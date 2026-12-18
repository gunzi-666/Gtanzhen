package alert

import (
	"fmt"
	"log"
	"sync"
	"time"

	"probe/internal/protocol"
	"probe/internal/server/hub"
	"probe/internal/server/store"
)

// ruleState 记录单个 (规则,服务器) 的运行状态。
// 一次持续突破只在跨过 Duration 阈值时通知一次，恢复时再通知一次，
// triggered 标志天然避免了重复轰炸，无需额外静默期。
type ruleState struct {
	condSince time.Time // 条件持续为真的起始时刻；零值表示当前为假
	triggered bool      // 是否处于已触发状态
}

type activeRule struct {
	store.AlertRule
	states map[uint64]ruleState // 仅保留条件持续成立的服务器，由 Engine.mu 保护
}

// Engine 是告警引擎。
type Engine struct {
	store *store.Store
	hub   *hub.Hub

	mu       sync.Mutex
	revision uint64
	rules    []*activeRule
}

// NewEngine 创建告警引擎。
func NewEngine(s *store.Store, h *hub.Hub) *Engine {
	return &Engine{store: s, hub: h}
}

// 规则只在首次使用或配置变更后查询一次。刷新时仅复用未修改规则的告警状态。
func (e *Engine) activeRules() []*activeRule {
	e.mu.Lock()
	defer e.mu.Unlock()
	rev := e.store.AlertRulesRevision()
	if e.rules != nil && rev == e.revision {
		return e.rules
	}
	rules, err := e.store.ListAlertRules()
	if err != nil {
		return nil // 查询失败不缓存，下次上报重试
	}
	prev := make(map[uint64]*activeRule, len(e.rules))
	for _, r := range e.rules {
		prev[r.ID] = r
	}
	active := make([]*activeRule, 0, len(rules))
	for _, rule := range rules {
		if !rule.Enabled {
			continue
		}
		r := prev[rule.ID]
		if r == nil || r.AlertRule != rule {
			r = &activeRule{AlertRule: rule, states: make(map[uint64]ruleState)}
		}
		active = append(active, r)
	}
	e.rules, e.revision = active, rev
	return active
}

// ForgetServer 在删除服务器后释放它的告警状态。
func (e *Engine) ForgetServer(serverID uint64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, r := range e.rules {
		delete(r.states, serverID)
	}
}

// OnMetrics 每次收到某服务器指标时评估其相关规则。
func (e *Engine) OnMetrics(serverID uint64, m protocol.Metrics) {
	rules := e.activeRules()
	if len(rules) == 0 {
		return
	}
	st, _ := e.hub.StateOf(serverID)
	for _, r := range rules {
		if r.Metric == "offline" || r.Metric == "online" || !r.Matches(serverID) {
			continue
		}
		value, ok := metricValue(r.Metric, m, st.Host)
		if !ok {
			continue
		}
		e.evaluate(r, serverID, st.Name, condTrue(r.Operator, value, r.Threshold), value)
	}
}

// OnOffline 服务器转离线时评估 offline 规则。
func (e *Engine) OnOffline(serverID uint64) {
	rules := e.activeRules()
	// 离线时间不能计入持续超限的窗口。已触发的告警仍等待指标恢复。
	e.mu.Lock()
	for _, r := range rules {
		if !r.states[serverID].triggered {
			delete(r.states, serverID)
		}
	}
	e.mu.Unlock()
	st, _ := e.hub.StateOf(serverID)
	for _, r := range rules {
		if r.Metric != "offline" || !r.Matches(serverID) {
			continue
		}
		msg := fmt.Sprintf("服务器 %s 已离线", nameOr(st.Name, serverID))
		e.fire(r.AlertRule, serverID, "triggered", msg)
	}
}

// OnOnline 服务器上线时评估 online 规则。first 表示该机首次上线。
func (e *Engine) OnOnline(serverID uint64, first bool) {
	st, _ := e.hub.StateOf(serverID)
	for _, r := range e.activeRules() {
		if r.Metric != "online" || !r.Matches(serverID) {
			continue
		}
		verb := "已上线"
		if first {
			verb = "首次上线"
		}
		msg := fmt.Sprintf("服务器 %s %s", nameOr(st.Name, serverID), verb)
		e.fire(r.AlertRule, serverID, "resolved", msg)
	}
}

// evaluate 推进单条规则的状态机。
func (e *Engine) evaluate(r *activeRule, serverID uint64, name string, condMet bool, value float64) {
	e.mu.Lock()
	s := r.states[serverID]
	if !condMet {
		delete(r.states, serverID)
		e.mu.Unlock()
		if s.triggered {
			msg := fmt.Sprintf("服务器 %s 的 %s 已恢复（当前 %.1f）", nameOr(name, serverID), metricLabel(r.Metric), value)
			e.fire(r.AlertRule, serverID, "resolved", msg)
		}
		return
	}
	if s.triggered {
		e.mu.Unlock()
		return
	}
	now := time.Now()
	if s.condSince.IsZero() {
		s.condSince = now
	}
	s.triggered = now.Sub(s.condSince) >= time.Duration(r.Duration)*time.Second
	r.states[serverID] = s
	e.mu.Unlock()
	if s.triggered {
		msg := fmt.Sprintf("服务器 %s 的 %s 达到 %.1f（阈值 %s %.1f，持续 %d 秒）",
			nameOr(name, serverID), metricLabel(r.Metric), value, r.Operator, r.Threshold, r.Duration)
		e.fire(r.AlertRule, serverID, "triggered", msg)
	}
}

// fire 记录事件并按需发送通知。
func (e *Engine) fire(r store.AlertRule, serverID uint64, state, msg string) {
	_ = e.store.AddAlertEvent(store.AlertEvent{RuleID: r.ID, ServerID: serverID, State: state, Message: msg})
	log.Printf("[alert] %s: %s", state, msg)

	if r.NotificationID == 0 {
		return
	}
	n, err := e.store.GetNotification(r.NotificationID)
	if err != nil || !n.Enabled {
		return
	}
	sender, err := BuildSender(n)
	if err != nil {
		log.Printf("[alert] invalid configuration for channel %d", n.ID)
		return
	}
	title := "[探针告警] " + r.Name
	if state == "resolved" {
		title = "[探针恢复] " + r.Name
	}
	go func() {
		if err := sender.Send(title, msg); err != nil {
			log.Printf("[alert] delivery failed for channel %d", n.ID)
		}
	}()
}

// metricValue 从指标中提取规则关注的数值。百分比类返回 0-100。
func metricValue(metric string, m protocol.Metrics, host *protocol.HostInfo) (float64, bool) {
	switch metric {
	case "cpu":
		return m.CPU, true
	case "mem":
		if host == nil || host.MemTotal == 0 {
			return 0, false
		}
		return float64(m.MemUsed) / float64(host.MemTotal) * 100, true
	case "disk":
		if host == nil || host.DiskTotal == 0 {
			return 0, false
		}
		return float64(m.DiskUsed) / float64(host.DiskTotal) * 100, true
	case "load1":
		return m.Load1, true
	case "net_in":
		return float64(m.NetInSpeed), true
	case "net_out":
		return float64(m.NetOutSpeed), true
	}
	return 0, false
}

func metricLabel(metric string) string {
	switch metric {
	case "cpu":
		return "CPU 使用率(%)"
	case "mem":
		return "内存使用率(%)"
	case "disk":
		return "磁盘使用率(%)"
	case "load1":
		return "1 分钟负载"
	case "net_in":
		return "入站速率(B/s)"
	case "net_out":
		return "出站速率(B/s)"
	}
	return metric
}

func condTrue(op string, value, threshold float64) bool {
	if op == "lt" {
		return value < threshold
	}
	return value > threshold
}

func nameOr(name string, id uint64) string {
	if name != "" {
		return name
	}
	return fmt.Sprintf("#%d", id)
}
