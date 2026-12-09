package gatewayboot

import (
	"context"
	"errors"
	"net/http"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/JulyZ0/chiron-desktop/config"
	"github.com/JulyZ0/chiron-desktop/internal/db"
)

// unreachableDSN 连一个必然被拒的端口：本机没有服务时 ECONNREFUSED 立刻返回，
// 不需要起真实 PG，也不会把测试拖成超时。
const unreachableDSN = "postgres://chiron:chiron@127.0.0.1:1/chiron?sslmode=disable&connect_timeout=1"

func testConfig(t *testing.T, dsn string) *config.Config {
	t.Helper()
	return &config.Config{
		AppSecret:       strings.Repeat("a", 40),
		JWTSecret:       strings.Repeat("b", 40),
		DeployMode:      config.DeployModeDesktop,
		PostgresDSN:     dsn,
		PostgresMaxConn: 2,
		PostgresMinConn: 1,
		RedisMode:       "single",
		RedisAddr:       "127.0.0.1:1",
		StorageBackend:  "local",
		StorageRoot:     t.TempDir(),
	}
}

// PG 连不上时必须返回带步骤名的 error：不 panic、不退进程，壳才能开窗显示原因。
func TestBuildPostgresUnreachableReturnsStepError(t *testing.T) {
	// 连两次：壳会重试 Build，第二次不能因为第一次的残留状态炸掉。
	for attempt := 1; attempt <= 2; attempt++ {
		gw, err := Build(Options{LifecycleCtx: context.Background(), Config: testConfig(t, unreachableDSN)})
		if err == nil {
			t.Fatalf("第 %d 次: 期望 PG 失败，实际成功了", attempt)
		}
		if gw != nil {
			t.Fatalf("第 %d 次: 失败时不应返回 Gateway", attempt)
		}
		if step := Step(err); step != "postgres" {
			t.Fatalf("第 %d 次: 步骤名 = %q, 期望 postgres（err=%v）", attempt, step, err)
		}
		if !strings.Contains(err.Error(), "postgres: ") {
			t.Fatalf("第 %d 次: error 没有带上步骤名前缀：%v", attempt, err)
		}
		if db.Pool != nil {
			t.Fatalf("第 %d 次: 失败后 db.Pool 仍非 nil，资源没收回", attempt)
		}
	}
}

// Config 为 nil 时退回 config.Load()：环境变量不合法 → config 步骤失败。
func TestBuildNilConfigFallsBackToLoad(t *testing.T) {
	t.Setenv("CHIRON_DEPLOY_MODE", config.DeployModeDesktop)
	t.Setenv("APP_SECRET", "short")

	gw, err := Build(Options{LifecycleCtx: context.Background()})
	if err == nil {
		t.Fatal("APP_SECRET 太短时 config.Load 必须失败")
	}
	if gw != nil {
		t.Fatal("失败时不应返回 Gateway")
	}
	if step := Step(err); step != "config" {
		t.Fatalf("步骤名 = %q, 期望 config（err=%v）", step, err)
	}
	if !strings.Contains(err.Error(), "APP_SECRET") {
		t.Fatalf("error 应来自 config.Load 的 APP_SECRET 校验：%v", err)
	}
}

// 显式 Config 优先于环境变量：同一个坏环境，走显式配置就应当在 postgres 步骤失败，
// 而不是在 config 步骤失败。
func TestBuildExplicitConfigBeatsEnvironment(t *testing.T) {
	t.Setenv("CHIRON_DEPLOY_MODE", config.DeployModeDesktop)
	t.Setenv("APP_SECRET", "short")

	_, err := Build(Options{
		LifecycleCtx: context.Background(),
		Config:       testConfig(t, unreachableDSN),
	})
	if err == nil {
		t.Fatal("期望 postgres 失败")
	}
	if step := Step(err); step != "postgres" {
		t.Fatalf("步骤名 = %q, 期望 postgres —— 显式 Config 被 config.Load() 覆盖了？（err=%v）", step, err)
	}
}

// LifecycleCtx 是必填：nil 不能静默退化成 Background，否则后台任务永远收不回来。
func TestBuildRejectsNilLifecycle(t *testing.T) {
	_, err := Build(Options{Config: testConfig(t, unreachableDSN)})
	if step := Step(err); step != "lifecycle" {
		t.Fatalf("步骤名 = %q, 期望 lifecycle（err=%v）", step, err)
	}
}

// Options 里的显式连接信息必须覆盖 Config，否则 4f 传 launcher 的 runtime-state 就是白传。
func TestBuildExplicitDNSStringWins(t *testing.T) {
	cfg := testConfig(t, "")
	_, err := Build(Options{LifecycleCtx: context.Background(), Config: cfg, PostgresDSN: unreachableDSN})
	if step := Step(err); step != "postgres" {
		t.Fatalf("步骤名 = %q, 期望 postgres（err=%v）", step, err)
	}
	if cfg.PostgresDSN != "" {
		t.Fatalf("不应改写调用方的 Config，实际 PostgresDSN = %q", cfg.PostgresDSN)
	}
}

// MigrationsDir 必须落到 MIGRATIONS_DIR：db.MigrationsDir() 只认这个环境变量，
// 否则它会按 chiron-desktop.exe 的相对路径找 migrations/versions 并失败。
func TestBuildAppliesMigrationsDir(t *testing.T) {
	t.Setenv(config.MigrationsDirEnv, "")
	dir := t.TempDir()

	_, err := Build(Options{
		LifecycleCtx:  context.Background(),
		Config:        testConfig(t, unreachableDSN),
		MigrationsDir: dir,
	})
	if step := Step(err); step != "postgres" {
		t.Fatalf("步骤名 = %q, 期望 postgres（err=%v）", step, err)
	}
	if got := os.Getenv(config.MigrationsDirEnv); got != dir {
		t.Fatalf("%s = %q, 期望 %q", config.MigrationsDirEnv, got, dir)
	}
}

// Shutdown 必须幂等且按登记的反序收尾；某一步 panic 不能把壳带走。
func TestShutdownIdempotentAndReverseOrder(t *testing.T) {
	gw := &Gateway{lifecycle: context.Background()}
	var got []string
	for _, name := range []string{"postgres", "redis", "hub", "background"} {
		name := name
		gw.add(name, func() { got = append(got, name) })
	}

	gw.Shutdown()
	gw.Shutdown() // 第二次必须什么都不做

	want := []string{"background", "hub", "redis", "postgres"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("收尾顺序 = %v, 期望 %v", got, want)
	}
}

func TestShutdownSurvivesPanickingCleanup(t *testing.T) {
	gw := &Gateway{lifecycle: context.Background()}
	reached := false
	gw.add("postgres", func() { reached = true })
	gw.add("boom", func() { panic("cleanup 炸了") })

	gw.Shutdown()
	if !reached {
		t.Fatal("前一步 panic 后，后面的收尾步骤没有执行")
	}
}

// Handler() 是给 4f 做「两态共用同一棵树」断言用的：必须返回同一个实例。
func TestHandlerReturnsSameTree(t *testing.T) {
	mux := http.NewServeMux()
	gw := &Gateway{handler: mux}
	if gw.Handler() != mux || gw.Handler() != gw.Handler() {
		t.Fatal("Handler() 必须返回同一个实例")
	}
	var nilGateway *Gateway
	if nilGateway.Handler() != nil {
		t.Fatal("nil Gateway 的 Handler() 必须是 nil")
	}
}

func TestStepAndSchemaDriftMessages(t *testing.T) {
	if Step(errors.New("别的包的错")) != "" {
		t.Fatal("非 gatewayboot 的 error 应返回空步骤名")
	}
	wrapped := &stepError{Step: "redis", Err: errors.New("dial tcp")}
	if !strings.HasPrefix(wrapped.Error(), "redis: ") {
		t.Fatalf("error 文本 = %q", wrapped.Error())
	}
	if !errors.Is(wrapped, wrapped.Err) {
		t.Fatal("stepError 必须能被 errors.Is/As 穿透")
	}

	cases := []struct {
		drift *SchemaDrift
		want  string
	}{
		{&SchemaDrift{Expected: "abc", Actual: "def", Reason: SchemaDriftRevision}, "不匹配"},
		{&SchemaDrift{Reason: SchemaDriftMissingTables, Missing: []string{"users"}}, "users"},
		{&SchemaDrift{Reason: SchemaDriftUnverified, Detail: "db 挂了"}, "db 挂了"},
	}
	for _, c := range cases {
		if msg := c.drift.Error(); !strings.Contains(msg, c.want) {
			t.Fatalf("%+v 的 error 文本 = %q, 期望包含 %q", c.drift, msg, c.want)
		}
	}
}
