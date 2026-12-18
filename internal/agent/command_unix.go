//go:build unix

package agent

import (
	"os"
	"os/exec"
	"syscall"
)

// 超时或断线时结束本条命令的进程组。只杀 sh 会留下仍在运行的子进程。
func configureCommand(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if err == syscall.ESRCH {
			return os.ErrProcessDone
		}
		return err
	}
}
