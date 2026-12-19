package stack

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/isolation"
)

// Go 原生的本地栈：PostgreSQL + Redis 由本进程直接拉起，不再经过
// `desktop-local`（3 817 行 Python）。
//
// 目标形态（见 docs/plans.md §3）：
//
//	<resources>/pg/bin/{initdb,pg_ctl,postgres,pg_isready}.exe
//	<resources>/redis/redis-server.exe
//	<userData>/local/pg      ← 数据目录（initdb 产物）
//	<userData>/local/redis   ← 数据目录 + 生成的服务端 conf
//
// 与 Python 版的**行为对齐点**（照抄而不是重新设计）：
//
//	initdb 用 `-A scram-sha-256` + 随机口令（旧版是 `-A trust`，已淘汰），
//	只监听 127.0.0.1；Redis 同样只监听 loopback 并加 requirepass
//	超级用户固定 `postgres`
//	Redis 只监听 127.0.0.1，`appendonly no` + `save ""`（本地缓存不落盘）
//	端口动态分配，写回 LauncherInfo 供网关与前端使用
//
// 与 Python 版的**有意差异**：不再有 `embedded-pack` / `unix socket` 分支——
// 那是 `embedded_postgres` 这个 PyPI 包带来的形态，Go 侧只做 TCP + 显式端口。

const (
	// LocalPGDirname 是 PG 数据目录名（相对 <userData>/local）。
	LocalPGDirname = "pg"
	// LocalRedisDirname 是 Redis 数据目录名。
	LocalRedisDirname = "redis"
	// LocalPGSuperuser 是 initdb 建出来的超级用户（与 Python 版一致）。
	LocalPGSuperuser = "postgres"
	// LocalPGDatabase 是应用库名。
	LocalPGDatabase = "chiron"
	// LocalPGReadyTimeout 是等待 PG 接受连接的上限。
	LocalPGReadyTimeout = 60 * time.Second
	// LocalRedisReadyTimeout 是等待 Redis 应答 PING 的上限。
	LocalRedisReadyTimeout = 20 * time.Second
)

// PGBinaries 是一套 PostgreSQL 客户端/服务端可执行文件。
type PGBinaries struct {
	Dir      string
	Initdb   string
	Postgres string
	PgcTL    string
	PSQL     string
	PgDump   string
	IsReady  string
}

// RedisBinary 是 Redis 服务端可执行文件。
type RedisBinary struct {
	Path string
}

// LocalPGBinaries 在 resources 下找 PG 可执行文件。
//
// 目录形状固定为 `<resources>/pg/bin/`。四个文件缺一不可：
// 少了 `pg_isready` 就没法做就绪探测，少了 `pg_ctl` 就没法优雅停止。
func LocalPGBinaries(resourcesDir string) (PGBinaries, error) {
	root := strings.TrimSpace(resourcesDir)
	if root == "" {
		return PGBinaries{}, errors.New("resources 目录为空")
	}
	binDir := filepath.Join(root, "pg", "bin")
	exe := func(name string) string { return filepath.Join(binDir, name) }
	paths := PGBinaries{
		Dir:      binDir,
		Initdb:   exe("initdb.exe"),
		Postgres: exe("postgres.exe"),
		PgcTL:    exe("pg_ctl.exe"),
		PSQL:     exe("psql.exe"),
		PgDump:   exe("pg_dump.exe"),
		IsReady:  exe("pg_isready.exe"),
	}
	for _, required := range []string{paths.Initdb, paths.Postgres, paths.PgcTL, paths.IsReady} {
		if !fileExists(required) {
			return PGBinaries{}, fmt.Errorf("随包 PostgreSQL 缺少 %s", filepath.Base(required))
		}
	}
	return paths, nil
}

// LocalRedisBinary 在 resources 下找 Redis 服务端。
func LocalRedisBinary(resourcesDir string) (RedisBinary, error) {
	root := strings.TrimSpace(resourcesDir)
	if root == "" {
		return RedisBinary{}, errors.New("resources 目录为空")
	}
	candidate := filepath.Join(root, "redis", "redis-server.exe")
	if !fileExists(candidate) {
		return RedisBinary{}, fmt.Errorf("随包 Redis 缺少 %s", filepath.Base(candidate))
	}
	return RedisBinary{Path: candidate}, nil
}

// LocalPGDataDir 返回 PG 数据目录。
func LocalPGDataDir(userDataDir string) string {
	return filepath.Join(userDataDir, "local", LocalPGDirname)
}

// LocalRedisDataDir 返回 Redis 数据目录。
func LocalRedisDataDir(userDataDir string) string {
	return filepath.Join(userDataDir, "local", LocalRedisDirname)
}

// BuildInitdbArgs 构造 initdb 参数。
//
// **认证方式是 scram-sha-256，口令由 --pwfile 提供**：
// 早期版本用 `-A trust`，等于「本机任意进程都能以超级用户连库」。
// 只监听 127.0.0.1 挡不住同用户的其它进程，而桌面机器上同用户进程
// 恰恰是最不可信的（任何下载的二进制都以该用户运行）。
//
// 口令文件由调用方创建并在 initdb 结束后删除；这里只接收路径。
func BuildInitdbArgs(dataDir, passwordFile string) []string {
	return []string{
		"-D", dataDir,
		"-U", LocalPGSuperuser,
		"-A", "scram-sha-256",
		"--pwfile=" + passwordFile,
		"-E", "UTF8",
		"--locale=C",
	}
}

// BuildPostgresArgs 构造 postgres 前台进程参数。
func BuildPostgresArgs(dataDir string, port int) []string {
	return []string{
		"-D", dataDir,
		"-p", strconv.Itoa(port),
		"-c", "listen_addresses=127.0.0.1",
		// 桌面场景：单用户、可重放。关掉 full_page_writes 与 fsync 能明显
		// 提升首次建库与迁移的速度，代价是断电时可能损坏——本地库可从快照重建。
		"-c", "fsync=off",
		"-c", "full_page_writes=off",
		"-c", "synchronous_commit=off",
	}
}

// BuildPGStopArgs 构造优雅停止参数。
func BuildPGStopArgs(dataDir string) []string {
	return []string{"-D", dataDir, "-m", "fast", "stop"}
}

// BuildPGDSN 构造连接串（scram-sha-256 口令认证）。
//
// 口令为空时保留无口令形式，只用于**迁移旧 trust 数据目录**：
// 连接成功后立刻 ALTER ROLE 设口令并改写 pg_hba。正常连接必须带口令。
//
// 显式 sslmode=disable：本地栈只监听 127.0.0.1，TLS 没有可信对象。
// 不写时 pgx 默认 prefer，每次连接都会先做一次必然失败的 TLS
// 握手，既慢又会把 "server refused TLS connection" 混进真正的错误里。
func BuildPGDSN(port int, database, password string) string {
	if strings.TrimSpace(database) == "" {
		database = LocalPGDatabase
	}
	userinfo := LocalPGSuperuser
	if password != "" {
		userinfo = url.UserPassword(LocalPGSuperuser, password).String()
	}
	return "postgresql://" + userinfo + "@127.0.0.1:" + strconv.Itoa(port) + "/" + database + "?sslmode=disable"
}

// PGDataInitialized 判断数据目录是否已经 initdb 过。
//
// 判据是 `PG_VERSION` 文件：initdb 最后一步才写它，所以它的存在
// 等价于「目录可用」。直接看目录非空是错的（日志文件也会让它非空）。
func PGDataInitialized(dataDir string) bool {
	return fileExists(filepath.Join(dataDir, "PG_VERSION"))
}

// RedisConf 生成 Redis 服务端配置。
//
// **必须写 requirepass**：只监听 loopback 不等于安全，同用户的任意进程
// 都能读本地缓存（会话、任务队列、OAuth state）。口令与 PG 口令一样
// 由 stack 生成并 0600 落盘。
//
// **路径必须写相对路径**：随包的 redis-server 是 msys（Cygwin）构建，
// 它按 POSIX 规则解析路径——传 `D:\...` 会被拼成 `/cygdrive/d/.../D:\...`
// 然后报「找不到配置文件」。所以进程以数据目录为工作目录启动，
// 配置里只写 `./` 与裸文件名。
//
// 用配置文件而不是命令行开关：Windows 下参数过长容易被截断，
// 且端口/目录/日志要找得到（出问题时用户能直接看）。
func RedisConf(port int, password string) string {
	var b strings.Builder
	b.WriteString("# 由 Chiron Desktop 生成，随进程生命周期存在\n")
	b.WriteString("bind 127.0.0.1\n")
	b.WriteString("protected-mode yes\n")
	b.WriteString("port " + strconv.Itoa(port) + "\n")
	if password != "" {
		b.WriteString("requirepass " + password + "\n")
	}
	b.WriteString("dir ./\n")
	b.WriteString("appendonly no\n")
	b.WriteString("save \"\"\n")
	b.WriteString("maxmemory 256mb\n")
	b.WriteString("maxmemory-policy allkeys-lru\n")
	b.WriteString("logfile ./redis.log\n")
	return b.String()
}

// BuildRedisArgs 构造 redis-server 参数。
//
// 只给一个裸文件名：进程的工作目录就是数据目录（见 RedisConf 的说明）。
func BuildRedisArgs() []string {
	return []string{"redis.conf"}
}

// RedisAddr 返回 Redis 监听地址。
func RedisAddr(port int) string {
	return "127.0.0.1:" + strconv.Itoa(port)
}

// WaitTCPReady 等一个 TCP 端口可连接。
func WaitTCPReady(ctx context.Context, addr string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		dialer := net.Dialer{Timeout: time.Second}
		conn, err := dialer.DialContext(ctx, "tcp", addr)
		if err == nil {
			_ = conn.Close()
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%s 在 %s 内没有就绪：%w", addr, timeout, err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// managedProc 是一个受管子进程。
type managedProc struct {
	name    string
	cmd     *exec.Cmd
	done    chan struct{}
	waitErr error
	// lease 是 KILL_ON_JOB_CLOSE 作业句柄：父进程崩溃时由操作系统兜底杀子进程。
	lease *isolation.Job
}

// startManaged 启动一个隐藏窗口的子进程并开始等待。
func startManaged(ctx context.Context, name, exe string, args, env []string, dir string) (*managedProc, error) {
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Dir = dir
	if env != nil {
		cmd.Env = env
	}
	hideWindow(cmd)
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("%s 启动失败：%w", name, err)
	}
	p := &managedProc{name: name, cmd: cmd, done: make(chan struct{})}
	go func() {
		p.waitErr = cmd.Wait()
		close(p.done)
	}()
	p.lease = attachKillOnCloseLease(cmd.Process.Pid)
	return p, nil
}

// Running 判断进程是否还在跑。
func (p *managedProc) Running() bool {
	if p == nil {
		return false
	}
	select {
	case <-p.done:
		return false
	default:
		return true
	}
}

// Stop 结束子进程：先请它自己退，超时再强杀。
func (p *managedProc) Stop(grace time.Duration) {
	if p == nil {
		return
	}
	defer p.closeLease()
	if p.cmd == nil || p.cmd.Process == nil {
		return
	}
	if !p.Running() {
		return
	}
	_ = p.cmd.Process.Signal(os.Interrupt)
	select {
	case <-p.done:
	case <-time.After(grace):
		_ = p.cmd.Process.Kill()
		<-p.done
	}
}

// closeLease 释放作业句柄。KILL_ON_JOB_CLOSE 会顺带杀掉仍在运行的子进程。
func (p *managedProc) closeLease() {
	if p == nil || p.lease == nil {
		return
	}
	_ = p.lease.Close()
	p.lease = nil
}

// LocalStackOptions 是启动本地栈的输入。
type LocalStackOptions struct {
	ResourcesDir string
	UserDataDir  string
	// RepoRoot 用于开发态定位 `migrations/sql`。
	RepoRoot string
	// OnLog 收到阶段日志（与 Python 引导器的 note 等价）。
	OnLog func(string)
}

// nativeStack 是已启动的句柄。
type nativeStack struct {
	pg        *managedProc
	redis     *managedProc
	pgData    string
	rdData    string
	info      LauncherInfo
	binaries  PGBinaries
	migration map[string]any
}

// StartLocalEnvironment 用 Go 拉起 PG 与 Redis，返回与 Python 引导器同形的
// `LauncherInfo`。
//
// 顺序是固定的，且**每一步失败都要回滚**：
//
//	initdb（仅首次）→ 起 postgres → 等 TCP → 建库 → 起 redis → 等 PING
//
// 回滚的理由很实际：半启动的栈会让下一次启动看到「目录非空但连不上」，
// 那是最难排查的状态。
func StartLocalEnvironment(ctx context.Context, opt LocalStackOptions) (*nativeStack, error) {
	started := time.Now()
	logf := func(format string, args ...any) {
		if opt.OnLog != nil {
			opt.OnLog(fmt.Sprintf(format, args...))
		}
	}

	binaries, err := LocalPGBinaries(opt.ResourcesDir)
	if err != nil {
		return nil, stackError(CodeMissingBinaries, "local-pg-binaries", err)
	}
	redisBin, err := LocalRedisBinary(opt.ResourcesDir)
	if err != nil {
		return nil, stackError(CodeMissingBinaries, "local-redis-binary", err)
	}
	if err := VerifyBinaryContract(opt.ResourcesDir); err != nil {
		if errors.Is(err, ErrBinaryLockMissing) {
			logf("未找到 %s：跳过二进制契约校验（开发态；发布包应包含）", BinaryLockName)
		} else {
			return nil, err
		}
	}

	pgData := LocalPGDataDir(opt.UserDataDir)
	redisData := LocalRedisDataDir(opt.UserDataDir)
	if err := os.MkdirAll(pgData, 0o755); err != nil {
		return nil, stackError(CodeDataDirUnavailable, "create-pg-data-dir", err)
	}
	if err := os.MkdirAll(redisData, 0o755); err != nil {
		return nil, stackError(CodeDataDirUnavailable, "create-redis-data-dir", err)
	}

	stack := &nativeStack{pgData: pgData, rdData: redisData, binaries: binaries}

	// 本地服务口令：生成一次、0600 落盘、后续复用。
	// 两个口令分开，避免「读到其中一个就等于拿到另一个」。
	pgPassword, err := EnsureLocalPassword(LocalPGPasswordPath(opt.UserDataDir))
	if err != nil {
		return nil, stackError(CodeDataDirUnavailable, "ensure-pg-password", err)
	}
	redisPassword, err := EnsureLocalPassword(LocalRedisPasswordPath(opt.UserDataDir))
	if err != nil {
		return nil, stackError(CodeDataDirUnavailable, "ensure-redis-password", err)
	}

	if !PGDataInitialized(pgData) {
		logf("初始化 PostgreSQL 数据目录：%s", pgData)
		// initdb 只从文件读口令；用完立刻删除，别把明文留在数据目录里。
		pwFile, pwErr := WritePGPasswordFile(filepath.Join(opt.UserDataDir, "local"), pgPassword)
		if pwErr != nil {
			return nil, stackError(CodeInitDBFailed, "write-pg-pwfile", pwErr)
		}
		out, initErr := runCapture(ctx, binaries.Initdb, BuildInitdbArgs(pgData, pwFile), 5*time.Minute)
		_ = os.Remove(pwFile)
		if initErr != nil {
			return nil, stackError(CodeInitDBFailed, "initdb",
				fmt.Errorf("initdb 失败：%w\n%s", initErr, tailText(out, 2000)))
		}
	}

	// PG 必须自己 bind 端口，所以"选端口"与"进程真正监听"之间必然有 TOCTOU 窗口。
	// 这里用 pickAndStart 兜住：子进程提前退出（端口被抢）时**立刻**换端口重试，
	// 而不是在 60 秒超时后报一句 wait-postgres-tcp（历史现象：启动慢、最后超时）。
	var pgProc *managedProc
	pgPort, pgProc, err := pickAndStart(ctx, 3,
		PickFreePort,
		func(port int) (*managedProc, error) {
			logf("启动 PostgreSQL（端口 %d）", port)
			return startManaged(ctx, "postgres", binaries.Postgres,
				BuildPostgresArgs(pgData, port), nil, binaries.Dir)
		},
		func(port int, proc *managedProc) error {
			return WaitTCPReadyOrExit(ctx, "127.0.0.1:"+strconv.Itoa(port), proc, LocalPGReadyTimeout)
		},
	)
	if err != nil {
		stack.Stop(5 * time.Second)
		return nil, stackError(CodePGSpawnFailed, "start-postgres", err)
	}
	stack.pg = pgProc
	// 旧数据目录可能是 `-A trust`：这里补设口令并收紧 pg_hba，
	// 新目录走的是校验路径（带口令连接成功即返回）。
	if err := ensurePGAuth(ctx, pgPort, pgData, pgPassword); err != nil {
		stack.Stop(5 * time.Second)
		return nil, stackError(CodePGConnectFailed, "ensure-pg-auth", err)
	}
	if err := ensurePGDatabase(ctx, pgPort, LocalPGDatabase, pgPassword); err != nil {
		stack.Stop(5 * time.Second)
		return nil, stackError(CodePGConnectFailed, "ensure-database", err)
	}

	// 迁移：静态 SQL 由 scripts/gen_migration_sql.py 在构建期生成。
	// 目录不存在时跳过（开发态还没生成过，或旧产物里没有），
	// 但**记录一行日志**——「没有跑迁移」和「跑成功了」必须能区分。
	migration := map[string]any{}
	if dir := MigrationsDirFor(opt.ResourcesDir, opt.RepoRoot); dir != "" {
		if files, head, loadErr := LoadMigrations(dir); loadErr != nil {
			logf("迁移目录不可用（%s）：%v", dir, loadErr)
			migration["skipped"] = loadErr.Error()
		} else {
			applied, applyErr := ApplyMigrations(ctx, BuildPGDSN(pgPort, LocalPGDatabase, pgPassword), files, head)
			if applyErr != nil {
				stack.Stop(5 * time.Second)
				return nil, stackError(CodeMigrationFailed, "apply-migrations", applyErr)
			}
			logf("迁移完成：%s → %s，执行 %d 个（跳过 %d 个，%dms）",
				applied.From, applied.To, len(applied.Applied), len(applied.Skipped), applied.ElapsedMS)
			migration = map[string]any{
				"from": applied.From, "to": applied.To,
				"applied": len(applied.Applied), "skipped": len(applied.Skipped),
				"elapsedMs": applied.ElapsedMS,
			}
		}
	} else {
		logf("未找到静态迁移 SQL（migrations/sql），跳过建表")
		migration["skipped"] = "migrations/sql not found"
	}
	stack.migration = migration

	// Redis 同样必须自己 bind 端口：与 PG 一样用 pickAndStart 兜住 TOCTOU。
	// 每次尝试都要重写 redis.conf（端口写在配置里）。
	confPath := filepath.Join(redisData, "redis.conf")
	var redisProc *managedProc
	redisPort, redisProc, err := pickAndStart(ctx, 3,
		PickFreePort,
		func(port int) (*managedProc, error) {
			if writeErr := os.WriteFile(confPath, []byte(RedisConf(port, redisPassword)), 0o600); writeErr != nil {
				return nil, writeErr
			}
			logf("启动 Redis（端口 %d）", port)
			return startManaged(ctx, "redis", redisBin.Path, BuildRedisArgs(), nil, redisData)
		},
		func(port int, _ *managedProc) error {
			return waitRedisReady(ctx, port, redisPassword, LocalRedisReadyTimeout)
		},
	)
	if err != nil {
		stack.Stop(5 * time.Second)
		return nil, stackError(CodeRedisSpawnFailed, "start-redis", err)
	}
	stack.redis = redisProc
	if err := waitRedisReady(ctx, redisPort, redisPassword, LocalRedisReadyTimeout); err != nil {
		stack.Stop(5 * time.Second)
		return nil, stackError(CodeRedisStartTimeout, "wait-redis-ping", err)
	}

	stack.info = LauncherInfo{
		PgDSN:         BuildPGDSN(pgPort, LocalPGDatabase, pgPassword),
		RedisAddr:     RedisAddr(redisPort),
		RedisPassword: redisPassword,
		DataDir:       opt.UserDataDir,
		PgBackend:     "bundled",
		PgPort:        pgPort,
		RedisBackend:  "bundled",
		RedisPort:     redisPort,
		StartupMS:     int(time.Since(started).Milliseconds()),
		Migration:     migration,
	}
	return stack, nil
}

// Info 返回引导器等价信息。
func (s *nativeStack) Info() LauncherInfo {
	if s == nil {
		return LauncherInfo{}
	}
	return s.info
}

// Stop 停掉本地栈：PG 走 `pg_ctl stop`（让 checkpoint 落地），Redis 走进程信号。
func (s *nativeStack) Stop(grace time.Duration) {
	if s == nil {
		return
	}
	if s.pg != nil && s.pg.Running() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		_, _ = runCapture(ctx, s.binaries.PgcTL, BuildPGStopArgs(s.pgData), 15*time.Second)
		cancel()
		s.pg.Stop(grace)
	}
	if s.redis != nil {
		s.redis.Stop(grace)
	}
}

// runCapture 同步跑一个子进程，返回合并输出。
func runCapture(ctx context.Context, exe string, args []string, timeout time.Duration) (string, error) {
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, exe, args...)
	hideWindow(cmd)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// tailText 取文本尾部（错误信息里塞整段 initdb 输出没人看）。
func tailText(text string, n int) string {
	runes := []rune(text)
	if len(runes) <= n {
		return text
	}
	return string(runes[len(runes)-n:])
}
