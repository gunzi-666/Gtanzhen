package store

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"
)

// Server 是一台被监控服务器的登记信息。
type Server struct {
	ID            uint64   `json:"id"`
	Name          string   `json:"name"`
	Secret        string   `json:"secret"`
	SortOrder     int      `json:"sort_order"`
	Hidden        bool     `json:"hidden"`
	Note          string   `json:"note"`
	ExpiresAt     int64    `json:"expires_at"` // 到期时间（unix 秒），0 表示未设置
	Tags          []string `json:"tags"`       // 个性标签，DB 内以逗号分隔存储
	Group         string   `json:"group"`      // 分组名，空表示未分组（DB 列名 grp，避开保留字）
	LastIP        string   `json:"last_ip"`    // Agent 最近一次接入的来源 IP（仅管理后台可见）
	LastIPv4      string   `json:"last_ipv4"`  // Agent 自测的公网 IPv4
	LastIPv6      string   `json:"last_ipv6"`  // Agent 自测的公网 IPv6
	ResetDay      int      `json:"reset_day"`  // 流量重置日（1-28），默认 1 号
	CreatedAt     int64    `json:"created_at"`
	TrafficIn     uint64   `json:"-"`
	TrafficOut    uint64   `json:"-"`
	TrafficPeriod string   `json:"-"`
}

// ClampResetDay 把流量重置日规整到 1-28。
func ClampResetDay(d int) int {
	if d < 1 {
		return 1
	}
	if d > 28 {
		return 28
	}
	return d
}

// TrafficPeriodKey 返回按重置日划分的当前计费周期键（周期起始月，YYYY-MM）。
// 例如重置日 5：7 月 5 日 ~ 8 月 4 日 都归入 "2026-07"。
func TrafficPeriodKey(now time.Time, resetDay int) string {
	resetDay = ClampResetDay(resetDay)
	if now.Day() >= resetDay {
		return now.Format("2006-01")
	}
	return now.AddDate(0, -1, 0).Format("2006-01")
}

// joinTags / splitTags 在 []string 与 DB 逗号分隔文本之间转换。
func joinTags(tags []string) string {
	var out []string
	for _, t := range tags {
		if t = strings.TrimSpace(t); t != "" {
			out = append(out, t)
		}
	}
	return strings.Join(out, ",")
}

func splitTags(s string) []string {
	out := []string{}
	for _, t := range strings.Split(s, ",") {
		if t = strings.TrimSpace(t); t != "" {
			out = append(out, t)
		}
	}
	return out
}

// ErrNotFound 表示记录不存在。
var ErrNotFound = errors.New("not found")

// MarkOnline 记录服务器本次上线时间，返回是否为该机首次上线。
// 用于区分「新装 Agent 首次上线」与「面板重启后的全量回连」。
func (s *Store) MarkOnline(id uint64) (first bool, err error) {
	var last int64
	if err := s.db.QueryRow(`SELECT last_online_at FROM servers WHERE id=?`, id).Scan(&last); err != nil {
		return false, err
	}
	if _, err := s.db.Exec(`UPDATE servers SET last_online_at=? WHERE id=?`, time.Now().Unix(), id); err != nil {
		return false, err
	}
	return last == 0, nil
}

// SaveLastIP 来源变化可能是同一密钥换机，旧机自测地址不能跨来源沿用。
func (s *Store) SaveLastIP(id uint64, ip string) error {
	_, err := s.db.Exec(`UPDATE servers SET last_ip=?1,last_ipv4='',last_ipv6=''
		WHERE id=?2 AND last_ip<>?1`, ip, id)
	return err
}

// SaveHostIPs 同一来源下，若某个已知地址明确变化，另一侧也不能沿用旧值。
// 否则保留暂时未测出的地址，供离线时查看。
func (s *Store) SaveHostIPs(id uint64, ipv4, ipv6 string) error {
	_, err := s.db.Exec(
		`UPDATE servers SET
			last_ipv4 = CASE WHEN ?1<>'' THEN ?1
				WHEN ?2<>'' AND last_ipv6<>'' AND last_ipv6<>?2 THEN '' ELSE last_ipv4 END,
			last_ipv6 = CASE WHEN ?2<>'' THEN ?2
				WHEN ?1<>'' AND last_ipv4<>'' AND last_ipv4<>?1 THEN '' ELSE last_ipv6 END
		WHERE id=?3`,
		ipv4, ipv6, id,
	)
	return err
}

// genSecret 生成随机 secret。
func genSecret() string {
	b := make([]byte, 20)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// CreateServer 新增一台服务器，自动生成 secret。
func (s *Store) CreateServer(name, note string) (*Server, error) {
	return s.CreateServerInGroup(name, note, "")
}

// CreateServerInGroup 在创建时一并保存分组，避免先创建再更新导致部分写入。
func (s *Store) CreateServerInGroup(name, note, group string) (*Server, error) {
	srv := &Server{
		Name:      name,
		Secret:    genSecret(),
		Note:      note,
		Group:     strings.TrimSpace(group),
		Tags:      []string{},
		ResetDay:  1,
		CreatedAt: time.Now().Unix(),
	}
	res, err := s.db.Exec(
		`INSERT INTO servers(name, secret, note, grp, created_at) VALUES(?,?,?,?,?)`,
		srv.Name, srv.Secret, srv.Note, srv.Group, srv.CreatedAt,
	)
	if err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()
	srv.ID = uint64(id)
	return srv, nil
}

// MoveServersToGroup 按服务器 ID 或整个来源分组移动，只更新 grp。目标留空表示移至未分组。
func (s *Store) MoveServersToGroup(ids []uint64, source, target string) (int64, error) {
	source, target = strings.TrimSpace(source), strings.TrimSpace(target)
	if (len(ids) == 0) == (source == "") {
		return 0, errors.New("请指定服务器列表或来源分组，二者只能选一个")
	}
	selector, arg := "grp=?", source
	if len(ids) > 0 {
		// 只绑定一个数组参数，不受大批量选择时 SQL 占位符数量的限制。
		data, err := json.Marshal(ids)
		if err != nil {
			return 0, err
		}
		selector, arg = "id IN (SELECT value FROM json_each(?))", string(data)
	}

	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var count int
	if err := tx.QueryRow("SELECT COUNT(*) FROM servers WHERE "+selector, arg).Scan(&count); err != nil {
		return 0, err
	}
	if count == 0 || (len(ids) > 0 && count != len(ids)) {
		return 0, ErrNotFound
	}
	res, err := tx.Exec("UPDATE servers SET grp=? WHERE grp<>? AND "+selector, target, target, arg)
	if err != nil {
		return 0, err
	}
	updated, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return updated, nil
}

// ListServers 返回所有服务器（按 sort_order, id）。
func (s *Store) ListServers() ([]Server, error) {
	now := time.Now()
	day, prev, cur := periodArgs(now)
	rows, err := s.db.Query(`SELECT id,name,secret,sort_order,hidden,note,expires_at,tags,grp,last_ip,last_ipv4,last_ipv6,reset_day,created_at,
		COALESCE(t.in_bytes,0), COALESCE(t.out_bytes,0)
		FROM servers LEFT JOIN traffic_monthly t ON t.server_id=servers.id AND t.year_month=`+currentPeriodSQL+`
		ORDER BY sort_order, id`, day, prev, cur)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Server{}
	for rows.Next() {
		var srv Server
		var hidden int
		var tags string
		if err := rows.Scan(&srv.ID, &srv.Name, &srv.Secret, &srv.SortOrder, &hidden, &srv.Note, &srv.ExpiresAt, &tags, &srv.Group, &srv.LastIP, &srv.LastIPv4, &srv.LastIPv6, &srv.ResetDay, &srv.CreatedAt, &srv.TrafficIn, &srv.TrafficOut); err != nil {
			return nil, err
		}
		srv.TrafficPeriod = TrafficPeriodKey(now, srv.ResetDay)
		srv.Hidden = hidden == 1
		srv.Tags = splitTags(tags)
		out = append(out, srv)
	}
	return out, rows.Err()
}

// UpdateServer 更新名称、备注、排序、隐藏、到期时间、标签、分组、流量重置日。
func (s *Store) UpdateServer(id uint64, name, note string, sortOrder int, hidden bool, expiresAt int64, tags []string, group string, resetDay int) error {
	h := 0
	if hidden {
		h = 1
	}
	res, err := s.db.Exec(
		`UPDATE servers SET name=?, note=?, sort_order=?, hidden=?, expires_at=?, tags=?, grp=?, reset_day=? WHERE id=?`,
		name, note, sortOrder, h, expiresAt, joinTags(tags), strings.TrimSpace(group), ClampResetDay(resetDay), id,
	)
	if err != nil {
		return err
	}
	return affected(res)
}

// DeleteServer 删除服务器及其历史数据，同一事务内停用关联监控并移除计划任务目标。
func (s *Store) DeleteServer(id uint64) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, q := range []string{
		`UPDATE monitors SET enabled=0,revision=revision+1 WHERE server_id=? AND enabled=1`,
		`DELETE FROM servers WHERE id=?`,
		`DELETE FROM metrics_minute WHERE server_id=?`,
		`DELETE FROM metrics_hour WHERE server_id=?`,
		`DELETE FROM traffic_monthly WHERE server_id=?`,
	} {
		if _, err := tx.Exec(q, id); err != nil {
			return err
		}
	}
	if err := removeCronTarget(tx, id); err != nil {
		return err
	}
	return tx.Commit()
}

// 计划任务目标以逗号分隔。按 ID 逐个匹配，不能把 1 误删成 10 的一部分。
func removeCronTarget(tx *sql.Tx, id uint64) error {
	rows, err := tx.Query(`SELECT id,server_ids FROM cron_tasks WHERE server_ids<>''`)
	if err != nil {
		return err
	}
	defer rows.Close()
	changes := make(map[uint64]string)
	for rows.Next() {
		var taskID uint64
		var ids string
		if err := rows.Scan(&taskID, &ids); err != nil {
			return err
		}
		var keep []string
		removed := false
		for part := range strings.SplitSeq(strings.ReplaceAll(ids, "，", ","), ",") {
			part = strings.TrimSpace(part)
			target, err := strconv.ParseUint(part, 10, 64)
			if err == nil && target == id {
				removed = true
			} else if part != "" {
				keep = append(keep, part)
			}
		}
		if removed {
			changes[taskID] = strings.Join(keep, ",")
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for taskID, ids := range changes {
		if _, err := tx.Exec(`UPDATE cron_tasks SET server_ids=?1,enabled=CASE WHEN ?1='' THEN 0 ELSE enabled END WHERE id=?2`, ids, taskID); err != nil {
			return err
		}
	}
	return nil
}

// AuthBySecret 通过 secret 查服务器 id 与名称，用于 Agent 认证。
func (s *Store) AuthBySecret(secret string) (uint64, string, bool) {
	var id uint64
	var name string
	err := s.db.QueryRow(`SELECT id,name FROM servers WHERE secret=?`, secret).Scan(&id, &name)
	if err != nil {
		return 0, "", false
	}
	return id, name, true
}

// SecretOf 返回指定服务器的 secret（用于命令签名）。
func (s *Store) SecretOf(id uint64) (string, error) {
	var secret string
	err := s.db.QueryRow(`SELECT secret FROM servers WHERE id=?`, id).Scan(&secret)
	if err == sql.ErrNoRows {
		return "", ErrNotFound
	}
	return secret, err
}

// affected 把 0 行影响转成 ErrNotFound。
func affected(res sql.Result) error {
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}
