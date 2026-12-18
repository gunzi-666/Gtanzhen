package task

import (
	"testing"

	"probe/internal/protocol"
)

type dispatchFunc func(uint64, protocol.TaskDispatch) bool

func (f dispatchFunc) Dispatch(id uint64, task protocol.TaskDispatch) bool { return f(id, task) }

func TestResultMustMatchServer(t *testing.T) {
	var m *Manager
	m = NewManager(dispatchFunc(func(id uint64, task protocol.TaskDispatch) bool {
		m.OnResult(id+1, protocol.TaskResult{TaskID: task.TaskID})
		m.OnResult(id, protocol.TaskResult{TaskID: task.TaskID, Success: true})
		m.OnResult(id, protocol.TaskResult{TaskID: task.TaskID})
		return true
	}), nil)
	res, err := m.Probe(1, protocol.TaskTCPing, "localhost:80", 1)
	if err != nil || !res.Success || len(m.pending) != 0 {
		t.Fatalf("result=%+v, pending=%d, err=%v", res, len(m.pending), err)
	}
}

func TestSignedDispatchAndSingleUpgrade(t *testing.T) {
	var m *Manager
	received := make(chan protocol.TaskDispatch, 2)
	m = NewManager(dispatchFunc(func(id uint64, task protocol.TaskDispatch) bool {
		received <- task
		if task.Type == protocol.TaskExecCommand {
			m.OnResult(id, protocol.TaskResult{TaskID: task.TaskID, Success: true})
		}
		return true
	}), func(id uint64) (string, error) { return "fixture", nil })
	if _, err := m.RunCommand(1, "test", 3); err != nil {
		t.Fatal(err)
	}
	cmd := <-received
	if !protocol.VerifyTask("fixture", cmd) || cmd.Type != protocol.TaskExecCommand || cmd.Timeout != 3 {
		t.Fatalf("unsigned command %+v", cmd)
	}
	const url = "https://example.invalid/agent"
	done := make(chan error, 1)
	go func() {
		_, err := m.Upgrade(1, url, 1)
		done <- err
	}()
	upgrade := <-received
	if !protocol.VerifyTask("fixture", upgrade) || upgrade.Type != protocol.TaskUpgrade || upgrade.Timeout != 1 {
		t.Fatalf("unsigned upgrade %+v", upgrade)
	}
	if _, err := m.Upgrade(1, url, 1); err == nil || len(received) != 0 {
		t.Fatal("duplicate upgrade dispatched")
	}
	m.OnResult(1, protocol.TaskResult{TaskID: upgrade.TaskID, Success: true})
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, err := m.Probe(1, protocol.TaskExecCommand, "test", 1); err == nil || len(received) != 0 {
		t.Fatal("accepted command as probe")
	}
}

type sessionDispatch struct {
	dispatchFunc
	session string
}

func (d sessionDispatch) TaskSession(id uint64) (string, bool) { return d.session, true }

func TestTaskIncludesAgentSession(t *testing.T) {
	var m *Manager
	d := sessionDispatch{session: "current", dispatchFunc: func(id uint64, task protocol.TaskDispatch) bool {
		if task.TaskSession != "current" || !protocol.VerifyTask("fixture", task) {
			t.Fatal("invalid connection signature")
		}
		m.OnResult(id, protocol.TaskResult{TaskID: task.TaskID, Success: true})
		return true
	}}
	secret := func(uint64) (string, error) { return "fixture", nil }
	m = NewManager(d, secret)
	if _, err := m.RunCommand(1, "fixture", 1); err != nil {
		t.Fatal(err)
	}
	// 旧连接没有标识，改用 v1 签名下发，存量节点仍可执行命令与升级。
	d.session = ""
	d.dispatchFunc = func(id uint64, task protocol.TaskDispatch) bool {
		if task.TaskSession != "" || task.Sign != protocol.SignTaskLegacy("fixture", task) {
			t.Fatal("expected legacy signature on legacy connection")
		}
		m.OnResult(id, protocol.TaskResult{TaskID: task.TaskID, Success: true})
		return true
	}
	m = NewManager(d, secret)
	if _, err := m.RunCommand(1, "fixture", 1); err != nil {
		t.Fatal(err)
	}
}
