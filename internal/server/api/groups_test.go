package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"probe/internal/server/store"
)

func TestAdminServerGroups(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "groups.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	a := &API{deps: Deps{Store: st}, sessions: &sessionStore{sessions: make(map[string]time.Time)}}
	mux := http.NewServeMux()
	a.registerServerRoutes(mux)
	token := a.sessions.create()
	request := func(method, path, body string, loggedIn bool, status int) []byte {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if loggedIn {
			req.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s: HTTP %d, want %d: %s", body, w.Code, status, w.Body.String())
		}
		return w.Body.Bytes()
	}
	for _, tc := range []struct{ body, group string }{
		{`{"name":"A","group":"  香港  "}`, "香港"},
		{`{"name":"B","group":"东京"}`, "东京"},
		{`{"name":"C"}`, ""},
	} {
		data := request("POST", "/api/admin/servers", tc.body, true, 200)
		var created store.Server
		if err := json.Unmarshal(data, &created); err != nil || created.Group != tc.group || created.ResetDay != 1 {
			t.Fatalf("create response %s, err=%v", data, err)
		}
	}
	if err := st.UpdateServer(1, "A", "keep", -5, true, 1234, []string{"tag"}, "香港", 7); err != nil {
		t.Fatal(err)
	}
	want, err := st.ListServers()
	if err != nil || len(want) != 3 {
		t.Fatal(err, want)
	}
	check := func(groups ...string) {
		t.Helper()
		for i, g := range groups {
			want[i].Group = g
		}
		got, err := st.ListServers()
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("unexpected server update: got %+v, want %+v, err=%v", got, want, err)
		}
	}
	check("香港", "东京", "")
	const path = "/api/admin/servers/group"
	const move = `{"server_ids":[1,2],"group":"  东京 "}`
	request("PUT", path, move, false, 401)
	request("POST", path, move, true, 405)
	for _, body := range []string{
		`{}`, `{"server_ids":[],"group":"x"}`, `{"server_ids":[1]}`,
		`{"server_ids":[1],"group":null}`, `{"source_group":" ","group":"x"}`,
		`{"server_ids":[1],"source_group":"东京","group":"x"}`,
		`{"server_ids":[1,1],"group":"x"}`, `{"server_ids":[0],"group":"x"}`,
		`{"server_ids":[9223372036854775808],"group":"x"}`,
	} {
		request("PUT", path, body, true, 400)
	}
	request("PUT", path, `{"server_ids":[1,999],"group":"x"}`, true, 409)
	request("PUT", path, `{"source_group":"missing","group":""}`, true, 409)
	check("香港", "东京", "")

	update := func(body string, count int) {
		t.Helper()
		data := request("PUT", path, body, true, 200)
		var result struct {
			Updated *int `json:"updated"`
		}
		if err := json.Unmarshal(data, &result); err != nil || result.Updated == nil || *result.Updated != count {
			t.Fatalf("%s: want %d changes, got %s", body, count, data)
		}
	}
	update(move, 1)
	update(move, 0)
	check("东京", "东京", "")
	update(`{"source_group":"东京","group":"新加坡"}`, 2)
	update(`{"server_ids":[3],"group":"hk's"}`, 1)
	check("新加坡", "新加坡", "hk's")
	update(`{"source_group":"新加坡","group":"hk's"}`, 2)
	update(`{"server_ids":[1],"group":""}`, 1)
	check("", "hk's", "hk's")
	update(`{"source_group":"hk's","group":""}`, 2)
	check("", "", "")
}
