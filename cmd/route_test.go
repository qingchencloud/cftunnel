package cmd

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/qingchencloud/cftunnel/internal/cfapi"
	"github.com/qingchencloud/cftunnel/internal/config"
)

type fakeIngress struct {
	pushes [][]cfapi.IngressRule
	failAt int
}

func (f *fakeIngress) PushIngressConfig(_ context.Context, tunnel string, rules []cfapi.IngressRule) error {
	if tunnel != "test-tunnel" {
		return errors.New("wrong tunnel")
	}
	f.pushes = append(f.pushes, rules)
	if len(f.pushes) == f.failAt {
		return errors.New("sync unavailable")
	}
	return nil
}

func routeFixture() *config.Config {
	return &config.Config{
		Tunnel: config.TunnelConfig{ID: "test-tunnel"},
		Routes: []config.RouteConfig{
			{Name: "public", Hostname: "app.example.test", Service: "http://localhost:8000"},
			{Name: "private", Hostname: "api.example.test", Service: "http://localhost:8001",
				ZoneID: "zone", DNSRecordID: "record", Auth: &config.AuthProxy{BearerSHA256: strings.Repeat("ad", 32)}},
			{Name: "other", Hostname: "mail.example.test", Service: "http://localhost:8002",
				Auth: &config.AuthProxy{Username: "user", Password: "fixture", SigningKey: strings.Repeat("ff", 32)}},
		},
	}
}

func TestSingleRouteToggle(t *testing.T) {
	cfg, client := routeFixture(), &fakeIngress{}
	saves := 0
	save := func() error { saves++; return nil }
	const proxy = "http://127.0.0.1:12345"
	for i, enabled := range []bool{false, false, true} {
		if err := setRouteEnabled(t.Context(), client, cfg, "private", enabled, 12345, save); err != nil {
			t.Fatal(err)
		}
		want := routeFixture()
		want.Routes[1].Disabled = !enabled
		if !reflect.DeepEqual(cfg, want) {
			t.Fatal("the toggle modified something other than the selected route's state")
		}
		apiService := "http_status:404"
		if enabled {
			apiService = proxy
		}
		rules := []cfapi.IngressRule{
			{Hostname: "app.example.test", Service: "http://localhost:8000"},
			{Hostname: "api.example.test", Service: apiService},
			{Hostname: "mail.example.test", Service: proxy},
		}
		if !reflect.DeepEqual(client.pushes[i], rules) {
			t.Fatalf("wrong cloud ingress: %+v", client.pushes[i])
		}
	}
	if saves != 2 {
		t.Fatalf("saved %d times; expected two state changes", saves)
	}
}

func TestToggleErrors(t *testing.T) {
	for _, tt := range []struct {
		name, target          string
		failAt, pushes, saves int
		message               string
	}{
		{"unknown", "missing", 0, 0, 0, "不存在"},
		{"remote failure", "private", 1, 1, 0, "本地状态未变"},
		{"local failure", "private", 0, 2, 1, "远端规则已回滚"},
		{"rollback failure", "private", 2, 2, 1, "远端回滚也失败"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cfg, client := routeFixture(), &fakeIngress{failAt: tt.failAt}
			saves := 0
			err := setRouteEnabled(t.Context(), client, cfg, tt.target, false, 12345, func() error {
				saves++
				return errors.New("save failed")
			})
			if err == nil || !strings.Contains(err.Error(), tt.message) {
				t.Fatalf("unexpected error: %v", err)
			}
			if !reflect.DeepEqual(cfg, routeFixture()) || len(client.pushes) != tt.pushes || saves != tt.saves {
				t.Fatal("unexpected mutation after error")
			}
			if tt.pushes == 2 && client.pushes[1][1].Service != "http://127.0.0.1:12345" {
				t.Fatal("rollback must restore the gateway, not the origin")
			}
		})
	}
}

func TestOfflineIngressAndWildcardOrder(t *testing.T) {
	cfg := routeFixture()
	cfg.Routes[0] = config.RouteConfig{Name: "wild", Hostname: "*.example.test", Service: "http://localhost:8000"}
	cfg.Routes[1].Disabled = true
	got, err := ingressRules(cfg.Routes, 0)
	if err != nil {
		t.Fatal(err)
	}
	want := []cfapi.IngressRule{
		{Hostname: "api.example.test", Service: "http_status:404"},
		{Hostname: "mail.example.test", Service: "http_status:503"},
		{Hostname: "*.example.test", Service: "http://localhost:8000"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("unexpected ingress: %+v", got)
	}
}

func TestInvalidIngressNotPublished(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*config.RouteConfig)
	}{
		{"duplicate name", func(r *config.RouteConfig) { r.Name = "other" }},
		{"duplicate host", func(r *config.RouteConfig) { r.Hostname = "APP.example.test." }},
		{"invalid credential", func(r *config.RouteConfig) { r.Auth.BearerSHA256 = "" }},
		{"port collision", func(r *config.RouteConfig) { r.Service = "http://localhost:12345" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, client := routeFixture(), &fakeIngress{}
			tc.change(&cfg.Routes[1])
			err := pushIngressWithGateway(client, t.Context(), cfg, 12345)
			if err == nil || len(client.pushes) != 0 {
				t.Fatalf("invalid config wasn't refused: %v", err)
			}
		})
	}
}

func TestReserveProtectedHostBeforeDNS(t *testing.T) {
	cfg, client := routeFixture(), &fakeIngress{}
	pending := cfg.Routes[1]
	cfg.Routes = cfg.Routes[:1]
	if err := reserveProtectedHost(client, t.Context(), cfg, pending); err != nil {
		t.Fatal(err)
	}
	if len(cfg.Routes) != 1 || len(client.pushes) != 1 || client.pushes[0][1].Service != "http_status:503" {
		t.Fatal("protected host must fail closed while its DNS and local state are pending")
	}
	client.failAt = 2
	if err := reserveProtectedHost(client, t.Context(), cfg, pending); err == nil {
		t.Fatal("ingress error should prevent the subsequent DNS edit")
	}
}
