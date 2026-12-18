package agent

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"os/exec"
	"runtime"
	"sync/atomic"
	"time"

	"probe/internal/protocol"
)

// maxOutputBytes 限制远程执行命令回传的输出大小，防止打爆面板。
const maxOutputBytes = 1 << 20 // 1MB

const truncationNotice = "\n...[output truncated]"

// 超出上限的部分继续消费但不保存在内存中，避免命令因管道关闭提前退出。
type commandOutput struct {
	buf       bytes.Buffer
	truncated bool
}

func (o *commandOutput) Write(p []byte) (int, error) {
	n := len(p)
	if room := maxOutputBytes - o.buf.Len(); n > room {
		p = p[:room]
		o.truncated = true
	}
	o.buf.Write(p)
	return n, nil
}

func runCommand(cmd *exec.Cmd) (string, error) {
	var out commandOutput
	cmd.Stdout, cmd.Stderr = &out, &out
	// 父进程退出后，仍持有输出管道的后台进程不能一直阻塞 Wait。
	cmd.WaitDelay = time.Second
	err := cmd.Run()
	if out.truncated {
		out.buf.Truncate(maxOutputBytes - len(truncationNotice))
		out.buf.WriteString(truncationNotice)
	}
	return out.buf.String(), err
}

// Executor 执行面板下发的任务。
type Executor struct {
	secret         string // 用于校验 exec 命令签名
	disableCommand bool   // Agent 侧单方面禁用远程执行
	guard          taskGuard
	upgradeKey     ed25519.PublicKey
	upgrading      atomic.Bool
}

// NewExecutor 创建任务执行器。
func NewExecutor(secret string, disableCommand bool) *Executor {
	return &Executor{secret: secret, disableCommand: disableCommand}
}

// Run 执行一个任务并返回结果。
func (e *Executor) Run(ctx context.Context, task protocol.TaskDispatch) protocol.TaskResult {
	res := protocol.TaskResult{TaskID: task.TaskID, Type: task.Type}
	if task.Timeout < 0 || int64(task.Timeout) > int64(math.MaxInt64/time.Second)-10 {
		res.Error = "invalid task timeout"
		return res
	}
	timeout := time.Duration(task.Timeout) * time.Second
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	if task.Type == protocol.TaskExecCommand || task.Type == protocol.TaskUpgrade {
		if err := e.guard.accept(e.secret, task, time.Now()); err != nil {
			res.Error = err.Error()
			return res
		}
	} else if task.Sign != "" || task.Nonce != "" || task.SignTs != 0 {
		// 不能把签名任务重新解释为无需验签的普通探测。
		res.Error = "unexpected task signature"
		return res
	}

	switch task.Type {
	case protocol.TaskTCPing:
		e.tcping(ctx, &res, task.Target, timeout)
	case protocol.TaskHTTPGet:
		e.httpGet(ctx, &res, task.Target, timeout)
	case protocol.TaskPing:
		e.ping(ctx, &res, task.Target, timeout)
	case protocol.TaskExecCommand:
		e.exec(ctx, &res, task, timeout)
	case protocol.TaskUpgrade:
		e.upgrade(ctx, &res, task, timeout)
	default:
		res.Error = "unknown task type"
	}
	return res
}

// tcping 测试 TCP 端口连通性并记录建连耗时。
func (e *Executor) tcping(ctx context.Context, res *protocol.TaskResult, target string, timeout time.Duration) {
	start := time.Now()
	dialer := net.Dialer{Timeout: timeout}
	conn, err := dialer.DialContext(ctx, "tcp", target)
	if err != nil {
		res.Error = err.Error()
		return
	}
	_ = conn.Close()
	res.Success = true
	res.Delay = float64(time.Since(start).Microseconds()) / 1000.0
}

// httpGet 探测 HTTP(S) 可用性。
func (e *Executor) httpGet(ctx context.Context, res *protocol.TaskResult, target string, timeout time.Duration) {
	client := &http.Client{Timeout: timeout}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		res.Error = err.Error()
		return
	}
	start := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		res.Error = err.Error()
		return
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	res.Delay = float64(time.Since(start).Microseconds()) / 1000.0
	res.HTTPCode = resp.StatusCode
	res.Success = resp.StatusCode < 400
	if !res.Success {
		res.Error = fmt.Sprintf("status %d", resp.StatusCode)
	}
}

// ping 用系统 ping 命令做 ICMP 探测（免 root，跨平台）。
func (e *Executor) ping(ctx context.Context, res *protocol.TaskResult, target string, timeout time.Duration) {
	var args []string
	if runtime.GOOS == "windows" {
		args = []string{"-n", "1", "-w", fmt.Sprintf("%d", timeout.Milliseconds()), target}
	} else {
		args = []string{"-c", "1", "-W", fmt.Sprintf("%d", int(timeout.Seconds())+1), target}
	}
	ctx, cancel := context.WithTimeout(ctx, timeout+2*time.Second)
	defer cancel()
	start := time.Now()
	out, err := runCommand(exec.CommandContext(ctx, "ping", args...))
	if err != nil {
		res.Error = out
		if res.Error == "" {
			res.Error = err.Error()
		}
		return
	}
	res.Success = true
	res.Delay = float64(time.Since(start).Microseconds()) / 1000.0
}

// exec 只执行通过 Run 验证的命令。
func (e *Executor) exec(ctx context.Context, res *protocol.TaskResult, task protocol.TaskDispatch, timeout time.Duration) {
	if e.disableCommand {
		res.Error = "command execution disabled on this agent"
		return
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(runCtx, "powershell", "-NonInteractive", "-Command", task.Target)
	} else {
		cmd = exec.CommandContext(runCtx, "sh", "-c", task.Target)
	}
	configureCommand(cmd)
	out, err := runCommand(cmd)
	res.Output = out
	if err != nil {
		res.Error = err.Error()
		return
	}
	res.Success = true
}
