package cmd

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/qingchencloud/cftunnel/internal/cfapi"
	"github.com/qingchencloud/cftunnel/internal/config"
	"github.com/qingchencloud/cftunnel/internal/daemon"
	"github.com/spf13/cobra"
)

func init() {
	route := &cobra.Command{Use: "route", Short: "单独启停一条 Cloud 路由，不重启隧道"}
	route.AddCommand(
		&cobra.Command{
			Use: "start <名称>", Aliases: []string{"enable", "up"},
			Short: "启用现有路由（不会启动整个隧道）", Args: cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				return changeRoute(cmd.Context(), args[0], true)
			},
		},
		&cobra.Command{
			Use: "stop <名称>", Aliases: []string{"disable", "down"},
			Short: "停用现有路由，保留 DNS 和鉴权配置", Args: cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				return changeRoute(cmd.Context(), args[0], false)
			},
		},
	)
	rootCmd.AddCommand(route)
}

func routeState(enabled bool) string {
	if enabled {
		return "已启用"
	}
	return "已停用"
}

func authMode(auth *config.AuthProxy) string {
	switch {
	case auth == nil:
		return "none"
	case auth.BearerSHA256 != "":
		return "bearer"
	default:
		return "password"
	}
}

// Cloudflare 更新替换整个 ingress；读、改、推送期间避免其他 CLI 覆盖改动。
func beginCloudEdit() (*config.Config, config.AuthConfig, func(), error) {
	lock, err := daemon.AcquireRouteLock()
	if err != nil {
		return nil, config.AuthConfig{}, nil, err
	}
	cfg, credentials, err := config.LoadForCloudEdit()
	if err != nil {
		_ = lock.Close()
		return nil, config.AuthConfig{}, nil, err
	}
	return cfg, credentials, sync.OnceFunc(func() { _ = lock.Close() }), nil
}

func changeRoute(ctx context.Context, name string, enabled bool) error {
	cfg, credentials, unlock, err := beginCloudEdit()
	if err != nil {
		return err
	}
	defer unlock()
	if cfg.Tunnel.ID == "" {
		return fmt.Errorf("尚未配置 Cloud 隧道")
	}
	client := cfapi.New(credentials.APIToken, credentials.AccountID)
	port := cloudGatewayPort(cfg.Tunnel.ID)
	if err := setRouteEnabled(ctx, client, cfg, name, enabled, port, cfg.Save); err != nil {
		return err
	}
	fmt.Printf("Cloud 路由 %s %s，DNS 和其他路由保持不变\n", name, routeState(enabled))
	warnPendingAuth(cfg, port)
	return nil
}

// 即使状态未变也重发规则，允许重试上一次超时的同步；不反复写本地文件。
func setRouteEnabled(ctx context.Context, client ingressClient, cfg *config.Config, name string, enabled bool, port int, save func() error) error {
	route := cfg.FindRoute(name)
	if route == nil {
		return fmt.Errorf("Cloud 路由 %s 不存在", name)
	}
	previous := route.Disabled
	route.Disabled = !enabled
	if err := pushIngressWithGateway(client, ctx, cfg, port); err != nil {
		route.Disabled = previous
		return fmt.Errorf("同步 ingress 失败，本地状态未变；可重试本命令: %w", err)
	}
	if previous == route.Disabled {
		return nil
	}
	if err := save(); err != nil {
		route.Disabled = previous
		rollback, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
		defer cancel()
		if undo := pushIngressWithGateway(client, rollback, cfg, port); undo != nil {
			return fmt.Errorf("保存配置失败: %w；远端回滚也失败: %v，请核对状态并重新同步", err, undo)
		}
		return fmt.Errorf("保存配置失败，远端规则已回滚: %w", err)
	}
	return nil
}
