package store

import (
	"database/sql"
	"path/filepath"
	"testing"
)

func TestConnectionHistoryMigrationAndRollup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	legacy, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"metrics_minute", "metrics_hour"} {
		if _, err := legacy.Exec(`CREATE TABLE ` + table + ` (
			server_id INTEGER, ts INTEGER, cpu_avg REAL, cpu_max REAL, mem_used INTEGER, disk_used INTEGER,
			net_in INTEGER, net_out INTEGER, load1 REAL, PRIMARY KEY (server_id, ts));
			INSERT INTO ` + table + ` VALUES (1,0,7,10,0,0,0,0,0)`); err != nil {
			t.Fatal(err)
		}
	}
	if err := legacy.Close(); err != nil {
		t.Fatal(err)
	}
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	srv, err := st.CreateServer("example", "")
	if err != nil {
		t.Fatal(err)
	}
	check := func(end int64, wantTCP, wantUDP uint64) {
		t.Helper()
		points, err := st.History(srv.ID, 0, end)
		if err != nil || len(points) != 2 {
			t.Fatalf("history: %+v, err=%v", points, err)
		}
		if old := points[0]; old.CPU != 7 || old.TCPConnCount != nil || old.UDPConnCount != nil {
			t.Fatalf("legacy point changed: %+v", old)
		}
		p := points[1]
		if p.TCPConnCount == nil || p.UDPConnCount == nil || *p.TCPConnCount != wantTCP || *p.UDPConnCount != wantUDP {
			t.Fatalf("expected TCP=%d UDP=%d for %d, got %+v", wantTCP, wantUDP, end, p)
		}
	}
	agg := NewAggregator(st)
	if !agg.flush(srv.ID, &minuteBucket{minuteTs: 3600, count: 2, tcpSum: 3, udpSum: 0}) {
		t.Fatal("minute write failed")
	}
	check(3600, 2, 0)

	// 同一小时包含缺失记录和真实的 0。均值忽略缺失，且不能先将分钟值取整。
	if _, err := st.db.Exec(`INSERT INTO metrics_minute(server_id,ts) VALUES(1,3660)`); err != nil {
		t.Fatal(err)
	}
	if !agg.flush(srv.ID, &minuteBucket{minuteTs: 3720, count: 1, tcpSum: 1, udpSum: 5}) {
		t.Fatal("minute write failed")
	}
	if err := st.rollupHours(3600, 7200); err != nil {
		t.Fatal(err)
	}
	check(25*3600, 1, 3)
}
