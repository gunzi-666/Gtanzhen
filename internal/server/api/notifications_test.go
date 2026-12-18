package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"probe/internal/server/store"
)

func TestNotificationSecrets(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "notify.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	a := &API{deps: Deps{Store: st}, sessions: &sessionStore{sessions: map[string]time.Time{}}}
	mux := http.NewServeMux()
	a.registerAlertRoutes(mux)
	token := a.sessions.create()
	request := func(method, path string, body any, want int) string {
		t.Helper()
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(method, "/api/admin/notifications"+path, bytes.NewReader(data))
		req.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s %s: got %d, want %d", method, path, w.Code, want)
		}
		output := w.Body.String()
		if strings.Contains(output, "private-") {
			t.Fatalf("secret exposed by %s %s", method, path)
		}
		return output
	}
	payload := func(kind string, config channelConfig, clear bool) map[string]any {
		raw, err := json.Marshal(config)
		if err != nil {
			t.Fatal(err)
		}
		return map[string]any{"name": "demo", "type": kind, "enabled": true, "config": string(raw), "clear_body": clear}
	}
	get := func(id uint64) channelConfig {
		t.Helper()
		n, err := st.GetNotification(id)
		if err != nil {
			t.Fatal(err)
		}
		c, err := readChannel(*n)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	mail := channelConfig{Host: "smtp.invalid", Port: 465, Username: "demo", Password: "private-password", To: "team@example.invalid"}
	tg := channelConfig{BotToken: "private-token", ChatID: "123"}
	hook := channelConfig{Method: "POST", URL: "https://example.invalid/private-url", Body: "private-body"}
	request("POST", "", payload("email", mail, false), 200)
	request("POST", "", payload("telegram", tg, false), 200)
	request("POST", "", payload("webhook", hook, false), 200)
	if list := request("GET", "", nil, 200); strings.Contains(list, "config") || strings.Contains(list, "smtp.invalid") {
		t.Fatal("list should contain only metadata")
	}
	for i, path := range []string{"/1", "/2", "/3"} {
		request("GET", path+"/edit", nil, 405)
		request("GET", path+"/test", nil, 405)
		var form struct {
			Config    channelConfig `json:"config"`
			HasSecret bool          `json:"has_secret"`
			HasBody   bool          `json:"has_body"`
			Type      string        `json:"type"`
		}
		if err := json.Unmarshal([]byte(request("POST", path+"/edit", nil, 200)), &form); err != nil {
			t.Fatal(err)
		}
		if !form.HasSecret || form.HasBody != (i == 2) {
			t.Fatal("bad saved field flags")
		}
		request("PUT", path, payload(form.Type, form.Config, false), 200)
		if get(uint64(i+1)) != []channelConfig{mail, tg, hook}[i] {
			t.Fatal("blank credentials replaced stored values")
		}
	}
	mail.Password = ""
	newHost := mail
	newHost.Host = "new.invalid"
	request("PUT", "/1", payload("email", newHost, false), 400)
	mail.To = "other@example.invalid"
	request("PUT", "/1", payload("email", mail, false), 400)
	mail.Password = "private-new"
	request("PUT", "/1", payload("email", mail, false), 200)
	if get(1) != mail {
		t.Fatal("new SMTP credentials lost")
	}
	tg.ChatID = "456"
	tg.BotToken = ""
	request("PUT", "/2", payload("telegram", tg, false), 400)
	tg.BotToken = "private-new"
	request("PUT", "/2", payload("telegram", tg, false), 200)
	if get(2) != tg {
		t.Fatal("new bot token lost")
	}
	hook.URL = "https://other.invalid/private-url"
	hook.Body = ""
	request("PUT", "/3", payload("webhook", hook, false), 400)
	request("PUT", "/3", payload("webhook", hook, true), 200)
	if get(3) != hook {
		t.Fatal("old webhook template still present")
	}
	hook.Body = "private-updated"
	replace := hook
	replace.URL = ""
	request("PUT", "/3", payload("webhook", replace, false), 200)
	if get(3) != hook {
		t.Fatal("webhook update failed")
	}
	// 非法 URL 在本地解析即失败，绝不向外发送。错误中也不应包含原地址。
	if _, err := st.CreateNotification(store.Notification{Type: "webhook", Config: `{"url":"https://private-invalid/%zz"}`}); err != nil {
		t.Fatal(err)
	}
	request("POST", "/4/test", nil, 502)
	a.sessions.sessions[token] = time.Now().Add(sessionTTL - time.Hour)
	request("POST", "/1/edit", nil, 403)
	request("POST", "/4/test", nil, 403)
	a.sessions.revoke(token)
	request("POST", "/1/edit", nil, 401)
	request("GET", "", nil, 401)
}
