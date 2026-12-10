package runtime

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 记录调用参数的假 Run（不真的执行）。
type fakeRun struct {
	calls   [][]string
	failOn  string
	failErr error
	// 创建 venv 时顺带造出解释器文件，模拟成功
	createPython string
}

func (f *fakeRun) run(_ context.Context, _ string, _ map[string]string, name string, args ...string) (string, string, error) {
	f.calls = append(f.calls, append([]string{name}, args...))
	joined := name + " " + strings.Join(args, " ")
	if f.failOn != "" && strings.Contains(joined, f.failOn) {
		return "", "boom", f.failErr
	}
	if f.createPython != "" {
		if err := os.MkdirAll(filepath.Dir(f.createPython), 0o755); err == nil {
			_ = os.WriteFile(f.createPython, []byte("MZ"), 0o755)
		}
	}
	return "ok", "", nil
}

func TestResolveUvPrefersExplicitThenBundled(t *testing.T) {
	layout := NewLayout(t.TempDir())
	// 显式
	explicit := filepath.Join(t.TempDir(), uvExecutableName())
	writeFileAt(t, explicit)
	if got, ok := ResolveUv(UvOptions{Layout: layout, UvPath: explicit}); !ok || got != explicit {
		t.Fatalf("应当优先用显式路径：%q %v", got, ok)
	}
	// 随包
	bundledDir := t.TempDir()
	bundled := filepath.Join(bundledDir, uvExecutableName())
	writeFileAt(t, bundled)
	if got, ok := ResolveUv(UvOptions{Layout: layout, BundledUvDir: bundledDir}); !ok || got != bundled {
		t.Fatalf("应当找到随包 uv：%q %v", got, ok)
	}
	// 已下载（含一层解包目录）
	downloaded := filepath.Join(layout.Root(), "uv", "0.5.14", "uv-0.5.14", uvExecutableName())
	writeFileAt(t, downloaded)
	if got, ok := ResolveUv(UvOptions{Layout: layout}); !ok || got != downloaded {
		t.Fatalf("应当找到已下载的 uv：%q %v", got, ok)
	}
}

func TestResolveUvReturnsFalseWhenMissing(t *testing.T) {
	if _, ok := ResolveUv(UvOptions{Layout: NewLayout(t.TempDir())}); ok {
		t.Fatal("没有 uv 时应当返回 false（调用方回落 python -m venv）")
	}
}

func TestEnsureVenvUsesUv(t *testing.T) {
	layout := NewLayout(t.TempDir())
	pythonEntry := filepath.Join(layout.Root(), "python", "3.12.9", "python.exe")
	writeFileAt(t, pythonEntry)

	venvDir := VenvDir(layout, "ws-1", "key1")
	runner := &fakeRun{createPython: venvPythonPath(venvDir)}
	// 必须有 uv 才会走 uv 路径
	uvDir := t.TempDir()
	writeFileAt(t, filepath.Join(uvDir, uvExecutableName()))

	result, err := EnsureVenv(context.Background(), UvOptions{
		Layout: layout, Workspace: "ws-1", ProfileKey: "key1",
		PythonEntry: pythonEntry, BundledUvDir: uvDir, Run: runner.run,
	})
	if err != nil {
		t.Fatalf("创建失败：%v", err)
	}
	if !result.Created || !result.UsedUv {
		t.Fatalf("应当用 uv 创建：%+v", result)
	}
	if len(runner.calls) != 1 {
		t.Fatalf("应当只调用一次：%v", runner.calls)
	}
	call := strings.Join(runner.calls[0], " ")
	for _, want := range []string{"venv", "--python", pythonEntry, venvDir} {
		if !strings.Contains(call, want) {
			t.Fatalf("命令里缺少 %q：%q", want, call)
		}
	}
}

func TestEnsureVenvFallsBackToBuiltinVenv(t *testing.T) {
	layout := NewLayout(t.TempDir())
	pythonEntry := filepath.Join(layout.Root(), "python", "3.12.9", "python.exe")
	writeFileAt(t, pythonEntry)
	venvDir := VenvDir(layout, "ws-1", "key1")

	// uv 存在但失败 → 应回落
	uvDir := t.TempDir()
	writeFileAt(t, filepath.Join(uvDir, uvExecutableName()))
	// 只让 uv 的命令失败（`uv venv --python ...` 含 `--python`），
	// 回落的 `python -m venv` 不含它——否则测的就不是回落了。
	runner := &fakeRun{createPython: venvPythonPath(venvDir), failOn: "--python", failErr: errors.New("uv too old")}

	result, err := EnsureVenv(context.Background(), UvOptions{
		Layout: layout, Workspace: "ws-1", ProfileKey: "key1",
		PythonEntry: pythonEntry, BundledUvDir: uvDir, Run: runner.run,
	})
	if err != nil {
		t.Fatalf("回落路径应当成功：%v", err)
	}
	if result.UsedUv {
		t.Fatal("应当是回落路径（UsedUv=false）")
	}
	// 第二次调用应当是 `python -m venv <dir>`
	last := strings.Join(runner.calls[len(runner.calls)-1], " ")
	if !strings.Contains(last, "-m venv") {
		t.Fatalf("应当回落到 python -m venv：%q", last)
	}
}

func TestEnsureVenvReusesExisting(t *testing.T) {
	layout := NewLayout(t.TempDir())
	pythonEntry := filepath.Join(layout.Root(), "python", "3.12.9", "python.exe")
	writeFileAt(t, pythonEntry)
	venvDir := VenvDir(layout, "ws-1", "key1")
	// 预置一个"已建好"的 venv
	writeFileAt(t, venvPythonPath(venvDir))

	runner := &fakeRun{}
	result, err := EnsureVenv(context.Background(), UvOptions{
		Layout: layout, Workspace: "ws-1", ProfileKey: "key1",
		PythonEntry: pythonEntry, Run: runner.run,
	})
	if err != nil {
		t.Fatalf("复用不该失败：%v", err)
	}
	if result.Created {
		t.Fatal("应当复用而不是重建（重建会丢掉已装依赖）")
	}
	if len(runner.calls) != 0 {
		t.Fatalf("复用时不该执行任何命令：%v", runner.calls)
	}
}

func TestEnsureVenvRejectsMissingPython(t *testing.T) {
	layout := NewLayout(t.TempDir())
	if _, err := EnsureVenv(context.Background(), UvOptions{
		Layout: layout, Workspace: "ws", ProfileKey: "k",
		PythonEntry: filepath.Join(layout.Root(), "python", "3.12.9", "python.exe"),
		Run:         (&fakeRun{}).run,
	}); err == nil {
		t.Fatal("解释器不存在必须报错")
	}
	if _, err := EnsureVenv(context.Background(), UvOptions{}); err == nil {
		t.Fatal("空解释器必须报错")
	}
}

func TestEnsureVenvCleansHalfBakedDir(t *testing.T) {
	layout := NewLayout(t.TempDir())
	pythonEntry := filepath.Join(layout.Root(), "python", "3.12.9", "python.exe")
	writeFileAt(t, pythonEntry)
	venvDir := VenvDir(layout, "ws", "k")
	// 半成品：目录在，但解释器不在
	if err := os.MkdirAll(venvDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFileAt(t, filepath.Join(venvDir, "leftover.txt"))

	runner := &fakeRun{createPython: venvPythonPath(venvDir)}
	if _, err := EnsureVenv(context.Background(), UvOptions{
		Layout: layout, Workspace: "ws", ProfileKey: "k",
		PythonEntry: pythonEntry, Run: runner.run,
	}); err != nil {
		t.Fatalf("应当清掉半成品后重建：%v", err)
	}
	if _, err := os.Stat(filepath.Join(venvDir, "leftover.txt")); err == nil {
		t.Fatal("半成品文件应当被清掉")
	}
}

func TestInstallRequirementsTargetsVenv(t *testing.T) {
	layout := NewLayout(t.TempDir())
	pythonEntry := filepath.Join(layout.Root(), "python", "3.12.9", "python.exe")
	writeFileAt(t, pythonEntry)
	venvDir := VenvDir(layout, "ws", "k")
	writeFileAt(t, venvPythonPath(venvDir)) // venv 已存在

	requirements := filepath.Join(t.TempDir(), "requirements.txt")
	writeFileAt(t, requirements)

	uvDir := t.TempDir()
	writeFileAt(t, filepath.Join(uvDir, uvExecutableName()))
	runner := &fakeRun{}
	if err := InstallRequirements(context.Background(), UvOptions{
		Layout: layout, Workspace: "ws", ProfileKey: "k",
		PythonEntry: pythonEntry, BundledUvDir: uvDir, Run: runner.run,
	}, requirements); err != nil {
		t.Fatalf("安装失败：%v", err)
	}
	call := strings.Join(runner.calls[0], " ")
	// 必须显式指定 venv 的解释器：装到 runtime 会污染所有 profile
	if !strings.Contains(call, "--python") || !strings.Contains(call, venvPythonPath(venvDir)) {
		t.Fatalf("必须装进 venv：%q", call)
	}
}

func TestInstallRequirementsRejectsMissingFile(t *testing.T) {
	if err := InstallRequirements(context.Background(), UvOptions{}, filepath.Join(t.TempDir(), "nope.txt")); err == nil {
		t.Fatal("依赖文件不存在必须报错")
	}
}

func TestEnvLocationForVenv(t *testing.T) {
	venvDir := filepath.Join("C:", "envs", "python", "ws", "k", "venv")
	location := EnvLocationFor(venvDir)
	if location.Kind != KindPython || location.Dir != venvDir {
		t.Fatalf("位置不对：%+v", location)
	}
	if len(location.BinDirs) != 1 || !strings.HasSuffix(location.BinDirs[0], "Scripts") {
		t.Fatalf("Windows 上应当是 Scripts：%v", location.BinDirs)
	}
	if location.Variables["VIRTUAL_ENV"] != "{env}" {
		t.Fatalf("VIRTUAL_ENV 应当用占位：%v", location.Variables)
	}
	// UV_PROJECT_ENVIRONMENT 也要指向 venv，否则 uv 会在工作区建第二个环境
	if location.Variables["UV_PROJECT_ENVIRONMENT"] != "{env}" {
		t.Fatalf("UV_PROJECT_ENVIRONMENT 应当指向同一 env：%v", location.Variables)
	}
}

func TestVenvBuildEnvDoesNotInheritPythonPath(t *testing.T) {
	layout := NewLayout(t.TempDir())
	env := venvBuildEnv(layout, filepath.Join("C:", "envs", "venv"))
	if _, leaked := env["PYTHONPATH"]; leaked {
		t.Fatal("建 venv 时不该继承宿主 PYTHONPATH")
	}
	if !strings.HasSuffix(env["UV_PYTHON_INSTALL_DIR"], filepath.Join("runtimes", "python")) {
		t.Fatalf("uv 的安装目录应当指向 runtimes/python：%q", env["UV_PYTHON_INSTALL_DIR"])
	}
	if env["PIP_DISABLE_PIP_VERSION_CHECK"] != "1" {
		t.Fatal("应当关掉 pip 版本检查（输出噪声）")
	}
}
