package daemon

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/qingchencloud/cftunnel/internal/config"
)

// pidFilePath 返回 PID 文件路径（函数调用替代包级变量，确保便携模式正确生效）
func pidFilePath() string {
	return filepath.Join(config.Dir(), "cloudflared.pid")
}

// Stop 停止 cloudflared
func Stop() error {
	if state, ok := CloudRuntime(); ok {
		return stopManagedCloud(state)
	}
	pid, err := readPID()
	if err != nil {
		return fmt.Errorf("未找到运行中的 cloudflared")
	}
	if err := processKill(pid); err != nil {
		return fmt.Errorf("停止 cloudflared 失败: %w", err)
	}
	os.Remove(pidFilePath())
	fmt.Println("cloudflared 已停止")
	return nil
}

// Running 检查 cloudflared 是否在运行
func Running() bool {
	if _, ok := CloudRuntime(); ok {
		return true
	}
	pid, err := readPID()
	if err != nil {
		return false
	}
	return processRunning(pid)
}

// PID 返回当前运行的 PID
func PID() int {
	if state, ok := CloudRuntime(); ok {
		return state.CloudflaredPID
	}
	pid, _ := readPID()
	return pid
}

func readPID() (int, error) {
	data, err := os.ReadFile(pidFilePath())
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(strings.TrimSpace(string(data)))
}
