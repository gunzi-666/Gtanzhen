package alert

import (
	"path/filepath"
	"testing"

	"probe/internal/protocol"
	"probe/internal/server/hub"
	"probe/internal/server/store"
)

func newTestEngine(t testing.TB) *Engine {
	t.Helper()
	s, err := store.Open(filepath.Join(t.TempDir(), "alerts.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return NewEngine(s, hub.New(nil, 2))
}

func TestAlertRulesRefresh(t *testing.T) {
	e := newTestEngine(t)
	s := e.store
	high := protocol.Metrics{CPU: 90}
	e.OnMetrics(1, high) // 空规则也需缓存，并在创建规则后立即刷新。
	cpu := store.AlertRule{Metric: "cpu", Threshold: 80, Enabled: true, ServerIDs: "1, 2"}
	id, err := s.CreateAlertRule(cpu)
	if err != nil {
		t.Fatal(err)
	}
	cpu.ID = id
	e.OnMetrics(1, high)
	e.OnMetrics(3, high)
	other, err := s.CreateAlertRule(store.AlertRule{Metric: "offline", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	e.OnMetrics(1, high) // 新增其他规则不能触发重复告警。
	e.OnOffline(1)
	e.OnMetrics(1, protocol.Metrics{})
	events, err := s.ListAlertEvents(10)
	if err != nil || len(events) != 3 || events[2].State != "triggered" ||
		events[1].RuleID != other || events[0].State != "resolved" {
		t.Fatalf("unexpected events: %+v, err=%v", events, err)
	}
	if len(e.rules[0].states) != 0 {
		t.Fatal("recovered server still has rule state")
	}
	cpu.Duration = 60
	if err := s.UpdateAlertRule(cpu); err != nil {
		t.Fatal(err)
	}
	e.OnMetrics(1, high)
	e.OnMetrics(2, high)
	e.OnOffline(1)
	if _, ok := e.rules[0].states[1]; ok || len(e.rules[0].states) != 1 {
		t.Fatal("offline transition should reset only this server's pending window")
	}
	e.ForgetServer(2)
	if len(e.rules[0].states) != 0 {
		t.Fatal("deleted server still has rule state")
	}
	cpu.Enabled = false
	if err := s.UpdateAlertRule(cpu); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteAlertRule(other); err != nil {
		t.Fatal(err)
	}
	if rules := e.activeRules(); len(rules) != 0 {
		t.Fatal("disabled or deleted rules still active")
	}
}

func BenchmarkOnMetrics(b *testing.B) {
	e := newTestEngine(b)
	for range 20 {
		if _, err := e.store.CreateAlertRule(store.AlertRule{Metric: "cpu", Enabled: true, Threshold: 80}); err != nil {
			b.Fatal(err)
		}
	}
	e.OnMetrics(1, protocol.Metrics{CPU: 10})
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		e.OnMetrics(uint64(i%100+1), protocol.Metrics{CPU: 10})
	}
}
