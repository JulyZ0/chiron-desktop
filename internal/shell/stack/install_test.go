package stack

// install_test.go：运行时安装的路径约定、pyvenv.cfg 改绑、清单/指纹、外部命令时序、
// 以及 dep-lock 的供应链判据。

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestResolveTarget(t *testing.T) {
	spec, err := ResolveTarget("")
	if err != nil || spec.ID != "core" || spec.RootName != "runtime" {
		t.Fatalf("默认目标应为 core：%+v %v", spec, err)
	}
	if spec, err := ResolveTarget("pageindex"); err != nil || spec.SourcesDir != "pageindex-service" {
		t.Fatalf("pageindex 目标不对：%+v %v", spec, err)
	}
	if _, err := ResolveTarget("nope"); err == nil {
		t.Fatal("未知目标应当报错")
	}
}

func TestVenvPointerAndDir(t *testing.T) {
	userData := t.TempDir()
	if got := VenvDir(userData, "core"); got != filepath.Join(userData, "local", "runtime", "venv") {
		t.Fatalf("默认 venv 目录不对：%s", got)
	}
	if got := ReadVenvPointer(userData, "core"); got != "" {
		t.Fatalf("没有指针时应当返回空：%s", got)
	}

	custom := filepath.Join(userData, "local", "runtime", "venv-2")
	if err := os.MkdirAll(custom, 0o755); err != nil {
		t.Fatalf("建目录失败：%v", err)
	}
	if err := WriteVenvPointer(userData, "core", custom); err != nil {
		t.Fatalf("写指针失败：%v", err)
	}
	if got := ReadVenvPointer(userData, "core"); got != custom {
		t.Fatalf("指针读回来不对：%s", got)
	}
	if got := VenvDir(userData, "core"); got != custom {
		t.Fatalf("VenvDir 没用指针：%s", got)
	}
	if got := VenvPython(userData, "core"); !strings.HasSuffix(got, filepath.Join("Scripts", "python.exe")) && platformIsWindows() {
		t.Fatalf("Windows 解释器路径不对：%s", got)
	}

	// 相对路径按 runtimeRoot 解析（源文件的 path.isAbsolute 分支）。
	if err := os.WriteFile(VenvPointerPath(userData, "core"), []byte("venv-rel\n"), 0o644); err != nil {
		t.Fatalf("写指针失败：%v", err)
	}
	if got := ReadVenvPointer(userData, "core"); got != filepath.Join(RuntimeRoot(userData, "core"), "venv-rel") {
		t.Fatalf("相对指针解析不对：%s", got)
	}
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("建目录失败：%v", err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("写文件失败：%v", err)
	}
}

// makeBundledRuntime 造一个随包 Python 运行时目录（只需解释器文件存在）。
func makeBundledRuntime(t *testing.T, resourcesDir, version string) string {
	t.Helper()
	dir := filepath.Join(resourcesDir, "python-runtime", platformKey(), "cpython-"+version+"-fixture")
	writeFile(t, InterpreterUnderHome(HomeForRuntime(dir)), "")
	return dir
}

func TestReadVenvCfgAndRebind(t *testing.T) {
	userData := t.TempDir()
	resources := t.TempDir()
	runtimeDir := makeBundledRuntime(t, resources, "3.14.4")

	venv := VenvDir(userData, "core")
	writeFile(t, filepath.Join(venv, "pyvenv.cfg"), strings.Join([]string{
		"home = C:\\gone\\python",
		"include-system-site-packages = false",
		"version = 3.14.4",
		"version_info = 3.14.4",
		"",
	}, "\r\n"))

	cfg := ReadVenvCfg(venv)
	if cfg == nil || cfg.Home != "C:\\gone\\python" || cfg.VersionInfo != "3.14.4" {
		t.Fatalf("pyvenv.cfg 解析不对：%+v", cfg)
	}

	result := RebindVenvBinding(RebindOptions{UserDataDir: userData, Target: "core", ResourcesDir: resources})
	if !result.Rebound || result.Reason != "rebound" {
		t.Fatalf("应当改绑成功：%+v", result)
	}
	if result.To != HomeForRuntime(runtimeDir) {
		t.Fatalf("改绑目标不对：%s", result.To)
	}
	after := ReadVenvCfg(venv)
	if after == nil || after.Home != HomeForRuntime(runtimeDir) {
		t.Fatalf("pyvenv.cfg 没被改成新 home：%+v", after)
	}

	// 再跑一次：绑定已经有效，不再动手。
	again := RebindVenvBinding(RebindOptions{UserDataDir: userData, Target: "core", ResourcesDir: resources})
	if again.Rebound || again.Reason != "binding-ok" {
		t.Fatalf("绑定有效时应当跳过：%+v", again)
	}
}

func TestRebindVersionMismatch(t *testing.T) {
	userData := t.TempDir()
	resources := t.TempDir()
	makeBundledRuntime(t, resources, "3.12.1")

	venv := VenvDir(userData, "core")
	writeFile(t, filepath.Join(venv, "pyvenv.cfg"), "home = C:\\gone\\python\nversion_info = 3.14.4\n")

	result := RebindVenvBinding(RebindOptions{UserDataDir: userData, Target: "core", ResourcesDir: resources})
	if result.Rebound || result.Reason != "version-mismatch" {
		t.Fatalf("ABI 不一致时不该改绑：%+v", result)
	}
	if !strings.Contains(result.Message, "ABI") {
		t.Fatalf("提示文本没说明原因：%s", result.Message)
	}
}

func TestRebindNoBindingFile(t *testing.T) {
	userData := t.TempDir()
	result := RebindVenvBinding(RebindOptions{UserDataDir: userData, Target: "core", ResourcesDir: t.TempDir()})
	if result.Rebound || result.Reason != "no-binding-file" {
		t.Fatalf("没有 pyvenv.cfg 时应当返回 no-binding-file：%+v", result)
	}
	result = RebindVenvBinding(RebindOptions{Target: "core"})
	if result.Reason != "no-user-data" {
		t.Fatalf("缺 userData 时应当返回 no-user-data：%+v", result)
	}
}

func TestInspectRuntimeStates(t *testing.T) {
	userData := t.TempDir()
	resources := t.TempDir()
	writeFile(t, filepath.Join(resources, "desktop-local", "app", "launcher.py"), "")

	// 没有解释器
	result := InspectRuntime(context.Background(), InspectOptions{UserDataDir: userData, ResourcesDir: resources, Target: "core"})
	if result.Ready || result.Reason != "venv-missing" {
		t.Fatalf("没有环境时应当 venv-missing：%+v", result)
	}
	if result.TargetLabel != "本地核心" {
		t.Fatalf("目标标签不对：%s", result.TargetLabel)
	}

	// 有解释器但没有源码
	venv := VenvDir(userData, "core")
	writeFile(t, VenvPython(userData, "core"), "")
	result = InspectRuntime(context.Background(), InspectOptions{UserDataDir: userData, ResourcesDir: t.TempDir(), Target: "core"})
	if result.Ready || result.Reason != "sources-missing" {
		t.Fatalf("缺源码时应当 sources-missing：%+v", result)
	}

	// 解释器 + 源码 + 探针通过
	result = InspectRuntime(context.Background(), InspectOptions{
		UserDataDir: userData, ResourcesDir: resources, Target: "core",
		Probe: func(context.Context, string, string, string) ProbeResult { return ProbeResult{OK: true, Reason: "ok"} },
	})
	if !result.Ready || result.Reason != "ok" {
		t.Fatalf("探针通过时应当 ready：%+v", result)
	}
	if !strings.Contains(result.VenvPython, venv) {
		t.Fatalf("解释器路径没带出来：%s", result.VenvPython)
	}

	// 探针失败要把原因与缺失模块透出来
	result = InspectRuntime(context.Background(), InspectOptions{
		UserDataDir: userData, ResourcesDir: resources, Target: "core",
		Probe: func(context.Context, string, string, string) ProbeResult {
			return ProbeResult{Reason: "missing-dependency", MissingModule: "redis", Message: "缺 redis"}
		},
	})
	if result.Ready || result.Reason != "missing-dependency" || result.MissingModule != "redis" {
		t.Fatalf("探针失败时字段不对：%+v", result)
	}
}

func TestDependencyFingerprintAndManifest(t *testing.T) {
	userData := t.TempDir()
	sources := t.TempDir()
	manifest := filepath.Join(sources, "pyproject.toml")
	writeFile(t, manifest, "[project]\nname = \"chiron\"\n")

	first := DependencyFingerprint(sources, "core")
	if len(first) != 64 {
		t.Fatalf("指纹长度不对：%s", first)
	}
	if again := DependencyFingerprint(sources, "core"); again != first {
		t.Fatal("同一份清单的指纹应当稳定")
	}
	writeFile(t, manifest, "[project]\nname = \"chiron\"\nversion = \"2\"\n")
	if changed := DependencyFingerprint(sources, "core"); changed == first {
		t.Fatal("清单变了，指纹应当变")
	}
	if got := DependencyFingerprint(t.TempDir(), "core"); got != "" {
		t.Fatalf("没有清单时应当返回空：%s", got)
	}

	if ReadManifest(userData, "core") != nil {
		t.Fatal("没有清单文件时应当返回 nil")
	}
	written := WriteManifest(userData, map[string]any{"dependencyFingerprint": first}, "core")
	if intField(written["version"]) != InstallManifestVersion {
		t.Fatalf("清单版本不对：%+v", written)
	}
	read := ReadManifest(userData, "core")
	if read == nil || read["dependencyFingerprint"] != first {
		t.Fatalf("清单读回来不对：%+v", read)
	}

	// 版本不符按「没有清单」处理
	writeFile(t, ManifestPath(userData, "core"), `{"version": 99}`)
	if ReadManifest(userData, "core") != nil {
		t.Fatal("清单版本不符时应当返回 nil")
	}
}

func TestRemoveVenv(t *testing.T) {
	userData := t.TempDir()
	venv := VenvDir(userData, "core")
	writeFile(t, filepath.Join(venv, "marker"), "x")

	removed, err := RemoveVenv(userData, "core", RemoveVenvOptions{})
	if err != nil {
		t.Fatalf("删除失败：%v", err)
	}
	if removed != venv {
		t.Fatalf("返回值应当是原目录：%s", removed)
	}
	if _, err := os.Stat(venv); !os.IsNotExist(err) {
		t.Fatal("目录还在")
	}

	// 删不掉 → 改名成 .stale-*，仍然返回原目录
	writeFile(t, filepath.Join(venv, "marker"), "x")
	var fallback struct{ from, to, moved string }
	removed, err = RemoveVenv(userData, "core", RemoveVenvOptions{
		Retries:    1,
		RetryDelay: time.Millisecond,
		Rm:         func(string) error { return errors.New("locked") },
		OnFallback: func(from, to, moved string) { fallback.from, fallback.to, fallback.moved = from, to, moved },
	})
	if err != nil {
		t.Fatalf("改名兜底应当成功：%v", err)
	}
	if removed != venv || fallback.moved == "" {
		t.Fatalf("改名兜底结果不对：%s %+v", removed, fallback)
	}
	if _, err := os.Stat(venv); !os.IsNotExist(err) {
		t.Fatal("原目录应当被改名移走")
	}

	// 删不掉也改不了名 → 切到新目录并写指针
	writeFile(t, filepath.Join(venv, "marker"), "x")
	var switched struct{ from, to, moved string }
	removed, err = RemoveVenv(userData, "core", RemoveVenvOptions{
		Retries:    1,
		RetryDelay: time.Millisecond,
		Rm:         func(string) error { return errors.New("locked") },
		Rename:     func(string, string) error { return errors.New("locked") },
		OnFallback: func(from, to, moved string) { switched.from, switched.to, switched.moved = from, to, moved },
	})
	if err != nil {
		t.Fatalf("切目录兜底应当成功：%v", err)
	}
	if removed == venv || switched.moved != "" {
		t.Fatalf("切目录兜底结果不对：%s %+v", removed, switched)
	}
	if got := ReadVenvPointer(userData, "core"); got != removed {
		t.Fatalf("指针没切到新目录：%s", got)
	}
}

func TestIndexCandidates(t *testing.T) {
	candidates := IndexCandidates("")
	if len(candidates) != len(PipIndexMirrors)+1 || candidates[len(candidates)-1] != "" {
		t.Fatalf("默认候选应当镜像 + 官方：%v", candidates)
	}
	explicit := IndexCandidates("https://pypi.org/simple")
	if len(explicit) != 1 || explicit[0] != "https://pypi.org/simple" {
		t.Fatalf("显式源应当只用它：%v", explicit)
	}
}

func TestApprovedIndexURL(t *testing.T) {
	if verdict := ApprovedIndexURL(""); !verdict.OK {
		t.Fatal("空源应当放行")
	}
	if verdict := ApprovedIndexURL("https://pypi.org/simple"); !verdict.OK {
		t.Fatalf("官方源应当放行：%+v", verdict)
	}
	if verdict := ApprovedIndexURL("http://pypi.org/simple"); verdict.OK || verdict.Reason != "index-not-https" {
		t.Fatalf("非 https 应当拒绝：%+v", verdict)
	}
	if verdict := ApprovedIndexURL("https://evil.example/simple"); verdict.OK || verdict.Reason != "index-host-not-approved" {
		t.Fatalf("名单外主机应当拒绝：%+v", verdict)
	}
	if verdict := ApprovedIndexURL("not a url"); verdict.OK || verdict.Reason != "unparsable-index-url" {
		t.Fatalf("坏 URL 应当拒绝：%+v", verdict)
	}
}

const goodLock = "requests==2.32.3 --hash=sha256:abcdef\nurllib3==2.2.1 --hash=sha256:012345\n"

func TestInspectLock(t *testing.T) {
	if verdict := InspectLock(""); verdict.OK || verdict.Reason != "lock-empty" {
		t.Fatalf("空锁文件应当拒绝：%+v", verdict)
	}
	if verdict := InspectLock("requests>=2.0 --hash=sha256:abc\n"); verdict.OK || verdict.Reason != "lock-not-pinned" {
		t.Fatalf("未固定版本应当拒绝：%+v", verdict)
	}
	if verdict := InspectLock("requests==2.0\n"); verdict.OK || verdict.Reason != "lock-not-hashed" {
		t.Fatalf("缺哈希应当拒绝：%+v", verdict)
	}
	verdict := InspectLock(goodLock)
	if !verdict.OK || verdict.Count != 2 {
		t.Fatalf("合格锁文件被拒：%+v", verdict)
	}

	// 续行（--hash 换行）要拼成一条
	wrapped := "requests==2.32.3 \\\n    --hash=sha256:abcdef\n"
	if got := InspectLock(wrapped); !got.OK {
		t.Fatalf("续行锁文件被误判：%+v", got)
	}
}

func TestInstallPolicyAndSupplyChainArgs(t *testing.T) {
	policy := InstallPolicy(goodLock, false)
	if !policy.OK || !policy.RequireHashes {
		t.Fatalf("有合格锁文件应当要求哈希：%+v", policy)
	}
	args := SupplyChainArgs(policy, "/sources/requirements.lock", "https://pypi.org/simple")
	if len(args) != 5 || args[0] != "--require-hashes" || args[1] != "-r" || args[3] != "--index-url" {
		t.Fatalf("供应链参数不对：%v", args)
	}

	refused := InstallPolicy("", false)
	if refused.OK || refused.Reason != "no-lock" {
		t.Fatalf("没锁文件应当拒绝：%+v", refused)
	}
	if !strings.Contains(refused.Message, "CHIRON_ALLOW_UNPINNED_DEPS=1") {
		t.Fatalf("拒绝提示没给出放行开关：%s", refused.Message)
	}

	allowed := InstallPolicy("", true)
	if !allowed.OK || !allowed.Unpinned || allowed.RequireHashes {
		t.Fatalf("显式放行应当通过：%+v", allowed)
	}
	args = SupplyChainArgs(allowed, "/sources/requirements.txt", "")
	if len(args) != 2 {
		t.Fatalf("放行时不该带哈希参数：%v", args)
	}
}

func TestPipInstallArgs(t *testing.T) {
	sources := t.TempDir()
	writeFile(t, filepath.Join(sources, "pyproject.toml"), "[project]\n")
	args := PipInstallArgs("/venv/python.exe", sources, "https://pypi.org/simple", "core", InstallPolicyResult{OK: true, RequireHashes: true})
	if args[0] != "pip" || args[1] != "install" || args[2] != "--python" || args[3] != "/venv/python.exe" {
		t.Fatalf("pip 参数前缀不对：%v", args)
	}
	joined := strings.Join(args, " ")
	if !strings.Contains(joined, "pyproject.toml") {
		t.Fatalf("没有锁文件时应当装清单：%v", args)
	}
	if !strings.Contains(joined, "--index-url https://pypi.org/simple") {
		t.Fatalf("依赖源没带上：%v", args)
	}
}

// TestRunCommandTiming 覆盖总超时、空闲超时、取消与失败退出码。
func TestRunCommandTiming(t *testing.T) {
	exe := helperExecutable(t)

	result, err := RunCommand(context.Background(), exe, []string{"-m", "app.stream"}, RunCommandOptions{
		Timeout: 5 * time.Second, Env: map[string]string{"STACK_STREAM_MODE": "ok"},
	})
	if err != nil {
		t.Fatalf("正常命令不该报错：%v", err)
	}
	if len(result.Tail) < 3 || result.Tail[0] != "line-1" {
		t.Fatalf("输出尾巴不对：%v", result.Tail)
	}

	_, err = RunCommand(context.Background(), exe, []string{"-m", "app.stream"}, RunCommandOptions{
		Timeout: 5 * time.Second, Env: map[string]string{"STACK_STREAM_MODE": "fail"},
	})
	if err == nil || !strings.Contains(err.Error(), "退出码 3") {
		t.Fatalf("失败命令的错误文本不对：%v", err)
	}

	started := time.Now()
	_, err = RunCommand(context.Background(), exe, []string{"-m", "app.stream"}, RunCommandOptions{
		Timeout: 250 * time.Millisecond, Env: map[string]string{"STACK_STREAM_MODE": "sleep"},
	})
	if err == nil || !strings.Contains(err.Error(), "超时") {
		t.Fatalf("总超时没生效：%v", err)
	}
	if elapsed := time.Since(started); elapsed > 3*time.Second {
		t.Fatalf("总超时熔断太慢：%v", elapsed)
	}

	idleStarted := time.Now()
	_, err = RunCommand(context.Background(), exe, []string{"-m", "app.stream"}, RunCommandOptions{
		Timeout:     5 * time.Second,
		IdleTimeout: 250 * time.Millisecond,
		Env:         map[string]string{"STACK_STREAM_MODE": "quiet"},
	})
	if err == nil {
		t.Fatal("空闲超时没生效")
	}
	var stalled *NetworkStalledError
	if !errors.As(err, &stalled) || stalled.Reason() != "network-stalled" {
		t.Fatalf("空闲超时的错误类型不对：%v", err)
	}
	if !strings.Contains(err.Error(), "没有任何输出") {
		t.Fatalf("空闲超时文本不对：%v", err)
	}
	if elapsed := time.Since(idleStarted); elapsed > 3*time.Second {
		t.Fatalf("空闲超时熔断太慢：%v", elapsed)
	}

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(150 * time.Millisecond)
		cancel()
	}()
	_, err = RunCommand(ctx, exe, []string{"-m", "app.stream"}, RunCommandOptions{
		Timeout: 5 * time.Second, Env: map[string]string{"STACK_STREAM_MODE": "sleep"},
	})
	if err == nil {
		t.Fatal("取消没生效")
	}
}

// TestEnsureRuntimeNeedsUv：没有随包 uv 时必须在动手之前失败（源文件顺序）。
func TestEnsureRuntimeNeedsUv(t *testing.T) {
	userData := t.TempDir()
	resources := t.TempDir()
	writeFile(t, filepath.Join(resources, "desktop-local", "app", "launcher.py"), "")
	writeFile(t, filepath.Join(resources, "desktop-local", "pyproject.toml"), "[project]\n")

	_, err := EnsureRuntime(EnsureOptions{
		Target: "core", UserDataDir: userData, ResourcesDir: resources,
	})
	if err == nil || !strings.Contains(err.Error(), "uv") {
		t.Fatalf("缺 uv 时报错不对：%v", err)
	}

	if _, err := EnsureRuntime(EnsureOptions{Target: "core"}); err == nil {
		t.Fatal("缺 userDataPath 应当报错")
	}

	if _, err := EnsureRuntime(EnsureOptions{Target: "nope", UserDataDir: userData}); err == nil {
		t.Fatal("未知目标应当报错")
	}

	// 源码缺失要给出「安装包不完整」的提示
	_, err = EnsureRuntime(EnsureOptions{Target: "core", UserDataDir: userData, ResourcesDir: t.TempDir()})
	if err == nil || !strings.Contains(err.Error(), "安装包不完整") {
		t.Fatalf("缺源码时提示不对：%v", err)
	}
}

// TestEnsureRuntimeReusesReadyEnvironment：环境已就绪时只补清单，不跑 uv。
func TestEnsureRuntimeReusesReadyEnvironment(t *testing.T) {
	userData := t.TempDir()
	resources := t.TempDir()
	writeFile(t, filepath.Join(resources, "desktop-local", "app", "launcher.py"), "")
	writeFile(t, filepath.Join(resources, "desktop-local", "pyproject.toml"), "[project]\n")
	writeFile(t, VenvPython(userData, "core"), "")

	stages := make([]string, 0, 4)
	result, err := EnsureRuntime(EnsureOptions{
		Target: "core", UserDataDir: userData, ResourcesDir: resources,
		OnStage: func(info StageInfo) { stages = append(stages, info.Stage) },
		Probe: func(context.Context, string, string, string) ProbeResult {
			return ProbeResult{OK: true, Reason: "ok"}
		},
	})
	if err != nil {
		t.Fatalf("已就绪的环境不该失败：%v", err)
	}
	if !result.OK || result.Reinstalled || result.Repaired {
		t.Fatalf("复用路径标记不对：%+v", result)
	}
	if len(result.Stages) != 1 || result.Stages[0] != InstallStages.Ready {
		t.Fatalf("阶段列表不对：%v", result.Stages)
	}
	if len(stages) != 2 {
		t.Fatalf("阶段回调次数不对（probing + ready）：%v", stages)
	}
	if stages[0] != InstallStages.Probing || stages[len(stages)-1] != InstallStages.Ready {
		t.Fatalf("阶段顺序不对：%v", stages)
	}
	if ReadManifest(userData, "core") == nil {
		t.Fatal("就绪路径应当补写安装清单")
	}
}
