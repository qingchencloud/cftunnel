package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/qingchencloud/cftunnel/internal/authproxy"
	"github.com/qingchencloud/cftunnel/internal/config"
	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"
)

func TestAuthFlags(t *testing.T) {
	parse := func(relay bool, args ...string) (*config.AuthProxy, error) {
		c := &cobra.Command{Use: "auth-test"}
		bindAuthFlags(c)
		if err := c.ParseFlags(args); err != nil {
			return nil, err
		}
		return authFromFlags(c, relay)
	}
	if a, err := parse(false); a != nil || err != nil {
		t.Error("无鉴权参数应保留原有行为")
	}
	if a, err := parse(false, "--auth", "admin:secret:pass"); err != nil || a.Password != "secret:pass" || len(a.SigningKey) != 64 {
		t.Error("密码模式应保留密码中的冒号，并自动生成签名密钥")
	}
	file := filepath.Join(t.TempDir(), "token.txt")
	if err := os.WriteFile(file, []byte("\uFEFFfixture-token\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	want, _ := authproxy.HashBearerToken("fixture-token")
	for _, args := range [][]string{{"--bearer", "fixture-token"}, {"--bearer-file", file}} {
		a, err := parse(false, args...)
		if err != nil || a.BearerSHA256 != want {
			t.Fatalf("无法读取 %s", args[0])
		}
		data, err := yaml.Marshal(a)
		if err != nil || strings.Contains(string(data), "fixture-token") {
			t.Fatal("不能将令牌原文写入配置")
		}
		if _, err := parse(true, args...); err == nil {
			t.Fatal("Relay 不支持应用层鉴权")
		}
	}
	for _, args := range [][]string{
		{"--auth="}, {"--bearer="}, {"--bearer-file="},
		{"--bearer", "invalid token"}, {"--bearer", "a", "--bearer-file", file},
		{"--auth", "user:pass", "--bearer", "a"},
	} {
		if _, err := parse(false, args...); err == nil {
			t.Fatalf("%s 应报错", args[0])
		}
	}
}
