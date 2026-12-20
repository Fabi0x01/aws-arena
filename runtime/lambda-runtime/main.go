package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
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
	"syscall"
	"time"
)

const maxInvokeBodyBytes = 64 << 20 // 64 MiB

const pythonWorkerScript = `
def _arena_worker_main():
    import contextlib, glob, importlib.util, io, json, os, sys, traceback

    _raw_fd = os.dup(3)
    os.set_inheritable(_raw_fd, False)
    os.close(3)
    _ipc_file = os.fdopen(_raw_fd, "w", buffering=1, encoding="utf-8")

    def _make_ipc_writer(f):
        def _w(obj):
            f.write(json.dumps(obj) + "\n")
            f.flush()
        return _w

    write_ipc = _make_ipc_writer(_ipc_file)
    del _ipc_file, _raw_fd

    managed_keys = (
        "AWS_ACCESS_KEY_ID",
        "AWS_SECRET_ACCESS_KEY",
        "AWS_SESSION_TOKEN",
        "AWS_REGION",
        "AWS_DEFAULT_REGION",
        "ARENA_FN_ARN",
        "ARENA_REQ_ID",
    )
    baseline_env = {k: os.environ.get(k) for k in managed_keys}

    task = "/var/task"
    for p in reversed(glob.glob("/opt/python/lib/python3*/site-packages")):
        if p not in sys.path:
            sys.path.insert(0, p)
    if os.path.isdir("/opt/python") and "/opt/python" not in sys.path:
        sys.path.insert(0, "/opt/python")
    if task not in sys.path:
        sys.path.insert(0, task)

    state = {"handler": None, "mod_key": None}

    class Ctx:
        def __init__(self, req):
            self.function_name = req.get("fnName") or os.environ.get("AWS_LAMBDA_FUNCTION_NAME", "fn")
            self.aws_request_id = req.get("reqId") or os.environ.get("ARENA_REQ_ID", "req-0")
            self.invoked_function_arn = req.get("fnArn") or os.environ.get("ARENA_FN_ARN", "")
            try:
                self.memory_limit_in_mb = int(req.get("memorySize") or os.environ.get("AWS_LAMBDA_FUNCTION_MEMORY_SIZE", "128"))
            except Exception:
                self.memory_limit_in_mb = 128

    def load_handler(handler):
        if state["handler"] is not None and state["mod_key"] == handler:
            return state["handler"]
        if "." not in handler:
            raise ValueError(f"Invalid handler format: {handler}")
        mod_name, fn_name = handler.rsplit(".", 1)
        if not mod_name or not fn_name or mod_name.startswith("/") or mod_name.startswith("\\") or os.path.isabs(mod_name):
            raise ValueError(f"Invalid handler path: {handler}")
        raw_parts = mod_name.replace("\\", "/").split("/")
        if any(p in ("", "..") for p in raw_parts):
            raise ValueError(f"Invalid handler path: {handler}")
        rel_parts = []
        for seg in raw_parts:
            sub_segs = seg.split(".")
            if any(s in ("", "..") for s in sub_segs):
                raise ValueError(f"Invalid handler path: {handler}")
            rel_parts.extend(sub_segs)
        task_real = os.path.realpath(task)
        task_prefix = task_real if task_real.endswith(os.sep) else task_real + os.sep
        candidate = os.path.join(task_real, *rel_parts) + ".py"
        mod_path = os.path.realpath(candidate)
        if not mod_path.startswith(task_prefix):
            raise ValueError(f"Handler path escapes task root: {handler}")
        spec = importlib.util.spec_from_file_location(".".join(rel_parts), mod_path)
        if spec is None or spec.loader is None:
            raise FileNotFoundError(f"Handler module not found: {mod_path}")
        mod = importlib.util.module_from_spec(spec)
        sys.modules[mod.__name__] = mod
        spec.loader.exec_module(mod)
        fn = getattr(mod, fn_name)
        state["handler"] = fn
        state["mod_key"] = handler
        return fn

    for line in sys.stdin:
        line = line.strip()
        if not line:
            continue
        log_buf = io.StringIO()
        try:
            req = json.loads(line)
            for k, base_v in baseline_env.items():
                if base_v is None:
                    os.environ.pop(k, None)
                else:
                    os.environ[k] = base_v
            env_updates = req.get("env") or {}
            for k, v in env_updates.items():
                if v is None:
                    os.environ.pop(k, None)
                else:
                    os.environ[k] = str(v)
            event = req.get("event")
            if event is None:
                event = {}
            handler = req.get("handler") or os.environ.get("LAMBDA_HANDLER", "index.handler")
            with contextlib.redirect_stdout(log_buf), contextlib.redirect_stderr(log_buf):
                fn = load_handler(handler)
                res = fn(event, Ctx(req))
            out = {"result": res, "logs": log_buf.getvalue()}
        except Exception as e:
            out = {
                "error": {"errorMessage": str(e), "errorType": type(e).__name__, "stackTrace": traceback.format_exc()},
                "logs": log_buf.getvalue() + "\n" + traceback.format_exc(),
            }
        write_ipc(out)

_arena_worker_main()
`

const nodeWorkerScript = `
(() => {
  const fs = require("fs");
  const net = require("net");
  const path = require("path");
  const Module = require("module");
  const readline = require("readline");
  const { pathToFileURL } = require("url");

  const writeIPC = (() => {
    const sockPath = process.env.ARENA_IPC_SOCK;
    delete process.env.ARENA_IPC_SOCK;
    if (!sockPath) throw new Error("Missing ARENA_IPC_SOCK");
    const sock = net.createConnection(sockPath);
    sock.on("error", () => {});
    const ready = new Promise((resolve, reject) => {
      sock.once("connect", () => {
        try { fs.unlinkSync(sockPath); } catch (_) {}
        resolve();
      });
      sock.once("error", reject);
    });
    return async (obj) => {
      await ready;
      const line = JSON.stringify(obj) + "\n";
      await new Promise((resolve, reject) => {
        sock.write(line, (err) => (err ? reject(err) : resolve()));
      });
    };
  })();

  const MANAGED_KEYS = [
    "AWS_ACCESS_KEY_ID",
    "AWS_SECRET_ACCESS_KEY",
    "AWS_SESSION_TOKEN",
    "AWS_REGION",
    "AWS_DEFAULT_REGION",
    "ARENA_FN_ARN",
    "ARENA_REQ_ID",
  ];
  const BASELINE_ENV = Object.create(null);
  for (const k of MANAGED_KEYS) {
    BASELINE_ENV[k] = Object.prototype.hasOwnProperty.call(process.env, k) ? process.env[k] : undefined;
  }

  const task = "/var/task";
  const nodeMajor = process.versions.node.split(".")[0];
  const layerPaths = [
    "/opt/nodejs/node" + nodeMajor + "/node_modules",
    "/opt/nodejs/node_modules",
  ];
  const existingNodePath = process.env.NODE_PATH ? process.env.NODE_PATH.split(path.delimiter) : [];
  const mergedNodePath = [...layerPaths, ...existingNodePath].filter(Boolean);
  process.env.NODE_PATH = mergedNodePath.join(path.delimiter);
  Module._initPaths();

  const origLog = console.log;
  const origErr = console.error;
  const origWarn = console.warn;

  const modCache = new Map();

  async function resolveHandler(handler) {
    if (modCache.has(handler)) return modCache.get(handler);
    const lastDot = handler.lastIndexOf(".");
    if (lastDot < 0) throw new Error("Invalid handler format: " + handler);
    const modName = handler.slice(0, lastDot);
    const fnName = handler.slice(lastDot + 1);
    if (!modName || !fnName || path.isAbsolute(modName) || modName.startsWith("/") || modName.startsWith("\\")) {
      throw new Error("Invalid handler path: " + handler);
    }
    const rawParts = modName.replace(/\\/g, "/").split("/");
    if (rawParts.some((p) => p === "" || p === "..")) {
      throw new Error("Invalid handler path: " + handler);
    }
    const taskReal = fs.realpathSync(task);
    const taskPrefix = taskReal.endsWith(path.sep) ? taskReal : taskReal + path.sep;
    let modPath = "";
    for (const ext of [".js", ".mjs", ".cjs"]) {
      const candidate = path.join(taskReal, modName + ext);
      if (!fs.existsSync(candidate)) continue;
      const resolved = fs.realpathSync(candidate);
      if (!resolved.startsWith(taskPrefix)) {
        throw new Error("Handler path escapes task root: " + handler);
      }
      modPath = resolved;
      break;
    }
    if (!modPath) throw new Error("Handler module not found: " + modName);
    let mod;
    if (modPath.endsWith(".mjs")) {
      mod = await import(pathToFileURL(modPath).href);
    } else {
      mod = require(modPath);
    }
    const fn = mod[fnName];
    if (typeof fn !== "function") throw new Error("Handler export not a function: " + handler);
    modCache.set(handler, fn);
    return fn;
  }

  const rl = readline.createInterface({ input: process.stdin, crlfDelay: Infinity });
  let chain = Promise.resolve();

  rl.on("line", (line) => {
    const trimmed = line.trim();
    if (!trimmed) return;
    chain = chain.then(async () => {
      const logs = [];
      const capture = (...args) =>
        logs.push(args.map((a) => (typeof a === "string" ? a : JSON.stringify(a))).join(" "));
      try {
        const req = JSON.parse(trimmed);
        for (const k of MANAGED_KEYS) {
          if (BASELINE_ENV[k] === undefined) delete process.env[k];
          else process.env[k] = BASELINE_ENV[k];
        }
        const envUpdates = req.env || {};
        for (const [k, v] of Object.entries(envUpdates)) {
          if (v === null || v === undefined) delete process.env[k];
          else process.env[k] = String(v);
        }
        const event = req.event !== undefined && req.event !== null ? req.event : {};
        const handler = req.handler || process.env.LAMBDA_HANDLER || "index.handler";
        const ctx = {
          functionName: req.fnName || process.env.AWS_LAMBDA_FUNCTION_NAME || "fn",
          awsRequestId: req.reqId || process.env.ARENA_REQ_ID || "req-0",
          invokedFunctionArn: req.fnArn || process.env.ARENA_FN_ARN || "",
          memoryLimitInMB: String(req.memorySize || process.env.AWS_LAMBDA_FUNCTION_MEMORY_SIZE || "128"),
        };
        console.log = capture; console.error = capture; console.warn = capture;
        const fn = await resolveHandler(handler);
        const res = await fn(event, ctx);
        console.log = origLog; console.error = origErr; console.warn = origWarn;
        await writeIPC({ result: res === undefined ? null : res, logs: logs.join("\n") });
      } catch (e) {
        console.log = origLog; console.error = origErr; console.warn = origWarn;
        await writeIPC({
          error: {
            errorMessage: e && e.message ? e.message : String(e),
            errorType: e && e.name ? e.name : "Error",
            stackTrace: e && e.stack ? e.stack : "",
          },
          logs: logs.join("\n") + "\n" + (e && e.stack ? e.stack : ""),
        });
      }
    });
  });
})();
`

type invokeReq struct {
	Event      json.RawMessage    `json:"event"`
	Env        map[string]*string `json:"env,omitempty"`
	Handler    string             `json:"handler,omitempty"`
	ReqID      string             `json:"reqId"`
	FnARN      string             `json:"fnArn"`
	FnName     string             `json:"fnName,omitempty"`
	MemorySize string             `json:"memorySize,omitempty"`
}

type envelope struct {
	Result any            `json:"result"`
	Error  map[string]any `json:"error,omitempty"`
	Logs   string         `json:"logs"`
}

type warmWorker struct {
	kind string // "python" | "node"

	mu      sync.Mutex
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	ipcR    io.ReadCloser
	ipcLn   net.Listener
	ipcSock string
	reader  *bufio.Reader
	stderr  *cappedBuffer
}

type cappedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
	max int
}

func newCappedBuffer(max int) *cappedBuffer {
	return &cappedBuffer{max: max}
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf.Write(p)
	if b.buf.Len() > b.max {
		excess := b.buf.Len() - b.max
		b.buf.Next(excess)
	}
	return len(p), nil
}

func (b *cappedBuffer) Drain() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := b.buf.String()
	b.buf.Reset()
	return s
}

func killProcessGroup(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	if pid := cmd.Process.Pid; pid > 0 {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
	}
	_ = cmd.Process.Kill()
}

func (w *warmWorker) startLocked() error {
	var (
		cmd     *exec.Cmd
		ipcR    io.ReadCloser
		ipcW    *os.File
		ipcLn   net.Listener
		ipcSock string
		err     error
	)
	env := append([]string(nil), os.Environ()...)
	if w.kind == "node" {
		ipcSock = filepath.Join(os.TempDir(), "arena-ipc-"+reqID()+".sock")
		_ = os.Remove(ipcSock)
		ipcLn, err = net.Listen("unix", ipcSock)
		if err != nil {
			return err
		}
		_ = os.Chmod(ipcSock, 0o600)
		if ul, ok := ipcLn.(*net.UnixListener); ok {
			_ = ul.SetDeadline(time.Now().Add(5 * time.Second))
		}
		env = append(env, "ARENA_IPC_SOCK="+ipcSock)
		cmd = exec.Command("node", "-e", nodeWorkerScript)
	} else {
		var rFile *os.File
		rFile, ipcW, err = os.Pipe()
		if err != nil {
			return err
		}
		ipcR = rFile
		cmd = exec.Command("python3", "-u", "-c", pythonWorkerScript)
		cmd.ExtraFiles = []*os.File{ipcW}
	}

	cmd.Dir = "/var/task"
	cmd.Env = env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		if ipcR != nil {
			_ = ipcR.Close()
		}
		if ipcW != nil {
			_ = ipcW.Close()
		}
		if ipcLn != nil {
			_ = ipcLn.Close()
		}
		if ipcSock != "" {
			_ = os.Remove(ipcSock)
		}
		return err
	}
	stderr := newCappedBuffer(16384)
	cmd.Stdout = stderr
	cmd.Stderr = stderr

	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		if ipcR != nil {
			_ = ipcR.Close()
		}
		if ipcW != nil {
			_ = ipcW.Close()
		}
		if ipcLn != nil {
			_ = ipcLn.Close()
		}
		if ipcSock != "" {
			_ = os.Remove(ipcSock)
		}
		return err
	}
	if ipcW != nil {
		// Close parent copy of write end so reads EOF if child exits.
		_ = ipcW.Close()
	}
	if ipcLn != nil {
		conn, aErr := ipcLn.Accept()
		_ = ipcLn.Close()
		_ = os.Remove(ipcSock)
		ipcLn = nil
		ipcSock = ""
		if aErr != nil {
			_ = stdin.Close()
			killProcessGroup(cmd)
			_ = cmd.Wait()
			return fmt.Errorf("node ipc connect failed: %w", aErr)
		}
		ipcR = conn
	}

	w.cmd = cmd
	w.stdin = stdin
	w.ipcR = ipcR
	w.ipcLn = ipcLn
	w.ipcSock = ipcSock
	w.reader = bufio.NewReaderSize(ipcR, 64*1024)
	w.stderr = stderr
	return nil
}

func (w *warmWorker) killLocked() {
	if w.stdin != nil {
		_ = w.stdin.Close()
		w.stdin = nil
	}
	if w.ipcR != nil {
		_ = w.ipcR.Close()
		w.ipcR = nil
	}
	if w.ipcLn != nil {
		_ = w.ipcLn.Close()
		w.ipcLn = nil
	}
	if w.ipcSock != "" {
		_ = os.Remove(w.ipcSock)
		w.ipcSock = ""
	}
	if w.cmd != nil {
		killProcessGroup(w.cmd)
		_ = w.cmd.Wait()
		w.cmd = nil
	}
	w.reader = nil
}

func (w *warmWorker) invoke(ctx context.Context, req invokeReq) ([]byte, string, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.cmd == nil {
		if err := w.startLocked(); err != nil {
			b, _ := json.Marshal(map[string]string{
				"errorMessage": "failed to start " + w.kind + " worker: " + err.Error(),
				"errorType":    "Runtime.ExitError",
			})
			return b, err.Error(), true
		}
	}

	line, err := json.Marshal(req)
	if err != nil {
		b, _ := json.Marshal(map[string]string{"errorMessage": err.Error(), "errorType": "Runtime.InvalidRequest"})
		return b, err.Error(), true
	}
	line = append(line, '\n')

	writeDone := make(chan error, 1)
	stdin := w.stdin
	go func() {
		_, wErr := stdin.Write(line)
		writeDone <- wErr
	}()
	select {
	case <-ctx.Done():
		extra := ""
		if w.stderr != nil {
			extra = w.stderr.Drain()
		}
		w.killLocked()
		<-writeDone
		errType := "Timeout"
		msg := "Task timed out"
		if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
			errType = "Runtime.ExitError"
			msg = ctx.Err().Error()
		}
		b, _ := json.Marshal(map[string]string{"errorMessage": msg, "errorType": errType})
		return b, extra, true
	case err := <-writeDone:
		if err != nil {
			extra := ""
			if w.stderr != nil {
				extra = w.stderr.Drain()
			}
			w.killLocked()
			b, _ := json.Marshal(map[string]string{
				"errorMessage": "worker stdin closed: " + err.Error(),
				"errorType":    "Runtime.ExitError",
			})
			return b, extra + "\n" + err.Error(), true
		}
	}

	type readResult struct {
		data []byte
		err  error
	}
	resCh := make(chan readResult, 1)
	rdr := w.reader
	go func() {
		data, rErr := rdr.ReadBytes('\n')
		resCh <- readResult{data: data, err: rErr}
	}()

	select {
	case <-ctx.Done():
		extra := ""
		if w.stderr != nil {
			extra = w.stderr.Drain()
		}
		w.killLocked()
		errType := "Timeout"
		msg := "Task timed out"
		if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
			errType = "Runtime.ExitError"
			msg = ctx.Err().Error()
		}
		b, _ := json.Marshal(map[string]string{"errorMessage": msg, "errorType": errType})
		return b, extra, true

	case rr := <-resCh:
		extra := ""
		if w.stderr != nil {
			extra = w.stderr.Drain()
		}
		if rr.err != nil {
			w.killLocked()
			b, _ := json.Marshal(map[string]string{
				"errorMessage": "worker exited unexpectedly: " + rr.err.Error(),
				"errorType":    "Runtime.ExitError",
			})
			return b, extra + string(rr.data), true
		}
		var env envelope
		if err := json.Unmarshal(bytes.TrimSpace(rr.data), &env); err != nil {
			w.killLocked()
			b, _ := json.Marshal(map[string]string{
				"errorMessage": "invalid runtime output: " + err.Error(),
				"errorType":    "Runtime.ExitError",
			})
			return b, extra + string(rr.data), true
		}
		logs := env.Logs
		if extra != "" {
			if logs != "" {
				logs += "\n"
			}
			logs += extra
		}
		if env.Error != nil {
			b, _ := json.Marshal(env.Error)
			return b, logs, true
		}
		b, _ := json.Marshal(env.Result)
		return b, logs, false
	}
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

func invokeBootstrap(ctx context.Context, payload []byte, id, fnARN string, envOverrides map[string]string) ([]byte, string, bool) {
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
		r.Body = http.MaxBytesReader(w, r.Body, maxInvokeBodyBytes)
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
		r.Body = http.MaxBytesReader(w, r.Body, maxInvokeBodyBytes)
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
	cmd := exec.Command(bootstrap)
	cmd.Dir = "/var/task"
	cmd.Stdout = &logBuf
	cmd.Stderr = &logBuf
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	env := append([]string(nil), os.Environ()...)
	env = append(env,
		"AWS_LAMBDA_RUNTIME_API="+apiAddr,
		"ARENA_REQ_ID="+id,
		"ARENA_FN_ARN="+fnARN,
	)
	for k, v := range envOverrides {
		env = append(env, k+"="+v)
	}
	cmd.Env = env
	if err := cmd.Start(); err != nil {
		b, _ := json.Marshal(map[string]string{"errorMessage": err.Error(), "errorType": "Runtime.ExitError"})
		return b, err.Error(), true
	}
	waitDone := func() {
		killProcessGroup(cmd)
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

func extractEnvOverrides(r *http.Request) (map[string]*string, map[string]string, string, string) {
	envPtrs := make(map[string]*string)
	envFlat := make(map[string]string)
	setOrNull := func(hdr, envKey string) {
		if v := r.Header.Get(hdr); v != "" {
			val := v
			envPtrs[envKey] = &val
			envFlat[envKey] = val
		} else {
			envPtrs[envKey] = nil
		}
	}
	setOrNull("X-Arena-Aws-Access-Key-Id", "AWS_ACCESS_KEY_ID")
	setOrNull("X-Arena-Aws-Secret-Access-Key", "AWS_SECRET_ACCESS_KEY")
	setOrNull("X-Arena-Aws-Session-Token", "AWS_SESSION_TOKEN")
	if reg := r.Header.Get("X-Arena-Aws-Region"); reg != "" {
		r1, r2 := reg, reg
		envPtrs["AWS_REGION"] = &r1
		envPtrs["AWS_DEFAULT_REGION"] = &r2
		envFlat["AWS_REGION"] = reg
		envFlat["AWS_DEFAULT_REGION"] = reg
	} else {
		envPtrs["AWS_REGION"] = nil
		envPtrs["AWS_DEFAULT_REGION"] = nil
	}
	id := r.Header.Get("X-Arena-Req-Id")
	if id == "" {
		id = reqID()
	}
	idVal := id
	envPtrs["ARENA_REQ_ID"] = &idVal
	envFlat["ARENA_REQ_ID"] = id

	fnARN := r.Header.Get("X-Arena-Fn-Arn")
	if fnARN == "" {
		fnARN = os.Getenv("ARENA_FN_ARN")
		envPtrs["ARENA_FN_ARN"] = nil
	} else {
		arnVal := fnARN
		envPtrs["ARENA_FN_ARN"] = &arnVal
		envFlat["ARENA_FN_ARN"] = fnARN
	}
	return envPtrs, envFlat, id, fnARN
}

func main() {
	pyWorker := &warmWorker{kind: "python"}
	nodeWorker := &warmWorker{kind: "node"}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	mux.HandleFunc("POST /2015-03-15/functions/function/invocations", func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, maxInvokeBodyBytes)
		payload, err := io.ReadAll(r.Body)
		if err != nil {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("X-Amz-Function-Error", "Unhandled")
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			b, _ := json.Marshal(map[string]string{"errorMessage": "Payload read failed: " + err.Error(), "errorType": "Runtime.InvalidRequest"})
			_, _ = w.Write(b)
			return
		}
		trimmed := bytes.TrimSpace(payload)
		if len(trimmed) == 0 {
			trimmed = []byte("{}")
		}
		if !json.Valid(trimmed) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("X-Amz-Function-Error", "Unhandled")
			w.WriteHeader(http.StatusOK)
			b, _ := json.Marshal(map[string]string{"errorMessage": "Invalid JSON payload", "errorType": "Runtime.InvalidRequest"})
			_, _ = w.Write(b)
			return
		}

		runtime := strings.ToLower(os.Getenv("LAMBDA_RUNTIME"))
		envPtrs, envFlat, id, fnARN := extractEnvOverrides(r)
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
			outBytes, logs, failed = invokeBootstrap(ctx, trimmed, id, fnARN, envFlat)
		case strings.HasPrefix(runtime, "node"):
			outBytes, logs, failed = nodeWorker.invoke(ctx, invokeReq{
				Event:      trimmed,
				Env:        envPtrs,
				Handler:    os.Getenv("LAMBDA_HANDLER"),
				ReqID:      id,
				FnARN:      fnARN,
				FnName:     os.Getenv("AWS_LAMBDA_FUNCTION_NAME"),
				MemorySize: os.Getenv("AWS_LAMBDA_FUNCTION_MEMORY_SIZE"),
			})
		default: // python3.*
			outBytes, logs, failed = pyWorker.invoke(ctx, invokeReq{
				Event:      trimmed,
				Env:        envPtrs,
				Handler:    os.Getenv("LAMBDA_HANDLER"),
				ReqID:      id,
				FnARN:      fnARN,
				FnName:     os.Getenv("AWS_LAMBDA_FUNCTION_NAME"),
				MemorySize: os.Getenv("AWS_LAMBDA_FUNCTION_MEMORY_SIZE"),
			})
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
