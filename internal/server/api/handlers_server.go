package api

import (
	"fmt"
	"math"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"probe/internal/server/hub"
	"probe/internal/server/store"
)

// adminIPs 在线时只展示本次连接的地址，避免换机后拼接出旧机器的另一协议族地址。
// 未收到自测信息（含旧 Agent）时按来源地址补充，离线后才使用持久化记录。
func adminIPs(s store.Server, st hub.State) (v4, v6 string) {
	src := st.IP
	if !st.Online {
		v4, v6, src = s.LastIPv4, s.LastIPv6, s.LastIP
	} else if st.Host != nil {
		v4, v6 = st.Host.IPv4, st.Host.IPv6
	}
	if ip := net.ParseIP(src); ip != nil {
		if ip.To4() != nil && v4 == "" {
			v4 = src
		} else if ip.To4() == nil && v6 == "" {
			v6 = src
		}
	}
	return v4, v6
}

// publicHost 是对公开状态页暴露的主机信息子集。
// 刻意不包含 hostname、内核版本、系统小版本、虚拟化等敏感/无用细节。
type publicHost struct {
	Platform  string   `json:"platform"`
	Arch      string   `json:"arch"`
	CPU       []string `json:"cpu,omitempty"`
	MemTotal  uint64   `json:"mem_total"`
	DiskTotal uint64   `json:"disk_total"`
}

// publicMetrics 是对公开状态页暴露的实时指标子集。
type publicMetrics struct {
	CPU          float64 `json:"cpu"`
	MemUsed      uint64  `json:"mem_used"`
	DiskUsed     uint64  `json:"disk_used"`
	NetInSpeed   uint64  `json:"net_in_speed"`
	NetOutSpeed  uint64  `json:"net_out_speed"`
	Load1        float64 `json:"load1"`
	Uptime       uint64  `json:"uptime"`
	ProcessCount uint64  `json:"process_count"`
	TCPConnCount *uint64 `json:"tcp_conn_count"`
	UDPConnCount *uint64 `json:"udp_conn_count"`
}

// publicServer 是状态页展示用的精简结构（不含 secret / note 等管理字段）。
type publicServer struct {
	ID         uint64         `json:"id"`
	Name       string         `json:"name"`
	Online     bool           `json:"online"`
	LastSeen   int64          `json:"last_seen"`
	Tags       []string       `json:"tags"`
	Group      string         `json:"group"`
	Host       *publicHost    `json:"host,omitempty"`
	Metrics    *publicMetrics `json:"metrics,omitempty"`
	TrafficIn  uint64         `json:"traffic_in"`  // 当月入站累计字节
	TrafficOut uint64         `json:"traffic_out"` // 当月出站累计字节
}

// publicServers 构建公开状态数据（合并 DB 登记与 Hub 实时态，过滤隐藏项）。
// REST 接口与浏览器 WebSocket 推送共用，保证两条通道暴露的字段一致。
func (a *API) publicServers() ([]publicServer, error) {
	servers, err := a.deps.Store.ListServers()
	if err != nil {
		return nil, err
	}
	out := make([]publicServer, 0, len(servers))
	for _, srv := range servers {
		if srv.Hidden {
			continue
		}
		row := publicServer{
			ID: srv.ID, Name: srv.Name, Tags: srv.Tags, Group: srv.Group,
			TrafficIn: srv.TrafficIn, TrafficOut: srv.TrafficOut,
		}
		st, ok := a.deps.Hub.StateOf(srv.ID)
		if ok {
			row.Online = st.Online
			row.LastSeen = st.LastSeen.Unix()
		}
		if m := st.Metrics; m != nil {
			row.Metrics = &publicMetrics{
				CPU:          m.CPU,
				MemUsed:      m.MemUsed,
				DiskUsed:     m.DiskUsed,
				NetInSpeed:   m.NetInSpeed,
				NetOutSpeed:  m.NetOutSpeed,
				Load1:        m.Load1,
				Uptime:       m.Uptime,
				ProcessCount: m.ProcessCount,
			}
			if !m.TCPUnavailable {
				row.Metrics.TCPConnCount = &m.TCPConnCount
			}
			if !m.UDPUnavailable {
				row.Metrics.UDPConnCount = &m.UDPConnCount
			}
		}
		if h := st.Host; h != nil {
			row.Host = &publicHost{
				Platform:  h.Platform,
				Arch:      h.Arch,
				CPU:       h.CPU,
				MemTotal:  h.MemTotal,
				DiskTotal: h.DiskTotal,
			}
		}
		out = append(out, row)
	}
	return out, nil
}

// handlePublicServers 返回状态页数据。
func (a *API) handlePublicServers(w http.ResponseWriter, r *http.Request) {
	if !a.requireStatusAccess(w, r) {
		return
	}
	out, err := a.publicServers()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "操作失败，请检查面板存储或配置")
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// handleHistory 返回单台服务器历史指标：/api/public/history?server_id=1&hours=6
func (a *API) handleHistory(w http.ResponseWriter, r *http.Request) {
	if !a.requireStatusAccess(w, r) {
		return
	}
	id, err := strconv.ParseUint(r.URL.Query().Get("server_id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid server_id")
		return
	}
	hours, _ := strconv.Atoi(r.URL.Query().Get("hours"))
	if hours > 365*24 {
		hours = 365 * 24
	}
	if hours <= 0 {
		hours = 1
	}
	to := time.Now().Unix()
	from := to - int64(hours)*3600
	points, err := a.deps.Store.History(id, from, to)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "操作失败，请检查面板存储或配置")
		return
	}
	writeJSON(w, http.StatusOK, points)
}

// registerServerRoutes 装配服务器管理接口（均需登录）。
func (a *API) registerServerRoutes(mux *http.ServeMux) {
	mux.Handle("/api/admin/servers", a.auth(http.HandlerFunc(a.handleServers)))
	mux.Handle("/api/admin/servers/group", a.auth(http.HandlerFunc(a.handleServerGroup)))
	mux.Handle("/api/admin/servers/", a.auth(http.HandlerFunc(a.handleServerItem)))
	mux.Handle("/api/admin/agent-latest", a.auth(http.HandlerFunc(a.handleAgentLatest)))
}

// handleServers 处理 /api/admin/servers 的 GET(列表) 与 POST(新增)。
func (a *API) handleServers(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		servers, err := a.deps.Store.ListServers()
		if err != nil {
			writeError(w, http.StatusInternalServerError, "操作失败，请检查面板存储或配置")
			return
		}
		// 附带在线状态、Agent 版本与来源 IP。
		type row struct {
			ID            uint64   `json:"id"`
			Name          string   `json:"name"`
			SecretHint    string   `json:"secret_hint"`
			Note          string   `json:"note"`
			SortOrder     int      `json:"sort_order"`
			Hidden        bool     `json:"hidden"`
			Online        bool     `json:"online"`
			AgentVersion  string   `json:"agent_version"`
			IPv4          string   `json:"ipv4"`
			IPv6          string   `json:"ipv6"`
			ExpiresAt     int64    `json:"expires_at"`
			Tags          []string `json:"tags"`
			Group         string   `json:"group"`
			ResetDay      int      `json:"reset_day"`
			CreatedAt     int64    `json:"created_at"`
			TrafficPeriod string   `json:"traffic_period"`
			TrafficIn     uint64   `json:"traffic_in"`
			TrafficOut    uint64   `json:"traffic_out"`
		}
		out := make([]row, 0, len(servers))
		for _, s := range servers {
			st, _ := a.deps.Hub.StateOf(s.ID)
			v4, v6 := adminIPs(s, st)
			out = append(out, row{
				ID: s.ID, Name: s.Name, SecretHint: "…" + s.Secret[max(0, len(s.Secret)-4):], Note: s.Note, SortOrder: s.SortOrder, Hidden: s.Hidden,
				Online: st.Online, AgentVersion: st.AgentVersion, IPv4: v4, IPv6: v6,
				ExpiresAt: s.ExpiresAt, Tags: s.Tags, Group: s.Group, ResetDay: s.ResetDay, CreatedAt: s.CreatedAt,
				TrafficPeriod: s.TrafficPeriod, TrafficIn: s.TrafficIn, TrafficOut: s.TrafficOut,
			})
		}
		writeJSON(w, http.StatusOK, out)
	case http.MethodPost:
		var body struct {
			Name  string `json:"name"`
			Note  string `json:"note"`
			Group string `json:"group"`
		}
		if err := readJSON(r, &body); err != nil || strings.TrimSpace(body.Name) == "" {
			writeError(w, http.StatusBadRequest, "name required")
			return
		}
		srv, err := a.deps.Store.CreateServerInGroup(body.Name, body.Note, body.Group)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "操作失败，请检查面板存储或配置")
			return
		}
		srv.Secret = ""
		writeJSON(w, http.StatusOK, srv)
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// handleServerGroup 按勾选的服务器批量移动，或对一个完整分组改名、合并、解散。
func (a *API) handleServerGroup(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var body struct {
		ServerIDs   []uint64 `json:"server_ids"`
		SourceGroup *string  `json:"source_group"`
		Group       *string  `json:"group"` // 必须显式传空串才能移至未分组
	}
	if err := readJSON(r, &body); err != nil || body.Group == nil {
		writeError(w, http.StatusBadRequest, "请提供有效的分组请求和目标分组")
		return
	}
	var source string
	if body.SourceGroup != nil {
		source = strings.TrimSpace(*body.SourceGroup)
		if body.ServerIDs != nil || source == "" {
			writeError(w, http.StatusBadRequest, "整组操作需指定非空来源分组，不能同时指定服务器")
			return
		}
	} else {
		if len(body.ServerIDs) == 0 {
			writeError(w, http.StatusBadRequest, "请至少选择一台服务器")
			return
		}
		seen := make(map[uint64]bool, len(body.ServerIDs))
		for _, id := range body.ServerIDs {
			if id == 0 || id > math.MaxInt64 || seen[id] {
				writeError(w, http.StatusBadRequest, "服务器 ID 无效或重复")
				return
			}
			seen[id] = true
		}
	}
	updated, err := a.deps.Store.MoveServersToGroup(body.ServerIDs, source, *body.Group)
	if err == store.ErrNotFound {
		writeError(w, http.StatusConflict, "服务器或来源分组已不存在，请刷新后重试")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "分组更新失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]int64{"updated": updated})
}

// handleServerItem 处理 /api/admin/servers/{id} 的 PUT(更新) 与 DELETE，
// 以及 /api/admin/servers/{id}/upgrade 的 POST(Agent 自升级)。
func (a *API) handleServerItem(w http.ResponseWriter, r *http.Request) {
	idStr := strings.TrimPrefix(r.URL.Path, "/api/admin/servers/")
	if id, action, ok := strings.Cut(idStr, "/"); ok && (action == "secret" || action == "rotate-secret" || action == "install-ticket") {
		a.handleAgentCredential(w, r, id, action)
		return
	}
	if rest, found := strings.CutSuffix(idStr, "/traffic"); found {
		a.handleTrafficCorrection(w, r, rest)
		return
	}
	if rest, found := strings.CutSuffix(idStr, "/upgrade"); found {
		id, err := strconv.ParseUint(rest, 10, 64)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid id")
			return
		}
		a.handleAgentUpgrade(w, r, id)
		return
	}
	id, err := strconv.ParseUint(idStr, 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid id")
		return
	}
	switch r.Method {
	case http.MethodPut:
		var body struct {
			Name      string   `json:"name"`
			Note      string   `json:"note"`
			SortOrder int      `json:"sort_order"`
			Hidden    bool     `json:"hidden"`
			ExpiresAt int64    `json:"expires_at"`
			Tags      []string `json:"tags"`
			Group     string   `json:"group"`
			ResetDay  int      `json:"reset_day"`
		}
		if err := readJSON(r, &body); err != nil {
			writeError(w, http.StatusBadRequest, "bad request")
			return
		}
		if err := a.deps.Store.UpdateServer(id, body.Name, body.Note, body.SortOrder, body.Hidden, body.ExpiresAt, body.Tags, body.Group, body.ResetDay); err != nil {
			writeError(w, http.StatusInternalServerError, "操作失败，请检查面板存储或配置")
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	case http.MethodDelete:
		if err := a.deps.Store.DeleteServer(id); err != nil {
			writeError(w, http.StatusInternalServerError, "操作失败，请检查面板存储或配置")
			return
		}
		a.enrollment.forget(id)
		a.deps.Hub.ForgetServer(id)
		a.reloadCron()
		if a.deps.OnServerDeleted != nil {
			a.deps.OnServerDeleted(id)
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// handleTrafficCorrection 修正当前账期的累计量，必须明确提交两个方向，避免空请求误清零。
func (a *API) handleTrafficCorrection(w http.ResponseWriter, r *http.Request, idStr string) {
	if r.Method != http.MethodPut {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	id, err := strconv.ParseUint(idStr, 10, 63)
	var body struct {
		Period   string  `json:"traffic_period"`
		ResetDay int     `json:"reset_day"`
		In       *uint64 `json:"traffic_in"`
		Out      *uint64 `json:"traffic_out"`
	}
	if err != nil || id == 0 || readJSON(r, &body) != nil || body.Period == "" ||
		body.ResetDay < 1 || body.ResetDay > 28 || body.In == nil || body.Out == nil ||
		*body.In > 1<<53-1 || *body.Out > 1<<53-1 {
		writeError(w, http.StatusBadRequest, "请填写有效的账期和双向流量")
		return
	}
	if err := a.deps.Store.CorrectTraffic(id, body.Period, body.ResetDay, *body.In, *body.Out); err != nil {
		if err == store.ErrPeriodChanged {
			writeError(w, http.StatusConflict, err.Error())
		} else {
			writeError(w, http.StatusInternalServerError, "流量校正失败")
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleAgentUpgrade 向指定服务器下发 Agent 自升级任务。
// 下载地址根据设置中的 GitHub 仓库与该机上报的 os/arch 自动拼出（latest release）。
func (a *API) handleAgentUpgrade(w http.ResponseWriter, r *http.Request, id uint64) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	repo := a.deps.Store.GetSetting(settingRepo, "")
	if !validRepo.MatchString(repo) {
		writeError(w, http.StatusBadRequest, "请先在设置页配置 GitHub 仓库（owner/name）")
		return
	}
	if _, busy := a.upgrades.LoadOrStore(id, true); busy {
		writeError(w, 409, "该服务器已在升级中")
		return
	}
	defer a.upgrades.Delete(id)
	st, ok := a.deps.Hub.StateOf(id)
	if !ok || !st.Online {
		writeError(w, http.StatusConflict, "服务器不在线，无法升级")
		return
	}
	if st.Host == nil {
		writeError(w, http.StatusConflict, "尚未收到该服务器的主机信息，请稍后重试")
		return
	}
	if latest := a.latestAgentVersion(); latest != "" && st.AgentVersion == latest {
		writeError(w, http.StatusConflict, "Agent 已是最新版本 "+latest+"，无需升级")
		return
	}
	bin := fmt.Sprintf("probe-agent-%s-%s", st.Host.OS, st.Host.Arch)
	if st.Host.OS == "windows" {
		bin += ".exe"
	}
	url := fmt.Sprintf("https://github.com/%s/releases/latest/download/%s", repo, bin)

	srvName := st.Name
	a.notifyTG("Agent 升级提醒",
		"面板向服务器「"+srvName+"」下发了 Agent 升级任务。\n时间："+time.Now().Format("2006-01-02 15:04:05")+
			"\n来源 IP："+clientIP(r))

	output, err := a.deps.Dispatcher.Upgrade(id, url, 180)
	if err != nil {
		msg := err.Error()
		if output != "" {
			msg += "：" + output
		}
		writeError(w, http.StatusBadGateway, msg)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "output": output})
}
