package stack

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"
)

func TestBuildInitdbArgs(t *testing.T) {
	args := strings.Join(BuildInitdbArgs(`C:\data\pg`, `C:\data\pg-pw`), " ")
	for _, want := range []string{"-D C:\\data\\pg", "-U postgres", "-A scram-sha-256", "--pwfile=C:\\data\\pg-pw", "-E UTF8", "--locale=C"} {
		if !strings.Contains(args, want) {
			t.Fatalf("initdb 参数缺少 %q：%s", want, args)
		}
	}
	if strings.Contains(args, "-A trust") || strings.Contains(args, " trust ") {
		t.Fatalf("initdb 不允许再使用 trust：%s", args)
	}
}

func TestBuildPostgresArgs(t *testing.T) {
	args := strings.Join(BuildPostgresArgs(`C:\data\pg`, 55432), " ")
	for _, want := range []string{"-p 55432", "listen_addresses=127.0.0.1"} {
		if !strings.Contains(args, want) {
			t.Fatalf("postgres 参数缺少 %q：%s", want, args)
		}
	}
	// trust 认证必须与 loopback 监听成对出现，不能只留下其中一半。
	if !strings.Contains(args, "listen_addresses=127.0.0.1") {
		t.Fatal("必须限制只监听 127.0.0.1")
	}
}

func TestBuildPGDSN(t *testing.T) {
	const password = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	if got := BuildPGDSN(55432, "chiron", password); got != "postgresql://postgres:"+password+"@127.0.0.1:55432/chiron?sslmode=disable" {
		t.Fatalf("DSN 形状不对：%s", got)
	}
	// 空口令只用于旧 trust 目录迁移，形状必须仍然合法。
	if got := BuildPGDSN(1, "", ""); got != "postgresql://postgres@127.0.0.1:1/chiron?sslmode=disable" {
		t.Fatalf("空库名/空口令的回落不对：%s", got)
	}
}

func TestRedisConf(t *testing.T) {
	const password = "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"
	conf := RedisConf(16379, password)
	for _, want := range []string{
		"port 16379", "bind 127.0.0.1", "requirepass " + password,
		"appendonly no", `save ""`,
		"dir ./", "logfile ./redis.log", "maxmemory-policy allkeys-lru",
	} {
		if !strings.Contains(conf, want) {
			t.Fatalf("redis.conf 缺少 %q：\n%s", want, conf)
		}
	}
	if strings.Contains(RedisConf(16379, ""), "requirepass") {
		t.Fatal("空口令时不应写 requirepass")
	}
}

func TestLocalBinariesMissing(t *testing.T) {
	if _, err := LocalPGBinaries(""); err == nil {
		t.Fatal("空 resources 应当报错")
	}
	if _, err := LocalPGBinaries(t.TempDir()); err == nil {
		t.Fatal("缺少 pg/bin 应当报错")
	}
	if _, err := LocalRedisBinary(t.TempDir()); err == nil {
		t.Fatal("缺少 redis-server 应当报错")
	}
}

func TestPGDataInitialized(t *testing.T) {
	dir := t.TempDir()
	if PGDataInitialized(dir) {
		t.Fatal("空目录不该判定为已初始化")
	}
	if err := os.WriteFile(filepath.Join(dir, "PG_VERSION"), []byte("18\n"), 0o644); err != nil {
		t.Fatalf("写 PG_VERSION 失败：%v", err)
	}
	if !PGDataInitialized(dir) {
		t.Fatal("有 PG_VERSION 应当判定为已初始化")
	}
}

func TestLocalStackDirs(t *testing.T) {
	if got := LocalPGDataDir(`C:\ud`); got != filepath.Join(`C:\ud`, "local", "pg") {
		t.Fatalf("PG 数据目录不对：%s", got)
	}
	if got := LocalRedisDataDir(`C:\ud`); got != filepath.Join(`C:\ud`, "local", "redis") {
		t.Fatalf("Redis 数据目录不对：%s", got)
	}
}

// fakeNativeResources 造一个「看起来有 PG/Redis 二进制」的 resources 目录。
func fakeNativeResources(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	bin := filepath.Join(root, "pg", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatalf("建目录失败：%v", err)
	}
	for _, name := range []string{"initdb.exe", "postgres.exe", "pg_ctl.exe", "pg_isready.exe"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("stub"), 0o644); err != nil {
			t.Fatalf("写 %s 失败：%v", name, err)
		}
	}
	redisDir := filepath.Join(root, "redis")
	if err := os.MkdirAll(redisDir, 0o755); err != nil {
		t.Fatalf("建 redis 目录失败：%v", err)
	}
	if err := os.WriteFile(filepath.Join(redisDir, "redis-server.exe"), []byte("stub"), 0o644); err != nil {
		t.Fatalf("写 redis-server 失败：%v", err)
	}
	return root
}

func TestUseNativeLocalStackSelection(t *testing.T) {
	empty := t.TempDir()
	cases := []struct {
		name      string
		mode      string
		resources string
		want      bool
	}{
		{"自动 + 缺二进制 → 不可用", "", empty, false},
		{"自动 + 有二进制 → 原生", "", fakeNativeResources(t), true},
		{"强制原生（即使缺二进制）", LocalStackModeNative, empty, true},
		{"未知模式 → 不可用", "launcher", fakeNativeResources(t), false},
	}
	for _, tc := range cases {
		s := &Stack{opt: Options{ResourcesDir: tc.resources, LocalStackMode: tc.mode}}
		if got := s.useNativeLocalStack(); got != tc.want {
			t.Fatalf("%s：期望 %v，实际 %v", tc.name, tc.want, got)
		}
	}
}

// TestStackNativeLocalStack 用真实的 Stack 对象走一遍原生栈的启停。
// 需要 CHIRON_TEST_LOCAL_STACK_RESOURCES（同 TestStartLocalEnvironment）。
func TestStackNativeLocalStack(t *testing.T) {
	resources := strings.TrimSpace(os.Getenv("CHIRON_TEST_LOCAL_STACK_RESOURCES"))
	if resources == "" {
		t.Skip("未设置 CHIRON_TEST_LOCAL_STACK_RESOURCES，跳过原生栈接线测试")
	}
	dataDir := t.TempDir()
	s := New(Options{
		DataDir:        dataDir,
		ResourcesDir:   resources,
		LocalStackMode: LocalStackModeNative,
	})
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()

	info, err := s.startLocalStack(ctx)
	if err != nil {
		t.Fatalf("startLocalStack 失败：%v", err)
	}
	if info.PgBackend != "bundled" || info.PgPort <= 0 {
		t.Fatalf("返回的 LauncherInfo 不对：%+v", info)
	}
	if !s.stopLocalStack(5 * time.Second) {
		t.Fatal("stopLocalStack 应当报告已停止")
	}
	if s.nativeStack != nil {
		t.Fatal("停止后 nativeStack 应当置空")
	}
}

func TestLoadMigrations(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "0001_a.sql"), []byte("BEGIN;\nCOMMIT;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "0002_b.sql"), []byte("BEGIN;\nCOMMIT;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, MigrationHeadFile), []byte("0002_b\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	files, head, err := LoadMigrations(dir)
	if err != nil {
		t.Fatalf("加载失败：%v", err)
	}
	if head != "0002_b" || len(files) != 2 {
		t.Fatalf("结果不对：head=%s files=%d", head, len(files))
	}
	if files[0].Revision != "0001_a" || files[1].Revision != "0002_b" {
		t.Fatalf("排序不对：%+v", files)
	}

	// head 指向不存在的文件必须报错，不能猜。
	if err := os.WriteFile(filepath.Join(dir, MigrationHeadFile), []byte("9999_x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadMigrations(dir); err == nil {
		t.Fatal("head 指向不存在的文件应当报错")
	}
}

func TestMigrationsDirForFindsRepo(t *testing.T) {
	repo := t.TempDir()
	sqlDir := filepath.Join(repo, "migrations", MigrationDirname)
	if err := os.MkdirAll(sqlDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sqlDir, MigrationHeadFile), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := MigrationsDirFor("", repo); got != sqlDir {
		t.Fatalf("应当找到仓库内的迁移目录：%s", got)
	}
	if got := MigrationsDirFor(t.TempDir(), t.TempDir()); got != "" {
		t.Fatalf("找不到时应当返回空：%s", got)
	}
}

// TestApplyMigrationsOnRealPostgres 用真实 PG 跑一遍静态 SQL：
// 空库 → 执行全套 → alembic_version 等于 head → 再跑一次不再执行。
func TestApplyMigrationsOnRealPostgres(t *testing.T) {
	resources := strings.TrimSpace(os.Getenv("CHIRON_TEST_LOCAL_STACK_RESOURCES"))
	sqlDir := strings.TrimSpace(os.Getenv("CHIRON_TEST_MIGRATIONS_SQL"))
	if resources == "" || sqlDir == "" {
		t.Skip("需要 CHIRON_TEST_LOCAL_STACK_RESOURCES 与 CHIRON_TEST_MIGRATIONS_SQL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()

	userData := t.TempDir()
	// sqlDir 形如 <repo>/migrations/sql，往上两级就是仓库根。
	repoRoot := filepath.Dir(filepath.Dir(sqlDir))
	stack, err := StartLocalEnvironment(ctx, LocalStackOptions{
		ResourcesDir: resources,
		UserDataDir:  userData,
		RepoRoot:     repoRoot,
	})
	if err != nil {
		t.Fatalf("启动本地栈失败：%v", err)
	}
	defer stack.Stop(10 * time.Second)

	info := stack.Info()
	if info.Migration == nil {
		t.Fatal("应当带上迁移结果")
	}
	files, head, err := LoadMigrations(sqlDir)
	if err != nil {
		t.Fatalf("加载迁移失败：%v", err)
	}

	conn, err := pgx.Connect(ctx, info.PgDSN)
	if err != nil {
		t.Fatalf("连接失败：%v", err)
	}
	defer func() { _ = conn.Close(context.Background()) }()

	var version string
	if err := conn.QueryRow(ctx, "SELECT version_num FROM alembic_version").Scan(&version); err != nil {
		t.Fatalf("读版本号失败：%v", err)
	}
	if version != head {
		t.Fatalf("版本号应当等于 head=%s，实际 %s", head, version)
	}

	// 再跑一次：应当全部跳过。
	again, err := ApplyMigrations(ctx, info.PgDSN, files, head)
	if err != nil {
		t.Fatalf("二次迁移失败：%v", err)
	}
	if len(again.Applied) != 0 {
		t.Fatalf("二次迁移不该再执行：%+v", again.Applied)
	}
	if len(again.Skipped) != len(files) {
		t.Fatalf("二次迁移应当全部跳过：skip=%d files=%d", len(again.Skipped), len(files))
	}
}

func TestRuntimeStatePayloadCarriesPGAndRedis(t *testing.T) {
	payload := RuntimeStatePayload(RuntimeStateInput{
		InstanceID:    "inst-1",
		DataDirKey:    "key-1",
		GatewayPort:   18080,
		EnginePort:    21667,
		EngineAddress: "127.0.0.1:21667",
		Launcher: LauncherInfo{
			PgPort: 21635, PgBackend: "bundled",
			RedisPort: 21663, RedisBackend: "bundled",
		},
	})
	if payload["pgPort"] != 21635 || payload["redisPort"] != 21663 {
		t.Fatalf("顶层 pg/redis 端口不对：%+v", payload)
	}
	if payload["pgBackend"] != "bundled" || payload["redisBackend"] != "bundled" {
		t.Fatalf("后端标记不对：%+v", payload)
	}
	launcher, ok := payload["launcher"].(map[string]any)
	if !ok {
		t.Fatalf("缺 launcher 子对象：%+v", payload)
	}
	if launcher["pgPort"] != 21635 || launcher["redisPort"] != 21663 {
		t.Fatalf("launcher 子对象端口不对：%+v", launcher)
	}
	engine, ok := payload["engine"].(map[string]any)
	if !ok || engine["address"] != "127.0.0.1:21667" || engine["ok"] != true {
		t.Fatalf("engine 子对象不对：%+v", payload["engine"])
	}
	ports, ok := payload["enginePorts"].([]int)
	if !ok || len(ports) != 1 || ports[0] != 21667 {
		t.Fatalf("enginePorts 不对：%+v", payload["enginePorts"])
	}
	// 写盘 → 读回 → schema 校验必须能通过（这是跨进程契约的最后一公里）。
	dir := t.TempDir()
	written, ok := WriteRuntimeState(dir, payload)
	if !ok {
		t.Fatal("写 runtime-state 失败")
	}
	if written["schema"] != StateSchema {
		t.Fatalf("schema 应当被补成 %d：%+v", StateSchema, written["schema"])
	}
	readBack, ok := ReadRuntimeState(dir)
	if !ok {
		t.Fatal("读回失败")
	}
	// JSON 往返后数字是 float64，这里两种类型都接受。
	switch got := readBack["pgPort"].(type) {
	case int:
		if got != 21635 {
			t.Fatalf("读回的 pgPort 不对：%+v", got)
		}
	case float64:
		if got != 21635 {
			t.Fatalf("读回的 pgPort 不对：%+v", got)
		}
	default:
		t.Fatalf("读回的 pgPort 类型不对：%T", readBack["pgPort"])
	}
}

// TestStartLocalEnvironment 是**真实**集成测试：需要一套 PG/Redis 二进制，
// 通过 CHIRON_TEST_LOCAL_STACK_RESOURCES 指向一个包含
// `pg/bin/*.exe` 与 `redis/redis-server.exe` 的目录才会跑。
//
// 它验证的是 P7-1 的核心断言：Go 进程能自己把 PG 与 Redis 拉起来、
// 建好库、连得上，再停干净；第二次启动复用既有数据目录。
func TestStartLocalEnvironment(t *testing.T) {
	resources := strings.TrimSpace(os.Getenv("CHIRON_TEST_LOCAL_STACK_RESOURCES"))
	if resources == "" {
		t.Skip("未设置 CHIRON_TEST_LOCAL_STACK_RESOURCES，跳过真实本地栈测试")
	}
	userData := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()

	first, err := StartLocalEnvironment(ctx, LocalStackOptions{
		ResourcesDir: resources,
		UserDataDir:  userData,
		OnLog:        func(line string) { t.Log("stack:", line) },
	})
	if err != nil {
		t.Fatalf("首次启动失败：%v", err)
	}
	info := first.Info()
	if info.PgPort <= 0 || info.RedisPort <= 0 {
		t.Fatalf("端口没有分配：%+v", info)
	}
	if info.PgBackend != "bundled" || info.RedisBackend != "bundled" {
		t.Fatalf("后端标记不对：%+v", info)
	}

	// PG：连得上，且应用库存在。
	conn, err := pgx.Connect(ctx, info.PgDSN)
	if err != nil {
		t.Fatalf("连接应用库失败：%v", err)
	}
	var one int
	if err := conn.QueryRow(ctx, "SELECT 1").Scan(&one); err != nil || one != 1 {
		t.Fatalf("SELECT 1 失败：%v", err)
	}
	_ = conn.Close(context.Background())

	// Redis：PING。
	client := redis.NewClient(&redis.Options{Addr: info.RedisAddr, Password: info.RedisPassword})
	if err := client.Ping(ctx).Err(); err != nil {
		t.Fatalf("Redis PING 失败：%v", err)
	}
	_ = client.Close()

	first.Stop(10 * time.Second)
	if first.pg.Running() || first.redis.Running() {
		t.Fatal("停止后不该还有存活进程")
	}

	// 第二次：数据目录已初始化，不该再 initdb。
	second, err := StartLocalEnvironment(ctx, LocalStackOptions{
		ResourcesDir: resources,
		UserDataDir:  userData,
	})
	if err != nil {
		t.Fatalf("二次启动失败：%v", err)
	}
	defer second.Stop(10 * time.Second)
	if _, err := os.Stat(filepath.Join(LocalPGDataDir(userData), "PG_VERSION")); err != nil {
		t.Fatalf("数据目录应当保留：%v", err)
	}
	if second.Info().StartupMS <= 0 {
		t.Fatalf("应当记录启动耗时：%+v", second.Info())
	}
}
