package stack

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestEnsureLocalPassword(t *testing.T) {
	file := filepath.Join(t.TempDir(), "local", "pg-password")
	first, err := EnsureLocalPassword(file)
	if err != nil {
		t.Fatalf("生成口令失败：%v", err)
	}
	if len(first) != 64 {
		t.Fatalf("口令应为 32 字节 hex：%d", len(first))
	}
	if !validLocalPassword(first) {
		t.Fatalf("生成的口令不是合法 hex：%q", first)
	}
	second, err := EnsureLocalPassword(file)
	if err != nil {
		t.Fatalf("复用口令失败：%v", err)
	}
	if second != first {
		t.Fatal("第二次调用应当复用已落盘的口令")
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("口令文件读不出：%v", err)
	}
	if strings.TrimSpace(string(raw)) != first {
		t.Fatal("文件内容应当就是口令")
	}
}

func TestWritePGPasswordFile(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "local")
	path, err := WritePGPasswordFile(dir, "abc123")
	if err != nil {
		t.Fatalf("写 pwfile 失败：%v", err)
	}
	defer func() { _ = os.Remove(path) }()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读 pwfile 失败：%v", err)
	}
	if string(raw) != "abc123\n" {
		t.Fatalf("pwfile 内容不对：%q", raw)
	}
}

func TestValidLocalPassword(t *testing.T) {
	if !validLocalPassword(strings.Repeat("a1", 32)) {
		t.Fatal("64 位 hex 应当合法")
	}
	for _, bad := range []string{"", "abc", strings.Repeat("z", 64), strings.Repeat("a", 64) + "'"} {
		if validLocalPassword(bad) {
			t.Fatalf("非法口令被接受：%q", bad)
		}
	}
}

func TestScramPGHBALine(t *testing.T) {
	cases := map[string]string{
		"host all all 127.0.0.1/32 trust":      "host\tall\tall\t127.0.0.1/32\tscram-sha-256",
		"host all all ::1/128 trust":           "host\tall\tall\t::1/128\tscram-sha-256",
		"local all all trust":                  "local\tall\tall\tscram-sha-256",
		"host all all 0.0.0.0/0 scram-sha-256": "host all all 0.0.0.0/0 scram-sha-256",
		"host all all 0.0.0.0/0 reject":        "host all all 0.0.0.0/0 reject",
		"# host all all all trust":             "# host all all all trust",
		"":                                     "",
	}
	for in, want := range cases {
		if got := scramPGHBALine(in); got != want {
			t.Fatalf("scramPGHBALine(%q) = %q，期望 %q", in, got, want)
		}
	}
	// 缩进保留。
	if got := scramPGHBALine("  host all all 127.0.0.1/32 trust"); !strings.HasPrefix(got, "  host") {
		t.Fatalf("前导空白应当保留：%q", got)
	}
}

func TestRewritePGHBAAndTrustDetect(t *testing.T) {
	dataDir := t.TempDir()
	path := filepath.Join(dataDir, "pg_hba.conf")
	original := "# 注释\nhost all all 127.0.0.1/32 trust\nlocal all all trust\n"
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatalf("写 pg_hba 失败：%v", err)
	}
	if !pgHBATrusts(dataDir) {
		t.Fatal("含 trust 行时应当判定为 trust")
	}
	if err := rewritePGHBA(dataDir); err != nil {
		t.Fatalf("改写 pg_hba 失败：%v", err)
	}
	if pgHBATrusts(dataDir) {
		t.Fatal("改写后不应再有 trust 行")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读改写结果失败：%v", err)
	}
	text := string(raw)
	if !strings.Contains(text, "# 注释") {
		t.Fatalf("注释应当保留：%s", text)
	}
	if !strings.Contains(text, "scram-sha-256") {
		t.Fatalf("应当写入 scram-sha-256：%s", text)
	}
	if _, err := os.Stat(path + ".trust.bak"); err != nil {
		t.Fatalf("应当保留 trust 备份：%v", err)
	}
}

func TestEnsureAppSecretProtectsRootKey(t *testing.T) {
	dataDir := t.TempDir()
	first, err := EnsureAppSecret(dataDir)
	if err != nil {
		t.Fatalf("生成 APP_SECRET 失败：%v", err)
	}
	if len(first) < AppSecretMinLength {
		t.Fatalf("APP_SECRET 太短：%d", len(first))
	}
	second, err := EnsureAppSecret(dataDir)
	if err != nil {
		t.Fatalf("复用 APP_SECRET 失败：%v", err)
	}
	if second != first {
		t.Fatal("第二次应当复用同一个 APP_SECRET")
	}

	raw, err := os.ReadFile(filepath.Join(dataDir, "auth", "app-secret"))
	if err != nil {
		t.Fatalf("读 app-secret 失败：%v", err)
	}
	text := strings.TrimSpace(string(raw))
	if runtime.GOOS == "windows" {
		if !strings.HasPrefix(text, appSecretFilePrefix) {
			t.Fatalf("Windows 上根密钥必须是 DPAPI 密文：%q", text)
		}
		if strings.Contains(text, first) {
			t.Fatal("密文里不应出现明文 secret")
		}
	} else if text != first {
		t.Fatalf("非 Windows 平台应退回 0600 明文：%q", text)
	}
}

func TestEnsureAppSecretUpgradesLegacyPlaintext(t *testing.T) {
	dataDir := t.TempDir()
	dir := filepath.Join(dataDir, "auth")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("建目录失败：%v", err)
	}
	legacy := strings.Repeat("ab", 32)
	file := filepath.Join(dir, "app-secret")
	if err := os.WriteFile(file, []byte(legacy), 0o600); err != nil {
		t.Fatalf("写旧明文失败：%v", err)
	}
	secret, err := EnsureAppSecret(dataDir)
	if err != nil {
		t.Fatalf("读取旧明文失败：%v", err)
	}
	if secret != legacy {
		t.Fatalf("应当继续使用旧 secret：%q", secret)
	}
	if runtime.GOOS != "windows" {
		return
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("读升级结果失败：%v", err)
	}
	if !strings.HasPrefix(strings.TrimSpace(string(raw)), appSecretFilePrefix) {
		t.Fatalf("旧明文应当被就地升级成密文：%q", raw)
	}
}

func TestBuildGatewayEnvCarriesRedisPassword(t *testing.T) {
	const password = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	env, err := BuildGatewayEnv(
		LauncherInfo{PgDSN: "postgres://x", RedisAddr: "127.0.0.1:6379", RedisPassword: password},
		GatewayEnvOptions{Port: 8080, AppSecret: strings.Repeat("s", 40)},
	)
	if err != nil {
		t.Fatalf("构造网关 env 失败：%v", err)
	}
	if env["REDIS_ADDR"] != "127.0.0.1:6379" {
		t.Fatalf("REDIS_ADDR 没传过去：%q", env["REDIS_ADDR"])
	}
	if env["REDIS_PASSWORD"] != password {
		t.Fatalf("REDIS_PASSWORD 没传过去：%q", env["REDIS_PASSWORD"])
	}
}

func TestBuildEngineEnvCarriesRedisURLWithPassword(t *testing.T) {
	const password = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	env, err := BuildEngineEnv(
		LauncherInfo{PgDSN: "postgres://x", RedisAddr: "127.0.0.1:6379", RedisPassword: password},
		EngineEnvOptions{Port: 8081, AppSecret: strings.Repeat("s", 40)},
	)
	if err != nil {
		t.Fatalf("构造引擎 env 失败：%v", err)
	}
	if env["REDIS_URL"] != "redis://:"+password+"@127.0.0.1:6379" {
		t.Fatalf("REDIS_URL 应带口令：%q", env["REDIS_URL"])
	}
}
