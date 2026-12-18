package agent

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"probe/internal/protocol"
)

func signedFixture(id, nonce string, ts int64) protocol.TaskDispatch {
	task := protocol.TaskDispatch{TaskID: id, Nonce: nonce, Type: protocol.TaskExecCommand, Target: "fixture", Timeout: 5, SignTs: ts}
	task.Sign = protocol.SignTask("fixture", task)
	return task
}

func TestTaskGuardAcrossConnections(t *testing.T) {
	client := NewClient(Config{Secret: "fixture"})
	previous := clientSession{Client: client}
	next := clientSession{Client: client}
	now := time.Unix(100000, 0)
	task := signedFixture("t", "n", now.Unix())
	for _, bad := range []protocol.TaskDispatch{
		signedFixture("", "n", now.Unix()), signedFixture("t", "", now.Unix()),
		signedFixture("t", "n", now.Add(-maxTaskAge-time.Second).Unix()),
		signedFixture("t", "n", now.Add(maxClockSkew+time.Second).Unix()),
	} {
		if err := previous.executor.guard.accept("fixture", bad, now); err == nil {
			t.Fatal("accepted malformed or stale task")
		}
	}
	if err := previous.executor.guard.accept("other", task, now); err == nil {
		t.Fatal("bad signature")
	}
	if err := previous.executor.guard.accept("fixture", task, now); err != nil {
		t.Fatal(err)
	}
	for _, dup := range []protocol.TaskDispatch{task, signedFixture("t", "other", now.Unix()), signedFixture("other", "n", now.Unix())} {
		if err := next.executor.guard.accept("fixture", dup, now); err == nil {
			t.Fatal("duplicate accepted on reconnect")
		}
	}
}

func TestTaskGuardConcurrentAndBounded(t *testing.T) {
	now := time.Unix(100000, 0)
	task := signedFixture("t", "n", now.Unix())
	var g taskGuard
	var accepted atomic.Int32
	var wg sync.WaitGroup
	for range 32 {
		wg.Go(func() {
			if g.accept("fixture", task, now) == nil {
				accepted.Add(1)
			}
		})
	}
	wg.Wait()
	if accepted.Load() != 1 {
		t.Fatalf("%d duplicate tasks ran", accepted.Load())
	}
	// 满载时也不能提前驱逐有效记录；到期后允许释放容量。
	for i := 0; i < maxSeenTasks*2-2; i++ {
		g.seen[string(rune(i+1))] = now.Unix()
	}
	if err := g.accept("fixture", signedFixture("another", "another", now.Unix()), now); err == nil {
		t.Fatal("unbounded cache")
	}
	if err := g.accept("fixture", task, now); err == nil {
		t.Fatal("evicted an active entry")
	}
	later := now.Add(maxTaskAge + time.Second)
	if err := g.accept("fixture", signedFixture("new", "new", later.Unix()), later); err != nil || len(g.seen) != 2 {
		t.Fatalf("expiry failed: %v, %d", err, len(g.seen))
	}
}
