//go:build windows

package daemon

import (
	"os"
	"os/exec"
	"strconv"

	"golang.org/x/sys/windows"
)

// processRunning 通过 Windows 进程句柄判断进程是否仍在运行。
func processRunning(pid int) bool {
	if pid <= 0 {
		return false
	}
	process, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(process)
	result, err := windows.WaitForSingleObject(process, 0)
	return err == nil && result == uint32(windows.WAIT_TIMEOUT)
}

// processKill 优雅终止进程（Windows: taskkill 不带 /F 发送关闭信号）
func processKill(pid int) error {
	if pid <= 0 {
		return os.ErrInvalid
	}
	return exec.Command("taskkill", "/PID", strconv.Itoa(pid)).Run()
}
