package authproxy

import (
	"crypto/sha256"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"

	"github.com/qingchencloud/cftunnel/internal/config"
	"gopkg.in/yaml.v3"
)

// Gateway 与 cloudflared 同生命周期，所有带鉴权的命名路由共用一个监听端口。
type Gateway struct {
	*localServer
	path   string
	mu     sync.Mutex
	digest [sha256.Size]byte
	routes map[string]*Proxy
}

func NewGateway() (*Gateway, error) {
	g := &Gateway{path: config.Path()}
	srv, err := listenLocal(g)
	if err != nil {
		return nil, err
	}
	g.localServer = srv
	return g, nil
}

func normalizeHost(host string) string {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return strings.ToLower(strings.TrimSuffix(host, "."))
}

// ValidateRoute 在任何 ingress 更新前拒绝不能安全代理的鉴权配置。
func ValidateRoute(route config.RouteConfig) error {
	if route.Auth == nil {
		return nil
	}
	_, err := routeConfig(route)
	return err
}

func routeConfig(route config.RouteConfig) (Config, error) {
	if normalizeHost(route.Hostname) == "" || strings.ContainsAny(route.Hostname, "*:/ \r\n\t") {
		return Config{}, fmt.Errorf("鉴权路由需要确定的主机名，不支持通配符")
	}
	u, err := url.Parse(route.Service)
	if err != nil || u.Scheme != "http" || u.User != nil ||
		(u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" ||
		!(strings.EqualFold(u.Hostname(), "localhost") || u.Hostname() == "127.0.0.1") {
		return Config{}, fmt.Errorf("鉴权路由的 service 应为 http://localhost:端口 或 http://127.0.0.1:端口")
	}
	return ForPort(u.Port(), *route.Auth)
}

// 配置可能由另一个 CLI 进程更新。仅缓存内容完全相同的已解析配置；读取或
// 解析失败绝不使用旧权限，且不把错误中的 YAML 内容或密钥发给外部客户端。
func (g *Gateway) lookup(host string) (*Proxy, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	data, err := os.ReadFile(g.path)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(data)
	if g.routes == nil || g.digest != sum {
		var cfg config.Config
		if err := yaml.Unmarshal(data, &cfg); err != nil {
			return nil, err
		}
		routes := make(map[string]*Proxy)
		for _, r := range cfg.Routes {
			name := normalizeHost(r.Hostname)
			_, duplicate := routes[name]
			routes[name] = nil
			if duplicate || r.Disabled || r.Auth == nil {
				continue
			}
			c, err := routeConfig(r)
			if err != nil {
				continue
			}
			port, _ := strconv.Atoi(c.TargetPort)
			if port != g.ListenPort() {
				routes[name] = newHandler(c)
			}
		}
		g.routes, g.digest = routes, sum
	}
	return g.routes[normalizeHost(host)], nil
}

func (g *Gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p, err := g.lookup(r.Host)
	if err != nil {
		http.Error(w, "Service Unavailable", http.StatusServiceUnavailable)
		return
	}
	if p == nil {
		http.NotFound(w, r)
		return
	}
	p.ServeHTTP(w, r)
}
