package store

import (
	"testing"
	"time"
)

func TestOptInLogRetention(t *testing.T) {
	s, id := trafficStore(t)
	now := time.Now()
	for _, ts := range []int64{now.Add(-31 * 24 * time.Hour).Unix(), now.Unix()} {
		if _, err := s.db.Exec("INSERT INTO task_logs(task_id,server_id,success,created_at) VALUES('test',?,1,?)", id, ts); err != nil {
			t.Fatal(err)
		}
		if _, err := s.db.Exec("INSERT INTO alert_events(rule_id,server_id,state,message,created_at) VALUES(1,?,'triggered','test',?)", id, ts); err != nil {
			t.Fatal(err)
		}
	}
	for _, value := range []string{"", "0", "-1", "typo", "9999999999999999999999", "4294967295", "30"} {
		t.Setenv("PROBE_LOG_RETENTION_DAYS", value)
		s.cleanup()
		want := 2
		if value == "30" {
			want = 1
		}
		for _, table := range []string{"task_logs", "alert_events"} {
			var n int
			var latest int64
			if err := s.db.QueryRow("SELECT COUNT(*),MAX(created_at) FROM "+table).Scan(&n, &latest); err != nil || n != want || latest != now.Unix() {
				t.Fatalf("retention %q, table %s: count=%d latest=%d err=%v", value, table, n, latest, err)
			}
		}
	}
}
