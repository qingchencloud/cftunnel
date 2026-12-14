//go:build !windows

package daemon

import (
	"os/exec"
	"syscall"
)

func DetachCloudSupervisor(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}
