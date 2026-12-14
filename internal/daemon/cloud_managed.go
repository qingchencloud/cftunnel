package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"

	"github.com/qingchencloud/cftunnel/internal/config"
)

// Config-scoped lease distinguishes the live supervisor from a stale PID or
// gateway address left behind by an abruptly exited process.
type CloudState struct {
	SupervisorPID  int    `json:"supervisor_pid"`
	CloudflaredPID int    `json:"cloudflared_pid"`
	GatewayPort    int    `json:"gateway_port"`
	TunnelID       string `json:"tunnel_id"`
}

func managedCloudPath() string { return filepath.Join(config.Dir(), "cloud-runtime.json") }

func cloudLease() (*os.File, bool, error) {
	return tryCloudFileLock("cloud-runtime.lock")
}

func tryCloudFileLock(name string) (*os.File, bool, error) {
	f, err := os.OpenFile(filepath.Join(config.Dir(), name), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, false, err
	}
	held, err := tryCloudLease(f)
	if err != nil || !held {
		_ = f.Close()
		return nil, held, err
	}
	return f, true, nil
}

// AcquireRouteLock serializes config and ingress writes by local CLI commands.
// Close the returned file to release the lock, including on failure.
func AcquireRouteLock() (*os.File, error) {
	if err := os.MkdirAll(config.Dir(), 0700); err != nil {
		return nil, err
	}
	f, available, err := tryCloudFileLock("cloud-routes.lock")
	if err != nil {
		return nil, err
	}
	if !available {
		return nil, fmt.Errorf("已有路由更新或隧道启动操作正在进行，请稍后重试")
	}
	return f, nil
}

func CloudRuntime() (CloudState, bool) {
	var state CloudState
	if _, err := os.Stat(managedCloudPath()); err != nil {
		return state, false
	}
	f, free, err := cloudLease()
	if err != nil {
		return state, false
	}
	if free {
		_ = f.Close()
		return state, false
	}
	state, err = readCloudState()
	if err != nil || state.SupervisorPID <= 0 || state.CloudflaredPID <= 0 ||
		state.GatewayPort <= 0 || state.GatewayPort > 65535 ||
		state.TunnelID == "" || !processRunning(state.SupervisorPID) || !processRunning(state.CloudflaredPID) {
		return CloudState{}, false
	}
	return state, true
}

func readCloudState() (CloudState, error) {
	var state CloudState
	data, err := os.ReadFile(managedCloudPath())
	if err == nil {
		err = json.Unmarshal(data, &state)
	}
	return state, err
}

func stopCloudPath(supervisorPID int) string {
	return filepath.Join(config.Dir(), "cloud-stop-"+strconv.Itoa(supervisorPID))
}

func stopManagedCloud(state CloudState) error {
	f, err := os.OpenFile(stopCloudPath(state.SupervisorPID), os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return fmt.Errorf("请求停止隧道失败: %w", err)
	}
	_ = f.Close()
	for deadline := time.Now().Add(12 * time.Second); time.Now().Before(deadline); {
		current, err := readCloudState()
		if errors.Is(err, os.ErrNotExist) || (err == nil && current.SupervisorPID != state.SupervisorPID) {
			fmt.Println("cloudflared 已停止")
			return nil
		}
		if !processRunning(state.SupervisorPID) && !processRunning(state.CloudflaredPID) {
			fmt.Println("cloudflared 已停止")
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return fmt.Errorf("等待隧道停止超时，请检查 cftunnel logs")
}

// RunManagedCloud holds the local ownership lease while synchronizing ingress
// and running cloudflared. The caller keeps its gateway open until we return.
func RunManagedCloud(ctx context.Context, bin, tunnelID, token string, port int, gatewayErrors <-chan error, syncIngress func() error, ready func(), output io.Writer) error {
	f, held, err := cloudLease()
	if err != nil {
		return fmt.Errorf("打开隧道运行锁失败: %w", err)
	}
	if !held {
		return fmt.Errorf("已有隧道正在启动或运行")
	}
	defer f.Close()
	// Clear stale runtime data before making the new gateway discoverable.
	if err := os.Remove(managedCloudPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := syncIngress(); err != nil {
		return fmt.Errorf("同步 ingress 失败，未启动隧道: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	child := exec.Command(bin, "tunnel", "--protocol", "http2", "run")
	child.Env = append(os.Environ(), "TUNNEL_TOKEN="+token, "TUNNEL_TOKEN_FILE=")
	child.Stdout, child.Stderr = output, output
	if err := child.Start(); err != nil {
		return fmt.Errorf("启动 cloudflared 失败: %w", err)
	}
	done := make(chan error, 1)
	go func() { done <- child.Wait() }()
	killAndWait := func() {
		stopChildProcess(child)
		select {
		case <-done:
		case <-time.After(6 * time.Second):
			_ = child.Process.Kill()
			<-done
		}
	}

	state := CloudState{SupervisorPID: os.Getpid(), CloudflaredPID: child.Process.Pid, GatewayPort: port, TunnelID: tunnelID}
	request := stopCloudPath(state.SupervisorPID)
	_ = os.Remove(request)
	defer os.Remove(request)
	defer os.Remove(managedCloudPath())
	data, _ := json.Marshal(state)
	tmp, err := os.CreateTemp(config.Dir(), ".cloud-runtime-*")
	if err == nil {
		_, err = tmp.Write(data)
		if closeErr := tmp.Close(); err == nil {
			err = closeErr
		}
		if err == nil {
			err = os.Rename(tmp.Name(), managedCloudPath())
		}
		_ = os.Remove(tmp.Name())
	}
	if err != nil {
		killAndWait()
		return fmt.Errorf("保存隧道运行状态失败: %w", err)
	}

	ready()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case err := <-done:
			if err != nil {
				return fmt.Errorf("cloudflared 已退出: %w", err)
			}
			return nil
		case err := <-gatewayErrors:
			killAndWait()
			if err == nil {
				return fmt.Errorf("鉴权代理已退出")
			}
			return fmt.Errorf("鉴权代理已退出: %w", err)
		case <-ctx.Done():
			killAndWait()
			return nil
		case <-ticker.C:
			if _, err := os.Stat(request); err == nil {
				killAndWait()
				return nil
			}
		}
	}
}
