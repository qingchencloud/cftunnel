package cmd

import (
	"fmt"
	"os"

	"github.com/qingchencloud/cftunnel/internal/authproxy"
	"github.com/qingchencloud/cftunnel/internal/daemon"
	"github.com/qingchencloud/cftunnel/internal/quickshare"
	"github.com/qingchencloud/cftunnel/internal/relay"
	"github.com/spf13/cobra"
)

var (
	quickRelay bool
	quickProto string
	quickShare shareFlags
)

func init() {
	bindAuthFlags(quickCmd)
	quickCmd.Flags().BoolVar(&quickRelay, "relay", false, "使用中继模式穿透（需先 relay init）")
	quickCmd.Flags().StringVar(&quickProto, "proto", "tcp", "中继协议 (tcp/udp)，仅 --relay 时有效")
	quickShare.bind(quickCmd)
	rootCmd.AddCommand(quickCmd)
}

var quickCmd = &cobra.Command{
	Use:   "quick <端口>",
	Short: "快速启动免域名隧道（生成 *.trycloudflare.com 随机域名）",
	Long:  "无需 Cloudflare 账户、API Token 或域名，一条命令生成临时公网地址。\n适合临时分享、快速调试，Ctrl+C 退出后域名自动失效。",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		if quickRelay && quickShare.enabled() {
			return fmt.Errorf("--qr/--telegram/--copy/--open/--share 目前仅支持 Cloud quick 模式；Relay 模式请使用 cftunnel share <公网地址>")
		}
		return startQuick(cmd, args[0], quickRelay, quickProto, quickShare)
	},
}

func startQuick(cmd *cobra.Command, port string, relayMode bool, proto string, flags shareFlags) error {
	auth, err := authFromFlags(cmd, relayMode)
	if err != nil {
		return err
	}
	var proxyConfig authproxy.Config
	if auth != nil {
		proxyConfig, err = authproxy.ForPort(port, *auth)
		if err != nil {
			return err
		}
	}
	mode := "cloud"
	if relayMode {
		mode = "relay"
	}
	if err := quickshare.RecordPort(port, mode); err != nil {
		fmt.Fprintf(os.Stderr, "记录最近端口失败（不影响启动）: %v\n", err)
	}

	if relayMode {
		return relay.StartQuick(port, proto)
	}
	onURL := func(publicURL string) {
		if flags.enabled() {
			presentShare(publicURL, flags)
		}
	}
	if auth != nil {
		return daemon.StartQuickWithProxyCallback(proxyConfig, onURL)
	}
	return daemon.StartQuickWithCallback(port, onURL)
}
