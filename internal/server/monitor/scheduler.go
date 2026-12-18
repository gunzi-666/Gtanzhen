// Package monitor 周期性地向 Agent 下发服务探测任务并记录结果。
package monitor

import (
	"log"
	"time"

	"probe/internal/protocol"
	"probe/internal/server/store"
	"probe/internal/server/task"
)

// Scheduler 服务监控调度器。
type Scheduler struct {
	store *store.Store
	tasks *task.Manager

	runs map[uint64]probeRun // 仅由调度循环访问，按监控项记录最近一次探测
}

type probeRun struct {
	start    time.Time
	done     chan struct{}
	revision int64
}

// New 创建调度器。
func New(s *store.Store, tm *task.Manager) *Scheduler {
	return &Scheduler{store: s, tasks: tm}
}

// Run 启动调度循环：每 10 秒检查一次哪些监控项到点该探测。
func (sc *Scheduler) Run() {
	ticker := time.NewTicker(10 * time.Second)
	go func() {
		for range ticker.C {
			sc.tick()
		}
	}()
}

func (sc *Scheduler) tick() {
	monitors, err := sc.store.ListMonitors()
	if err != nil {
		return
	}
	now := time.Now()
	runs := make(map[uint64]probeRun, len(monitors))
	for _, mon := range monitors {
		if !mon.Enabled {
			continue
		}
		// 新配置在下一轮首测，不等待旧配置的间隔或迟到的回报。
		if last, ok := sc.runs[mon.ID]; ok && last.revision == mon.Revision {
			runs[mon.ID] = last
			if now.Sub(last.start) < time.Duration(mon.Interval)*time.Second {
				continue
			}
			select {
			case <-last.done:
			default:
				continue // 慢探测仍在等待回报，不重复下发。
			}
		}
		done := make(chan struct{})
		runs[mon.ID] = probeRun{start: now, done: done, revision: mon.Revision}
		go func() {
			defer close(done)
			sc.probe(mon)
		}()
	}
	sc.runs = runs // 自动移除已经删除的监控项。
}

// probe 执行一次探测并保存结果。
func (sc *Scheduler) probe(mon store.Monitor) {
	typ := protocol.TaskType(mon.Type)
	res, err := sc.tasks.Probe(mon.ServerID, typ, mon.Target, 10)

	// 远端错误可能含完整 URL，不保留第三方响应内容。
	result := store.MonitorResult{
		MonitorID: mon.ID, Revision: mon.Revision, Ts: time.Now().Unix(),
		Success: err == nil && res.Success, Delay: res.Delay,
	}
	if err != nil {
		result.Message = err.Error()
	}
	if err := sc.store.AddMonitorResult(result); err != nil {
		log.Printf("[monitor] save result: %v", err)
	}
}
