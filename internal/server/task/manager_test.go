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
