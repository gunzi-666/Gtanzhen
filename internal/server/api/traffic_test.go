package api

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"probe/internal/server/hub"
	"probe/internal/server/store"
)

func TestAdminTrafficCorrection(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	srv, err := st.CreateServer("test", "")
	if err != nil {
		t.Fatal(err)
	}
	a := &API{deps: Deps{Store: st, Hub: hub.New(st.AuthBySecret, 2)}, sessions: &sessionStore{sessions: make(map[string]time.Time)}}
	handler := a.auth(http.HandlerFunc(a.handleServerItem))
	token := a.sessions.create()
	send := func(authed bool, body string, status int) {
		t.Helper()
		req := httptest.NewRequest("PUT", fmt.Sprintf("/api/admin/servers/%d/traffic", srv.ID), strings.NewReader(body))
		if authed {
			req.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("HTTP %d: %s", w.Code, w.Body.String())
		}
	}
	ym := store.TrafficPeriodKey(time.Now(), 1)
	valid := fmt.Sprintf(`{"traffic_period":"%s","reset_day":1,"traffic_in":100,"traffic_out":200}`, ym)
	send(false, valid, 401)
	send(true, valid, 200)
	send(true, `{}`, 400)
	send(true, strings.Replace(valid, `,"traffic_out":200`, "", 1), 400)
	send(true, strings.Replace(valid, "100", "-1", 1), 400)
	send(true, strings.Replace(valid, ym, "2000-01", 1), 409)
	items, err := a.publicServers()
	if err != nil || len(items) != 1 || items[0].TrafficIn != 100 || items[0].TrafficOut != 200 {
		t.Fatal(items, err)
	}
	send(true, fmt.Sprintf(`{"traffic_period":"%s","reset_day":1,"traffic_in":0,"traffic_out":0}`, ym), 200)
	if x, y := st.TrafficMonth(srv.ID, ym); x != 0 || y != 0 {
		t.Fatal(x, y)
	}
}
