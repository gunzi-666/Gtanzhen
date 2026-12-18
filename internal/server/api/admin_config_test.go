package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"probe/internal/server/store"
)

func configAPI(t *testing.T) *API {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "panel.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return &API{deps: Deps{Store: st}}
}

func TestCronValidationBeforeWrite(t *testing.T) {
	a := configAPI(t)
	save := func(method, schedule, targets string, want int) {
		t.Helper()
		data, err := json.Marshal(store.CronTask{
			Name: "test", Command: "example", Schedule: schedule, ServerIDs: targets, Enabled: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		if method == http.MethodPost {
			a.handleCrons(w, httptest.NewRequest(method, "/api/admin/crons", strings.NewReader(string(data))))
		} else {
			a.handleCronItem(w, httptest.NewRequest(method, "/api/admin/crons/1", strings.NewReader(string(data))))
		}
		if w.Code != want {
			t.Fatalf("%s %q %q: got %d, want %d (%s)", method, schedule, targets, w.Code, want, w.Body.String())
		}
	}
	save("POST", "bad schedule", "1", 400)
	save("POST", "TZ=UTC", "1", 400)
	save("POST", "0 * * * *", "", 400)
	save("POST", " @every 1h ", "1，2", 200)
	save("PUT", "99 * * * *", "1", 400)
	save("PUT", "0 * * * *", "0", 400)
	save("PUT", "0 * * * *", "1,bad", 400)
	list, err := a.deps.Store.ListCronTasks()
	if err != nil || len(list) != 1 || list[0].Schedule != "@every 1h" || list[0].ServerIDs != "1,2" {
		t.Fatalf("unexpected saved tasks: %+v, err=%v", list, err)
	}
	save("PUT", "CRON_TZ=UTC 0 6 * * MON-FRI", "1,2", 200)
}

func TestUnbindingDisablesExpiryReminders(t *testing.T) {
	a := configAPI(t)
	st := a.deps.Store
	if err := st.SetSettings(map[string]string{
		settingTGToken: "test", settingTGChat: "1", settingExpireEnabled: "1",
	}); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	a.handleTGUnbind(w, httptest.NewRequest("POST", "/api/admin/tg/unbind", nil))
	if w.Code != 200 || a.tgBound() || st.GetSetting(settingExpireEnabled, "") != "0" {
		t.Fatal("unbinding should disable expiry reminders", w.Body.String())
	}

	// 旧版本即使已解绑也保留开启标记。读取后直接保存不应导致其他设置无法修改。
	if err := st.SetSetting(settingExpireEnabled, "1"); err != nil {
		t.Fatal(err)
	}
	w = httptest.NewRecorder()
	a.handleSettings(w, httptest.NewRequest("GET", "/api/admin/settings", nil))
	var settings map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &settings); err != nil || settings[settingExpireEnabled] != false {
		t.Fatal("stale expiry flag", err)
	}
	settings[settingSiteName] = "test"
	data, err := json.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	w = httptest.NewRecorder()
	a.handleSettings(w, httptest.NewRequest("PUT", "/api/admin/settings", strings.NewReader(string(data))))
	if w.Code != 200 || st.GetSetting(settingSiteName, "") != "test" || st.GetSetting(settingExpireEnabled, "") != "0" {
		t.Fatal("failed to save settings after unbinding", w.Body.String())
	}
}
