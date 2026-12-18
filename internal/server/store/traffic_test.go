package store

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"probe/internal/protocol"
)

func trafficStore(t testing.TB) (*Store, uint64) {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "probe.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	srv, err := s.CreateServer("test", "")
	if err != nil {
		t.Fatal(err)
	}
	return s, srv.ID
}

func TestTrafficMigrationAndReconnect(t *testing.T) {
	// 从还没有 counter_id 列的 SQLite 文件升级。
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE traffic_monthly (
		server_id INTEGER NOT NULL,year_month TEXT NOT NULL,
		in_bytes INTEGER NOT NULL DEFAULT 0,out_bytes INTEGER NOT NULL DEFAULT 0,
		last_in INTEGER NOT NULL DEFAULT 0,last_out INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY(server_id,year_month));
		INSERT INTO traffic_monthly VALUES(1,'2026-12',100,200,999,999)`)
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	srv, err := s.CreateServer("test", "")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.Local)
	check := func(source string, in, out, wantIn, wantOut uint64) {
		t.Helper()
		m := protocol.Metrics{NetCounterID: source, NetInTransfer: in, NetOutTransfer: out}
		if err := s.updateTraffic(srv.ID, m, now); err != nil {
			t.Fatal(err)
		}
		x, y := s.TrafficMonth(srv.ID, "2026-12")
		if x != wantIn || y != wantOut {
			t.Fatalf("%q: got %d/%d, want %d/%d", source, x, y, wantIn, wantOut)
		}
	}
	const pb = 1 << 50
	check("A", 10<<30, 4*pb, 100, 200)
	check("A", 11<<30, 4*pb+5, 100+1<<30, 205)
	// 换机时入站大得多，出站更小，两边都不能把历史计数加进来。
	check("B", 2*pb, 50, 100+1<<30, 205)
	check("", 0, 0, 100+1<<30, 205)
	check("B", 2*pb+3, 55, 103+1<<30, 210)
	check("B", 2*pb+3, 55, 103+1<<30, 210)
	// 面板重启后同一采集器可以接续累计。
	s.Close()
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	check("B", 2*pb+5, 60, 105+1<<30, 215)
	check("B", 42, 63, 105+1<<30, 218)
	check("B", 43, 64, 106+1<<30, 219)
	check("A", 11<<30, 4*pb+5, 106+1<<30, 219)
}

func TestTrafficPeriodAndCorrection(t *testing.T) {
	s, id := trafficStore(t)
	if err := s.UpdateServer(id, "test", "", 0, false, 0, nil, "", 5); err != nil {
		t.Fatal(err)
	}
	write := func(at time.Time, n uint64) {
		t.Helper()
		if err := s.updateTraffic(id, protocol.Metrics{NetCounterID: "A", NetInTransfer: n, NetOutTransfer: 2 * n}, at); err != nil {
			t.Fatal(err)
		}
	}
	before := time.Date(2023, 1, 4, 23, 59, 59, 0, time.FixedZone("UTC+8", 8*3600))
	write(before.Add(-time.Second), 40)
	write(before, 50)
	write(before.Add(time.Second), 65)
	write(before.Add(2*time.Second), 68)
	if x, y := s.TrafficMonth(id, "2022-12"); x != 10 || y != 20 {
		t.Fatalf("previous %d/%d", x, y)
	}
	if x, y := s.TrafficMonth(id, "2023-01"); x != 3 || y != 6 {
		t.Fatalf("new %d/%d", x, y)
	}
	now := time.Now()
	ym := TrafficPeriodKey(now, 5)
	write(now, 1<<50)
	write(now, 2<<50)
	if err := s.CorrectTraffic(id, ym, 5, 700, 800); err != nil {
		t.Fatal(err)
	}
	if err := s.CorrectTraffic(id, ym, 4, 0, 0); !errors.Is(err, ErrPeriodChanged) {
		t.Fatal(err)
	}
	if err := s.CorrectTraffic(id, "2022-12", 5, 0, 0); !errors.Is(err, ErrPeriodChanged) {
		t.Fatal(err)
	}
	write(now, 3<<50)
	write(now, 3<<50+5)
	list, err := s.ListServers()
	if err != nil || len(list) != 1 {
		t.Fatal(err, list)
	}
	if v := list[0]; v.TrafficIn != 705 || v.TrafficOut != 810 || v.TrafficPeriod != ym {
		t.Fatalf("bad period totals: %d/%d %s", v.TrafficIn, v.TrafficOut, v.TrafficPeriod)
	}
	if x, y := s.TrafficMonth(id, "2022-12"); x != 10 || y != 20 {
		t.Fatal("edited history")
	}
}

func TestHistoryAverageAndDeletedServer(t *testing.T) {
	s, id := trafficStore(t)
	_, err := s.db.Exec(`INSERT INTO metrics_hour(server_id,ts,cpu_avg,cpu_max,mem_used,disk_used,net_in,net_out,load1)
		VALUES (?,0,1.1,2.2,10.5,11.6,12.8,13.9,0)`, id)
	if err != nil {
		t.Fatal(err)
	}
	points, err := s.History(id, 0, 25*3600)
	if err != nil || len(points) != 1 || points[0].MemUsed != 10 || points[0].NetOut != 13 {
		t.Fatal(err, points)
	}
	a := NewAggregator(s)
	m := protocol.Metrics{NetCounterID: "one", NetInTransfer: 10}
	a.Add(id, m)
	a.buckets[id].minuteTs -= 60
	a.FlushAll()
	if len(a.buckets) != 0 {
		t.Fatal("finished buckets still retained")
	}
	if err := s.DeleteServer(id); err != nil {
		t.Fatal(err)
	}
	// 删除前已在处理的采样不能重建历史。
	a.Add(id, m)
	a.FlushAll()
	for _, table := range []string{"traffic_monthly", "metrics_minute", "metrics_hour"} {
		var n int
		if err := s.db.QueryRow("SELECT count(*) FROM " + table).Scan(&n); err != nil || n != 0 {
			t.Fatal(table, n, err)
		}
	}
}

func BenchmarkTraffic(b *testing.B) {
	s, id := trafficStore(b)
	a := NewAggregator(s)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		a.Add(id, protocol.Metrics{NetCounterID: "A", NetInTransfer: uint64(i), NetOutTransfer: uint64(i)})
	}
}

func TestRollupCatchesMissedHours(t *testing.T) {
	s, id := trafficStore(t)
	for _, sec := range []int64{3600, 3660, 7200, 10800, 14400} {
		if _, err := s.db.Exec(`INSERT INTO metrics_minute(server_id,ts,cpu_avg,cpu_max,mem_used,disk_used,net_in,net_out,load1)
			VALUES(?,?,20,30,?,0,0,0,0)`, id, sec, sec/60); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.rollupHours(0, 7200); err != nil {
		t.Fatal(err)
	}
	// 两小时后启动，补齐两小时数据，当前未结束的小时仍只保留分钟数据。
	if err := s.rollupHours(0, 14400); err != nil {
		t.Fatal(err)
	}
	points, err := s.History(id, 0, 25*3600)
	if err != nil || len(points) != 3 || points[0].MemUsed != 60 || points[1].Ts != 7200 || points[2].Ts != 10800 {
		t.Fatal(err, points)
	}
}

func TestLegacyCounterTemporaryDip(t *testing.T) {
	s, id := trafficStore(t)
	now := time.Date(2026, 1, 2, 0, 0, 0, 0, time.Local)
	const high = uint64(1) << 50
	steps := []struct{ in, out, totalIn, totalOut uint64 }{
		{high, high, 0, 0},
		{high + 100, high + 10, 100, 10},
		{0, high + 20, 100, 20},
		{0, high + 30, 100, 30},
		{high + 120, 99, 120, 30},
		{high + 130, 105, 130, 36},
		{100, 108, 130, 39},
		{101, 110, 131, 41},
	}
	for i, step := range steps {
		err := s.updateTraffic(id, protocol.Metrics{NetCounterID: "legacy-on-one-connection", NetInTransfer: step.in, NetOutTransfer: step.out}, now)
		if err != nil {
			t.Fatal(err)
		}
		if in, out := s.TrafficMonth(id, "2026-01-01"); in != step.totalIn || out != step.totalOut {
			t.Fatalf("step %d totals=%d/%d", i, in, out)
		}
	}
}

func TestChangingResetDayKeepsPreviousBills(t *testing.T) {
	s, id := trafficStore(t)
	setDay := func(day int) {
		t.Helper()
		if err := s.UpdateServer(id, "test", "", 0, false, 0, nil, "", day); err != nil {
			t.Fatal(err)
		}
	}
	write := func(month time.Month, n uint64) {
		t.Helper()
		now := time.Date(2026, month, 18, 12, 0, 0, 0, time.Local)
		if err := s.updateTraffic(id, protocol.Metrics{NetCounterID: "agent", NetInTransfer: n, NetOutTransfer: 2 * n}, now); err != nil {
			t.Fatal(err)
		}
	}
	check := func(period string, want uint64) {
		t.Helper()
		if in, out := s.TrafficMonth(id, period); in != want || out != 2*want {
			t.Fatalf("%s totals=%d/%d, want %d/%d", period, in, out, want, 2*want)
		}
	}
	write(11, 1)
	write(11, 101)
	write(12, 103)
	write(12, 113)
	setDay(20)
	write(12, 114)
	write(12, 121)
	check("2026-11", 100)
	check("2026-11-01", 100)
	check("2026-11-20", 7)
	check("2026-12-01", 10)
	setDay(1)
	write(12, 125)
	write(12, 126)
	check("2026-12-01", 11)
	check("2026-11-20", 7)
}

func TestCorrectionUsesExactPeriod(t *testing.T) {
	s, id := trafficStore(t)
	// 28 号与 27 号可能在不同月，也可能指向同月，均需保护旧账。
	for _, day := range []int{28, 27} {
		if err := s.UpdateServer(id, "test", "", 0, false, 0, nil, "", day); err != nil {
			t.Fatal(err)
		}
		rows, err := s.ListServers()
		if err != nil || len(rows) != 1 {
			t.Fatal(err)
		}
		if rows[0].TrafficIn != 0 || rows[0].TrafficOut != 0 {
			t.Fatal("old totals leaked into new period")
		}
		if err := s.CorrectTraffic(id, rows[0].TrafficPeriod, day, uint64(day), 200); err != nil {
			t.Fatal(err)
		}
		if err := s.updateTraffic(id, protocol.Metrics{NetCounterID: "same", NetInTransfer: 99}, time.Now()); err != nil {
			t.Fatal(err)
		}
		if err := s.updateTraffic(id, protocol.Metrics{NetCounterID: "same", NetInTransfer: 100}, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := s.ListServers()
	if err != nil || len(rows) != 1 || rows[0].TrafficIn != 28 || rows[0].TrafficOut != 200 {
		t.Fatal(err, rows)
	}
	old := TrafficPeriodKey(time.Now(), 28)
	if err := s.CorrectTraffic(id, old, 28, 0, 0); !errors.Is(err, ErrPeriodChanged) {
		t.Fatal(err)
	}
	if in, out := s.TrafficMonth(id, old+"-28"); in != 29 || out != 200 {
		t.Fatal(in, out)
	}
}

func TestMigrateTrafficWithCustomResetDay(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	srv, err := s.CreateServer("server", "")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.UpdateServer(srv.ID, "server", "", 0, false, 0, nil, "", 7); err != nil {
		t.Fatal(err)
	}
	_, err = s.db.Exec(`INSERT INTO traffic_monthly(server_id,year_month,in_bytes,out_bytes,last_in,last_out,counter_id)
		VALUES (?, '2025-12', 300, 400, 100, 200, 'old')`, srv.ID)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	when := time.Date(2026, 1, 1, 0, 0, 0, 0, time.Local)
	if err = s.updateTraffic(srv.ID, protocol.Metrics{NetCounterID: "old", NetInTransfer: 101, NetOutTransfer: 202}, when); err != nil {
		t.Fatal(err)
	}
	if err = s.UpdateServer(srv.ID, "server", "", 0, false, 0, nil, "", 15); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if in, out := s.TrafficMonth(srv.ID, "2025-12-07"); in != 301 || out != 402 {
		t.Fatal(in, out)
	}
	if in, out := s.TrafficMonth(srv.ID, "2025-12-15"); in != 0 || out != 0 {
		t.Fatal(in, out)
	}
}
