package api

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// 每台服务器只保留最新的一次领用许可，退出、轮换或过期后不可再用。
type enrollment struct {
	digest   [32]byte
	session  string
	deadline time.Time
}
type enrollmentStore struct {
	mu      sync.Mutex
	tickets map[uint64]enrollment
}

func (e *enrollmentStore) forget(id uint64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.tickets, id)
}

func (a *API) handleAgentCredential(w http.ResponseWriter, r *http.Request, idStr, action string) {
	if r.Method != http.MethodPost {
		writeError(w, 405, "method not allowed")
		return
	}
	id, err := strconv.ParseUint(idStr, 10, 63)
	if err != nil || id == 0 {
		writeError(w, 400, "invalid id")
		return
	}
	// 与注销和签发并发时，先到者完整完成后再处理另一项。
	a.policyMu.Lock()
	defer a.policyMu.Unlock()
	session := cookieValue(r, sessionCookie)
	if !a.sessions.valid(session) {
		writeError(w, 401, "unauthorized")
		return
	}
	if action == "rotate-secret" {
		if err := a.deps.Store.RotateSecret(id); err != nil {
			writeError(w, 500, "密钥轮换失败")
			return
		}
		a.enrollment.forget(id)
		a.deps.Hub.ForgetServer(id)
		writeJSON(w, 200, map[string]bool{"ok": true})
		return
	}
	secret, err := a.deps.Store.SecretOf(id)
	if err != nil {
		writeError(w, 404, "服务器不可用")
		return
	}
	if action == "secret" {
		writeJSON(w, 200, map[string]string{"secret": secret})
		return
	}
	ticket := fmt.Sprintf("%d.%s", id, rand.Text())
	e := &a.enrollment
	e.mu.Lock()
	if e.tickets == nil {
		e.tickets = make(map[uint64]enrollment)
	}
	for k, t := range e.tickets {
		if time.Now().After(t.deadline) {
			delete(e.tickets, k)
		}
	}
	e.tickets[id] = enrollment{sha256.Sum256([]byte(ticket)), session, time.Now().Add(5 * time.Minute)}
	e.mu.Unlock()
	writeJSON(w, 200, map[string]string{"ticket": ticket})
}

func (a *API) handleEnroll(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, 405, "method not allowed")
		return
	}
	var body struct {
		Ticket string `json:"ticket"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1024)
	if readJSON(r, &body) != nil {
		writeError(w, 400, "bad request")
		return
	}
	prefix, _, _ := strings.Cut(body.Ticket, ".")
	id, err := strconv.ParseUint(prefix, 10, 63)
	digest := sha256.Sum256([]byte(body.Ticket))
	a.policyMu.RLock()
	defer a.policyMu.RUnlock()
	e := &a.enrollment
	e.mu.Lock()
	t, ok := e.tickets[id]
	if err != nil || !ok || subtle.ConstantTimeCompare(digest[:], t.digest[:]) != 1 || !time.Now().Before(t.deadline) || !a.sessions.valid(t.session) {
		e.mu.Unlock()
		writeError(w, 403, "安装凭据无效或已过期，请重新复制一键命令")
		return
	}
	delete(e.tickets, id)
	e.mu.Unlock()
	secret, err := a.deps.Store.SecretOf(id)
	if err != nil {
		writeError(w, 503, "服务器不可用")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	fmt.Fprintln(w, secret)
}
