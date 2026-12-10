package stack

// stackenv_test.go：环境构造与端口/路径纯函数（local-stack.cjs 的 env 段）。
// 这些函数决定网关/引擎/知识库到底拿到什么环境，出错只会表现为「起的来但连不上」，
// 所以逐键断言，而不是只断言「有几个键」。

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDeriveSubsecret(t *testing.T) {
	secret := strings.Repeat("a", 40)
	jwt := DeriveSubsecret(secret, SecretDomainJWT)
	internal := DeriveSubsecret(secret, SecretDomainInternal)
	if jwt == internal {
		t.Fatal("不同域的派生密钥不该相同")
	}
	if strings.ContainsAny(jwt, "+/=") {
		t.Fatalf("应当是 base64url（无 padding）：%s", jwt)
	}
	decoded, err := base64.RawURLEncoding.DecodeString(jwt)
	if err != nil {
		t.Fatalf("不是合法的 base64url：%v", err)
	}
	if len(decoded) != 32 {
		t.Fatalf("HMAC-SHA256 应当是 32 字节：%d", len(decoded))
	}
	if DeriveSubsecret(secret, SecretDomainJWT) != jwt {
		t.Fatal("同输入应当稳定")
	}
}

func TestDataDirKeyOf(t *testing.T) {
	if got := DataDirKeyOf("  "); got != "" {
		t.Fatalf("空路径应当返回空：%s", got)
	}
	key := DataDirKeyOf(`C:\Users\A\Chiron\local`)
	if len(key) != 16 {
		t.Fatalf("应当是 16 位 hex：%s", key)
	}
	// 归一化：反斜杠换成正斜杠、转小写（源文件就是这么对齐不同写法的）。
	if DataDirKeyOf("C:/Users/A/Chiron/local") != key {
		t.Fatal("同一目录的两种写法应当得到同一个 key")
	}
	if DataDirKeyOf("C:\\Users\\B\\Chiron\\local") == key {
		t.Fatal("不同目录不该撞 key")
	}
}

func TestIsPortConflictPatterns(t *testing.T) {
	positive := []string{
		"listen tcp 127.0.0.1:8080: bind: Only one usage of each socket address",
		"failed to bind port",
		"EADDRINUSE",
		"another server might be running",
		"",
	}
	if IsPortConflict(positive[0]) != true || IsPortConflict(positive[1]) != true {
		t.Fatal("端口占用文本没认出来")
	}
	if !IsPortConflict(strings.ToUpper(positive[2])) {
		t.Fatal("大小写不该影响判定")
	}
	if !IsPortConflict(positive[3]) {
		t.Fatal("另一条占用文本没认出来")
	}
	if IsPortConflict(positive[4]) {
		t.Fatal("空文本不该判为占用")
	}
	if IsPortConflict("context deadline exceeded") {
		t.Fatal("超时不该被误判成端口占用")
	}
}

func TestLocalDataPathsAndWebRoot(t *testing.T) {
	if paths := LocalDataPaths(""); len(paths) != 0 {
		t.Fatalf("空 dataDir 应当返回空表：%v", paths)
	}
	root := filepath.Join("D:", "chiron", "local")
	paths := LocalDataPaths(root)
	for _, item := range LocalDataSubdirs {
		if paths[item.Env] != filepath.Join(root, item.Sub) {
			t.Fatalf("%s 映射不对：%s", item.Env, paths[item.Env])
		}
	}
	if len(paths) != len(LocalDataSubdirs) {
		t.Fatalf("映射数量不对：%d", len(paths))
	}

	resources := t.TempDir()
	if got := ResolveWebRoot(resources, ""); got != "" {
		t.Fatalf("没有 index.html 时不该返回目录：%s", got)
	}
	writeFile(t, filepath.Join(resources, "web", "index.html"), "<html></html>")
	if got := ResolveWebRoot(resources, ""); got != filepath.Join(resources, "web") {
		t.Fatalf("随包 web 目录没被选中：%s", got)
	}
	dev := t.TempDir()
	writeFile(t, filepath.Join(dev, "index.html"), "<html></html>")
	if got := ResolveWebRoot("", dev); got != dev {
		t.Fatalf("devDist 没被选中：%s", got)
	}
	// 随包优先于 devDist
	if got := ResolveWebRoot(resources, dev); got != filepath.Join(resources, "web") {
		t.Fatalf("优先级不对：%s", got)
	}
}

func TestEnginePoolSize(t *testing.T) {
	t.Setenv("CHIRON_ENGINE_POOL_SIZE", "")
	if got := EnginePoolSize(); got != 1 {
		t.Fatalf("默认池大小应当是 1：%d", got)
	}
	t.Setenv("CHIRON_ENGINE_POOL_SIZE", "3")
	if got := EnginePoolSize(); got != 3 {
		t.Fatalf("池大小应当是 3：%d", got)
	}
	t.Setenv("CHIRON_ENGINE_POOL_SIZE", "99")
	if got := EnginePoolSize(); got != 4 {
		t.Fatalf("池大小上限应当是 4：%d", got)
	}
	t.Setenv("CHIRON_ENGINE_POOL_SIZE", "0")
	if got := EnginePoolSize(); got != 1 {
		t.Fatalf("池大小下限应当是 1：%d", got)
	}
	t.Setenv("CHIRON_ENGINE_POOL_SIZE", "abc")
	if got := EnginePoolSize(); got != 1 {
		t.Fatalf("非法值应当退回 1：%d", got)
	}
}

func TestPickFreePortAndListening(t *testing.T) {
	port, err := PickFreePort()
	if err != nil {
		t.Fatalf("取端口失败：%v", err)
	}
	if !IsValidPort(port) {
		t.Fatalf("取到的端口不合法：%d", port)
	}
	if IsPortListening(port, 200*time.Millisecond) {
		t.Fatalf("刚放开的端口不该在监听：%d", port)
	}
	if IsPortListening(0, 0) {
		t.Fatal("端口 0 不该判为监听")
	}
	if IsValidPort(0) || IsValidPort(70000) {
		t.Fatal("端口范围判定不对")
	}
}

// TestBuildGatewayEnv 逐键对齐 buildGatewayEnv。
func TestBuildGatewayEnv(t *testing.T) {
	info := LauncherInfo{PgDSN: "postgres://x", RedisAddr: "127.0.0.1:6379"}
	dataDir := filepath.Join(t.TempDir(), "local")
	resources := t.TempDir()
	writeFile(t, filepath.Join(resources, "migrations", "versions", "0001.py"), "")
	writeFile(t, filepath.Join(resources, "web", "index.html"), "<html></html>")

	env, err := BuildGatewayEnv(info, GatewayEnvOptions{
		Port:         4321,
		AppSecret:    strings.Repeat("s", AppSecretMinLength),
		DataDir:      dataDir,
		InstanceID:   "abc123",
		DataDirKey:   "key123",
		ResourcesDir: resources,
	})
	if err != nil {
		t.Fatalf("构造失败：%v", err)
	}

	want := map[string]string{
		"POSTGRES_DSN":             "postgres://x",
		"PORT":                     "4321",
		"REDIS_ADDR":               "127.0.0.1:6379",
		"BIND_HOST":                DefaultHost,
		"AGENT_SUBMIT_TIMEOUT":     "15m",
		"AGENT_GOAL_TIMEOUT":       "72h",
		LocalBootstrapEnv:          "1",
		DisableRegistrationEnv:     "1",
		"CHIRON_INSTANCE_ID":       "abc123",
		"CHIRON_INSTANCE_PROTOCOL": "1",
		"CHIRON_DATA_DIR_KEY":      "key123",
		"CHIRON_DATA_DIR":          dataDir,
		"STORAGE_ROOT":             dataDir,
		"PLUGIN_DATA_DIR":          filepath.Join(dataDir, "plugins"),
		"CHIRON_RESOURCES_DIR":     resources,
		"MIGRATIONS_DIR":           filepath.Join(resources, "migrations", "versions"),
		"CHIRON_WEB_ROOT":          filepath.Join(resources, "web"),
		"JWT_SECRET":               DeriveSubsecret(strings.Repeat("s", AppSecretMinLength), SecretDomainJWT),
		"INTERNAL_TOKEN":           DeriveSubsecret(strings.Repeat("s", AppSecretMinLength), SecretDomainInternal),
	}
	for key, value := range want {
		if env[key] != value {
			t.Fatalf("%s = %q，期望 %q", key, env[key], value)
		}
	}
	// **Playwright 不再注入**：浏览器能力改由扩展实现，安装包也不再打包浏览器。
	if got := env["PLAYWRIGHT_BROWSERS_PATH"]; got != "" {
		t.Fatalf("不该再注入 PLAYWRIGHT_BROWSERS_PATH，实际 %q", got)
	}

	// 注入的 env 优先：BIND_HOST / 超时 / LOCAL_BOOTSTRAP 都不该被覆盖。
	env, err = BuildGatewayEnv(info, GatewayEnvOptions{
		Env: map[string]string{
			"BIND_HOST": "0.0.0.0", "AGENT_SUBMIT_TIMEOUT": "1m",
			LocalBootstrapEnv: "0", "CUSTOM": "1",
		},
		Port: 4321, AppSecret: strings.Repeat("s", AppSecretMinLength),
	})
	if err != nil {
		t.Fatalf("构造失败：%v", err)
	}
	if env["BIND_HOST"] != "0.0.0.0" || env["AGENT_SUBMIT_TIMEOUT"] != "1m" || env[LocalBootstrapEnv] != "0" {
		t.Fatalf("注入优先没生效：%v", env)
	}
	if env["CUSTOM"] != "1" {
		t.Fatal("注入的自定义变量丢了")
	}
	if env[DisableRegistrationEnv] != "1" {
		t.Fatal("DISABLE_REGISTRATION 应当恒为 1")
	}
}

func TestBuildGatewayEnvRejectsBadInput(t *testing.T) {
	if _, err := BuildGatewayEnv(LauncherInfo{}, GatewayEnvOptions{Port: 1, AppSecret: strings.Repeat("s", 40)}); err == nil {
		t.Fatal("缺 DSN 应当报错")
	}
	if _, err := BuildGatewayEnv(LauncherInfo{PgDSN: "x"}, GatewayEnvOptions{Port: 1, AppSecret: "short"}); err == nil {
		t.Fatal("APP_SECRET 太短应当报错")
	}
	if _, err := BuildGatewayEnv(LauncherInfo{PgDSN: "x"}, GatewayEnvOptions{Port: 0, AppSecret: strings.Repeat("s", 40)}); err == nil {
		t.Fatal("端口非法应当报错")
	}
}

// TestBuildEngineEnv 覆盖开关、数据目录、沙箱降级、内部地址。
func TestBuildEngineEnv(t *testing.T) {
	info := LauncherInfo{PgDSN: "postgres://x", RedisAddr: "127.0.0.1:6379"}
	dataDir := t.TempDir()
	resources := t.TempDir()
	writeFile(t, filepath.Join(resources, "playwright-browsers", resourcePlatformKey(), "chrome.exe"), "")

	env, err := BuildEngineEnv(info, EngineEnvOptions{
		Port:                 5555,
		AppSecret:            strings.Repeat("s", AppSecretMinLength),
		DataDir:              dataDir,
		ResourcesDir:         resources,
		GatewayPort:          4321,
		KnowledgeServicePort: 6666,
		EngineToggles:        &map[string]bool{"SUPERAGENT_TAKEOVER_ENABLED": true},
	})
	if err != nil {
		t.Fatalf("构造失败：%v", err)
	}

	want := map[string]string{
		"APP_SECRET":                        strings.Repeat("s", AppSecretMinLength),
		"POSTGRES_DSN":                      "postgres://x",
		"HTTP_HOST":                         DefaultHost,
		"HTTP_PORT":                         "5555",
		"ENGINE_ADVERTISE_URL":              "http://127.0.0.1:5555",
		"DEGRADED_MODE":                     "true",
		"SANDBOX_BACKEND":                   "local",
		"SANDBOX_ISOLATION_ALLOW_DOWNGRADE": "true",
		"GATEWAY_INTERNAL_URL":              "http://127.0.0.1:4321",
		"KNOWLEDGE_SERVICE_URL":             "http://127.0.0.1:6666",
		"REDIS_URL":                         "redis://127.0.0.1:6379",
		"SUPERAGENT_TAKEOVER_ENABLED":       "true",
		"CHIRON_RESOURCES_DIR":              resources,
		"SKILL_STORE_PATH":                  filepath.Join(dataDir, "skills"),
		"LOG_DIR":                           filepath.Join(dataDir, "logs"),
		// Playwright 已移除：残留目录只作为"历史遗留"标记，不再注入浏览器路径。
		"CHIRON_LEGACY_PLAYWRIGHT_DIR": filepath.Join(resources, "playwright-browsers"),
		"CHIRON_ZCODE_PLUGINS_PATH":    filepath.Join(resources, "zcode-plugins"),
	}
	for key, value := range want {
		if env[key] != value {
			t.Fatalf("%s = %q，期望 %q", key, env[key], value)
		}
	}
	if env["JWT_SECRET"] == "" || env["INTERNAL_TOKEN"] == "" {
		t.Fatal("本地模式派生的密钥没写进引擎环境")
	}

	if _, err := BuildEngineEnv(LauncherInfo{}, EngineEnvOptions{Port: 1, AppSecret: strings.Repeat("s", 40)}); err == nil {
		t.Fatal("缺 DSN 应当报错")
	}
	if _, err := BuildEngineEnv(LauncherInfo{PgDSN: "x"}, EngineEnvOptions{Port: 1, AppSecret: "x"}); err == nil {
		t.Fatal("APP_SECRET 太短应当报错")
	}
}

// TestBuildKnowledgeServiceEnv 覆盖模型三级回退与端口/网关地址。
func TestBuildKnowledgeServiceEnv(t *testing.T) {
	info := LauncherInfo{PgDSN: "postgres://x", RedisAddr: "127.0.0.1:6379"}
	dataDir := t.TempDir()
	env := BuildKnowledgeServiceEnv(info, KnowledgeEnvOptions{
		Port:             6666,
		GatewayPort:      4321,
		AppSecret:        strings.Repeat("s", 40),
		DataDir:          dataDir,
		KnowledgeSecrets: &KnowledgeSecrets{Model: "qwen", BaseURL: "http://llm", APIKey: "sk"},
	})
	if env["PAGEINDEX_PORT"] != "6666" || env["GATEWAY_INTERNAL_URL"] != "http://127.0.0.1:4321" {
		t.Fatalf("端口/网关地址不对：%v", env)
	}
	if env["KNOWLEDGE_SELFHOSTED_CHAT_MODEL"] != "qwen" || env["KNOWLEDGE_SELFHOSTED_INDEX_MODEL"] != "qwen" {
		t.Fatalf("模型名没写全：%v", env)
	}
	if env["KNOWLEDGE_SELFHOSTED_LLM_BASE_URL"] != "http://llm" || env["KNOWLEDGE_SELFHOSTED_LLM_API_KEY"] != "sk" {
		t.Fatalf("LLM 配置没写全：%v", env)
	}
	if env["REDIS_URL"] != "redis://127.0.0.1:6379" || env["POSTGRES_DSN"] != "postgres://x" {
		t.Fatalf("依赖地址不对：%v", env)
	}
	if env["KNOWLEDGE_LOCAL_PATH"] != filepath.Join(dataDir, "knowledge") {
		t.Fatalf("知识库目录不对：%v", env["KNOWLEDGE_LOCAL_PATH"])
	}

	// 没有 secrets 时回退到 OPENAI_MODEL / LLM_BASE_URL / LLM_API_KEY。
	t.Setenv("OPENAI_MODEL", "gpt-x")
	t.Setenv("LLM_BASE_URL", "http://env")
	t.Setenv("LLM_API_KEY", "env-key")
	env = BuildKnowledgeServiceEnv(info, KnowledgeEnvOptions{Port: 6666})
	if env["KNOWLEDGE_SELFHOSTED_CHAT_MODEL"] != "gpt-x" {
		t.Fatalf("环境变量回退没生效：%v", env)
	}
	if env["KNOWLEDGE_SELFHOSTED_LLM_BASE_URL"] != "http://env" || env["KNOWLEDGE_SELFHOSTED_LLM_API_KEY"] != "env-key" {
		t.Fatalf("LLM 环境变量回退没生效：%v", env)
	}
}

func TestEvaluateKnowledgeHealth(t *testing.T) {
	if verdict := EvaluateKnowledgeHealth(nil); verdict.Trusted || verdict.Reason != "not-pageindex" {
		t.Fatalf("空 body 不该可信：%+v", verdict)
	}
	if verdict := EvaluateKnowledgeHealth(map[string]any{"service": "other"}); verdict.Trusted || verdict.Reason != "not-pageindex" {
		t.Fatalf("别的服务不该可信：%+v", verdict)
	}
	if verdict := EvaluateKnowledgeHealth(map[string]any{"service": KnowledgeServiceIdentity, "engine": "pageindex==unknown"}); verdict.Trusted {
		t.Fatalf("版本未知不该可信：%+v", verdict)
	}
	if verdict := EvaluateKnowledgeHealth(map[string]any{
		"service": KnowledgeServiceIdentity, "engine": "pageindex==1.2.3", "schema": "2",
	}); verdict.Trusted || verdict.Reason != "schema-mismatch" {
		t.Fatalf("索引布局不符不该可信：%+v", verdict)
	}
	verdict := EvaluateKnowledgeHealth(map[string]any{
		"service": KnowledgeServiceIdentity, "engine": "pageindex==1.2.3", "schema": "1",
	})
	if !verdict.Trusted || verdict.Engine != "pageindex==1.2.3" || verdict.Schema != "1" {
		t.Fatalf("合格响应应当可信：%+v", verdict)
	}
}

func TestKnowledgePortOccupiedMessage(t *testing.T) {
	foreign := KnowledgePortOccupiedMessage(1234, KnowledgeProbe{Reason: "not-pageindex", Detail: "占用方自报服务名 x"})
	if !strings.Contains(foreign, "已被其它程序占用") {
		t.Fatalf("外来占用文案不对：%s", foreign)
	}
	if !strings.Contains(foreign, "127.0.0.1:1234") {
		t.Fatalf("文案里应当带上地址：%s", foreign)
	}
	stale := KnowledgePortOccupiedMessage(1234, KnowledgeProbe{Reason: "schema-mismatch"})
	if !strings.Contains(stale, "没办法复用") {
		t.Fatalf("同族但版本不符的文案不对：%s", stale)
	}
}

func TestResolveResourcesDirFallsBackToExecutable(t *testing.T) {
	if got := ResolveResourcesDir("D:\\res"); got != "D:\\res" {
		t.Fatalf("显式资源目录没被采纳：%s", got)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Skip("取可执行文件路径失败")
	}
	if got := ResolveResourcesDir(""); got != filepath.Dir(exe) {
		t.Fatalf("默认资源目录应当是可执行文件目录：%s", got)
	}
}
