package store

import (
	"database/sql"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMonitorRevisionFollowsTheProbe(t *testing.T) {
	s, id := trafficStore(t)
	second, err := s.CreateServer("second", "")
	if err != nil {
		t.Fatal(err)
	}
	m := Monitor{Name: "test", Target: "A.invalid", Type: "tcping", ServerID: id, Interval: 60, Enabled: true}
	m.ID, err = s.CreateMonitor(m)
	if err != nil {
		t.Fatal(err)
	}
	put := func(revision, ts int64) {
		t.Helper()
		if err := s.AddMonitorResult(MonitorResult{
			MonitorID: m.ID, Revision: revision, Ts: ts, Success: true,
		}); err != nil {
			t.Fatal(err)
		}
	}
	check := func(ts int64) {
		t.Helper()
		rows, err := s.PublicMonitors()
		if err != nil || len(rows) != 1 || rows[0].HasResult != (ts != 0) || rows[0].LastTs != ts {
			t.Fatalf("monitor status: %+v err=%v", rows, err)
		}
		results, err := s.MonitorResults(m.ID, 10)
		if err != nil || ts == 0 && len(results) != 0 || ts != 0 && (len(results) != 1 || results[0].Ts != ts) {
			t.Fatalf("monitor history: %+v err=%v", results, err)
		}
	}
	edit := func() int64 {
		t.Helper()
		if err := s.UpdateMonitor(m); err != nil {
			t.Fatal(err)
		}
		rows, err := s.ListMonitors()
		if err != nil || len(rows) != 1 {
			t.Fatal(rows, err)
		}
		return rows[0].Revision
	}

	put(0, 1)
	m.Name, m.Interval = "renamed", 10
	if edit() != 0 {
		t.Fatal("cosmetic changes lost history")
	}
	check(1)
	m.Target = "B.invalid"
	version := edit()
	check(0)
	put(0, 2) // 更改目标前启动的探测现在才返回
	check(0)
	put(version, 3)
	check(3)
	m.Target = "A.invalid"
	edit()
	put(0, 4) // 即使新目标重新与最初一致，最初的任务也不能写回
	check(0)
	m.ServerID = second.ID
	version = edit()
	put(version, 5)
	check(5)
	m.Type = "ping"
	edit()
	put(version, 6)
	check(0)
	m.Enabled = false
	edit()
	m.Enabled = true
	edit()
	put(version, 7)
	check(0)
	var n int
	if err := s.db.QueryRow("SELECT count(*) FROM monitor_results").Scan(&n); err != nil || n != 3 {
		t.Fatalf("expected exactly three accepted results, got %d, err=%v", n, err)
	}
}

func TestMonitorPublicVisibilityAndRedaction(t *testing.T) {
	s, id := trafficStore(t)
	m := Monitor{Name: "status", Type: "http_get", Target: "https://service.invalid/path?key=private-test-value", ServerID: id, Interval: 60, Enabled: true}
	var err error
	m.ID, err = s.CreateMonitor(m)
	if err != nil {
		t.Fatal(err)
	}
	write := func(ts int64) {
		t.Helper()
		if err := s.AddMonitorResult(MonitorResult{MonitorID: m.ID, Ts: ts, Message: "dial failed " + m.Target}); err != nil {
			t.Fatal(err)
		}
	}
	read := func(wantVisible, stale bool) {
		t.Helper()
		rows, err := s.PublicMonitors()
		if err != nil {
			t.Fatal(err)
		}
		history, err := s.MonitorResults(m.ID, 10)
		if err != nil {
			t.Fatal(err)
		}
		if !wantVisible {
			if len(rows) != 0 || len(history) != 0 {
				t.Fatal("non-public monitor returned")
			}
			return
		}
		if len(rows) != 1 || len(history) == 0 || !rows[0].HasResult || rows[0].Stale != stale {
			t.Fatalf("unexpected status: %+v history=%+v", rows, history)
		}
		b, err := json.Marshal([]any{rows, history})
		if err != nil || strings.Contains(string(b), "private-test-value") || strings.Contains(string(b), "service.invalid") || strings.Contains(string(b), "server_id") {
			t.Fatalf("unexpected public fields %s err=%v", b, err)
		}
	}
	write(time.Now().Add(-10 * time.Minute).Unix())
	read(true, true)
	var persisted string
	if err := s.db.QueryRow("SELECT message FROM monitor_results WHERE monitor_id=?", m.ID).Scan(&persisted); err != nil || persisted != "探测失败" {
		t.Fatal("raw monitor error should never be persisted", err)
	}
	// 已经落库的旧记录不能随公开列表或历史响应泄露。
	if _, err := s.db.Exec("UPDATE monitor_results SET message=? WHERE monitor_id=?", m.Target, m.ID); err != nil {
		t.Fatal(err)
	}
	read(true, true)
	write(time.Now().Unix())
	read(true, false)
	for _, hidden := range []bool{true, false} {
		if err := s.UpdateServer(id, "test", "", 0, hidden, 0, nil, "", 1); err != nil {
			t.Fatal(err)
		}
		read(!hidden, false)
	}
	m.Enabled = false
	if err := s.UpdateMonitor(m); err != nil {
		t.Fatal(err)
	}
	read(false, false)
}

func TestMonitorLegacyRowsStayReadableAfterMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE monitors (id INTEGER PRIMARY KEY,name TEXT,type TEXT,target TEXT,server_id INTEGER,interval INTEGER,enabled INTEGER,created_at INTEGER);
		CREATE TABLE monitor_results (monitor_id INTEGER,ts INTEGER,success INTEGER,delay REAL,message TEXT,PRIMARY KEY(monitor_id,ts));
		INSERT INTO monitors VALUES(1,'legacy','ping','A.invalid',0,90,1,0);
		INSERT INTO monitor_results VALUES(1,10,1,23,'')`)
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	rows, err := s.PublicMonitors()
	if err != nil || len(rows) != 1 || !rows[0].HasResult || rows[0].LastDelay != 23 || !rows[0].Stale {
		t.Fatal(rows, err)
	}
}
