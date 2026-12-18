package store

import "time"

// Monitor 服务监控项。
// Type：ping / tcping / http_get。Target：探测目标（地址或 URL）。
// ServerID：由哪台 Agent 发起探测。Interval：探测间隔（秒）。
type Monitor struct {
	ID        uint64 `json:"id"`
	Name      string `json:"name"`
	Type      string `json:"type"`
	Target    string `json:"target"`
	ServerID  uint64 `json:"server_id"`
	Interval  int    `json:"interval"`
	Enabled   bool   `json:"enabled"`
	CreatedAt int64  `json:"created_at"`
	Revision  int64  `json:"-"` // 从调度到写回必须属于同一版探测配置。
}

// ListMonitors 返回全部监控项。
func (s *Store) ListMonitors() ([]Monitor, error) {
	rows, err := s.db.Query(`SELECT id,name,type,target,server_id,interval,enabled,created_at,revision FROM monitors ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Monitor{}
	for rows.Next() {
		var m Monitor
		var enabled int
		if err := rows.Scan(&m.ID, &m.Name, &m.Type, &m.Target, &m.ServerID, &m.Interval, &enabled, &m.CreatedAt, &m.Revision); err != nil {
			return nil, err
		}
		m.Enabled = enabled == 1
		out = append(out, m)
	}
	return out, rows.Err()
}

// MonitorStatus 仅包含公开状态页需要的字段，不返回探测地址、URL 参数或节点 ID。
type MonitorStatus struct {
	ID          uint64  `json:"id"`
	Name        string  `json:"name"`
	Type        string  `json:"type"`
	Interval    int     `json:"interval"`
	Enabled     bool    `json:"enabled"`
	LastSuccess bool    `json:"last_success"`
	LastDelay   float64 `json:"last_delay"`
	LastMessage string  `json:"last_message"`
	HasResult   bool    `json:"has_result"`
	LastTs      int64   `json:"last_ts"`
	Stale       bool    `json:"stale"`
}

// 列表和历史统一过滤隐藏、已删除节点及停用项，兼容早期未绑定节点的监控。
const visibleMonitor = `m.enabled=1 AND (m.server_id=0 OR EXISTS (
	SELECT 1 FROM servers WHERE id=m.server_id AND hidden=0))`

// 探测错误可能包含带凭据的 URL 或内网地址，只公布固定的结果摘要。
func publicMonitorMessage(success bool, message string) string {
	if success {
		return ""
	}
	switch message {
	case "server offline", "task timeout":
		return message
	default:
		return "探测失败"
	}
}

// PublicMonitors 按配置版本查找最新一条，避免新目标继承旧目标的结果。
func (s *Store) PublicMonitors() ([]MonitorStatus, error) {
	rows, err := s.db.Query(`
		SELECT m.id,m.name,m.type,m.interval,COALESCE(r.ts,0),
		       COALESCE(r.success,0),COALESCE(r.delay,0),COALESCE(substr(r.message,1,32),''),r.ts IS NOT NULL
		FROM monitors m
		LEFT JOIN monitor_results r ON r.monitor_id=m.id AND r.revision=m.revision AND r.ts=(
			SELECT MAX(ts) FROM monitor_results WHERE monitor_id=m.id AND revision=m.revision
		)
		WHERE ` + visibleMonitor + ` ORDER BY m.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MonitorStatus{}
	now := time.Now().Unix()
	for rows.Next() {
		var m MonitorStatus
		m.Enabled = true
		if err := rows.Scan(&m.ID, &m.Name, &m.Type, &m.Interval, &m.LastTs,
			&m.LastSuccess, &m.LastDelay, &m.LastMessage, &m.HasResult); err != nil {
			return nil, err
		}
		if m.HasResult {
			m.LastMessage = publicMonitorMessage(m.LastSuccess, m.LastMessage)
			// 调度精度为 10 秒，允许两次间隔和探测超时的余量。
			m.Stale = now-m.LastTs > 2*int64(max(m.Interval, 10))+30
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// CreateMonitor 新增监控项。
func (s *Store) CreateMonitor(m Monitor) (uint64, error) {
	if m.Interval <= 0 {
		m.Interval = 60
	}
	res, err := s.db.Exec(
		`INSERT INTO monitors(name,type,target,server_id,interval,enabled,created_at) VALUES(?,?,?,?,?,?,?)`,
		m.Name, m.Type, m.Target, m.ServerID, m.Interval, boolInt(m.Enabled), time.Now().Unix(),
	)
	if err != nil {
		return 0, err
	}
	id, _ := res.LastInsertId()
	return uint64(id), nil
}

// UpdateMonitor 仅改名或间隔时保留历史；目标、节点、协议或启停变化时隔离旧结果。
func (s *Store) UpdateMonitor(m Monitor) error {
	if m.Interval <= 0 {
		m.Interval = 60
	}
	res, err := s.db.Exec(
		`UPDATE monitors SET name=?1,type=?2,target=?3,server_id=?4,interval=?5,enabled=?6,
			revision=revision + CASE WHEN type<>?2 OR target<>?3 OR server_id<>?4 OR enabled<>?6 THEN 1 ELSE 0 END
		 WHERE id=?7`,
		m.Name, m.Type, m.Target, m.ServerID, m.Interval, boolInt(m.Enabled), m.ID,
	)
	if err != nil {
		return err
	}
	return affected(res)
}

// DeleteMonitor 删除监控项及其结果。
func (s *Store) DeleteMonitor(id uint64) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM monitors WHERE id=?`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM monitor_results WHERE monitor_id=?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

// MonitorResult 一次探测结果。
type MonitorResult struct {
	MonitorID uint64  `json:"monitor_id"`
	Revision  int64   `json:"-"`
	Ts        int64   `json:"ts"`
	Success   bool    `json:"success"`
	Delay     float64 `json:"delay"`
	Message   string  `json:"message"`
}

// AddMonitorResult 仅保存结果摘要。写入时确认监控仍启用且版本未变，丢弃旧任务的迟到结果。
func (s *Store) AddMonitorResult(r MonitorResult) error {
	_, err := s.db.Exec(
		`INSERT OR REPLACE INTO monitor_results(monitor_id,ts,success,delay,message,revision)
		 SELECT id,?,?,?,?,revision FROM monitors WHERE id=? AND enabled=1 AND revision=?`,
		r.Ts, boolInt(r.Success), r.Delay, publicMonitorMessage(r.Success, r.Message), r.MonitorID, r.Revision,
	)
	return err
}

// MonitorResults 仅返回当前公开配置的最近 limit 条结果（按时间升序）。
func (s *Store) MonitorResults(monitorID uint64, limit int) ([]MonitorResult, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := s.db.Query(
		`SELECT ts,success,delay,message FROM (
			SELECT r.ts,r.success,r.delay,substr(r.message,1,32) AS message FROM monitors m
			JOIN monitor_results r ON r.monitor_id=m.id AND r.revision=m.revision
			WHERE m.id=? AND `+visibleMonitor+` ORDER BY r.ts DESC LIMIT ?
		) ORDER BY ts ASC`,
		monitorID, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MonitorResult{}
	for rows.Next() {
		r := MonitorResult{MonitorID: monitorID}
		var success int
		if err := rows.Scan(&r.Ts, &success, &r.Delay, &r.Message); err != nil {
			return nil, err
		}
		r.Success = success == 1
		r.Message = publicMonitorMessage(r.Success, r.Message)
		out = append(out, r)
	}
	return out, rows.Err()
}
