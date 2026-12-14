package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/JulyZ0/chiron-desktop/internal/config/limits"
	"github.com/JulyZ0/chiron-desktop/internal/config/netcfg"
)

func TestLoadUsesDefaultsWhenNoFile(t *testing.T) {
	settings, err := Load(Options{UserDataDir: t.TempDir()})
	if err != nil {
		t.Fatalf("加载失败：%v", err)
	}
	if settings.Source != "default" {
		t.Fatalf("Source = %q", settings.Source)
	}
	if settings.Net.PreferredPort != netcfg.Default().PreferredPort {
		t.Fatalf("端口默认值 = %d", settings.Net.PreferredPort)
	}
	if settings.Paths.CapabilitiesDir == "" {
		t.Fatal("派生路径必须已算好")
	}
}

func TestLoadAppliesConfigFile(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "config.toml")
	body := `
[net]
preferred_port = 19100
port_span = 5

[paths]
user_data_dir = "` + filepath.ToSlash(filepath.Join(dir, "custom")) + `"
`
	if err := os.WriteFile(configPath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	settings, err := Load(Options{UserDataDir: dir, ConfigPath: configPath})
	if err != nil {
		t.Fatalf("加载失败：%v", err)
	}
	if settings.Net.PreferredPort != 19100 {
		t.Fatalf("端口 = %d", settings.Net.PreferredPort)
	}
	if settings.Net.PortSpan != 5 {
		t.Fatalf("跨度 = %d", settings.Net.PortSpan)
	}
	// 改根目录后派生字段必须整体重算，否则布局会自相矛盾。
	wantLocal := filepath.Join(dir, "custom", "local")
	if settings.Paths.LocalDir != wantLocal {
		t.Fatalf("LocalDir = %q，期望 %q", settings.Paths.LocalDir, wantLocal)
	}
}

// 环境变量必须覆盖文件：这是运维临时改端口的手段。
func TestEnvOverridesFile(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(configPath, []byte("[net]\npreferred_port = 19100\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	env := func(key string) string {
		if key == EnvLocalPort {
			return "19222"
		}
		return ""
	}

	settings, err := Load(Options{UserDataDir: dir, ConfigPath: configPath, Env: env})
	if err != nil {
		t.Fatalf("加载失败：%v", err)
	}
	if settings.Net.PreferredPort != 19222 {
		t.Fatalf("环境变量未生效：%d", settings.Net.PreferredPort)
	}
}

// 非法端口不能把应用带进坏状态：忽略并保留默认值。
func TestInvalidEnvPortIsIgnored(t *testing.T) {
	env := func(key string) string {
		if key == EnvLocalPort {
			return "not-a-port"
		}
		return ""
	}
	settings, err := Load(Options{UserDataDir: t.TempDir(), Env: env})
	if err != nil {
		t.Fatalf("加载失败：%v", err)
	}
	if settings.Net.PreferredPort != netcfg.Default().PreferredPort {
		t.Fatalf("非法端口应当被忽略，实际 %d", settings.Net.PreferredPort)
	}
}

// 配置文件写错必须报错并带路径，而不是静默用默认值。
func TestMalformedConfigReportsPath(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(configPath, []byte("[[unsupported]]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Load(Options{UserDataDir: dir, ConfigPath: configPath})
	if err == nil {
		t.Fatal("格式错误必须报错")
	}
	if !strings.Contains(err.Error(), configPath) {
		t.Fatalf("错误信息应包含路径，实际：%v", err)
	}
}

// 运行态里有端口时给出真实 base URL。
func TestLocalAPIBaseURLUsesRuntimePort(t *testing.T) {
	dir := t.TempDir()
	settings, err := Load(Options{UserDataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if got := settings.LocalAPIBaseURL(); got != "" {
		t.Fatalf("没有运行态时不该编造地址，实际 %q", got)
	}

	state := `{"pid":123,"gatewayPort":18600}`
	if err := os.MkdirAll(filepath.Dir(settings.Paths.RuntimeStateFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settings.Paths.RuntimeStateFile, []byte(state), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, want := settings.LocalAPIBaseURL(), "http://127.0.0.1:18600"; got != want {
		t.Fatalf("base URL = %q，期望 %q", got, want)
	}
}

// 运行态文件损坏时不能 panic，也不能编造端口。
func TestRuntimeStateCorruptionIsTolerated(t *testing.T) {
	dir := t.TempDir()
	settings, err := Load(Options{UserDataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(settings.Paths.RuntimeStateFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settings.Paths.RuntimeStateFile, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := settings.RuntimeGatewayPort(); ok {
		t.Fatal("损坏的运行态不该给出端口")
	}
}

// config.toml 的 [limits] / [checkpoint] 必须真的落到 limits.Current：
// 业务包（internal/agent）在包初始化时读取它，接错线不会有任何编译错误。
func TestConfigAppliesLimits(t *testing.T) {
	previous := limits.Current
	t.Cleanup(func() { limits.Current = previous })

	dir := t.TempDir()
	configPath := filepath.Join(dir, "config.toml")
	body := "[limits]\nmax_context_tokens = 4096\n\n[checkpoint]\nmax_retention_days = 30\n"
	if err := os.WriteFile(configPath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	settings, err := Load(Options{UserDataDir: dir, ConfigPath: configPath})
	if err != nil {
		t.Fatalf("加载失败：%v", err)
	}
	if settings.Limits.MaxContextTokens != 4096 {
		t.Fatalf("settings.Limits.MaxContextTokens = %d", settings.Limits.MaxContextTokens)
	}
	if limits.Current.MaxContextTokens != 4096 {
		t.Fatalf("limits.Current 未被更新：%d", limits.Current.MaxContextTokens)
	}
	if limits.Current.CheckpointMaxRetentionDays != 30 {
		t.Fatalf("checkpoint 分组未生效：%d", limits.Current.CheckpointMaxRetentionDays)
	}
	// 未在文件里出现的项保持默认。
	if limits.Current.ToolResultMaxChars != limits.Default().ToolResultMaxChars {
		t.Fatalf("未配置的项被改动了：%d", limits.Current.ToolResultMaxChars)
	}
}
