package cmd

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"

	"github.com/qingchencloud/cftunnel/internal/authproxy"
	"github.com/qingchencloud/cftunnel/internal/cfapi"
	"github.com/qingchencloud/cftunnel/internal/config"
)

type ingressClient interface {
	PushIngressConfig(context.Context, string, []cfapi.IngressRule) error
}

// 在创建/切换 DNS 前先为受保护域名预留规则。即使随后 DNS 或本地写入失败，
// 新域名也只会得到 503，或由尚未读到该路由的网关返回 404，不会落入通配路由。
func reserveProtectedHost(client ingressClient, ctx context.Context, cfg *config.Config, route config.RouteConfig) error {
	if route.Auth == nil {
		return nil
	}
	candidate := *cfg
	candidate.Routes = append(candidate.Routes, route)
	if err := pushIngressWithGateway(client, ctx, &candidate, cloudGatewayPort(cfg.Tunnel.ID)); err != nil {
		return fmt.Errorf("预先同步鉴权规则失败，DNS 未修改: %w", err)
	}
	return nil
}

func pushIngress(client ingressClient, ctx context.Context, cfg *config.Config) error {
	port := cloudGatewayPort(cfg.Tunnel.ID)
	if err := pushIngressWithGateway(client, ctx, cfg, port); err != nil {
		return err
	}
	warnPendingAuth(cfg, port)
	return nil
}

func warnPendingAuth(cfg *config.Config, port int) {
	if port == 0 {
		for _, r := range cfg.Routes {
			if r.Auth != nil && !r.Disabled {
				fmt.Fprintln(os.Stderr, "提示: 鉴权网关未运行，受保护路由暂时返回 503；请使用 cftunnel up 启动托管隧道。")
				return
			}
		}
	}
}

func pushIngressWithGateway(client ingressClient, ctx context.Context, cfg *config.Config, port int) error {
	rules, err := ingressRules(cfg.Routes, port)
	if err != nil {
		return err
	}
	return client.PushIngressConfig(ctx, cfg.Tunnel.ID, rules)
}

// 不修改持久化的 service。所有入口（含 add、remove、wizard）使用同一套规则；
// 没有对应的鉴权网关时只返回 503，绝不回退到受保护的源服务。
func ingressRules(routes []config.RouteConfig, port int) ([]cfapi.IngressRule, error) {
	if port < 0 || port > 65535 {
		return nil, fmt.Errorf("鉴权网关端口无效")
	}
	seenHosts := make(map[string]bool)
	seenNames := make(map[string]bool)
	rules := make([]cfapi.IngressRule, 0, len(routes))
	for _, route := range routes {
		host := strings.ToLower(strings.TrimSuffix(route.Hostname, "."))
		if strings.TrimSpace(route.Name) == "" || seenNames[route.Name] {
			return nil, fmt.Errorf("路由名称为空或重复: %q", route.Name)
		}
		if host == "" || seenHosts[host] || strings.ContainsAny(host, ":/ \t\r\n") || strings.Contains(strings.TrimPrefix(host, "*."), "*") {
			return nil, fmt.Errorf("路由域名无效或重复: %q", route.Hostname)
		}
		seenNames[route.Name], seenHosts[host] = true, true
		service := route.Service
		switch {
		case route.Disabled:
			// 不能简单地省略规则，否则仍可能被通配域名匹配。
			service = "http_status:404"
		case route.Auth != nil:
			if err := authproxy.ValidateRoute(route); err != nil {
				return nil, fmt.Errorf("路由 %s 鉴权配置无效: %w", route.Name, err)
			}
			if port == 0 {
				service = "http_status:503"
			} else {
				u, _ := url.Parse(route.Service) // ValidateRoute 已检查地址
				targetPort, _ := strconv.Atoi(u.Port())
				if targetPort == port {
					return nil, fmt.Errorf("路由 %s 的端口与鉴权网关冲突", route.Name)
				}
				service = fmt.Sprintf("http://127.0.0.1:%d", port)
			}
		}
		rules = append(rules, cfapi.IngressRule{Hostname: host, Service: service})
	}
	// 精确域名优先；多个通配域名按范围从小到大匹配。
	sort.SliceStable(rules, func(i, j int) bool {
		a, b := rules[i].Hostname, rules[j].Hostname
		if !strings.HasPrefix(b, "*.") {
			return false
		}
		return !strings.HasPrefix(a, "*.") || len(a) > len(b)
	})
	return rules, nil
}
