package config

import (
	"os"
	"path/filepath"
	"sync"

	"gopkg.in/yaml.v3"
)

type Config struct {
	Version     int               `yaml:"version"`
	Auth        AuthConfig        `yaml:"auth"`
	Tunnel      TunnelConfig      `yaml:"tunnel"`
	Routes      []RouteConfig     `yaml:"routes"`
	Relay       RelayConfig       `yaml:"relay,omitempty"`
	Cloudflared CloudflaredConfig `yaml:"cloudflared"`
	SelfUpdate  SelfUpdateConfig  `yaml:"self_update"`
}

type AuthConfig struct {
	APIToken  string `yaml:"api_token"`
	AccountID string `yaml:"account_id"`
}

type TunnelConfig struct {
	ID    string `yaml:"id"`
	Name  string `yaml:"name"`
	Token string `yaml:"token"`
}

type RouteConfig struct {
	Name        string     `yaml:"name"`
	Hostname    string     `yaml:"hostname"`
	Service     string     `yaml:"service"`
	ZoneID      string     `yaml:"zone_id"`
	DNSRecordID string     `yaml:"dns_record_id"`
	Auth        *AuthProxy `yaml:"auth,omitempty"`
	Disabled    bool       `yaml:"disabled,omitempty"` // 旧配置未指定时仍启用
}

// AuthProxy 鉴权代理配置
type AuthProxy struct {
	Username     string `yaml:"username,omitempty"`
	Password     string `yaml:"password,omitempty"`
	SigningKey   string `yaml:"signing_key,omitempty"`
	CookieTTL    int    `yaml:"cookie_ttl,omitempty"`    // 秒，默认 86400
	BearerSHA256 string `yaml:"bearer_sha256,omitempty"` // 与密码模式互斥，不保存 Bearer 原文
}

// CookieTTLOrDefault 返回 Cookie 有效期（秒），默认 86400
func (a *AuthProxy) CookieTTLOrDefault() int {
	if a.CookieTTL > 0 {
		return a.CookieTTL
	}
	return 86400
}

// RelayConfig 中继模式配置
type RelayConfig struct {
	Server string      `yaml:"server,omitempty"`
	Token  string      `yaml:"token,omitempty"`
	Rules  []RelayRule `yaml:"rules,omitempty"`
}

// RelayRule 中继穿透规则
type RelayRule struct {
	Name       string `yaml:"name"`
	Proto      string `yaml:"proto"`              // tcp/udp/http/https/stcp
	LocalIP    string `yaml:"local_ip,omitempty"` // 默认 127.0.0.1
	LocalPort  int    `yaml:"local_port"`
	RemotePort int    `yaml:"remote_port,omitempty"` // HTTP 模式可选
	Domain     string `yaml:"domain,omitempty"`      // HTTP 模式用
}

type CloudflaredConfig struct {
	Path       string `yaml:"path"`
	AutoUpdate bool   `yaml:"auto_update"`
}

type SelfUpdateConfig struct {
	AutoCheck bool `yaml:"auto_check"` // 启动时自动检查 cftunnel 更新
}

var (
	dirOnce    sync.Once
	dirPath    string
	isPortable bool
)

// Dir 返回配置目录路径
// 便携模式：程序同级目录存在 portable 文件时，使用程序所在目录
// 普通模式：~/.cftunnel/
func Dir() string {
	dirOnce.Do(func() {
		if exe, err := os.Executable(); err == nil {
			if real, err := filepath.EvalSymlinks(exe); err == nil {
				exeDir := filepath.Dir(real)
				if _, err := os.Stat(filepath.Join(exeDir, "portable")); err == nil {
					dirPath = exeDir
					isPortable = true
					return
				}
			}
		}
		home, _ := os.UserHomeDir()
		dirPath = filepath.Join(home, ".cftunnel")
	})
	return dirPath
}

// Portable 返回当前是否处于便携模式
func Portable() bool {
	Dir() // 确保 dirOnce 已执行
	return isPortable
}

func Path() string {
	return filepath.Join(Dir(), "config.yml")
}

func Load() (*Config, error) {
	cfg, err := loadFile()
	if err != nil {
		return nil, err
	}
	cfg.applyEnvOverrides()
	return cfg, nil
}

// LoadForCloudEdit 将临时的环境变量凭据和待写回的配置分开。
func LoadForCloudEdit() (*Config, AuthConfig, error) {
	cfg, err := loadFile()
	if err != nil {
		return nil, AuthConfig{}, err
	}
	runtime := *cfg
	runtime.applyEnvOverrides()
	return cfg, runtime.Auth, nil
}

func loadFile() (*Config, error) {
	data, err := os.ReadFile(Path())
	if err != nil {
		if os.IsNotExist(err) {
			return defaultConfig(), nil
		}
		return nil, err
	}
	var cfg Config
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, err
	}
	// 老配置没有新字段时默认启用启动检查，用户显式写 false 仍保持关闭。
	var raw map[string]interface{}
	if yaml.Unmarshal(data, &raw) == nil {
		section, hasSection := raw["self_update"].(map[string]interface{})
		if !hasSection || section["auto_check"] == nil {
			cfg.SelfUpdate.AutoCheck = true
		}
	}
	return &cfg, nil
}

func defaultConfig() *Config {
	return &Config{
		Version:    1,
		SelfUpdate: SelfUpdateConfig{AutoCheck: true},
	}
}

// applyEnvOverrides 用环境变量覆盖配置（CI/CD 和 Docker 场景）
func (c *Config) applyEnvOverrides() {
	if v := os.Getenv("CFTUNNEL_API_TOKEN"); v != "" {
		c.Auth.APIToken = v
	}
	if v := os.Getenv("CFTUNNEL_ACCOUNT_ID"); v != "" {
		c.Auth.AccountID = v
	}
	if v := os.Getenv("CFTUNNEL_RELAY_SERVER"); v != "" {
		c.Relay.Server = v
	}
	if v := os.Getenv("CFTUNNEL_RELAY_TOKEN"); v != "" {
		c.Relay.Token = v
	}
}

func (c *Config) Save() error {
	if err := os.MkdirAll(Dir(), 0700); err != nil {
		return err
	}
	data, err := yaml.Marshal(c)
	if err != nil {
		return err
	}
	// 运行中的鉴权网关也会读配置。先完整写入同目录临时文件，再替换旧文件。
	tmp, err := os.CreateTemp(Dir(), ".config-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), Path())
}

func (c *Config) FindRoute(name string) *RouteConfig {
	for i := range c.Routes {
		if c.Routes[i].Name == name {
			return &c.Routes[i]
		}
	}
	return nil
}

func (c *Config) RemoveRoute(name string) bool {
	for i, r := range c.Routes {
		if r.Name == name {
			c.Routes = append(c.Routes[:i], c.Routes[i+1:]...)
			return true
		}
	}
	return false
}

// FindRelayRule 查找中继规则
func (c *Config) FindRelayRule(name string) *RelayRule {
	for i := range c.Relay.Rules {
		if c.Relay.Rules[i].Name == name {
			return &c.Relay.Rules[i]
		}
	}
	return nil
}

// RemoveRelayRule 删除中继规则
func (c *Config) RemoveRelayRule(name string) bool {
	for i, r := range c.Relay.Rules {
		if r.Name == name {
			c.Relay.Rules = append(c.Relay.Rules[:i], c.Relay.Rules[i+1:]...)
			return true
		}
	}
	return false
}
