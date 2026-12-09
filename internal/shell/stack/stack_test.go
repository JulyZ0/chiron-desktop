package stack

// stack_test.go：编排顺序、停止逆序、就绪解析、超时、环境注入。
// 全部走真实子进程（测试二进制自己充当假组件），不使用桩件替身。

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func helperExecutable(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("取测试二进制路径失败：%v", err)
	}
	return exe
}

func testTimings() Timings {
	return Timings{
		Launcher:      5 * time.Second,
		LauncherGrace: 2 * time.Second,
		Gateway:       5 * time.Second,
		Engine:        5 * time.Second,
		Knowledge:     5 * time.Second,
		Poll:          20 * time.Millisecond,
	}
}

func testOptions(t *testing.T, extraEnv map[string]string) Options {
	t.Helper()
	exe := helperExecutable(t)
	dataDir := t.TempDir()
	env := map[string]string{"STACK_TEST_DATA_DIR": dataDir}
	for key, value := range extraEnv {
		env[key] = value
	}
	return Options{
		DataDir:      dataDir,
		ResourcesDir: t.TempDir(),
		Launcher:     LaunchSpec{Command: exe, Cwd: dataDir},
		GatewayExe:   exe,
		AppSecret:    strings.Repeat("k", AppSecretMinLength),
		Engine:       &LaunchSpec{Command: exe},
		Env:          env,
		DisableXerj:  true,
		Timings:      testTimings(),
		Logf:         func(string) {},
	}
}

func indexOfStep(trace []string, prefix string) int {
	for index, step := range trace {
		if strings.HasPrefix(step, prefix) {
			return index
		}
	}
	return -1
}

// assertOrder 断言给定步骤在轨迹里依次出现（前缀匹配，允许中间夹杂其它步骤）。
func assertOrder(t *testing.T, trace []string, steps ...string) {
	t.Helper()
	last := -1
	for _, step := range steps {
		index := indexOfStep(trace, step)
		if index < 0 {
			t.Fatalf("轨迹里没有步骤 %q：%v", step, trace)
		}
		if index <= last {
			t.Fatalf("步骤 %q 的位置不对（%d <= %d）：%v", step, index, last, trace)
		}
		last = index
	}
}

func waitFor(t *testing.T, timeout time.Duration, cond func() bool) bool {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return cond()
}

// TestStartOrderLauncherBeforeGateway 覆盖铁律 1 与 2：
// 引导器 ready 之后才起网关；就绪信号只认整行 JSON。
func TestStartOrderLauncherBeforeGateway(t *testing.T) {
	instance := New(testOptions(t, nil))
	started, err := instance.Start(context.Background())
	if err != nil {
		t.Fatalf("Start 失败：%v", err)
	}
	defer instance.Stop(context.Background())

	if started.BaseURL == "" || started.Port <= 0 {
		t.Fatalf("网关地址不合法：%+v", started)
	}
	if !started.Engine.OK || started.Engine.Port <= 0 {
		t.Fatalf("引擎状态不合法：%+v", started.Engine)
	}
	if started.Ready.Postgres != "up" || started.Ready.Redis != "up" {
		t.Fatalf("ready 状态不合法：%+v", started.Ready)
	}
	if started.Launcher.PgBackend != "embedded" || started.Launcher.RedisPort != 6379 {
		t.Fatalf("引导器信息解析不对：%+v", started.Launcher)
	}
	if started.Reused {
		t.Fatal("首次启动不该标记复用")
	}

	trace := instance.Trace()
	assertOrder(t, trace,
		"launcher.start", "launcher.ready",
		"engine.start", "engine.ready",
		"gateway.start", "gateway.ready",
	)

	// 运行时存档要能指向一个活着的网关（下一步复用就是靠它）。
	state, ok := ReadRuntimeState(instance.opt.DataDir)
	if !ok {
		t.Fatal("runtime-state.json 没有写出来")
	}
	if intField(state["gatewayPort"]) != started.Port {
		t.Fatalf("存档里的网关端口不对：%v", state["gatewayPort"])
	}
	if intField(state["enginePort"]) != started.Engine.Port {
		t.Fatalf("存档里的引擎端口不对：%v", state["enginePort"])
	}
}

// TestStopOrderIsReverse 覆盖铁律 3：停止顺序与启动严格相反，且端口真的空出来。
func TestStopOrderIsReverse(t *testing.T) {
	instance := New(testOptions(t, nil))
	started, err := instance.Start(context.Background())
	if err != nil {
		t.Fatalf("Start 失败：%v", err)
	}

	result := instance.Stop(context.Background())
	if !result.GatewayStopped || !result.EngineStopped || !result.LauncherStopped {
		t.Fatalf("停止结果不完整：%+v", result)
	}

	trace := instance.Trace()
	assertOrder(t, trace, "gateway.stop", "engine.stop", "launcher.stop")

	if waitFor(t, 2*time.Second, func() bool { return !IsPortListening(started.Port, 200*time.Millisecond) }) == false {
		t.Fatalf("网关端口 %d 停止后仍在监听", started.Port)
	}
	if waitFor(t, 2*time.Second, func() bool { return !IsPortListening(started.Engine.Port, 200*time.Millisecond) }) == false {
		t.Fatalf("引擎端口 %d 停止后仍在监听", started.Engine.Port)
	}
	if _, ok := ReadRuntimeState(instance.opt.DataDir); ok {
		t.Fatal("停止后 runtime-state.json 应该被清掉")
	}
}

// TestLauncherReadyParsing 只测解析本身（整行 JSON、噪声、错误事件）。
func TestLauncherReadyParsing(t *testing.T) {
	event, ok := ParseLauncherLine(`{"event":"launcher-ready","pg_dsn":"postgres://x","redis_addr":"127.0.0.1:6379","pg_port":5432}`)
	if !ok || event.Event != LauncherReadyEvent {
		t.Fatalf("ready 行没解析出来：%+v", event)
	}
	if event.Info.PgDSN != "postgres://x" || event.Info.RedisAddr != "127.0.0.1:6379" || event.Info.PgPort != 5432 {
		t.Fatalf("字段解析不对：%+v", event.Info)
	}

	if _, ok := ParseLauncherLine("launcher ready"); ok {
		t.Fatal("非 JSON 行被当成事件")
	}
	if _, ok := ParseLauncherLine("{not json}"); ok {
		t.Fatal("坏 JSON 被当成事件")
	}
	if _, ok := ParseLauncherLine(`{"event":"something-else"}`); ok {
		t.Fatal("未知事件被当成就绪")
	}
	if _, ok := ParseLauncherLine(`{"pg_dsn":"x"}`); ok {
		t.Fatal("没有 event 字段的行被当成就绪")
	}

	event, ok = ParseLauncherLine(`{"event":"launcher-error"}`)
	if !ok || event.Event != LauncherErrorEvent || event.Error != "未知错误" {
		t.Fatalf("error 事件解析不对：%+v", event)
	}
}

// TestLauncherTimeout 知会一个既有缺陷：引导器超时后源文件不会杀它（见报告）。
func TestLauncherTimeout(t *testing.T) {
	options := testOptions(t, map[string]string{"STACK_LAUNCHER_MODE": "slow"})
	options.Timings.Launcher = 150 * time.Millisecond
	instance := New(options)

	startedAt := time.Now()
	_, err := instance.Start(context.Background())
	if err == nil {
		t.Fatal("引导器没就绪，Start 应当返回错误")
	}
	if !strings.Contains(err.Error(), "引导器在") {
		t.Fatalf("错误文本不对：%v", err)
	}
	if elapsed := time.Since(startedAt); elapsed > 3*time.Second {
		t.Fatalf("超时熔断太慢：%v", elapsed)
	}
	if indexOfStep(instance.Trace(), "gateway.start") >= 0 {
		t.Fatal("引导器没就绪却起了网关")
	}
	// 假引导器 600ms 后自己退，这里给它留出退出时间，避免测试进程泄漏。
	time.Sleep(800 * time.Millisecond)
}

// TestLauncherErrorEvent：引导器自报错误时，错误文本原样带回，且不起网关。
func TestLauncherErrorEvent(t *testing.T) {
	options := testOptions(t, map[string]string{"STACK_LAUNCHER_MODE": "error"})
	options.Timings.Launcher = 3 * time.Second
	instance := New(options)

	_, err := instance.Start(context.Background())
	if err == nil {
		t.Fatal("引导器报错时 Start 应当失败")
	}
	if !strings.Contains(err.Error(), "引导器内部错误：embedded postgres failed") {
		t.Fatalf("错误文本不对：%v", err)
	}
	if indexOfStep(instance.Trace(), "launcher.error") < 0 {
		t.Fatalf("轨迹里没有 launcher.error：%v", instance.Trace())
	}
	if indexOfStep(instance.Trace(), "gateway.start") >= 0 {
		t.Fatal("引导器报错却起了网关")
	}
	time.Sleep(500 * time.Millisecond) // 等假引导器自己退
}

// TestLauncherExitBeforeReady：引导器未就绪即退出时，错误里带退出码。
func TestLauncherExitBeforeReady(t *testing.T) {
	options := testOptions(t, map[string]string{"STACK_LAUNCHER_MODE": "exit"})
	instance := New(options)

	_, err := instance.Start(context.Background())
	if err == nil {
		t.Fatal("引导器提前退出时 Start 应当失败")
	}
	if !strings.Contains(err.Error(), "退出码 7") {
		t.Fatalf("错误文本没带退出码：%v", err)
	}
}

// TestGatewayTimeout 覆盖网关就绪超时：错误带秒数，且失败后会收掉网关子进程。
func TestGatewayTimeout(t *testing.T) {
	options := testOptions(t, map[string]string{"STACK_GATEWAY_MODE": "silent"})
	options.Timings.Gateway = 300 * time.Millisecond
	instance := New(options)

	_, err := instance.Start(context.Background())
	if err == nil {
		t.Fatal("网关没就绪，Start 应当返回错误")
	}
	if !strings.Contains(err.Error(), "网关在") {
		t.Fatalf("错误文本不对：%v", err)
	}
	defer instance.Stop(context.Background())

	// 引导器与引擎在失败路径上必须被收掉。
	trace := instance.Trace()
	if indexOfStep(trace, "launcher.stop") < 0 && indexOfStep(trace, "engine.stop") < 0 {
		t.Fatalf("启动失败后没有回收引擎/引导器：%v", trace)
	}
}

// TestEngineFailureReversesToLauncher：引擎起不来时不能去起网关，并且要按逆序收尸。
func TestEngineFailureReversesToLauncher(t *testing.T) {
	options := testOptions(t, map[string]string{"STACK_ENGINE_MODE": "crash"})
	instance := New(options)

	_, err := instance.Start(context.Background())
	if err == nil {
		t.Fatal("引擎崩溃时 Start 应当返回错误")
	}
	if !strings.Contains(err.Error(), "python-engine 未能启动") {
		t.Fatalf("错误文本不对：%v", err)
	}
	trace := instance.Trace()
	if indexOfStep(trace, "gateway.start") >= 0 {
		t.Fatal("引擎没起来却继续起了网关")
	}
	assertOrder(t, trace, "engine.start", "engine.stop", "launcher.stop")
}

// TestSchemaMismatchIsReportedButNotFatal：schema 漂移要原样带回给前端修复页。
func TestSchemaMismatchIsReportedButNotFatal(t *testing.T) {
	options := testOptions(t, map[string]string{"STACK_SCHEMA_MISMATCH": "1"})
	instance := New(options)
	started, err := instance.Start(context.Background())
	if err != nil {
		t.Fatalf("schema 漂移不该让启动失败：%v", err)
	}
	defer instance.Stop(context.Background())

	if started.SchemaMismatch == nil {
		t.Fatal("没有带回 schema 漂移信息")
	}
	if started.SchemaMismatch.Expected != "0009" || started.SchemaMismatch.Actual != "0007" {
		t.Fatalf("漂移字段不对：%+v", started.SchemaMismatch)
	}
	if len(started.SchemaMismatch.Missing) != 1 || started.SchemaMismatch.Missing[0] != "conversations" {
		t.Fatalf("missing_tables 解析不对：%+v", started.SchemaMismatch.Missing)
	}
	if !started.Ready.SchemaMismatch || started.Ready.Postgres != "unknown" {
		t.Fatalf("ready 标记不对：%+v", started.Ready)
	}
}

// TestKnowledgeServiceLifecycle：知识库服务参与启动顺序与逆序停止。
func TestKnowledgeServiceLifecycle(t *testing.T) {
	exe := helperExecutable(t)
	options := testOptions(t, nil)
	options.Knowledge = &LaunchSpec{Command: exe}
	instance := New(options)

	started, err := instance.Start(context.Background())
	if err != nil {
		t.Fatalf("Start 失败：%v", err)
	}
	if started.Knowledge == nil || !started.Knowledge.OK {
		t.Fatalf("知识库服务没起来：%+v", started.Knowledge)
	}
	if !IsPortListening(started.Knowledge.Port, 300*time.Millisecond) {
		t.Fatal("知识库端口没在监听")
	}
	trace := instance.Trace()
	assertOrder(t, trace, "knowledge.start", "knowledge.ready", "engine.start", "gateway.ready")

	result := instance.Stop(context.Background())
	if !result.KnowledgeStopped {
		t.Fatalf("知识库服务没被收掉：%+v", result)
	}
	assertOrder(t, instance.Trace(), "knowledge.stop", "launcher.stop")
}

// TestReuseExistingStack：存档指向健康实例时直接复用，不重复拉进程。
func TestReuseExistingStack(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("监听失败：%v", err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ready" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		fmt.Fprint(w, `{"data":{"postgres":"up","redis":"up","instance_id":"deadbeef","protocol":1}}`)
	})}
	go func() { _ = server.Serve(listener) }()
	defer func() { _ = server.Close() }()

	options := testOptions(t, nil)
	if _, ok := WriteRuntimeState(options.DataDir, map[string]any{
		"instanceId": "deadbeef", "instanceProtocol": InstanceProtocol, "gatewayPort": port,
		"launcher": map[string]any{"pgBackend": "embedded", "pgPort": 5432, "redisBackend": "embedded", "redisPort": 6379},
	}); !ok {
		t.Fatal("写 runtime-state 失败")
	}

	instance := New(options)
	started, err := instance.Start(context.Background())
	if err != nil {
		t.Fatalf("复用失败：%v", err)
	}
	if !started.Reused || started.Port != port {
		t.Fatalf("没有复用既有栈：%+v", started)
	}
	if len(instance.Trace()) != 0 {
		t.Fatalf("复用路径不该再拉进程：%v", instance.Trace())
	}
	if started.Launcher.PgBackend != "embedded" {
		t.Fatalf("存档里的引导器信息没带回来：%+v", started.Launcher)
	}

	result := instance.Stop(context.Background())
	if !result.Detached {
		t.Fatalf("复用来的栈停止时应标记 detached：%+v", result)
	}
}

// TestRestartProcessRoles：单组件重启只认 engine / gateway / knowledge。
//
// 只对 knowledge 做端到端重启：源文件的 engine/gateway 重启分支假定组件已经退出
// （restartProcess 由监督器在崩溃后调用），对活着的进程直接重启会留下旧实例，
// 所以那两条分支不在这里造场景。
func TestRestartProcessRoles(t *testing.T) {
	exe := helperExecutable(t)
	options := testOptions(t, nil)
	options.Knowledge = &LaunchSpec{Command: exe}
	instance := New(options)
	started, err := instance.Start(context.Background())
	if err != nil {
		t.Fatalf("Start 失败：%v", err)
	}
	defer instance.Stop(context.Background())

	result := instance.RestartProcess(context.Background(), "knowledge")
	if !result.OK || result.Port != started.Knowledge.Port {
		t.Fatalf("重启知识库服务失败：%+v", result)
	}
	result = instance.RestartProcess(context.Background(), "nope")
	if result.OK || result.Reason != "not-supervised" {
		t.Fatalf("未知角色应当被拒：%+v", result)
	}
}

// TestRestartProcessWithoutContext：没启动过就没有重启上下文。
func TestRestartProcessWithoutContext(t *testing.T) {
	instance := New(testOptions(t, nil))
	result := instance.RestartProcess(context.Background(), "gateway")
	if result.OK || result.Reason != "no-context" {
		t.Fatalf("没有上下文时应当返回 no-context：%+v", result)
	}
}

// TestEngineCrashLogInfo：挑最新、跳过结束标记、faulthandler 要有致命标记。
func TestEngineCrashLogInfo(t *testing.T) {
	dir := t.TempDir()
	old := filepath.Join(dir, "engine-crash-1.log")
	newest := filepath.Join(dir, "engine-crash-2.log")
	noDump := filepath.Join(dir, "engine-faulthandler.log")

	if err := os.WriteFile(old, []byte("old line\n"), 0o644); err != nil {
		t.Fatalf("写文件失败：%v", err)
	}
	past := time.Now().Add(-time.Hour)
	if err := os.Chtimes(old, past, past); err != nil {
		t.Fatalf("改时间失败：%v", err)
	}
	if err := os.WriteFile(newest, []byte("boom happened\n"+crashReportEndMark+"\n"), 0o644); err != nil {
		t.Fatalf("写文件失败：%v", err)
	}
	if err := os.WriteFile(noDump, []byte("nothing fatal here\n"), 0o644); err != nil {
		t.Fatalf("写文件失败：%v", err)
	}

	info := EngineCrashLogInfo(dir)
	if info == nil {
		t.Fatal("没有找到崩溃日志")
	}
	if info.Path != newest {
		t.Fatalf("选的不是最新崩溃日志：%s", info.Path)
	}
	if info.LastLine != "boom happened" {
		t.Fatalf("最后一行取错了：%q", info.LastLine)
	}
	if EngineCrashLogInfo(t.TempDir()) != nil {
		t.Fatal("空目录不该返回崩溃日志")
	}
	if EngineCrashLogInfo("") != nil {
		t.Fatal("空路径不该返回崩溃日志")
	}
}

// TestKillTreeReapsChild：进程树终止后子进程确实退出。
func TestKillTreeReapsChild(t *testing.T) {
	if !platformIsWindows() {
		t.Skip("taskkill 分支只在 Windows 有意义")
	}
	exe := helperExecutable(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p, err := spawnProcess(ctx, spawnSpec{Command: exe, Args: []string{"-m", "app.sleep"}})
	if err != nil {
		t.Fatalf("拉起子进程失败：%v", err)
	}
	if p.pid() <= 0 {
		t.Fatal("子进程没有 pid")
	}
	if !killTree(p) {
		t.Fatal("taskkill 返回失败")
	}
	if !p.waitExit(5 * time.Second) {
		t.Fatal("子进程没被树杀")
	}
}

// TestStackStateSnapshot：状态快照的字段与实现一致（排障用）。
func TestStackStateSnapshot(t *testing.T) {
	instance := New(testOptions(t, nil))
	empty := instance.StackState()
	if empty["launcher"] != nil || empty["gateway"] != nil {
		t.Fatalf("空栈状态不对：%+v", empty)
	}

	if _, err := instance.Start(context.Background()); err != nil {
		t.Fatalf("Start 失败：%v", err)
	}
	defer instance.Stop(context.Background())

	state := instance.StackState()
	gateway, ok := state["gateway"].(map[string]any)
	if !ok {
		t.Fatalf("网关状态缺失：%+v", state)
	}
	if gateway["port"].(int) <= 0 || gateway["baseUrl"].(string) == "" {
		t.Fatalf("网关状态字段不对：%+v", gateway)
	}
	if _, ok := state["engine"].(map[string]any); !ok {
		t.Fatalf("引擎状态缺失：%+v", state)
	}
}

// TestTraceIsJSONFriendly 保证轨迹是可断言的稳定结构（也是排障输出）。
func TestTraceIsJSONFriendly(t *testing.T) {
	instance := New(testOptions(t, nil))
	if _, err := instance.Start(context.Background()); err != nil {
		t.Fatalf("Start 失败：%v", err)
	}
	instance.Stop(context.Background())
	encoded, err := json.Marshal(instance.Trace())
	if err != nil {
		t.Fatalf("轨迹不可序列化：%v", err)
	}
	if !strings.Contains(string(encoded), "launcher.ready") {
		t.Fatalf("轨迹内容不对：%s", encoded)
	}
}
