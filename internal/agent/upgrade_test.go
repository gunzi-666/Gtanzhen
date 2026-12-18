package agent

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"probe/internal/protocol"
)

func TestVerifiedDownload(t *testing.T) {
	pub, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	msg := []byte("test artifact, not executable")
	filename := agentFilename()
	sig := ed25519.Sign(private, []byte(fmt.Sprintf("%x  %s\n", sha256.Sum256(msg), filename)))
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/redirect/"):
			http.Redirect(w, r, "http://localhost/unused", http.StatusFound)
		case strings.HasSuffix(r.URL.Path, ".sig"):
			w.Write(sig)
		case strings.HasPrefix(r.URL.Path, "/tampered/"):
			w.Write([]byte("wrong contents"))
		default:
			w.Write(msg)
		}
	}))
	defer srv.Close()
	dir := t.TempDir()
	get := func(target string) (string, error) {
		return downloadVerified(t.Context(), srv.Client().Transport, dir, target, pub)
	}
	for _, target := range []string{
		srv.URL + "/tampered/" + filename,
		srv.URL + "/redirect/" + filename,
		srv.URL + "/other-platform",
		"http" + strings.TrimPrefix(srv.URL, "https") + "/" + filename,
	} {
		if _, err := get(target); err == nil {
			t.Fatalf("accepted invalid artifact %q", target)
		}
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
		t.Fatal("failed downloads retained")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := downloadVerified(ctx, srv.Client().Transport, dir, srv.URL+"/"+filename, pub); !errors.Is(err, context.Canceled) {
		t.Fatal("cancellation", err)
	}
	artifact, err := get(srv.URL + "/" + filename)
	if err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(artifact); err != nil || !bytes.Equal(data, msg) {
		t.Fatal("unexpected contents")
	}
}

func TestUpgradeGates(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	task := protocol.TaskDispatch{TaskID: "u", Type: protocol.TaskUpgrade, Target: "https://localhost/" + agentFilename(), SignTs: time.Now().Unix() - 10, Timeout: 1, Nonce: "n"}
	task.Sign = protocol.SignTask("fixture", task)
	for _, cfg := range []Config{
		{Secret: "fixture"},
		{Secret: "fixture", UpgradeKey: pub, DisableUpgrade: true},
	} {
		res := NewClient(cfg).executor.Run(t.Context(), task)
		if !strings.Contains(res.Error, "disabled") {
			t.Fatalf("gate failed: %+v", res)
		}
	}
	executor := NewClient(Config{Secret: "fixture", UpgradeKey: pub}).executor
	res := executor.Run(t.Context(), task)
	if !strings.Contains(res.Error, context.DeadlineExceeded.Error()) || executor.upgrading.Load() {
		t.Fatalf("expired upgrade: %+v", res)
	}
	executor.upgrading.Store(true)
	task.TaskID, task.Nonce = "second", "n2"
	task.Sign = protocol.SignTask("fixture", task)
	if res = executor.Run(t.Context(), task); !strings.Contains(res.Error, "already in progress") {
		t.Fatalf("mutual exclusion failed: %+v", res)
	}
}

// 只用临时密钥和虚拟制品，脚本不连接任何远程服务。
func TestReleaseScriptInterop(t *testing.T) {
	script := filepath.Join("..", "..", "scripts", "sign-release.sh")
	if _, err := os.Stat(script); err != nil {
		t.Skip("source tree unavailable")
	}
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash unavailable")
	}
	version, err := exec.Command("openssl", "version").Output()
	if err != nil || !strings.HasPrefix(string(version), "OpenSSL 3.") {
		t.Skip("OpenSSL 3 unavailable")
	}

	pub, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	der, err := x509.MarshalPKCS8PrivateKey(private)
	if err != nil {
		t.Fatal(err)
	}
	key := filepath.Join(dir, "key.pem")
	keyData := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	if err := os.WriteFile(key, keyData, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := ParseUpgradeKey(keyData); err == nil {
		t.Fatal("private key accepted as trust root")
	}
	der, err = x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	pinned, err := ParseUpgradeKey(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
	if err != nil {
		t.Fatal(err)
	}
	msg := []byte("release fixture\n")
	paths := []string{filepath.Join(dir, agentFilename()), filepath.Join(dir, "probe-server-windows-amd64.exe")}
	for _, path := range paths {
		if err := os.WriteFile(path, msg, 0600); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.CommandContext(t.Context(), "bash", script, paths[0], paths[1], paths[0]+".sig")
	cmd.Env = append(os.Environ(), "PROBE_SIGNING_KEY_FILE="+key)
	out, err := cmd.CombinedOutput()
	if err != nil || bytes.Contains(out, keyData) {
		t.Fatalf("release script failed: %v", err)
	}
	for _, path := range paths {
		sig, err := os.ReadFile(path + ".sig")
		if err != nil {
			t.Fatal(err)
		}
		if !VerifyUpgradeSignature(pinned, filepath.Base(path), sha256.Sum256(msg), sig) {
			t.Fatal("signature mismatch")
		}
		if VerifyUpgradeSignature(pinned, "changed", sha256.Sum256(msg), sig) {
			t.Fatal("filename not bound")
		}
	}
	if _, err := os.Stat(paths[0] + ".sig.sig"); !os.IsNotExist(err) {
		t.Fatal("signed a signature")
	}
}
