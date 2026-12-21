package transfer

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func TestRealSFTPServerPutGetOverS3(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "tf.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	svc := NewService(d)
	defer svc.StopSession(t.Context(), "s1")

	objects := map[string][]byte{}
	fakeGW := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := strings.TrimPrefix(r.URL.Path, "/my-bkt/")
		switch r.Method {
		case http.MethodPut:
			b, _ := io.ReadAll(r.Body)
			objects[key] = b
			w.WriteHeader(200)
		case http.MethodGet:
			if data, ok := objects[key]; ok {
				_, _ = w.Write(data)
				return
			}
			w.WriteHeader(404)
		}
	})
	svc.SetGateway(fakeGW, func(sid string) *sts.CallerIdentity {
		return &sts.CallerIdentity{SessionID: sid, AccountID: "111111111111", AccessKeyID: "AKIA", SecretAccessKey: "SEC"}
	})
	caller := &sts.CallerIdentity{SessionID: "s1", AccountID: "111111111111"}
	call := func(op string, body map[string]any) map[string]any {
		raw, _ := json.Marshal(body)
		rr := httptest.NewRecorder()
		svc.HandleAWS(rr, httptest.NewRequest(http.MethodPost, "/", nil), &gateway.ParsedRequest{Service: "transfer", Operation: op, Region: "us-east-1", RawBody: raw}, caller)
		var out map[string]any
		_ = json.Unmarshal(rr.Body.Bytes(), &out)
		return out
	}

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sshPub, _ := ssh.NewPublicKey(pub)
	signer, _ := ssh.NewSignerFromKey(priv)

	srvID := call("CreateServer", map[string]any{"Protocols": []string{"SFTP"}})["ServerId"].(string)
	srv := call("DescribeServer", map[string]any{"ServerId": srvID})["Server"].(map[string]any)
	endpoint := srv["_endpoint"].(string)

	call("CreateUser", map[string]any{"ServerId": srvID, "UserName": "alice", "HomeDirectory": "/my-bkt/uploads"})
	call("ImportSshPublicKey", map[string]any{"ServerId": srvID, "UserName": "alice", "SshPublicKeyBody": string(ssh.MarshalAuthorizedKey(sshPub))})

	client, err := ssh.Dial("tcp", endpoint, &ssh.ClientConfig{
		User:            "alice",
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
	})
	if err != nil {
		t.Fatalf("SSH dial failed: %v", err)
	}
	defer client.Close()

	sc, err := sftp.NewClient(client)
	if err != nil {
		t.Fatalf("SFTP client failed: %v", err)
	}
	defer sc.Close()

	f, err := sc.Create("hello.txt")
	if err != nil {
		t.Fatalf("SFTP create failed: %v", err)
	}
	_, _ = f.Write([]byte("hello real sftp over s3"))
	_ = f.Close()

	if string(objects["uploads/hello.txt"]) != "hello real sftp over s3" {
		t.Fatalf("expected S3 upload from SFTP, got %+v", objects)
	}
}
