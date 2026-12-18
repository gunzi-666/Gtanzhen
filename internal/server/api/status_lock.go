package api

import (
	"net/http"

	"golang.org/x/crypto/bcrypt"
)

// 状态页访问密码相关设置键。
const (
	settingStatusPwEnabled = "status_password_enabled" // "1" 开启
	settingStatusPwHash    = "status_password_hash"    // bcrypt 哈希
)

const statusCookie = "probe_status"

func cookieValue(r *http.Request, name string) string {
	if c, err := r.Cookie(name); err == nil {
		return c.Value
	}
	return ""
}

// 只有明确未开启保护才允许匿名访问。读取失败、值异常或密码缺失均拒绝放行。
func (a *API) statusPolicy() (bool, error) {
	value, found, err := a.deps.Store.LookupSetting(settingStatusPwEnabled)
	if err != nil {
		return true, err
	}
	return found && value != "0", nil
}

func (a *API) statusUnlocked(r *http.Request) bool {
	locked, err := a.statusPolicy()
	if err != nil {
		return false
	}
	return !locked || a.statusSessions.valid(cookieValue(r, statusCookie)) || a.sessions.valid(cookieValue(r, sessionCookie))
}

// requireStatusAccess 公开接口的守卫；未解锁时写 401 并返回 false。
func (a *API) requireStatusAccess(w http.ResponseWriter, r *http.Request) bool {
	if a.statusUnlocked(r) {
		return true
	}
	writeError(w, http.StatusUnauthorized, "status_locked")
	return false
}

// handleStatusUnlock 处理 POST /api/public/unlock：校验状态页密码并发放 cookie。
func (a *API) handleStatusUnlock(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var body struct {
		Password string `json:"password"`
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "bad request")
		return
	}
	a.policyMu.RLock()
	defer a.policyMu.RUnlock()
	locked, err := a.statusPolicy()
	if err != nil {
		writeError(w, 503, "状态页配置读取失败")
		return
	}
	if !locked {
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		return
	}
	if a.statusLimit.blocked() {
		writeError(w, http.StatusTooManyRequests, "尝试过于频繁，请稍后再试")
		return
	}
	hash, found, err := a.deps.Store.LookupSetting(settingStatusPwHash)
	if err != nil || !found || hash == "" {
		writeError(w, 503, "状态页密码尚不可用")
		return
	}
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(body.Password)) != nil {
		a.statusLimit.fail()
		writeError(w, http.StatusUnauthorized, "密码错误")
		return
	}
	a.statusLimit.reset()
	tok := a.statusSessions.create()
	setSessionCookie(w, r, statusCookie, tok)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
