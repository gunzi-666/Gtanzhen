package cron

import (
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"probe/internal/protocol"
	"probe/internal/server/store"
	"probe/internal/server/task"
)

func TestUniqueCronTargets(t *testing.T) {
	got := parseIDs("2, 1,2, ,01,0,x,3")
	if !slices.Equal(got, []uint64{2, 1, 3}) {
		t.Fatalf("unexpected targets: %v", got)
	}
}

type commandDispatch struct {
	sid    uint64
	taskID string
}

type fakeAgent chan commandDispatch

func (a fakeAgent) Dispatch(sid uint64, task protocol.TaskDispatch) bool {
	a <- commandDispatch{sid, task.TaskID}
	return true
}

func (a fakeAgent) read(t *testing.T) commandDispatch {
	t.Helper()
	select {
	case call := <-a:
		return call
	case <-time.After(5 * time.Second):
		t.Fatal("missing dispatch")
		return commandDispatch{}
	}
}

func (c commandDispatch) finish(r *Runner, success bool) {
	r.tasks.OnResult(c.sid, protocol.TaskResult{
		TaskID: c.taskID, Success: success, Output: "private output", Error: "private error",
	})
}

func newRunner(t *testing.T, targets string) (*Runner, *scheduledJob, fakeAgent) {
	t.Helper()
	s, err := store.Open(filepath.Join(t.TempDir(), "jobs.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	a := make(fakeAgent, maxRunning*3)
	m := task.NewManager(a, func(id uint64) (string, error) { return "test", nil })
	r := New(s, m)
	id, err := s.CreateCronTask(store.CronTask{Name: "test", Schedule: "@every 1s", ServerIDs: targets, Command: "test command", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	r.Reload()
	job := r.byJob[id]
	if job == nil {
		t.Fatal("task not scheduled")
	}
	return r, job, a
}

func waitRunning(t *testing.T, r *Runner, count int) {
	t.Helper()
	end := time.Now().Add(5 * time.Second)
	for {
		r.mu.Lock()
		n := len(r.active)
		r.mu.Unlock()
		if n == count {
			return
		}
		if time.Now().After(end) {
			t.Fatalf("got %d active tasks, want %d", n, count)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestCronSkipsBusyTargetAndRedactsOutput(t *testing.T) {
	r, job, a := newRunner(t, "1,2")
	r.run(job)
	slow, fast := a.read(t), a.read(t)
	if slow.sid == fast.sid {
		t.Fatal("duplicate server")
	}
	fast.finish(r, true)
	waitRunning(t, r, 1)
	r.run(job)
	next := a.read(t)
	if next.sid != fast.sid || len(a) != 0 {
		t.Fatal("target still running was dispatched twice")
	}
	slow.finish(r, false)
	next.finish(r, true)
	waitRunning(t, r, 0)
	logs, err := r.store.ListTaskLogs(10)
	if err != nil || len(logs) != 3 {
		t.Fatal(err, len(logs))
	}
	failures := 0
	for _, entry := range logs {
		if entry.Output != "" {
			t.Fatal("command data persisted")
		}
		if !entry.Success {
			failures++
		}
	}
	if failures != 1 {
		t.Fatalf("expected one failure, got %d", failures)
	}
}

func TestCronBoundsWorkersAndCancelsOldQueue(t *testing.T) {
	targets := make([]string, maxRunning+1)
	for i := range targets {
		targets[i] = strconv.Itoa(i + 1)
	}
	r, job, a := newRunner(t, strings.Join(targets, ","))
	done := make(chan struct{})
	go func() { defer close(done); r.run(job) }()
	var pending []commandDispatch
	for range maxRunning {
		pending = append(pending, a.read(t))
	}
	waitRunning(t, r, maxRunning)
	// 同一任务下一轮不能再排队；其它任务也受同一上限约束。
	r.run(job)
	second, err := r.store.CreateCronTask(store.CronTask{Name: "other", Schedule: "@daily", ServerIDs: "1", Command: "another", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	r.Reload()
	if r.byJob[job.task.ID] != job {
		t.Fatal("unrelated reload replaced running plan")
	}
	waiting := r.byJob[second]
	otherDone := make(chan struct{})
	go func() { defer close(otherDone); r.run(waiting) }()
	if err := r.store.DeleteCronTask(second); err != nil {
		t.Fatal(err)
	}
	r.Reload()
	select {
	case <-otherDone:
	case <-time.After(5 * time.Second):
		t.Fatal("deleted plan still queued")
	}
	pending[0].finish(r, true)
	last := a.read(t)
	if last.sid != maxRunning+1 {
		t.Fatalf("unexpected queued target: %d", last.sid)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("batch did not complete")
	}
	last.finish(r, true)
	for _, p := range pending[1:] {
		p.finish(r, true)
	}
	waitRunning(t, r, 0)
	if len(a) > 0 {
		t.Fatal("queued obsolete or overlapping task")
	}
}
