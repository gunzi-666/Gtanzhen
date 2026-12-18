package agent

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"probe/internal/protocol"
)

// CleanupOldBinary 清理上次升级留下的旧二进制（启动时调用，失败忽略）。
func CleanupOldBinary() {
	if exe, err := selfPath(); err == nil {
		_ = os.Remove(exe + ".old")
	}
}

// selfPath 返回当前可执行文件的真实路径（解析符号链接）。
func selfPath() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(exe)
}

// ParseUpgradeKey 加载本机管理员预置的 Ed25519 公钥，不从面板或发布页自动获取密钥。
func ParseUpgradeKey(data []byte) (ed25519.PublicKey, error) {
	block, rest := pem.Decode(data)
	if block != nil && block.Type == "PUBLIC KEY" && len(bytes.TrimSpace(rest)) == 0 {
		key, err := x509.ParsePKIXPublicKey(block.Bytes)
		if pub, ok := key.(ed25519.PublicKey); err == nil && ok {
			return pub, nil
		}
	}
	return nil, errors.New("expected one Ed25519 public key in PKIX PEM format")
}

// VerifyUpgradeSignature 验证 sha256sum 生成的一整行，绑定发布文件名和摘要。
func VerifyUpgradeSignature(pub ed25519.PublicKey, filename string, digest [sha256.Size]byte, sig []byte) bool {
	msg := fmt.Sprintf("%x  %s\n", digest, filename)
	return len(pub) == ed25519.PublicKeySize && ed25519.Verify(pub, []byte(msg), sig)
}

func agentFilename() string {
	name := "probe-agent-" + runtime.GOOS + "-" + runtime.GOARCH
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return name
}

// upgrade 只处理通过 Run 验证的升级任务。凭据与升级信任根是独立的。
func (e *Executor) upgrade(ctx context.Context, res *protocol.TaskResult, task protocol.TaskDispatch, timeout time.Duration) {
	if len(e.upgradeKey) != ed25519.PublicKeySize {
		res.Error = "agent upgrade disabled or no trusted public key configured"
		return
	}
	if !e.upgrading.CompareAndSwap(false, true) {
		res.Error = "agent upgrade already in progress"
		return
	}
	defer func() {
		// 成功时一直持有互斥，直到新进程启动。
		if !res.Success {
			e.upgrading.Store(false)
		}
	}()

	// 覆盖下载、验签和版本自检。迟到的任务也不能获得全新的等待窗口。
	timeout = min(timeout, 5*time.Minute)
	deadline := time.Unix(task.SignTs, 0).Add(timeout)
	if limit := time.Now().Add(timeout); deadline.After(limit) {
		deadline = limit
	}
	ctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()

	exe, err := selfPath()
	if err != nil {
		res.Error = "cannot locate running agent"
		return
	}
	tmp, err := downloadVerified(ctx, http.DefaultTransport, filepath.Dir(exe), task.Target, e.upgradeKey)
	if err != nil {
		res.Error = err.Error()
		return
	}
	defer os.Remove(tmp)

	// 只有验签通过的文件才会获得执行权限并进行版本检查。
	cmd := exec.CommandContext(ctx, tmp, "-version")
	configureCommand(cmd)
	verOut, err := runCommand(cmd)
	newVer := strings.TrimSpace(verOut)
	if err != nil || newVer == "" || len(newVer) > 128 || strings.ContainsAny(newVer, "\r\n") {
		res.Error = "new binary self-check failed"
		return
	}
	if err := ctx.Err(); err != nil {
		res.Error = err.Error()
		return
	}

	// Windows 上运行中的 exe 不能覆盖但可以改名，先把自己挪开再放新文件。
	old := exe + ".old"
	_ = os.Remove(old)
	if err := os.Rename(exe, old); err != nil {
		res.Error = "backup current binary failed"
		return
	}
	if err := os.Rename(tmp, exe); err != nil {
		res.Error = "replace binary failed"
		if os.Rename(old, exe) != nil {
			res.Error += "; restore previous binary manually from .old"
		}
		return
	}

	res.Success = true
	res.Output = fmt.Sprintf("upgraded %s -> %s, restarting", Version, newVer)
	log.Printf("upgrade done (%s -> %s), exiting for restart", Version, newVer)
	// 留出时间把结果发回面板，再退出交给 systemd 拉起新版本。
	time.AfterFunc(2*time.Second, func() { os.Exit(0) })
}

const maxUpgradeBytes = 128 << 20

// downloadVerified 用与当前程序同目录的独立临时文件接收内容，失败时清理。
// 不向面板转发可能包含临时签名 URL 的 HTTP 错误信息。
func downloadVerified(ctx context.Context, transport http.RoundTripper, dir, target string, key ed25519.PublicKey) (string, error) {
	u, err := url.Parse(target)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		u.Fragment != "" || path.Base(u.Path) != agentFilename() {
		return "", errors.New("expected an HTTPS URL for " + agentFilename())
	}
	client := &http.Client{Transport: transport, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if req.URL.Scheme != "https" || req.URL.User != nil || len(via) >= 10 {
			return errors.New("invalid upgrade redirect")
		}
		return nil
	}}
	get := func(address string) (io.ReadCloser, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
		if err != nil {
			return nil, errors.New("invalid upgrade request")
		}
		resp, err := client.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, errors.New("upgrade download failed")
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			return nil, fmt.Errorf("upgrade download HTTP %d", resp.StatusCode)
		}
		return resp.Body, nil
	}

	sigURL := *u
	sigURL.Path += ".sig"
	sigURL.RawPath = ""
	signature, err := get(sigURL.String())
	if err != nil {
		return "", fmt.Errorf("signature: %w", err)
	}
	sig, err := io.ReadAll(io.LimitReader(signature, ed25519.SignatureSize+1))
	signature.Close()
	if err != nil || len(sig) != ed25519.SignatureSize {
		return "", errors.New("invalid upgrade signature size")
	}
	body, err := get(target)
	if err != nil {
		return "", err
	}
	defer body.Close()
	f, err := os.CreateTemp(dir, ".probe-upgrade-*"+path.Ext(agentFilename()))
	if err != nil {
		return "", errors.New("cannot create temporary upgrade file")
	}
	tmp := f.Name()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(body, maxUpgradeBytes+1))
	closeErr := f.Close()
	if err != nil || closeErr != nil || n == 0 || n > maxUpgradeBytes {
		os.Remove(tmp)
		return "", errors.New("invalid or incomplete upgrade download")
	}
	if !VerifyUpgradeSignature(key, agentFilename(), [sha256.Size]byte(h.Sum(nil)), sig) {
		os.Remove(tmp)
		return "", errors.New("upgrade signature verification failed")
	}
	if err := os.Chmod(tmp, 0o755); err != nil {
		os.Remove(tmp)
		return "", errors.New("cannot make verified upgrade executable")
	}
	return tmp, nil
}
