package agent

import (
	"context"
	"net"
	"os/exec"
	"runtime"
	"testing"
	"time"

	"probe/internal/protocol"
)

func TestCommandOutputBoundedWhileRunning(t *testing.T) {
	var out commandOutput
	block := make([]byte, 32*1024)
	for range 1024 {
		n, err := out.Write(block)
		if err != nil || n != len(block) {
			t.Fatalf("write reported %d bytes, %v", n, err)
		}
	}
	if out.buf.Len() != maxOutputBytes || !out.truncated {
		t.Fatalf("retained %d bytes, truncated=%v", out.buf.Len(), out.truncated)
	}
}

func TestCommandCancellationStopsShellChildren(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a Unix shell")
	}
	for _, name := range []string{"sh", "sleep"} {
		if _, err := exec.LookPath(name); err != nil {
			t.Skip(err)
		}
	}
	// 只有 shell 被杀时，sleep 会一直持有管道，直到退出或触发 WaitDelay。
	task := protocol.TaskDispatch{
		Type: protocol.TaskExecCommand, Target: "sleep 4 & wait", SignTs: time.Now().Unix(),
	}
	task.Sign = protocol.SignExec("test", task.TaskID, task.Target, task.Nonce, task.SignTs)
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	result := NewExecutor("test", false).Run(ctx, task)
	if result.Success || ctx.Err() == nil || time.Since(start) >= time.Second {
		t.Fatalf("cancelled shell returned %+v after %s", result, time.Since(start))
	}
}

func TestTCPProbeHonoursCancelledSession(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	res := NewExecutor("", false).Run(ctx, protocol.TaskDispatch{Type: protocol.TaskTCPing, Target: l.Addr().String()})
	if res.Success || res.Error == "" {
		t.Fatalf("unexpected TCP result: %+v", res)
	}
}
