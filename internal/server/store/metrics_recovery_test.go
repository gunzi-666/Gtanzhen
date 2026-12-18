package store

import (
	"testing"
	"time"

	"probe/internal/protocol"
)

func TestRecoveryFillsEachServerHourAndPreservesCompletedRows(t *testing.T) {
	s, id := trafficStore(t)
	other, err := s.CreateServer("other", "")
	if err != nil {
		t.Fatal(err)
	}
	agg := NewAggregator(s)
	write := func(id uint64, ts int64, cpu float64) {
		t.Helper()
		if !agg.flush(id, &minuteBucket{minuteTs: ts, count: 1, cpuSum: cpu}) {
			t.Fatal("write failed")
		}
	}
	write(id, 7200, 54)
	if err := s.rollupHours(0, 10800); err != nil {
		t.Fatal(err)
	}
	// 只剩一部分分钟数据时，不能用它们覆盖已经完成的小时。
	write(id, 7200, 20)
	for _, sec := range []int64{3600, 7200, 10800, 14400} {
		write(other.ID, sec, 42)
	}
	// 即使另一台机器也有最新的小时，内部仍可能缺失更早的小时。
	if err := s.rollupHours(10800, 14400); err != nil {
		t.Fatal(err)
	}
	if err := s.rollupHours(0, 14400); err != nil {
		t.Fatal(err)
	}
	points, err := s.History(other.ID, 0, 25*3600)
	if err != nil || len(points) != 3 || points[0].Ts != 3600 || points[1].Ts != 7200 || points[2].Ts != 10800 {
		t.Fatalf("missing earlier hours: %+v, err=%v", points, err)
	}
	points, err = s.History(id, 0, 25*3600)
	if err != nil || len(points) != 1 || points[0].CPU != 54 {
		t.Fatalf("existing rollup changed: %+v, err=%v", points, err)
	}
}

func TestFlushFailureRetainsFinishedMinute(t *testing.T) {
	s, id := trafficStore(t)
	agg := NewAggregator(s)
	prev := time.Now().Truncate(time.Minute).Add(-time.Minute).Unix()
	agg.buckets[id] = &minuteBucket{minuteTs: prev, count: 1, cpuSum: 31}
	if _, err := s.db.Exec(`CREATE TEMP TRIGGER reject_write BEFORE INSERT ON metrics_minute
		BEGIN SELECT RAISE(FAIL,'temporary test error'); END`); err != nil {
		t.Fatal(err)
	}
	agg.Add(id, protocol.Metrics{CPU: 12})
	if agg.FlushAll() || len(agg.retry[id]) != 1 {
		t.Fatal("failed writes must block rollup and retain the prior minute")
	}
	if _, err := s.db.Exec("DROP TRIGGER reject_write"); err != nil {
		t.Fatal(err)
	}
	if !agg.FlushAll() || len(agg.retry) != 0 {
		t.Fatal("failed minute not retried")
	}
	points, err := s.History(id, prev, prev+120)
	if err != nil || len(points) != 2 || points[0].CPU != 31 || points[1].CPU != 12 {
		t.Fatalf("unexpected recovery: %+v,%v", points, err)
	}
	agg.retry[id] = []*minuteBucket{{minuteTs: prev, count: 1}}
	agg.ForgetServer(id)
	if len(agg.retry) != 0 || len(agg.buckets) != 0 {
		t.Fatal("deleted server has pending data")
	}
}

func TestHistoryVisibilityAndIndependentConnectionSamples(t *testing.T) {
	s, id := trafficStore(t)
	agg := NewAggregator(s)
	b := minuteBucket{minuteTs: 3600}
	b.add(protocol.Metrics{TCPConnCount: 100, UDPUnavailable: true})
	b.add(protocol.Metrics{TCPUnavailable: true, UDPConnCount: 0})
	missing := minuteBucket{minuteTs: 3660}
	missing.add(protocol.Metrics{TCPUnavailable: true, UDPUnavailable: true})
	if !agg.flush(id, &b) || !agg.flush(id, &missing) {
		t.Fatal("save failed")
	}
	if err := s.rollupHours(0, 7200); err != nil {
		t.Fatal(err)
	}
	for _, end := range []int64{7200, 25 * 3600} {
		points, err := s.History(id, 0, end)
		if err != nil || len(points) == 0 {
			t.Fatal(err, points)
		}
		p := points[0]
		if p.TCPConnCount == nil || *p.TCPConnCount != 100 || p.UDPConnCount == nil || *p.UDPConnCount != 0 {
			t.Fatalf("invalid readings included: %+v", p)
		}
		if end == 7200 && (len(points) != 2 || points[1].TCPConnCount != nil || points[1].UDPConnCount != nil) {
			t.Fatalf("unavailable should remain NULL: %+v", points)
		}
	}
	if err := s.UpdateServer(id, "hidden", "", 0, true, 0, nil, "", 1); err != nil {
		t.Fatal(err)
	}
	for _, end := range []int64{7200, 25 * 3600} {
		if points, err := s.History(id, 0, end); err != nil || len(points) != 0 {
			t.Fatalf("hidden server history returned: %+v, %v", points, err)
		}
	}
}
