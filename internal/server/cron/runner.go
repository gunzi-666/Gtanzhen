// Package cron 按 cron 表达式定时向目标服务器下发远程命令。
package cron

import (
	"errors"
	"log"
	"strconv"
	"strings"
	"sync"

	"probe/internal/server/store"
	"probe/internal/server/task"

	robfig "github.com/robfig/cron/v3"
)

// Runner 计划任务运行器，把 DB 中的 cron 任务注册到调度器。
type Runner struct {
	store *store.Store
	tasks *task.Manager

	mu    sync.Mutex
	cron  *robfig.Cron
	byJob map[uint64]robfig.EntryID // cronTaskID -> 调度条目
}

// New 创建运行器。
func New(s *store.Store, tm *task.Manager) *Runner {
	return &Runner{
		store: s,
		tasks: tm,
		cron:  robfig.New(),
		byJob: make(map[uint64]robfig.EntryID),
	}
}

// Start 加载任务并启动调度。
func (r *Runner) Start() {
	r.Reload()
	r.cron.Start()
}

// Reload 重新从数据库加载所有启用的计划任务。
// 增删改计划任务后由 API 调用以即时生效。
func (r *Runner) Reload() {
	// 查询也要串行，避免并发保存时旧快照最后生效。
	r.mu.Lock()
	defer r.mu.Unlock()
	tasks, err := r.store.ListCronTasks()
	if err != nil {
		log.Printf("[cron] list tasks: %v", err)
		return
	}
	for _, id := range r.byJob {
		r.cron.Remove(id)
	}
	r.byJob = make(map[uint64]robfig.EntryID)

	for _, t := range tasks {
		if !t.Enabled {
			continue
		}
		schedule, err := parseSchedule(t.Schedule)
		if err != nil {
			log.Printf("[cron] invalid schedule for task %d (%q): %v", t.ID, t.Schedule, err)
			continue
		}
		r.byJob[t.ID] = r.cron.Schedule(schedule, robfig.FuncJob(func() { r.run(t) }))
	}
}

// 保存与重载共用调度器的标准解析器。旧库里只有时区前缀的表达式
// 在 robfig/cron v3.0.1 会因找不到空格而越界，需先拒绝。
func parseSchedule(spec string) (robfig.Schedule, error) {
	spec = strings.TrimSpace(spec)
	if (strings.HasPrefix(spec, "TZ=") || strings.HasPrefix(spec, "CRON_TZ=")) && !strings.Contains(spec, " ") {
		return nil, errors.New("时区后缺少 cron 表达式")
	}
	return robfig.ParseStandard(spec)
}

// ValidateTask 校验配置格式。目标服务器可以暂时离线。
func ValidateTask(t store.CronTask) error {
	if strings.TrimSpace(t.Name) == "" || strings.TrimSpace(t.Command) == "" {
		return errors.New("请填写任务名称和命令")
	}
	if _, err := parseSchedule(t.Schedule); err != nil {
		return errors.New("cron 表达式无效，请检查调度时间")
	}
	for part := range strings.SplitSeq(t.ServerIDs, ",") {
		id, err := strconv.ParseUint(strings.TrimSpace(part), 10, 63)
		if err != nil || id == 0 {
			return errors.New("请填写有效的目标服务器 ID，多个 ID 用逗号分隔")
		}
	}
	return nil
}

// run 在任务的所有目标服务器上执行命令并记录日志。
func (r *Runner) run(t store.CronTask) {
	for _, serverID := range parseIDs(t.ServerIDs) {
		go func(sid uint64) {
			output, err := r.tasks.RunCommand(sid, t.Command, 60)
			logEntry := store.TaskLog{
				CronID:   t.ID,
				ServerID: sid,
				Success:  err == nil,
				Output:   output,
			}
			if err != nil {
				if logEntry.Output != "" {
					logEntry.Output += "\n"
				}
				logEntry.Output += "错误: " + err.Error()
			}
			_ = r.store.AddTaskLog(logEntry)
		}(serverID)
	}
}

func parseIDs(s string) []uint64 {
	var out []uint64
	seen := make(map[uint64]bool)
	for part := range strings.SplitSeq(s, ",") {
		if id, err := strconv.ParseUint(strings.TrimSpace(part), 10, 64); err == nil && id != 0 && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}
