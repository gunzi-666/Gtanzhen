package hub

import (
	"crypto/rand"
	"encoding/json"
	"log"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"probe/internal/protocol"

	"github.com/gorilla/websocket"
)

var upgrader = websocket.Upgrader{
	ReadBufferSize:  4096,
	WriteBufferSize: 4096,
	CheckOrigin:     func(r *http.Request) bool { return true },
}

// conn 封装一条 Agent 连接。
type conn struct {
	ws              *websocket.Conn
	serverID        uint64
	legacyCounterID string // 无采集器标识的旧 Agent 仅在同一连接内连续计数
	writeMu         sync.Mutex
}

// HandleWS 是 Agent 接入的 HTTP 处理器（挂在 /api/agent）。
func (h *Hub) HandleWS(w http.ResponseWriter, r *http.Request) {
	ws, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer ws.Close()

	// 第一条必须是认证。
	ws.SetReadLimit(8 << 10)
	ws.SetReadDeadline(time.Now().Add(15 * time.Second))
	_, data, err := ws.ReadMessage()
	if err != nil {
		return
	}
	var msg protocol.Message
	if err := json.Unmarshal(data, &msg); err != nil || msg.Type != protocol.TypeAuth {
		return
	}
	var auth protocol.AuthRequest
	if err := msg.Decode(&auth); err != nil {
		return
	}
	id, name, ok := h.auth(auth.Secret)
	result := protocol.AuthResult{OK: ok, ServerID: id, ReportPeriod: h.reportPeriod}
	c := &conn{ws: ws, serverID: id}
	if !ok {
		result.Message = "invalid secret"
	} else if !h.reserve(c) {
		// 原机器恢复后，两个 Agent 不能持续互踢、交替上报和执行任务。
		result.OK = false
		result.Message = "another agent is connected with this secret"
	} else {
		defer h.unregister(c)
	}
	if err := c.sendMsg(protocol.TypeAuthResult, "", result); err != nil || !result.OK {
		return
	}

	ip := agentIP(r)
	if !h.register(c, name, auth.AgentVersion, ip) {
		return
	}
	log.Printf("agent online: server_id=%d name=%s from %s", id, name, ip)

	ws.SetReadLimit(2 << 20) // 2MB 上限，防超大消息

	for {
		// Agent 每 15 秒发心跳，超时释放半开连接，允许换机接入。
		ws.SetReadDeadline(time.Now().Add(h.offlineAfter))
		_, data, err := ws.ReadMessage()
		if err != nil {
			return
		}
		var m protocol.Message
		if err := json.Unmarshal(data, &m); err != nil {
			continue
		}
		h.dispatch(c, &m)
	}
}

// agentIP 取 Agent 真实来源 IP：面板挂在反代后面时优先取转发头。
func agentIP(r *http.Request) string {
	if v := r.Header.Get("X-Forwarded-For"); v != "" {
		return strings.TrimSpace(strings.SplitN(v, ",", 2)[0])
	}
	if v := r.Header.Get("X-Real-IP"); v != "" {
		return v
	}
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return r.RemoteAddr
}

// reserve 在回复认证结果前占用名额，注册完成前不下发任务。
func (h *Hub) reserve(c *conn) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.conns[c.serverID] != nil {
		return false
	}
	h.conns[c.serverID] = c
	return true
}

func (h *Hub) register(c *conn, name, agentVersion, ip string) bool {
	h.mu.Lock()
	if h.conns[c.serverID] != c {
		h.mu.Unlock()
		return false
	}
	s, ok := h.states[c.serverID]
	if !ok {
		s = &State{ServerID: c.serverID}
		h.states[c.serverID] = s
	}
	// 两种情况触发上线回调：
	// 1. 发过离线告警的机器回连（恢复上线，与离线告警对称）；
	// 2. 内存中没有该机状态（fresh）——可能是新装 Agent 首次上线，
	//    也可能是面板重启后的回连，由上层查持久化记录区分。
	// 快速重连（升级/网络抖动，未发过离线告警）不触发，避免打扰。
	cameBack := ok && s.notifiedOffline
	s.Name = name
	s.AgentVersion = agentVersion
	s.IP = ip
	s.Online = true
	s.LastSeen = time.Now()
	s.Host, s.Metrics = nil, nil
	s.notifiedOffline = false
	if cameBack || !ok {
		h.fireOnline(c.serverID, !ok)
	}
	h.mu.Unlock()
	// 在连接的读循环中依次写来源和自测地址，避免异步更新反序或跨越下一次重连。
	if h.onConnect != nil {
		h.onConnect(c.serverID, ip)
	}
	return true
}

// unregister 注销连接（仅当仍是当前连接时才置离线）。
func (h *Hub) unregister(c *conn) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.conns[c.serverID] == c {
		delete(h.conns, c.serverID)
		if s, ok := h.states[c.serverID]; ok {
			s.Online = false
		}
	}
}

// dispatch 处理 Agent 上报的消息。
func (h *Hub) dispatch(c *conn, m *protocol.Message) {
	switch m.Type {
	case protocol.TypeHeartbeat:
		h.touch(c)
	case protocol.TypeHostInfo:
		var hi protocol.HostInfo
		if err := m.Decode(&hi); err == nil {
			h.setHost(c, &hi)
		}
	case protocol.TypeMetrics:
		var mt protocol.Metrics
		if err := m.Decode(&mt); err == nil {
			if mt.NetCounterID == "" && (mt.NetInTransfer != 0 || mt.NetOutTransfer != 0) {
				// 旧版没有采集器标识，跨连接无法判断是否换机。零读数可能来自采集失败。
				if c.legacyCounterID == "" {
					c.legacyCounterID = "legacy-" + rand.Text()
				}
				mt.NetCounterID = c.legacyCounterID
			}
			if h.setMetrics(c, &mt) && h.onMetrics != nil {
				h.onMetrics(c.serverID, mt)
			}
		}
	case protocol.TypeTaskResult:
		var res protocol.TaskResult
		if err := m.Decode(&res); err == nil && h.onTaskResult != nil {
			h.onTaskResult(c.serverID, res)
		}
	}
}

func (h *Hub) touch(c *conn) {
	id := c.serverID
	h.mu.Lock()
	defer h.mu.Unlock()
	if s, ok := h.states[id]; ok && h.conns[id] == c {
		if s.notifiedOffline {
			h.fireOnline(id, false)
		}
		s.Online = true
		s.LastSeen = time.Now()
		s.notifiedOffline = false
	}
}

func (h *Hub) setHost(c *conn, hi *protocol.HostInfo) {
	id := c.serverID
	h.mu.Lock()
	if s, ok := h.states[id]; ok && h.conns[id] == c {
		s.Host = hi
		s.LastSeen = time.Now()
	} else {
		h.mu.Unlock()
		return
	}
	h.mu.Unlock()
	if h.onHostIP != nil && (hi.IPv4 != "" || hi.IPv6 != "") {
		h.onHostIP(id, hi.IPv4, hi.IPv6)
	}
}

func (h *Hub) setMetrics(c *conn, m *protocol.Metrics) bool {
	id := c.serverID
	h.mu.Lock()
	defer h.mu.Unlock()
	if s, ok := h.states[id]; ok && h.conns[id] == c {
		if s.notifiedOffline {
			h.fireOnline(id, false)
		}
		s.Metrics = m
		s.Online = true
		s.LastSeen = time.Now()
		s.notifiedOffline = false
		return true
	}
	return false
}

// sendMsg 发送任意消息。
func (c *conn) sendMsg(t protocol.MessageType, id string, payload any) error {
	msg, err := protocol.NewMessage(t, id, time.Now().Unix(), payload)
	if err != nil {
		return err
	}
	data, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_ = c.ws.SetWriteDeadline(time.Now().Add(10 * time.Second))
	return c.ws.WriteMessage(websocket.TextMessage, data)
}

// sendTask 下发任务。
func (c *conn) sendTask(task protocol.TaskDispatch) error {
	return c.sendMsg(protocol.TypeTaskDispatch, task.TaskID, task)
}
