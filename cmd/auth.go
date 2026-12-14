package cmd

import (
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/qingchencloud/cftunnel/internal/authproxy"
	"github.com/qingchencloud/cftunnel/internal/config"
	"github.com/spf13/cobra"
)

func bindAuthFlags(cmd *cobra.Command) {
	cmd.Flags().String("auth", "", "启用密码保护 (格式: 用户名:密码)")
	cmd.Flags().String("bearer", "", "启用 Bearer 鉴权 (仅传令牌，建议使用 --bearer-file)")
	cmd.Flags().String("bearer-file", "", "从单行文本文件读取 Bearer 令牌")
	cmd.MarkFlagsMutuallyExclusive("auth", "bearer", "bearer-file")
}

// authFromFlags 必须在创建 DNS、启动隧道等操作之前调用。显式传空值不是关闭鉴权。
func authFromFlags(cmd *cobra.Command, relay bool) (*config.AuthProxy, error) {
	flags := cmd.Flags()
	if !flags.Changed("auth") && !flags.Changed("bearer") && !flags.Changed("bearer-file") {
		return nil, nil
	}
	if relay {
		return nil, fmt.Errorf("--auth、--bearer 和 --bearer-file 仅支持 Cloud 模式，不能用于 Relay")
	}
	if err := cmd.ValidateFlagGroups(); err != nil {
		return nil, err
	}
	if flags.Changed("auth") {
		s, _ := flags.GetString("auth")
		user, pass, err := parseAuth(s)
		if err != nil {
			return nil, err
		}
		return &config.AuthProxy{
			Username: user, Password: pass,
			SigningKey: hex.EncodeToString(authproxy.RandomKey()),
		}, nil
	}
	token, _ := flags.GetString("bearer")
	if flags.Changed("bearer-file") {
		path, _ := flags.GetString("bearer-file")
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			return nil, fmt.Errorf("--bearer-file 需要可读取的普通文件")
		}
		file, err := os.Open(path)
		if err != nil {
			return nil, fmt.Errorf("无法打开 Bearer 令牌文件")
		}
		defer file.Close()
		// 8192 字节令牌，允许 UTF-8 BOM 和一个 Windows CRLF 或 LF。
		b, err := io.ReadAll(io.LimitReader(file, 8192+6))
		if err != nil {
			return nil, fmt.Errorf("无法读取 Bearer 令牌文件")
		}
		token = strings.TrimPrefix(string(b), "\uFEFF")
		token = strings.TrimSuffix(strings.TrimSuffix(token, "\n"), "\r")
	}
	digest, err := authproxy.HashBearerToken(token)
	if err != nil {
		return nil, err
	}
	return &config.AuthProxy{BearerSHA256: digest}, nil
}

// parseAuth 只按第一个冒号分隔，允许密码包含冒号。
func parseAuth(s string) (string, string, error) {
	user, pass, ok := strings.Cut(s, ":")
	if !ok || user == "" || pass == "" {
		return "", "", fmt.Errorf("--auth 格式应为 用户名:密码，且两项均不能为空")
	}
	return user, pass, nil
}
