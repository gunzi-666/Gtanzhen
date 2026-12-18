package agent

import (
	"errors"
	"sync"
	"time"

	"probe/internal/protocol"
)

const (
	maxTaskAge   = 5 * time.Minute
	maxClockSkew = 30 * time.Second
	maxSeenTasks = 4096
)

// 存在 Executor 内，连接重建时不会清空。只缓存验签通过的任务标识。
type taskGuard struct {
	mu        sync.Mutex
	seen      map[string]int64
	lastSweep int64
}

func (g *taskGuard) accept(secret string, task protocol.TaskDispatch, now time.Time) error {
	ts := now.Unix()
	if task.SignTs <= 0 || task.SignTs < ts-int64(maxTaskAge/time.Second) ||
		task.SignTs > ts+int64(maxClockSkew/time.Second) {
		return errors.New("task timestamp outside allowed window")
	}
	if len(task.TaskID) == 0 || len(task.TaskID) > 128 || len(task.Nonce) == 0 || len(task.Nonce) > 128 ||
		!protocol.VerifyTask(secret, task) {
		return errors.New("invalid task signature (requires v2)")
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	if g.seen == nil {
		g.seen = make(map[string]int64)
	}
	// 缓存满时也不提前驱逐处于签名有效期内的任务。清理开销至多每秒一次。
	if ts-g.lastSweep >= 60 || (len(g.seen) >= maxSeenTasks*2 && ts != g.lastSweep) {
		for k, expires := range g.seen {
			if expires < ts {
				delete(g.seen, k)
			}
		}
		g.lastSweep = ts
	}
	id, nonce := "id/"+task.TaskID, "nonce/"+task.Nonce
	if g.seen[id] >= ts || g.seen[nonce] >= ts {
		return errors.New("duplicate task")
	}
	if len(g.seen) >= maxSeenTasks*2 {
		return errors.New("too many recent tasks")
	}
	expires := task.SignTs + int64(maxTaskAge/time.Second)
	g.seen[id], g.seen[nonce] = expires, expires
	return nil
}
