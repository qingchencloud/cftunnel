package cmd

import (
	"fmt"

	"github.com/qingchencloud/cftunnel/internal/config"
	"github.com/qingchencloud/cftunnel/internal/selfupdate"
	"github.com/spf13/cobra"
)

func init() {
	rootCmd.AddCommand(upCmd)
}

var upCmd = &cobra.Command{
	Use:   "up [路由名称]",
	Short: "启动 Cloud 隧道；指定名称时只启用该路由，不启动整个隧道",
	Args:  cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		if len(args) == 1 {
			return changeRoute(cmd.Context(), args[0], true)
		}
		cfg, err := config.Load()
		if err != nil {
			return err
		}
		if cfg.Tunnel.Token == "" {
			return fmt.Errorf("请先运行 cftunnel init && cftunnel create <名称>")
		}
		if _, err := ingressRules(cfg.Routes, 0); err != nil {
			return err
		}
		if cfg.SelfUpdate.AutoCheck {
			if latest, err := selfupdate.LatestVersion(); err == nil {
				if latest != "v"+Version && latest != Version {
					fmt.Printf("发现新版本: %s → %s (运行 cftunnel update 更新)\n", Version, latest)
				}
			}
		}
		return launchCloudRunner(cfg)
	},
}
