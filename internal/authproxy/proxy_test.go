package authproxy

import (
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/qingchencloud/cftunnel/internal/config"
	"gopkg.in/yaml.v3"
)

func TestPasswordLoginAndUpgrade(t *testing.T) {
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") != "app=ok" || r.Header.Get("Authorization") != "Bearer app-token" {
			t.Error("代理应只移除自己的 Cookie，并保留应用凭证")
		}
		if r.Header.Get("Upgrade") != "websocket" {
			t.Error("未传递已认证的 WebSocket 升级请求")
		}
		w.Header().Set("Cache-Control", "public")
		w.WriteHeader(http.StatusNoContent)
	}))
	defer app.Close()
	u, _ := url.Parse(app.URL)
	auth := config.AuthProxy{Username: "测试用户", Password: "valid:password", SigningKey: hex.EncodeToString(RandomKey())}
	cfg, err := ForPort(u.Port(), auth)
	if err != nil {
		t.Fatal(err)
	}
	p := newHandler(cfg)
	login := func(password string) *httptest.ResponseRecorder {
		form := url.Values{"username": {auth.Username}, "password": {password}}
		req := httptest.NewRequest("POST", "https://one.test"+loginPath, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		p.ServeHTTP(w, req)
		return w
	}
	if w := login("wrong"); w.Code != 303 || len(w.Result().Cookies()) != 0 {
		t.Fatal("错误密码不应签发 Cookie")
	}
	w := login(auth.Password)
	if w.Code != 303 || len(w.Result().Cookies()) != 1 {
		t.Fatalf("登录响应状态: %d", w.Code)
	}
	session := w.Result().Cookies()[0]
	if !session.Secure || !session.HttpOnly || session.SameSite != http.SameSiteLaxMode || session.MaxAge != 86400 {
		t.Fatal("缺少 HTTPS Cookie 属性")
	}
	request := func(host string, c *http.Cookie) int {
		req := httptest.NewRequest("GET", "https://"+host+"/chat", nil)
		req.Header.Set("Connection", "Upgrade")
		req.Header.Set("Upgrade", "websocket")
		req.Header.Set("Authorization", "Bearer app-token")
		req.AddCookie(&http.Cookie{Name: "app", Value: "ok"})
		if c != nil {
			req.AddCookie(c)
		}
		w := httptest.NewRecorder()
		p.ServeHTTP(w, req)
		if w.Header().Get("Cache-Control") != "no-store" {
			t.Error("鉴权响应不应允许共享缓存")
		}
		return w.Code
	}
	if request("one.test", nil) != 401 || request("two.test", session) != 401 {
		t.Fatal("WebSocket 需要当前主机的有效会话")
	}
	if got := request("one.test:443", session); got != 204 {
		t.Fatalf("已登录请求状态: %d", got)
	}
	p.cfg.Password = "rotated"
	if request("one.test", session) != 401 {
		t.Fatal("更新口令后旧会话不应仍然生效")
	}
}

func TestBearerAuthorization(t *testing.T) {
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "app=ok" {
			t.Error("Bearer 代理不应转发隧道凭证或丢弃应用 Cookie")
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer app.Close()
	u, _ := url.Parse(app.URL)
	digest, err := HashBearerToken("fixture.~+/==")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := ForPort(u.Port(), config.AuthProxy{BearerSHA256: digest})
	if err != nil {
		t.Fatal(err)
	}
	p := newHandler(cfg)
	for _, tc := range []struct {
		name    string
		headers []string
		want    int
	}{
		{"missing", nil, 401},
		{"invalid", []string{"Bearer wrong"}, 401},
		{"wrong scheme", []string{"Basic fixture.~+/=="}, 401},
		{"duplicate", []string{"Bearer fixture.~+/==", "Bearer fixture.~+/=="}, 401},
		{"valid", []string{"bEaReR fixture.~+/=="}, 204},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest("POST", "https://one.test/api", nil)
			req.AddCookie(&http.Cookie{Name: "app", Value: "ok"})
			for _, header := range tc.headers {
				req.Header.Add("Authorization", header)
			}
			w := httptest.NewRecorder()
			p.ServeHTTP(w, req)
			if w.Code != tc.want || (tc.want == 401 && w.Header().Get("WWW-Authenticate") != `Bearer realm="cftunnel"`) {
				t.Fatalf("响应状态 %d，预期 %d；请检查 Bearer challenge", w.Code, tc.want)
			}
		})
	}
}

func TestGatewayReload(t *testing.T) {
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer origin.Close()
	g, err := NewGateway()
	if err != nil {
		t.Fatal(err)
	}
	g.path = filepath.Join(t.TempDir(), "config.yml")
	if err := g.Start(); err != nil {
		t.Fatal(err)
	}
	defer g.Stop()
	digest, _ := HashBearerToken("test-token")
	route := config.RouteConfig{Name: "api", Hostname: "Api.test", Service: origin.URL, Auth: &config.AuthProxy{BearerSHA256: digest}}
	save := func(routes ...config.RouteConfig) {
		t.Helper()
		data, err := yaml.Marshal(config.Config{Routes: routes})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(g.path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	client := &http.Client{Timeout: 2 * time.Second}
	check := func(host string, want int) {
		t.Helper()
		req, err := http.NewRequest("GET", fmt.Sprintf("http://127.0.0.1:%d/api", g.ListenPort()), nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Host = host
		req.Header.Set("Authorization", "Bearer test-token")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("%s：状态 %d，预期 %d", host, resp.StatusCode, want)
		}
	}
	save(route)
	check("api.test:443", 204)
	check("unknown.test", 404)
	route.Disabled = true
	save(route)
	check("api.test", 404)
	route.Disabled = false
	save(route)
	check("api.test", 204)
	if err := os.Remove(g.path); err != nil {
		t.Fatal(err)
	}
	check("api.test", 503)
	save(route, route)
	check("api.test", 404)
	save(route)
	check("api.test", 204)
	route.Auth = nil
	save(route)
	check("api.test", 404)
}

func TestAuthConfigValidation(t *testing.T) {
	for _, auth := range []config.AuthProxy{
		{}, {Username: "user", Password: "pass"}, {BearerSHA256: "oops"},
		{BearerSHA256: strings.Repeat("a", 64), Password: "pass"},
	} {
		if _, err := ForPort("8080", auth); err == nil {
			t.Error("无效配置应返回错误")
		}
	}
}
