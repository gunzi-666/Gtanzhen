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

const maxRunning = 32

type scheduledJob struct {
	task        store.CronTask
	entry       robfig.EntryID
	targets     []uint64
	dispatching bool // 此任务已有一轮正在分发，不能再排入下一轮。
}

type runKey struct{ taskID, serverID uint64 }

// Runner 计划任务运行器，把 DB 中的 cron 任务注册到调度器。
type Runner struct {
	store *store.Store
	tasks *task.Manager

	mu     sync.Mutex
	ready  *sync.Cond
	cron   *robfig.Cron
	byJob  map[uint64]*scheduledJob
	active map[runKey]bool
}

// New 创建运行器。
func New(s *store.Store, tm *task.Manager) *Runner {
	r := &Runner{
		store:  s,
		tasks:  tm,
		cron:   robfig.New(),
		byJob:  make(map[uint64]*scheduledJob),
		active: make(map[runKey]bool),
	}
	r.ready = sync.NewCond(&r.mu)
	return r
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
	next := make(map[uint64]*scheduledJob)
	for _, t := range tasks {
		if !t.Enabled {
			continue
		}
		if prior := r.byJob[t.ID]; prior != nil && prior.task == t {
			next[t.ID] = prior
			continue
		}
		schedule, err := parseSchedule(t.Schedule)
		if err != nil {
			log.Printf("[cron] invalid schedule for task %d", t.ID)
			continue
		}
		job := &scheduledJob{task: t, targets: parseIDs(t.ServerIDs)}
		job.entry = r.cron.Schedule(schedule, robfig.FuncJob(func() { r.run(job) }))
		next[t.ID] = job
	}
	for id, old := range r.byJob {
		if next[id] != old {
			r.cron.Remove(old.entry)
		}
	}
	r.byJob = next
	r.ready.Broadcast() // 唤醒正在等待执行名额的旧任务，使其及时停止分发。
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

// 同一任务只保留一轮分发，慢节点未完成时跳过该节点。等到有名额才启动
// 执行协程，避免高频任务跨周期积压，同时保证目标数超过上限时仍能分批执行。
func (r *Runner) run(job *scheduledJob) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if job.dispatching || r.byJob[job.task.ID] != job {
		return
	}
	job.dispatching = true
	defer func() { job.dispatching = false }()
	for _, sid := range job.targets {
		key := runKey{job.task.ID, sid}
		if r.active[key] {
			continue
		}
		for len(r.active) >= maxRunning {
			r.ready.Wait()
			if r.byJob[job.task.ID] != job {
				return
			}
		}
		r.active[key] = true
		go r.execute(key, job.task.Command)
	}
}

func (r *Runner) execute(key runKey, command string) {
	defer func() {
		r.mu.Lock()
		delete(r.active, key)
		r.ready.Signal()
		r.mu.Unlock()
	}()
	_, err := r.tasks.RunCommand(key.serverID, command, 60)
	// 命令、输出和原始错误都可能含凭据，只持久化目标与执行状态。
	if logErr := r.store.AddTaskLog(store.TaskLog{
		CronID: key.taskID, ServerID: key.serverID, Success: err == nil,
	}); logErr != nil {
		log.Printf("[cron] cannot record status for task %d, server %d", key.taskID, key.serverID)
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
