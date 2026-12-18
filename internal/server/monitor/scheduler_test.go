package monitor

import (
	"path/filepath"
	"testing"
	"time"

	"probe/internal/protocol"
	"probe/internal/server/store"
	"probe/internal/server/task"
)

type offlineDispatcher struct{}

func (offlineDispatcher) Dispatch(uint64, protocol.TaskDispatch) bool { return false }

func TestMonitorLifecycle(t *testing.T) {
	s, err := store.Open(filepath.Join(t.TempDir(), "monitors.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	create := func(enabled bool) uint64 {
		t.Helper()
		id, err := s.CreateMonitor(store.Monitor{Name: "TCP", Type: "tcping", Interval: 10, Enabled: enabled})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	id := create(true)
	create(false)
	sc := New(s, task.NewManager(offlineDispatcher{}, nil))
	pending := make(chan struct{})
	sc.runs = map[uint64]probeRun{id: {start: time.Now().Add(-time.Minute), done: pending}}
	sc.tick()
	if len(sc.runs) != 1 || sc.runs[id].done != pending {
		t.Fatal("scheduler started a disabled or overlapping probe")
	}
	close(pending)
	sc.tick()
	done := sc.runs[id].done
	if done == pending || done == nil {
		t.Fatal("scheduler did not start the next probe")
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("probe did not finish")
	}

	// 最新的失败结果不能被旧的成功结果覆盖；无历史项也要显示。
	old := store.MonitorResult{MonitorID: id, Ts: 1, Success: true, Delay: 8}
	if err := s.AddMonitorResult(old); err != nil {
		t.Fatal(err)
	}
	empty := create(true)
	items, err := s.PublicMonitors()
	if err != nil || len(items) != 2 || items[0].ID != id || !items[0].Enabled || !items[0].HasResult ||
		items[0].LastSuccess || items[0].LastMessage != task.ErrOffline.Error() ||
		items[1].ID != empty || items[1].HasResult {
		t.Fatalf("public monitors=%+v, err=%v", items, err)
	}
	for _, mid := range []uint64{id, empty} {
		if err := s.DeleteMonitor(mid); err != nil {
			t.Fatal(err)
		}
	}
	sc.tick()
	if len(sc.runs) != 0 {
		t.Fatal("deleted monitor still tracked")
	}
	if err := s.AddMonitorResult(old); err != nil {
		t.Fatal(err)
	}
	if results, err := s.MonitorResults(id, 10); err != nil || len(results) != 0 {
		t.Fatalf("late result persisted for deleted monitor: %+v, err=%v", results, err)
	}
}

func TestConfigChangeStartsNextProbeWithoutWaiting(t *testing.T) {
	s, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	m := store.Monitor{Target: "A.invalid", Type: "tcping", Enabled: true, Interval: 3600}
	m.ID, err = s.CreateMonitor(m)
	if err != nil {
		t.Fatal(err)
	}
	sc := New(s, task.NewManager(offlineDispatcher{}, nil))
	old := make(chan struct{})
	sc.runs = map[uint64]probeRun{m.ID: {start: time.Now(), done: old}}
	m.Target = "B.invalid"
	if err := s.UpdateMonitor(m); err != nil {
		t.Fatal(err)
	}
	sc.tick()
	run := sc.runs[m.ID]
	if run.done == nil || run.done == old {
		t.Fatal("changed monitor is waiting on an old task")
	}
	select {
	case <-run.done:
	case <-time.After(3 * time.Second):
		t.Fatal("new probe did not complete")
	}
	rows, err := s.PublicMonitors()
	if err != nil || len(rows) != 1 || !rows[0].HasResult {
		t.Fatalf("new revision did not receive results: %+v %v", rows, err)
	}
}
