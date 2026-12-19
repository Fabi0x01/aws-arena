package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const pythonRunner = `
import importlib.util, io, json, os, sys, contextlib, traceback

task = "/var/task"
sys.path.insert(0, task)
handler = os.environ.get("LAMBDA_HANDLER", "index.handler")
mod_name, fn_name = handler.rsplit(".", 1)
event = json.loads(sys.stdin.read() or "{}")

class Ctx:
    function_name = os.environ.get("AWS_LAMBDA_FUNCTION_NAME", "fn")
    aws_request_id = os.environ.get("ARENA_REQ_ID", "req-0")
    invoked_function_arn = os.environ.get("ARENA_FN_ARN", "")
    memory_limit_in_mb = int(os.environ.get("AWS_LAMBDA_FUNCTION_MEMORY_SIZE", "128"))

log_buf = io.StringIO()
try:
    mod_path = os.path.join(task, *mod_name.split(".")) + ".py"
    spec = importlib.util.spec_from_file_location(mod_name, mod_path)
    if spec is None or spec.loader is None:
        raise FileNotFoundError(f"Handler module not found: {mod_path}")
    mod = importlib.util.module_from_spec(spec)
    with contextlib.redirect_stdout(log_buf), contextlib.redirect_stderr(log_buf):
        spec.loader.exec_module(mod)
        fn = getattr(mod, fn_name)
        res = fn(event, Ctx())
    out = {"result": res, "logs": log_buf.getvalue()}
except Exception as e:
    out = {
        "error": {"errorMessage": str(e), "errorType": type(e).__name__, "stackTrace": traceback.format_exc()},
        "logs": log_buf.getvalue() + "\n" + traceback.format_exc(),
    }
sys.stdout.write(json.dumps(out))
`

const nodeRunner = `
const fs = require("fs");
const path = require("path");
const { pathToFileURL } = require("url");

(async () => {
  const task = "/var/task";
  const handler = process.env.LAMBDA_HANDLER || "index.handler";
  const lastDot = handler.lastIndexOf(".");
  const modName = handler.slice(0, lastDot);
  const fnName = handler.slice(lastDot + 1);
  const raw = fs.readFileSync(0, "utf8") || "{}";
  const event = JSON.parse(raw);

  const logs = [];
  const capture = (...args) => logs.push(args.map((a) => (typeof a === "string" ? a : JSON.stringify(a))).join(" "));
  const origLog = console.log, origErr = console.error, origWarn = console.warn;
  console.log = capture; console.error = capture; console.warn = capture;

  const ctx = {
    functionName: process.env.AWS_LAMBDA_FUNCTION_NAME || "fn",
    awsRequestId: process.env.ARENA_REQ_ID || "req-0",
    invokedFunctionArn: process.env.ARENA_FN_ARN || "",
    memoryLimitInMB: process.env.AWS_LAMBDA_FUNCTION_MEMORY_SIZE || "128",
  };

  try {
    let modPath = path.join(task, modName + ".js");
    if (!fs.existsSync(modPath)) modPath = path.join(task, modName + ".mjs");
    if (!fs.existsSync(modPath)) modPath = path.join(task, modName + ".cjs");
    let mod;
    if (modPath.endsWith(".mjs")) {
      mod = await import(pathToFileURL(modPath).href);
    } else {
      delete require.cache[modPath];
      mod = require(modPath);
    }
    const fn = mod[fnName];
    if (typeof fn !== "function") throw new Error("Handler export not a function: " + handler);
    const res = await fn(event, ctx);
    console.log = origLog; console.error = origErr; console.warn = origWarn;
    process.stdout.write(JSON.stringify({ result: res === undefined ? null : res, logs: logs.join("\n") }));
  } catch (e) {
    console.log = origLog; console.error = origErr; console.warn = origWarn;
    process.stdout.write(JSON.stringify({
      error: { errorMessage: e.message || String(e), errorType: e.name || "Error", stackTrace: e.stack || "" },
      logs: logs.join("\n") + "\n" + (e.stack || ""),
    }));
  }
})();
`

type envelope struct {
	Result any            `json:"result"`
	Error  map[string]any `json:"error,omitempty"`
	Logs   string         `json:"logs"`
}

func reqID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func encodeLogs(s string) string {
	if len(s) > 4096 {
		s = s[len(s)-4096:]
	}
	return base64.StdEncoding.EncodeToString([]byte(s))
}

func invokeBootstrap(ctx context.Context, payload []byte, id, fnARN string) ([]byte, string, bool) {
	bootstrap := filepath.Join("/var/task", "bootstrap")
	if _, err := os.Stat(bootstrap); err != nil {
		b, _ := json.Marshal(map[string]string{"errorMessage": "bootstrap executable not found", "errorType": "Runtime.InvalidHandler"})
		return b, "bootstrap not found", true
	}
	_ = os.Chmod(bootstrap, 0o755)

	var (
		mu       sync.Mutex
		served   bool
		respBody []byte
		isErr    bool
		doneCh   = make(chan struct{})
	)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /2018-06-01/runtime/invocation/next", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		already := served
		served = true
		mu.Unlock()
		if already {
			<-r.Context().Done()
			return
		}
		w.Header().Set("Lambda-Runtime-Aws-Request-Id", id)
		w.Header().Set("Lambda-Runtime-Invoked-Function-Arn", fnARN)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(payload)
	})
	mux.HandleFunc("POST /2018-06-01/runtime/invocation/", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		respBody = b
		isErr = strings.HasSuffix(r.URL.Path, "/error")
		mu.Unlock()
		w.WriteHeader(http.StatusAccepted)
		select {
		case <-doneCh:
		default:
			close(doneCh)
		}
	})
	mux.HandleFunc("POST /2018-06-01/runtime/init/error", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		respBody = b
		isErr = true
		mu.Unlock()
		w.WriteHeader(http.StatusAccepted)
		select {
		case <-doneCh:
		default:
			close(doneCh)
		}
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		b, _ := json.Marshal(map[string]string{"errorMessage": err.Error(), "errorType": "Runtime.ExitError"})
		return b, err.Error(), true
	}
	apiAddr := ln.Addr().String()
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), time.Second)
		_ = srv.Shutdown(shutCtx)
		cancel()
	}()

	var logBuf bytes.Buffer
	cmd := exec.CommandContext(ctx, bootstrap)
	cmd.Dir = "/var/task"
	cmd.Stdout = &logBuf
	cmd.Stderr = &logBuf
	cmd.Env = append(os.Environ(),
		"AWS_LAMBDA_RUNTIME_API="+apiAddr,
		"ARENA_REQ_ID="+id,
		"ARENA_FN_ARN="+fnARN,
	)
	if err := cmd.Start(); err != nil {
		b, _ := json.Marshal(map[string]string{"errorMessage": err.Error(), "errorType": "Runtime.ExitError"})
		return b, err.Error(), true
	}
	waitDone := func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}

	select {
	case <-doneCh:
		waitDone()
		mu.Lock()
		defer mu.Unlock()
		return respBody, logBuf.String(), isErr
	case <-ctx.Done():
		waitDone()
		b, _ := json.Marshal(map[string]string{"errorMessage": "Task timed out", "errorType": "Timeout"})
		return b, logBuf.String(), true
	}
}

func main() {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	mux.HandleFunc("POST /2015-03-15/functions/function/invocations", func(w http.ResponseWriter, r *http.Request) {
		payload, _ := io.ReadAll(r.Body)
		runtime := strings.ToLower(os.Getenv("LAMBDA_RUNTIME"))
		id := reqID()
		fnARN := os.Getenv("ARENA_FN_ARN")
		timeoutSec := 30
		if t := os.Getenv("LAMBDA_TIMEOUT"); t != "" {
			var parsed int
			if _, err := fmt.Sscanf(t, "%d", &parsed); err == nil && parsed > 0 {
				timeoutSec = parsed
			}
		}
		ctx, cancel := context.WithTimeout(r.Context(), time.Duration(timeoutSec)*time.Second)
		defer cancel()

		var outBytes []byte
		var logs string
		var failed bool

		switch {
		case strings.HasPrefix(runtime, "provided") || strings.HasPrefix(runtime, "go"):
			outBytes, logs, failed = invokeBootstrap(ctx, payload, id, fnARN)
		case strings.HasPrefix(runtime, "node"):
			cmd := exec.CommandContext(ctx, "node", "-e", nodeRunner)
			cmd.Dir = "/var/task"
			cmd.Stdin = bytes.NewReader(payload)
			cmd.Env = append(os.Environ(), "ARENA_REQ_ID="+id, "ARENA_FN_ARN="+fnARN)
			var stdout, stderr bytes.Buffer
			cmd.Stdout = &stdout
			cmd.Stderr = &stderr
			_ = cmd.Run()
			var env envelope
			if err := json.Unmarshal(stdout.Bytes(), &env); err != nil {
				failed = true
				logs = stderr.String() + stdout.String()
				outBytes, _ = json.Marshal(map[string]string{"errorMessage": "invalid runtime output: " + err.Error(), "errorType": "Runtime.ExitError"})
			} else if env.Error != nil {
				failed = true
				logs = env.Logs + stderr.String()
				outBytes, _ = json.Marshal(env.Error)
			} else {
				logs = env.Logs + stderr.String()
				outBytes, _ = json.Marshal(env.Result)
			}
		default: // python3.*
			cmd := exec.CommandContext(ctx, "python3", "-c", pythonRunner)
			cmd.Dir = "/var/task"
			cmd.Stdin = bytes.NewReader(payload)
			cmd.Env = append(os.Environ(), "ARENA_REQ_ID="+id, "ARENA_FN_ARN="+fnARN)
			var stdout, stderr bytes.Buffer
			cmd.Stdout = &stdout
			cmd.Stderr = &stderr
			_ = cmd.Run()
			var env envelope
			if err := json.Unmarshal(stdout.Bytes(), &env); err != nil {
				failed = true
				logs = stderr.String() + stdout.String()
				outBytes, _ = json.Marshal(map[string]string{"errorMessage": "invalid runtime output: " + err.Error(), "errorType": "Runtime.ExitError"})
			} else if env.Error != nil {
				failed = true
				logs = env.Logs + stderr.String()
				outBytes, _ = json.Marshal(env.Error)
			} else {
				logs = env.Logs + stderr.String()
				outBytes, _ = json.Marshal(env.Result)
			}
		}

		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Arena-Lambda-Log", encodeLogs(logs))
		if failed {
			w.Header().Set("X-Amz-Function-Error", "Unhandled")
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(outBytes)
	})
	log.Printf("lambda-rie listening on :8080")
	log.Fatal(http.ListenAndServe(":8080", mux))
}
