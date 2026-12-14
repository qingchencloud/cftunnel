//go:build !windows

package daemon

import (
	"os"
	"syscall"
)

// processRunning 检查进程是否存活（Unix: kill -0）
func processRunning(pid int) bool {
	return pid > 0 && syscall.Kill(pid, 0) == nil
}

// processKill 终止进程（Unix: SIGINT）
func processKill(pid int) error {
	if pid <= 0 {
		return os.ErrInvalid
	}
	proc, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	return proc.Signal(os.Interrupt)
}
