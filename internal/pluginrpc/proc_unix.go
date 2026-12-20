//go:build unix

package pluginrpc

import (
	"os/exec"
	"syscall"
)

func setProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func killProcessGroup(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	// The child leads its own process group, so negative PID reaches any
	// helpers it spawned and closes inherited stdio pipes.
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
}
