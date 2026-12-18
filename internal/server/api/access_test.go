package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"probe/internal/server/hub"
	"probe/internal/server/store"
)

func testAccessAPI(t *testing.T) *API {
	t.Helper()
	a := configAPI(t)
	a.deps.Hub = hub.New(a.deps.Store.AuthBySecret, 2)
	a.adminUser = "test-admin"
	a.adminPass = "test-password-local"
	a.sessions = &sessionStore{sessions: map[string]time.Time{}}
	a.statusSessions = &sessionStore{sessions: map[string]time.Time{}}
	a.pusher = newPusher(a)
	return a
}

func accessRequest(t *testing.T, h http.Handler, code int, method, path, body string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, "https://panel.test"+path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", "https://panel.test")
	for _, cookie := range cookies {
		r.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != code {
		t.Fatalf("%s %s: HTTP %d, expected %d", method, path, w.Code, code)
	}
	return w
}
func TestStatusAccessLifecycle(t *testing.T) {
	a := testAccessAPI(t)
	handler := a.protectHTTP(http.HandlerFunc(a.pusher.handle))
	server := httptest.NewServer(handler)
	defer server.Close()
	connect := func(cookie *http.Cookie) *websocket.Conn {
		t.Helper()
		headers := http.Header{"Origin": {server.URL}}
		if cookie != nil {
			headers.Set("Cookie", cookie.String())
		}
		ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), headers)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { ws.Close() })
		ws.SetReadDeadline(time.Now().Add(10 * time.Second))
		if _, _, err := ws.ReadMessage(); err != nil {
			t.Fatal(err)
		}
		return ws
	}
	closed := func(ws *websocket.Conn) {
		t.Helper()
		ws.SetReadDeadline(time.Now().Add(2 * time.Second))
		if _, _, err := ws.ReadMessage(); err == nil {
			t.Fatal("continued pushing after revocation")
		} else if timeout, ok := err.(interface{ Timeout() bool }); ok && timeout.Timeout() {
			t.Fatal("not disconnected")
		}
	}
	settings := http.HandlerFunc(a.handleSettings)
	unlock := func(pass string) *http.Cookie {
		w := accessRequest(t, http.HandlerFunc(a.handleStatusUnlock), 200, "POST", "/api/public/unlock", fmt.Sprintf(`{"password":%q}`, pass))
		c := w.Result().Cookies()[0]
		if !c.HttpOnly || !c.Secure {
			t.Fatal("expected secure visitor cookie")
		}
		return &http.Cookie{Name: c.Name, Value: c.Value}
	}
	update := func(body string) { accessRequest(t, settings, 200, "PUT", "/api/admin/settings", body) }
	guest := connect(nil)
	update(`{"status_password_enabled":true,"status_password":"first-password"}`)
	closed(guest)
	old := unlock("first-password")
	ws := connect(old)
	update(`{"site_name":"only change name"}`)
	a.pusher.broadcast()
	if _, _, err := ws.ReadMessage(); err != nil {
		t.Fatal(err)
	}
	update(`{"status_password":"second-password"}`)
	closed(ws)
	accessRequest(t, http.HandlerFunc(a.handlePublicServers), 401, "GET", "/api/public/servers", "", old)
	next := unlock("second-password")
	sub := connect(next)
	a.statusSessions.mu.Lock()
	a.statusSessions.sessions[next.Value] = time.Now().Add(-time.Second)
	a.statusSessions.mu.Unlock()
	a.pusher.broadcast()
	closed(sub)
	admin := &http.Cookie{Name: sessionCookie, Value: a.sessions.create()}
	logged := connect(admin)
	accessRequest(t, http.HandlerFunc(a.handleLogout), 200, "POST", "/api/logout", "{}", admin)
	closed(logged)
	if a.sessions.valid(admin.Value) {
		t.Fatal("logout retained token")
	}
}

func TestAuthStorageFailureAndFreshLogin(t *testing.T) {
	a := testAccessAPI(t)
	login := a.protectHTTP(http.HandlerFunc(a.handleLogin))
	payload := `{"username":"test-admin","password":"test-password-local"}`
	w := accessRequest(t, login, 200, "POST", "/api/login", payload)
	c := w.Result().Cookies()[0]
	if !c.Secure || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("login response protections missing")
	}
	c = &http.Cookie{Name: c.Name, Value: c.Value}
	a.sessions.sessions[c.Value] = time.Now().Add(sessionTTL - 16*time.Minute)
	guard := a.auth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	accessRequest(t, guard, 403, "POST", "/api/admin/settings", "{}", c)
	renewed := accessRequest(t, a.auth(http.HandlerFunc(a.handleReauth)), 200, "POST", "/api/admin/reauth", payload, c).Result().Cookies()[0]
	if renewed.Value == c.Value || a.sessions.valid(c.Value) || !a.sessions.recent(renewed.Value) {
		t.Fatal("reauth did not rotate session")
	}
	accessRequest(t, guard, 204, "POST", "/api/admin/settings", "{}", renewed)
	if err := a.deps.Store.Close(); err != nil {
		t.Fatal(err)
	}
	accessRequest(t, login, 401, "POST", "/api/login", payload)
	if a.statusUnlocked(httptest.NewRequest("GET", "/", nil)) {
		t.Fatal("configuration error opened page")
	}
}

func TestRequestPolicy(t *testing.T) {
	a := testAccessAPI(t)
	proxies, err := ParseTrustedProxies("192.0.2.1,2001:db8::/64")
	if err != nil {
		t.Fatal(err)
	}
	a.deps.TrustedProxies = proxies
	for _, c := range []struct {
		peer, origin string
		code         int
		proxied      bool
	}{
		{"192.0.2.1", "https://panel.test", 200, true},
		{"192.0.2.1", "https://other.test", 403, true},
		{"192.0.2.1", "http://panel.test", 403, true},
		// 不可信来源伪造的转发头一律丢弃，但请求本身按明文策略处理。
		{"192.0.2.2", "https://panel.test", 200, false},
	} {
		r := httptest.NewRequest("POST", "http://panel.test/api/example", nil)
		r.RemoteAddr = c.peer + ":1234"
		r.Header.Set("X-Forwarded-For", "192.0.2.8, 192.0.2.9")
		r.Header.Set("X-Forwarded-Proto", "https")
		r.Header.Set("Origin", c.origin)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		a.protectHTTP(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			want, secure := c.peer, false
			if c.proxied {
				want, secure = "192.0.2.9", true
			}
			if clientIP(r) != want || secureRequest(r) != secure {
				t.Errorf("invalid proxy identity from %s: %s", c.peer, clientIP(r))
			}
		})).ServeHTTP(w, r)
		if w.Code != c.code || w.Header().Get("Access-Control-Allow-Credentials") != "" {
			t.Errorf("wrong request policy %s: %d", c.origin, w.Code)
		}
	}
	if _, err := ParseTrustedProxies("0.0.0.0/0"); err == nil {
		t.Error("unbounded proxy trust")
	}
}

// 反代未转发 X-Forwarded-Proto 时（宝塔等默认模板），HTTPS 页面的同源写操作
// 不能被当成跨源拒绝；跨站 Origin 仍然拦截。
func TestOriginWithoutForwardedProto(t *testing.T) {
	a := testAccessAPI(t)
	for _, c := range []struct {
		origin string
		code   int
	}{
		{"https://panel.test", 204},
		{"http://panel.test", 204},
		{"https://evil.test", 403},
	} {
		r := httptest.NewRequest("POST", "http://panel.test/api/example", nil)
		r.RemoteAddr = "192.0.2.5:1234"
		r.Header.Set("Origin", c.origin)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		a.protectHTTP(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(204)
		})).ServeHTTP(w, r)
		if w.Code != c.code {
			t.Errorf("origin %s got %d", c.origin, w.Code)
		}
	}
}

// 反代把 Host 改写成上游 IP 时（宝塔反代到 IP 的默认配置），同源请求的 Origin
// 与 Host 必然不同，此时以浏览器的 Sec-Fetch-Site 为准；跨站标记仍然拦截。
func TestOriginWithRewrittenHost(t *testing.T) {
	a := testAccessAPI(t)
	for _, c := range []struct {
		site string
		code int
	}{
		{"same-origin", 204},
		{"cross-site", 403},
		{"", 403},
	} {
		r := httptest.NewRequest("POST", "http://10.0.0.5:8008/api/example", nil)
		r.RemoteAddr = "192.0.2.5:1234"
		r.Header.Set("Origin", "https://panel.test")
		r.Header.Set("Content-Type", "application/json")
		if c.site != "" {
			r.Header.Set("Sec-Fetch-Site", c.site)
		}
		w := httptest.NewRecorder()
		a.protectHTTP(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(204)
		})).ServeHTTP(w, r)
		if w.Code != c.code {
			t.Errorf("sec-fetch-site %q got %d", c.site, w.Code)
		}
	}
}

// 明文跨机访问默认放行（只记一次警告），开启强制 HTTPS 后才拒绝。
func TestPlaintextPolicy(t *testing.T) {
	a := testAccessAPI(t)
	for _, c := range []struct {
		require bool
		code    int
	}{{false, 204}, {true, 403}} {
		a.deps.RequireHTTPS = c.require
		r := httptest.NewRequest("GET", "http://panel.test/api/example", nil)
		r.RemoteAddr = "192.0.2.5:1234"
		w := httptest.NewRecorder()
		a.protectHTTP(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(204)
		})).ServeHTTP(w, r)
		if w.Code != c.code {
			t.Errorf("require_https=%v got %d", c.require, w.Code)
		}
	}
}

func TestAgentCredentialLifecycle(t *testing.T) {
	a := testAccessAPI(t)
	srv, err := a.deps.Store.CreateServer("fixture", "")
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	a.registerServerRoutes(mux)
	mux.HandleFunc("/api/agent/enroll", a.handleEnroll)
	h := a.protectHTTP(mux)
	cookie := &http.Cookie{Name: sessionCookie, Value: a.sessions.create()}
	list := accessRequest(t, h, 200, "GET", "/api/admin/servers", "", cookie)
	if strings.Contains(list.Body.String(), srv.Secret) {
		t.Fatal("list contained key")
	}
	path := fmt.Sprintf("/api/admin/servers/%d/", srv.ID)
	issue := func() string {
		w := accessRequest(t, h, 200, "POST", path+"install-ticket", "{}", cookie)
		var obj struct {
			Ticket string `json:"ticket"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &obj); err != nil || obj.Ticket == "" {
			t.Fatal("no ticket")
		}
		return fmt.Sprintf(`{"ticket":%q}`, obj.Ticket)
	}
	grant := issue()
	enrolled := accessRequest(t, h, 200, "POST", "/api/agent/enroll", grant)
	if strings.TrimSpace(enrolled.Body.String()) != srv.Secret || enrolled.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("invalid enrollment response")
	}
	accessRequest(t, h, 403, "POST", "/api/agent/enroll", grant)
	old := issue()
	accessRequest(t, h, 200, "POST", path+"rotate-secret", "{}", cookie)
	accessRequest(t, h, 403, "POST", "/api/agent/enroll", old)
	if _, _, ok := a.deps.Store.AuthBySecret(srv.Secret); ok {
		t.Fatal("rotation retained old key")
	}
	exp := issue()
	entry := a.enrollment.tickets[srv.ID]
	entry.deadline = time.Now().Add(-time.Second)
	a.enrollment.tickets[srv.ID] = entry
	accessRequest(t, h, 403, "POST", "/api/agent/enroll", exp)
	revoked := issue()
	a.sessions.revoke(cookie.Value)
	accessRequest(t, h, 403, "POST", "/api/agent/enroll", revoked)
	accessRequest(t, h, 401, "POST", path+"secret", "{}", cookie)
}

func TestTaskLogOmitsRawOutput(t *testing.T) {
	a := testAccessAPI(t)
	st := a.deps.Store
	if err := st.AddTaskLog(store.TaskLog{ServerID: 1, Output: "fixture-only-output"}); err != nil {
		t.Fatal(err)
	}
	var raw string
	if err := st.DB().QueryRow("SELECT output FROM task_logs").Scan(&raw); err != nil || raw != "" {
		t.Fatal("output persisted")
	}
	if _, err := st.DB().Exec("UPDATE task_logs SET output='legacy'"); err != nil {
		t.Fatal(err)
	}
	rows, err := st.ListTaskLogs(1)
	if err != nil || len(rows) != 1 || rows[0].Output != "" {
		t.Fatal("legacy data returned")
	}
}

func TestVerificationCodeScope(t *testing.T) {
	var codes codeStore
	codes.put("bind", &verifyCode{session: "admin-A", code: "123456", expires: time.Now().Add(time.Minute)})
	if _, ok := codes.check("bind", "admin-B", "123456"); ok {
		t.Fatal("different login authorized")
	}
	if _, ok := codes.check("bind", "admin-A", "123456"); !ok {
		t.Fatal("owner rejected")
	}
	if _, ok := codes.check("bind", "admin-A", "123456"); ok {
		t.Fatal("accepted used code")
	}
}
