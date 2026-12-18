package api

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"net/http"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
)

const sessionCookie = "probe_session"
const sessionTTL = 7 * 24 * time.Hour

// sessionStore 内存会话表。
type sessionStore struct {
	mu       sync.RWMutex
	sessions map[string]time.Time // token -> 过期时间
}

func newSessionStore() *sessionStore {
	s := &sessionStore{sessions: make(map[string]time.Time)}
	go s.gc()
	return s
}

func (s *sessionStore) gc() {
	t := time.NewTicker(time.Hour)
	for range t.C {
		now := time.Now()
		s.mu.Lock()
		for tok, exp := range s.sessions {
			if now.After(exp) {
				delete(s.sessions, tok)
			}
		}
		s.mu.Unlock()
	}
}

func (s *sessionStore) create() string {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	tok := hex.EncodeToString(b)
	s.mu.Lock()
	s.sessions[tok] = time.Now().Add(sessionTTL)
	s.mu.Unlock()
	return tok
}

func (s *sessionStore) recent(tok string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return time.Until(s.sessions[tok]) > sessionTTL-15*time.Minute
}

func (s *sessionStore) valid(tok string) bool {
	if tok == "" || s == nil {
		return false
	}
	s.mu.RLock()
	exp, ok := s.sessions[tok]
	s.mu.RUnlock()
	return ok && time.Now().Before(exp)
}

func (s *sessionStore) revoke(tok string) {
	s.mu.Lock()
	delete(s.sessions, tok)
	s.mu.Unlock()
}

// revokeAll 吊销所有会话（改密码后强制全部重新登录）。
func (s *sessionStore) revokeAll() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.sessions = make(map[string]time.Time)
	s.mu.Unlock()
}

// loginLimiter 简单的登录失败限速（按无差别全局计数）。
type loginLimiter struct {
	mu       sync.Mutex
	fails    int
	blockTil time.Time
}

func (l *loginLimiter) blocked() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return time.Now().Before(l.blockTil)
}

func (l *loginLimiter) fail() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.fails++
	if l.fails >= 5 {
		l.blockTil = time.Now().Add(time.Minute)
		l.fails = 0
	}
}

func (l *loginLimiter) reset() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.fails = 0
}

// 初始凭据仅在数据库明确没有对应设置时生效。
func (a *API) effectiveUser() string {
	u, found, err := a.deps.Store.LookupSetting(settingAdminUser)
	if err != nil {
		return ""
	}
	if found {
		return u
	}
	return a.adminUser
}

func (a *API) checkPassword(pass string) bool {
	hash, found, err := a.deps.Store.LookupSetting(settingPassHash)
	if err != nil || pass == "" {
		return false
	}
	if found {
		return bcrypt.CompareHashAndPassword([]byte(hash), []byte(pass)) == nil
	}
	return subtle.ConstantTimeCompare([]byte(pass), []byte(a.adminPass)) == 1
}

func setSessionCookie(w http.ResponseWriter, r *http.Request, name, value string) {
	age := int(sessionTTL.Seconds())
	if value == "" {
		age = -1
	}
	http.SetCookie(w, &http.Cookie{Name: name, Value: value, Path: "/", HttpOnly: true, Secure: secureRequest(r), SameSite: http.SameSiteLaxMode, MaxAge: age})
}

func (a *API) revokeAdmins() {
	a.sessions.revokeAll()
	a.codes.clear()
	if a.pusher != nil {
		a.pusher.disconnect(func(c *browserClient) bool { return c.admin != "" })
	}
}

// auth 是要求登录的中间件。
func (a *API) auth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(sessionCookie)
		if err != nil || !a.sessions.valid(c.Value) {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return
		}
		if r.Method != "GET" && r.URL.Path != "/api/admin/reauth" && !a.sessions.recent(c.Value) {
			writeError(w, http.StatusForbidden, "reauth_required")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (a *API) handleLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if a.loginLimit.blocked() {
		writeError(w, http.StatusTooManyRequests, "too many attempts, try again later")
		return
	}
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "bad request")
		return
	}
	a.policyMu.RLock()
	defer a.policyMu.RUnlock()
	user := a.effectiveUser()
	userOK := user != "" && subtle.ConstantTimeCompare([]byte(body.Username), []byte(user)) == 1
	passOK := a.checkPassword(body.Password)
	if !userOK || !passOK {
		a.loginLimit.fail()
		writeError(w, http.StatusUnauthorized, "invalid credentials")
		return
	}
	a.loginLimit.reset()
	tok := a.sessions.create()
	setSessionCookie(w, r, sessionCookie, tok)
	// 已绑定 TG 时发送登录提醒。
	a.notifyTG("面板登录提醒",
		"管理员 "+body.Username+" 登录了面板后台。\n时间："+time.Now().Format("2006-01-02 15:04:05")+
			"\n来源 IP："+clientIP(r)+"\n\n若非本人操作，请立即修改密码！")
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (a *API) handleReauth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, 405, "method not allowed")
		return
	}
	if a.loginLimit.blocked() {
		writeError(w, 429, "请稍后重试")
		return
	}
	var body struct {
		Password string `json:"password"`
	}
	if readJSON(r, &body) != nil {
		writeError(w, 400, "bad request")
		return
	}
	a.policyMu.Lock()
	defer a.policyMu.Unlock()
	old, err := r.Cookie(sessionCookie)
	if err != nil || !a.sessions.valid(old.Value) || !a.checkPassword(body.Password) {
		a.loginLimit.fail()
		writeError(w, 401, "管理员密码错误或会话已失效")
		return
	}
	a.loginLimit.reset()
	a.sessions.revoke(old.Value)
	if a.pusher != nil {
		a.pusher.disconnect(func(c *browserClient) bool { return c.admin == old.Value })
	}
	setSessionCookie(w, r, sessionCookie, a.sessions.create())
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (a *API) handleLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, 405, "method not allowed")
		return
	}
	a.policyMu.Lock()
	defer a.policyMu.Unlock()
	admin, visitor := cookieValue(r, sessionCookie), cookieValue(r, statusCookie)
	a.sessions.revoke(admin)
	a.statusSessions.revoke(visitor)
	if a.pusher != nil {
		a.pusher.disconnect(func(c *browserClient) bool {
			return (admin != "" && c.admin == admin) || (visitor != "" && c.visitor == visitor)
		})
	}
	setSessionCookie(w, r, sessionCookie, "")
	setSessionCookie(w, r, statusCookie, "")
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (a *API) handleMe(w http.ResponseWriter, r *http.Request) {
	c, err := r.Cookie(sessionCookie)
	loggedIn := err == nil && a.sessions.valid(c.Value)
	writeJSON(w, http.StatusOK, map[string]bool{"logged_in": loggedIn})
}
