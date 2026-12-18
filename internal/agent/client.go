package agent

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"log"
	"math"
	"net"
	"net/url"
	"strings"
	"sync"
	"time"

	"probe/internal/protocol"

	"github.com/gorilla/websocket"
)

// Version 是 Agent 版本号，由 cmd/agent 在启动时用构建注入的版本覆盖。
var Version = "dev"

// Config 是 Agent 运行配置。
type Config struct {
	Server          string // 面板 WS 地址，例如 ws://127.0.0.1:8008/api/agent
	Secret          string
	ReportPeriod    int  // 上报间隔（秒），面板可在认证时覆盖
	DisableCommand  bool // 禁用远程执行
	DisableUpgrade  bool
	UpgradeKey      ed25519.PublicKey
	AllowInsecureWS bool
}

// Client 是 Agent 主体，管理连接生命周期。
type Client struct {
	cfg       Config
	collector *Collector
	executor  *Executor
	taskSlots chan struct{} // 重连期间也限制正在执行的任务总数
}

// 每次重连使用独立的写锁和连接。上一轮尚未退出的任务不能向新连接写入。
type clientSession struct {
	taskSession string
	*Client
	mu   sync.Mutex
	conn *websocket.Conn
}

const maxMessageBytes = 2 << 20 // 与面板的 WebSocket 消息上限一致。
const maxConcurrentTasks = 32

// ValidateServerURL 在发送认证密钥前检查协议。仅本机调试默认允许明文连接。
func ValidateServerURL(server string, allowInsecure bool) error {
	u, err := url.Parse(server)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" ||
		(u.Scheme != "ws" && u.Scheme != "wss") {
		return errors.New("invalid panel WebSocket URL")
	}
	return nil
}

// InsecureServerURL 判断是否为跨机明文连接。明文不阻止 Agent 启动，
// 否则按 ws:// 装机的老节点升级后会直接掉线，只在日志中提示风险。
func InsecureServerURL(server string) bool {
	u, err := url.Parse(server)
	if err != nil || u.Scheme != "ws" {
		return false
	}
	return !strings.EqualFold(u.Hostname(), "localhost") && !net.ParseIP(u.Hostname()).IsLoopback()
}

// NewClient 创建 Agent 客户端。
func NewClient(cfg Config) *Client {
	if cfg.ReportPeriod <= 0 {
		cfg.ReportPeriod = 2
	}
	executor := NewExecutor(cfg.Secret, cfg.DisableCommand)
	if !cfg.DisableUpgrade {
		executor.upgradeKey = append(ed25519.PublicKey(nil), cfg.UpgradeKey...)
	}
	return &Client{
		cfg:       cfg,
		collector: NewCollector(),
		executor:  executor,
		taskSlots: make(chan struct{}, maxConcurrentTasks),
	}
}

// Run 启动 Agent，断线后自动重连，直到 ctx 取消。
func (c *Client) Run(ctx context.Context) {
	backoff := time.Second
	for {
		if ctx.Err() != nil {
			return
		}
		start := time.Now()
		err := c.connectOnce(ctx)
		if time.Since(start) >= time.Minute {
			backoff = time.Second
		}
		if err != nil {
			log.Printf("connection closed: %v; retry in %s", err, backoff)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(2*backoff, 30*time.Second)
	}
}

// connectOnce 建立一次连接，完成认证与收发循环。
func (c *Client) connectOnce(ctx context.Context) error {
	if err := ValidateServerURL(c.cfg.Server, c.cfg.AllowInsecureWS); err != nil {
		return err
	}
	conn, _, err := websocket.DefaultDialer.DialContext(ctx, c.cfg.Server, nil)
	if err != nil {
		return err
	}
	defer conn.Close()
	conn.SetReadLimit(maxMessageBytes)
	s := &clientSession{Client: c, conn: conn, taskSession: rand.Text()}

	// ReadMessage 不感知 ctx，收到退出信号时主动关连接让它立即返回，
	// 否则 systemctl stop 会一直等到超时被 SIGKILL。
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()

	// 认证。
	auth := protocol.AuthRequest{TaskSession: s.taskSession, Secret: c.cfg.Secret, AgentVersion: Version}
	if err := s.send(protocol.TypeAuth, "", auth); err != nil {
		return err
	}

	// 面板只在认证时保证回复，避免握手后一直卡在认证阶段。
	_ = conn.SetReadDeadline(time.Now().Add(15 * time.Second))
	_, data, err := conn.ReadMessage()
	if err != nil {
		return err
	}
	_ = conn.SetReadDeadline(time.Time{})
	var msg protocol.Message
	if err := unmarshal(data, &msg); err != nil {
		return err
	}
	if msg.Type != protocol.TypeAuthResult {
		return errUnexpected
	}
	var ar protocol.AuthResult
	if err := msg.Decode(&ar); err != nil {
		return err
	}
	if !ar.OK {
		log.Printf("auth rejected: %s", ar.Message)
		return errAuthRejected
	}
	period := c.cfg.ReportPeriod
	if ar.ReportPeriod > 0 {
		period = ar.ReportPeriod
	}
	if int64(period) > int64(math.MaxInt64/time.Second) {
		return errUnexpected
	}
	log.Printf("authenticated, server_id=%d, report every %ds", ar.ServerID, period)

	// 上报主机静态信息。
	if err := s.send(protocol.TypeHostInfo, "", c.collector.HostInfo()); err != nil {
		return err
	}

	loopCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer conn.Close() // 上报出错时唤醒阻塞的读循环，触发重连。
		s.reportLoop(loopCtx, time.Duration(period)*time.Second)
	}()
	defer func() {
		cancel()
		conn.Close()
		<-done // 下一次连接复用采集器前，保证本轮采集已经结束。
	}()

	// 读循环：处理下发任务与心跳。
	for {
		_, data, err := conn.ReadMessage()
		if err != nil {
			return err
		}
		var m protocol.Message
		if err := unmarshal(data, &m); err != nil {
			continue
		}
		s.handle(loopCtx, &m)
	}
}

// reportLoop 周期性采集并上报指标，同时发送心跳。
func (c *clientSession) reportLoop(ctx context.Context, period time.Duration) {
	ticker := time.NewTicker(period)
	defer ticker.Stop()
	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m := c.collector.Metrics(ctx)
			if err := c.send(protocol.TypeMetrics, "", m); err != nil {
				return
			}
		case <-heartbeat.C:
			if err := c.send(protocol.TypeHeartbeat, "", struct{}{}); err != nil {
				return
			}
		}
	}
}

// handle 处理面板下发的消息。
func (c *clientSession) handle(ctx context.Context, m *protocol.Message) {
	switch m.Type {
	case protocol.TypeHeartbeat:
		// 忽略，仅保活。
	case protocol.TypeTaskDispatch:
		var task protocol.TaskDispatch
		if err := m.Decode(&task); err != nil {
			return
		}
		select {
		case c.taskSlots <- struct{}{}:
		default:
			res := protocol.TaskResult{Type: task.Type, TaskID: task.TaskID, Error: "agent task limit reached"}
			_ = c.send(protocol.TypeTaskResult, task.TaskID, res)
			return
		}
		go func() {
			defer func() { <-c.taskSlots }()
			res := c.runTask(ctx, task)
			if ctx.Err() == nil {
				_ = c.send(protocol.TypeTaskResult, task.TaskID, res)
			}
		}()
	}
}

// 即使进程重启导致内存去重表被清空，前一条连接的签名也无法沿用。
func (c *clientSession) runTask(ctx context.Context, task protocol.TaskDispatch) protocol.TaskResult {
	if (task.Type == protocol.TaskExecCommand || task.Type == protocol.TaskUpgrade) && (c.taskSession == "" || task.TaskSession != c.taskSession) {
		return protocol.TaskResult{TaskID: task.TaskID, Type: task.Type, Error: "task session mismatch"}
	}
	return c.executor.Run(ctx, task)
}

// send 发送一条消息（加锁保证并发写安全）。
func (c *clientSession) send(t protocol.MessageType, id string, payload any) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	data, err := marshalMessage(t, id, payload)
	if err != nil {
		return err
	}
	_ = c.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	return c.conn.WriteMessage(websocket.TextMessage, data)
}

func marshalMessage(t protocol.MessageType, id string, payload any) ([]byte, error) {
	msg, err := protocol.NewMessage(t, id, time.Now().Unix(), payload)
	if err != nil {
		return nil, err
	}
	// JSON 中单字节可转义为 6 字节。只在实际超限时缩短命令或 ping 输出，
	// 给消息信封和错误信息留出空间，避免面板因收到超大帧而断开连接。
	if result, ok := payload.(protocol.TaskResult); ok && len(msg.Payload) > maxMessageBytes-1024 {
		const safeBytes = (maxMessageBytes - 1024) / 12 // Output 和 Error 各留一半。
		if len(result.Output) > safeBytes {
			result.Output = result.Output[:safeBytes] + truncationNotice
		}
		if len(result.Error) > safeBytes {
			result.Error = result.Error[:safeBytes] + truncationNotice
		}
		msg, err = protocol.NewMessage(t, id, msg.Ts, result)
		if err != nil {
			return nil, err
		}
	}
	return marshal(msg)
}
