// Package task 负责向 Agent 下发一次性任务（探测/命令）并把结果路由回调用方。
package task

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"math"
	"sync"
	"time"

	"probe/internal/protocol"
)

// Dispatcher 抽象“把任务送达某台 Agent”的能力（由 hub 实现）。
type Dispatcher interface {
	Dispatch(serverID uint64, task protocol.TaskDispatch) bool
}

// SecretFunc 返回某服务器的 secret（用于命令签名）。
type SecretFunc func(serverID uint64) (string, error)

type pendingTask struct {
	serverID uint64
	result   chan protocol.TaskResult
}

// Manager 管理待回报的任务。
type Manager struct {
	dispatcher Dispatcher
	secretOf   SecretFunc

	mu        sync.Mutex
	pending   map[string]pendingTask
	upgrading map[uint64]bool
}

// NewManager 创建任务管理器。
func NewManager(d Dispatcher, secretOf SecretFunc) *Manager {
	return &Manager{
		dispatcher: d,
		secretOf:   secretOf,
		pending:    make(map[string]pendingTask),
		upgrading:  make(map[uint64]bool),
	}
}

// OnResult 是注册到 hub 的任务结果回调。
func (m *Manager) OnResult(serverID uint64, res protocol.TaskResult) {
	m.mu.Lock()
	task, ok := m.pending[res.TaskID]
	if !ok || task.serverID != serverID {
		m.mu.Unlock()
		return
	}
	delete(m.pending, res.TaskID)
	m.mu.Unlock()
	task.result <- res // 每个任务只有一个发送者，且通道有一个缓冲位。
}

var (
	// ErrOffline 目标服务器不在线，无法下发。
	ErrOffline = errors.New("server offline")
	// ErrTimeout 等待结果超时。
	ErrTimeout = errors.New("task timeout")
)

func newTaskID() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Probe 下发一个探测任务（ping/tcping/http_get）并等待结果。
func (m *Manager) Probe(serverID uint64, typ protocol.TaskType, target string, timeout int) (protocol.TaskResult, error) {
	switch typ {
	case protocol.TaskPing, protocol.TaskTCPing, protocol.TaskHTTPGet:
	default:
		return protocol.TaskResult{}, errors.New("invalid probe type")
	}
	task := protocol.TaskDispatch{
		TaskID:  newTaskID(),
		Type:    typ,
		Target:  target,
		Timeout: timeout,
	}
	return m.dispatchAndWait(serverID, task, timeout)
}

// RunCommand 下发一条已签名的远程执行命令并等待输出。
func (m *Manager) RunCommand(serverID uint64, command string, timeout int) (string, error) {
	if timeout <= 0 {
		timeout = 60
	}
	return m.signedTask(serverID, protocol.TaskExecCommand, command, timeout)
}

// Upgrade 每个节点同时只接受一个升级请求。Agent 也会在本机执行互斥。
func (m *Manager) Upgrade(serverID uint64, url string, timeout int) (string, error) {
	m.mu.Lock()
	if m.upgrading[serverID] {
		m.mu.Unlock()
		return "", errors.New("agent upgrade already in progress")
	}
	m.upgrading[serverID] = true
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		delete(m.upgrading, serverID)
		m.mu.Unlock()
	}()
	if timeout <= 0 {
		timeout = 180
	}
	return m.signedTask(serverID, protocol.TaskUpgrade, url, timeout)
}

func (m *Manager) signedTask(serverID uint64, kind protocol.TaskType, target string, timeout int) (string, error) {
	secret, err := m.secretOf(serverID)
	if err != nil {
		return "", err
	}
	task := protocol.TaskDispatch{
		TaskID:  newTaskID(),
		Type:    kind,
		Target:  target,
		Timeout: timeout,
		Nonce:   newTaskID(),
		SignTs:  time.Now().Unix(),
	}
	// 旧版 Agent 只认 v1 签名。拒发会让存量节点连一键升级都用不了，
	// 因此按连接标识选择签名版本：有标识用 v2，没有则沿用旧格式。
	legacy := false
	if live, ok := m.dispatcher.(interface{ TaskSession(uint64) (string, bool) }); ok {
		session, online := live.TaskSession(serverID)
		if !online {
			return "", ErrOffline
		}
		task.TaskSession = session
		legacy = session == ""
	}
	if legacy {
		task.Sign = protocol.SignTaskLegacy(secret, task)
	} else {
		task.Sign = protocol.SignTask(secret, task)
	}
	if task.Sign == "" {
		return "", errors.New("cannot sign task")
	}
	res, err := m.dispatchAndWait(serverID, task, timeout)
	if err != nil {
		return "", err
	}
	if !res.Success {
		if res.Error == "" {
			return res.Output, errors.New("agent task failed")
		}
		return res.Output, errors.New(res.Error)
	}
	return res.Output, nil
}

// dispatchAndWait 送达任务并阻塞等待结果。
func (m *Manager) dispatchAndWait(serverID uint64, task protocol.TaskDispatch, timeout int) (protocol.TaskResult, error) {
	if int64(timeout) > int64(math.MaxInt64/time.Second)-10 {
		return protocol.TaskResult{}, errors.New("invalid task timeout")
	}
	ch := make(chan protocol.TaskResult, 1)
	m.mu.Lock()
	m.pending[task.TaskID] = pendingTask{serverID: serverID, result: ch}
	m.mu.Unlock()

	if !m.dispatcher.Dispatch(serverID, task) {
		m.mu.Lock()
		delete(m.pending, task.TaskID)
		m.mu.Unlock()
		return protocol.TaskResult{}, ErrOffline
	}

	wait := time.Duration(timeout)*time.Second + 10*time.Second
	select {
	case res := <-ch:
		return res, nil
	case <-time.After(wait):
		m.mu.Lock()
		delete(m.pending, task.TaskID)
		m.mu.Unlock()
		return protocol.TaskResult{}, ErrTimeout
	}
}
