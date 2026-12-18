//go:build !unix

package agent

import "os/exec"

// 非 Unix 平台使用 CommandContext 默认的取消逻辑。
func configureCommand(cmd *exec.Cmd) {}
