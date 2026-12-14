package cmd

import (
	"context"
	"fmt"
	"strings"

	"github.com/qingchencloud/cftunnel/internal/cfapi"
	"github.com/qingchencloud/cftunnel/internal/config"
	"github.com/spf13/cobra"
)

var addDomain string

func init() {
	addCmd.Flags().StringVar(&addDomain, "domain", "", "完整域名 (如 webhook.example.com)")
	addCmd.MarkFlagRequired("domain")
	bindAuthFlags(addCmd)
	rootCmd.AddCommand(addCmd)
}

// findZoneForDomain 通过遍历账户 Zone 列表匹配域名（支持多级 TLD）
func findZoneForDomain(client *cfapi.Client, ctx context.Context, domain string) (*cfapi.ZoneInfo, error) {
	zoneList, err := client.ListZones(ctx)
	if err != nil {
		return nil, err
	}
	for _, z := range zoneList {
		if domain == z.Name || strings.HasSuffix(domain, "."+z.Name) {
			return &cfapi.ZoneInfo{ID: z.ID, Name: z.Name}, nil
		}
	}
	return nil, fmt.Errorf("未找到域名 %s 对应的 Zone，请确认域名已添加到 Cloudflare", domain)
}

var addCmd = &cobra.Command{
	Use:   "add <名称> <端口>",
	Short: "添加路由（自动创建 CNAME + 更新 ingress）",
	Args:  cobra.ExactArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		auth, err := authFromFlags(cmd, false)
		if err != nil {
			return err
		}
		name, port := args[0], args[1]
		service := "http://localhost:" + port
		cfg, credentials, unlock, err := beginCloudEdit()
		if err != nil {
			return err
		}
		defer unlock()
		if cfg.Tunnel.ID == "" {
			return fmt.Errorf("请先运行 cftunnel init && cftunnel create <名称>")
		}
		route := config.RouteConfig{Name: name, Hostname: addDomain, Service: service, Auth: auth}
		if _, err := ingressRules(append(cfg.Routes, route), cloudGatewayPort(cfg.Tunnel.ID)); err != nil {
			return err
		}

		client := cfapi.New(credentials.APIToken, credentials.AccountID)
		ctx := cmd.Context()

		// 查找域名对应的 Zone（支持多级 TLD）
		zone, err := findZoneForDomain(client, ctx, addDomain)
		if err != nil {
			return err
		}

		// 检查 DNS 记录是否已存在
		target := cfg.Tunnel.ID + ".cfargotunnel.com"
		existingRecordID, err := client.FindDNSRecord(ctx, zone.ID, addDomain)
		if err != nil {
			return err
		}
		if err := reserveProtectedHost(client, ctx, cfg, route); err != nil {
			return err
		}

		var recordID string
		if existingRecordID != "" {
			// 记录已存在,更新
			fmt.Printf("DNS 记录已存在,正在更新 %s → %s\n", addDomain, target)
			if err := client.UpdateCNAME(ctx, zone.ID, existingRecordID, addDomain, target); err != nil {
				return err
			}
			recordID = existingRecordID
		} else {
			// 记录不存在,创建
			fmt.Printf("正在创建 DNS 记录 %s → %s\n", addDomain, target)
			recordID, err = client.CreateCNAME(ctx, zone.ID, addDomain, target)
			if err != nil {
				return err
			}
		}

		route.ZoneID, route.DNSRecordID = zone.ID, recordID

		// 保存路由
		cfg.Routes = append(cfg.Routes, route)
		if err := cfg.Save(); err != nil {
			return err
		}

		if auth != nil {
			// 受保护域名在写入 DNS 前已同步，网关会读取新保存的路由。
			warnPendingAuth(cfg, cloudGatewayPort(cfg.Tunnel.ID))
		} else if err := pushIngress(client, ctx, cfg); err != nil {
			return fmt.Errorf("推送 ingress 失败: %w（DNS 和本地路由已保存；排查后可用 cftunnel up %s 重试同步）", err, name)
		}

		fmt.Printf("路由已添加: %s → %s (%s)\n", addDomain, service, name)
		return nil
	},
}
