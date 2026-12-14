package cmd

import (
	"github.com/qingchencloud/cftunnel/internal/daemon"
	"github.com/spf13/cobra"
)

func init() {
	rootCmd.AddCommand(downCmd)
}

var downCmd = &cobra.Command{
	Use:   "down [路由名称]",
	Short: "停止 Cloud 隧道；指定名称时只停用该路由，保留 DNS",
	Args:  cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		if len(args) == 1 {
			return changeRoute(cmd.Context(), args[0], false)
		}
		return daemon.Stop()
	},
}
