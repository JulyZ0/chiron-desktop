package stack

// components_test.go：运行时解析层（components.cjs）的等价性。

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// makeRepo 造一个「开发态仓库」：desktop-local / python-engine / pageindex-service 三份源码。
func makeRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "desktop-local", "app", "launcher.py"), "")
	writeFile(t, filepath.Join(root, "python-engine", "app", "main.py"), "")
	writeFile(t, filepath.Join(root, "pageindex-service", "app", "search_api.py"), "")
	return root
}

func TestComponentsRootAndComponentDir(t *testing.T) {
	userData := t.TempDir()
	c := NewComponents(ComponentsOptions{UserDataPath: userData})
	if got := c.ComponentsRoot(); got != filepath.Join(userData, "components") {
		t.Fatalf("组件根目录不对：%s", got)
	}
	if _, err := c.ComponentDir("core"); err != nil {
		t.Fatalf("core 应当是已知组件：%v", err)
	}
	if _, err := c.ComponentDir("bogus"); err == nil {
		t.Fatal("未知组件应当报错")
	}
	if !strings.Contains(c.CoreBinaryPath(), filepath.Join("components", "core")) {
		t.Fatalf("组件二进制路径不对：%s", c.CoreBinaryPath())
	}
}

func TestResolveCoreLaunchDev(t *testing.T) {
	repo := makeRepo(t)
	t.Setenv(CoreEnvNames.Python, "")
	c := NewComponents(ComponentsOptions{UserDataPath: t.TempDir(), ResourcesDir: t.TempDir(), RepoRoot: repo})

	launch, err := c.ResolveCoreLaunch()
	if err != nil {
		t.Fatalf("开发态应当能解析：%v", err)
	}
	if launch.Kind != "dev" || launch.Command != "python" {
		t.Fatalf("开发态解析结果不对：%+v", launch)
	}
	if launch.Cwd != filepath.Join(repo, "desktop-local") {
		t.Fatalf("cwd 不对：%s", launch.Cwd)
	}
	if len(launch.Args) != 2 || launch.Args[0] != "-m" || launch.Args[1] != "app.launcher" {
		t.Fatalf("参数不对：%v", launch.Args)
	}

	t.Setenv(CoreEnvNames.Python, "C:\\python314\\python.exe")
	launch, err = c.ResolveCoreLaunch()
	if err != nil || launch.Command != "C:\\python314\\python.exe" {
		t.Fatalf("CHIRON_PYTHON 没被采纳：%+v %v", launch, err)
	}
}

func TestResolveCoreLaunchMissingEverything(t *testing.T) {
	c := NewComponents(ComponentsOptions{UserDataPath: t.TempDir(), ResourcesDir: t.TempDir(), RepoRoot: t.TempDir()})
	_, err := c.ResolveCoreLaunch()
	if err == nil {
		t.Fatal("没有任何源码时应当报错")
	}
	var launchErr *RuntimeLaunchError
	if !errors.As(err, &launchErr) {
		t.Fatalf("错误类型不对：%T", err)
	}
	if launchErr.Reason != "launcher-missing" {
		t.Fatalf("错误原因不对：%s", launchErr.Reason)
	}
}

// TestResolveCoreLaunchPackagedFailsWithoutRuntime：随包源码在、但没有任何可用解释器。
func TestResolveCoreLaunchPackagedFailsWithoutRuntime(t *testing.T) {
	resources := t.TempDir()
	writeFile(t, filepath.Join(resources, "desktop-local", "app", "launcher.py"), "")
	t.Setenv(CoreEnvNames.Python, "")

	c := NewComponents(ComponentsOptions{UserDataPath: t.TempDir(), ResourcesDir: resources, RepoRoot: t.TempDir()})
	_, err := c.ResolveCoreLaunch()
	if err == nil {
		t.Fatal("没有解释器时应当报错")
	}
	var launchErr *RuntimeLaunchError
	if !errors.As(err, &launchErr) {
		t.Fatalf("错误类型不对：%T", err)
	}
	if launchErr.Reason != "runtime-unavailable" {
		t.Fatalf("错误原因不对：%s", launchErr.Reason)
	}
	if len(launchErr.Attempts) != 1 || launchErr.Attempts[0].Probe.Reason != "venv-missing" {
		t.Fatalf("首次尝试记录不对：%+v", launchErr.Attempts)
	}
	if !strings.Contains(launchErr.Guidance, "CHIRON_PIP_INDEX_URL") {
		t.Fatalf("指引里应当提到镜像源：%s", launchErr.Guidance)
	}
}

func TestResolveCoreLaunchPackagedUsesExplicitPython(t *testing.T) {
	resources := t.TempDir()
	writeFile(t, filepath.Join(resources, "desktop-local", "app", "launcher.py"), "")
	t.Setenv(CoreEnvNames.Python, "C:\\py\\python.exe")

	c := NewComponents(ComponentsOptions{
		UserDataPath: t.TempDir(), ResourcesDir: resources, RepoRoot: t.TempDir(),
		Probe: func(_ context.Context, python, cwd, label string) ProbeResult {
			if python != "C:\\py\\python.exe" || cwd != filepath.Join(resources, "desktop-local") {
				t.Fatalf("探针入参不对：%s %s", python, cwd)
			}
			return ProbeResult{OK: true, Reason: "ok"}
		},
	})
	launch, err := c.ResolveCoreLaunch()
	if err != nil {
		t.Fatalf("显式解释器可用时应当解析成功：%v", err)
	}
	if launch.Kind != "packaged" || launch.Command != "C:\\py\\python.exe" {
		t.Fatalf("解析结果不对：%+v", launch)
	}
}

func TestInspectLocalRuntimeDev(t *testing.T) {
	c := NewComponents(ComponentsOptions{UserDataPath: t.TempDir(), ResourcesDir: t.TempDir(), RepoRoot: t.TempDir()})
	state := c.InspectLocalRuntime()
	if !state.Ready || state.Reason != "dev" {
		t.Fatalf("没有随包源码时应当按 dev 就绪：%+v", state)
	}
}

func TestInspectLocalRuntimePackagedNotReady(t *testing.T) {
	resources := t.TempDir()
	writeFile(t, filepath.Join(resources, "desktop-local", "app", "launcher.py"), "")
	c := NewComponents(ComponentsOptions{
		UserDataPath: t.TempDir(), ResourcesDir: resources, RepoRoot: t.TempDir(),
		Probe: func(context.Context, string, string, string) ProbeResult {
			return ProbeResult{Reason: "venv-missing", Message: "还没建环境"}
		},
	})
	state := c.InspectLocalRuntime()
	if state.Ready {
		t.Fatalf("没有环境时不该就绪：%+v", state)
	}
	if state.Reason != "venv-missing" {
		t.Fatalf("原因不对：%+v", state)
	}
	if state.Knowledge == nil || state.Knowledge.Reason != "dev" {
		t.Fatalf("知识库状态应当透出来：%+v", state.Knowledge)
	}
}

func TestResolveEngineAndKnowledgeLaunchDev(t *testing.T) {
	repo := makeRepo(t)
	t.Setenv(CoreEnvNames.Python, "")
	t.Setenv("CHIRON_PAGEINDEX_PYTHON", "")

	c := NewComponents(ComponentsOptions{UserDataPath: t.TempDir(), ResourcesDir: t.TempDir(), RepoRoot: repo})

	engine, ok := c.ResolveEngineLaunch()
	if !ok || engine.Kind != "dev" || engine.Command != "python" {
		t.Fatalf("引擎开发态解析不对：%+v %v", engine, ok)
	}
	if engine.Cwd != filepath.Join(repo, "python-engine") {
		t.Fatalf("引擎 cwd 不对：%s", engine.Cwd)
	}

	knowledge, ok := c.ResolveKnowledgeServiceLaunch()
	if !ok || knowledge.Kind != "dev" {
		t.Fatalf("知识库开发态解析不对：%+v %v", knowledge, ok)
	}
	joined := strings.Join(knowledge.Args, " ")
	if joined != "-m uvicorn app.search_api:app --host 127.0.0.1" {
		t.Fatalf("知识库启动参数不对：%v", knowledge.Args)
	}
}

func TestResolveEngineLaunchPackagedUsesVenv(t *testing.T) {
	resources := t.TempDir()
	writeFile(t, filepath.Join(resources, "python-engine", "app", "main.py"), "")
	userData := t.TempDir()
	writeFile(t, VenvPython(userData, "engine"), "")
	t.Setenv(CoreEnvNames.Python, "")

	c := NewComponents(ComponentsOptions{UserDataPath: userData, ResourcesDir: resources, RepoRoot: t.TempDir()})
	engine, ok := c.ResolveEngineLaunch()
	if !ok || engine.Kind != "packaged" || engine.Command != VenvPython(userData, "engine") {
		t.Fatalf("随包引擎应当用 venv 解释器：%+v %v", engine, ok)
	}

	// venv 不存在时解析失败（源文件返回 null，调用方退回「没有引擎」）。
	if err := os.Remove(VenvPython(userData, "engine")); err != nil {
		t.Fatalf("删 venv 失败：%v", err)
	}
	if _, ok := c.ResolveEngineLaunch(); ok {
		t.Fatal("venv 缺失时不该解析出引擎")
	}
}

func TestEnsureRuntimesDevMode(t *testing.T) {
	c := NewComponents(ComponentsOptions{UserDataPath: t.TempDir(), ResourcesDir: t.TempDir(), RepoRoot: t.TempDir()})

	engine, err := c.EnsureEngineRuntime()
	if err != nil || !engine.OK || engine.Reason != "dev" {
		t.Fatalf("开发态引擎应当直接 ok：%+v %v", engine, err)
	}
	knowledge := c.EnsureKnowledgeServiceRuntime()
	if !knowledge.OK || knowledge.Reason != "dev" {
		t.Fatalf("开发态知识库应当直接 ok：%+v", knowledge)
	}
}

func TestInstallRuntimeForUnknownTarget(t *testing.T) {
	c := NewComponents(ComponentsOptions{UserDataPath: t.TempDir(), ResourcesDir: t.TempDir()})
	if _, err := c.InstallRuntimeFor("nope", false); err == nil {
		t.Fatal("未知安装目标应当报错")
	}
	result, err := c.InstallRuntimeFor("engine", false)
	if err != nil {
		t.Fatalf("没有随包源码时应当短路：%v", err)
	}
	if !result.OK || result.Reason != "sources-missing" {
		t.Fatalf("短路结果不对：%+v", result)
	}
}

func TestResolveGatewayExe(t *testing.T) {
	resources := t.TempDir()
	c := NewComponents(ComponentsOptions{UserDataPath: t.TempDir(), ResourcesDir: resources, RepoRoot: t.TempDir()})
	if got := c.ResolveGatewayExe(); got != "" {
		t.Fatalf("没有网关时应当返回空：%s", got)
	}
	exe := "chiron"
	if platformIsWindows() {
		exe = "chiron.exe"
	}
	target := filepath.Join(resources, exe)
	writeFile(t, target, "MZ")
	if got := c.ResolveGatewayExe(); got != target {
		t.Fatalf("随包网关没被找到：%s", got)
	}
}

func TestBuildCoreEnvAndCliArgs(t *testing.T) {
	env := BuildCoreEnv(map[string]any{
		"dataDir":           "D:\\data",
		"port":              4321,
		"token":             "tok",
		"inferenceProxyUrl": "http://127.0.0.1:9000",
		"authEnabled":       false,
	}, map[string]string{"EXTRA": "1"})

	if env["CHIRON_DATA_DIR"] != "D:\\data" || env["CHIRON_LOCAL_DATA_DIR"] != "D:\\data" {
		t.Fatalf("数据目录与别名没写全：%v", env)
	}
	if env["CHIRON_PORT"] != "4321" || env["CHIRON_LOCAL_PORT"] != "4321" {
		t.Fatalf("端口与别名没写全：%v", env)
	}
	if env["CHIRON_DEVICE_TOKEN"] != "tok" || env["CHIRON_INFERENCE_PROXY"] != "http://127.0.0.1:9000" {
		t.Fatalf("令牌/代理没写全：%v", env)
	}
	if env["CHIRON_LOCAL_AUTH_ENABLED"] != "0" {
		t.Fatalf("authEnabled=false 应当写 0：%s", env["CHIRON_LOCAL_AUTH_ENABLED"])
	}
	if env["EXTRA"] != "1" {
		t.Fatalf("注入的环境没保留：%v", env)
	}

	// 缺省：authEnabled 未给时写 1
	env = BuildCoreEnv(map[string]any{}, nil)
	if env["CHIRON_LOCAL_AUTH_ENABLED"] != "1" {
		t.Fatalf("默认应当启用本地鉴权：%s", env["CHIRON_LOCAL_AUTH_ENABLED"])
	}

	args := CoreCliArgs("D:\\data", 4321, "http://p")
	if strings.Join(args, " ") != "--data-dir D:\\data --port 4321 --inference-proxy http://p" {
		t.Fatalf("core 参数不对：%v", args)
	}
	if len(CoreCliArgs("", 0, "")) != 0 {
		t.Fatal("空参数时不该输出任何 flag")
	}
}

func TestRuntimeGuidanceBranches(t *testing.T) {
	cases := map[string]string{
		"sources-missing":    "安装包不完整",
		"venv-missing":       "CHIRON_PIP_INDEX_URL",
		"missing-dependency": "缺少依赖包",
		"other":              "重启本地后端",
	}
	for reason, want := range cases {
		text := RuntimeGuidance(ProbeResult{Reason: reason, Message: "探测失败"})
		if !strings.Contains(text, want) {
			t.Fatalf("reason=%s 的指引里缺 %q：%s", reason, want, text)
		}
	}
}

func TestProbeBundledRuntimeAndCache(t *testing.T) {
	ClearRuntimeProbeCache()
	t.Cleanup(ClearRuntimeProbeCache)

	exe := helperExecutable(t)
	t.Setenv("STACK_PROBE_MODE", "ok")
	result := ProbeBundledRuntime(t.Context(), exe, "", "本地核心")
	if !result.OK {
		t.Fatalf("探针应当通过：%+v", result)
	}
	runtimeProbeMu.Lock()
	cached := len(runtimeProbeCache)
	runtimeProbeMu.Unlock()
	if cached != 1 {
		t.Fatalf("成功结果应当进缓存：%d", cached)
	}

	empty := ProbeBundledRuntime(t.Context(), "", "", "本地核心")
	if empty.OK || empty.Reason != "missing" {
		t.Fatalf("空解释器应当返回 missing：%+v", empty)
	}
}

func TestKillProcessTreeByPID(t *testing.T) {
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
	if !KillProcessTree(p.pid()) {
		t.Fatal("按 pid 树杀失败")
	}
	if !p.waitExit(5 * time.Second) {
		t.Fatal("子进程没退出")
	}
	if KillProcessTree(0) {
		t.Fatal("pid=0 不该报成功")
	}
}
