package runtime

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// setupRuntimeTree 造一棵"已安装"的运行时目录树：<prefix>/runtimes/<kind>/<ver>/...
func setupRuntimeTree(t *testing.T) (Layout, string) {
	t.Helper()
	prefix := t.TempDir()
	layout := NewLayout(prefix)
	root := filepath.Join(layout.Root(), "python", "3.12.9", "cpython-3.12.9")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFileAt(t, filepath.Join(root, "python.exe"))
	writeFileAt(t, filepath.Join(root, "Scripts", "pip.exe"))
	return layout, root
}

func writeFileAt(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("MZ"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestApplyZeroOverlayIsIdentity(t *testing.T) {
	// **P8-3 最关键的一条**：未绑定 profile 时，环境必须与原来逐字节一致。
	base := map[string]string{
		"PATH": `C:\Windows\system32`, "SYSTEMROOT": `C:\Windows`,
		"TEMP": `C:\Temp`, "PYTHONPATH": `C:\sneaky`,
	}
	out := Apply(base, Overlay{})
	if len(out) != len(base) {
		t.Fatalf("零 overlay 不该增删键：%v", out)
	}
	for key, want := range base {
		if out[key] != want {
			t.Fatalf("%s 被改了：%q ≠ %q", key, out[key], want)
		}
	}
}

func TestBuildOverlayPythonRuntime(t *testing.T) {
	layout, root := setupRuntimeTree(t)
	envDir := filepath.Join(layout.EnvDir(KindPython, "ws-1", "abc"), "venv")
	if err := os.MkdirAll(filepath.Join(envDir, "Scripts"), 0o755); err != nil {
		t.Fatal(err)
	}

	overlay, err := BuildOverlay(OverlayOptions{
		RuntimesRoot: layout.Root(),
		EnvsRoot:     layout.EnvRoot(),
		Runtimes: []RuntimeLocation{{
			Kind: KindPython, Version: "3.12.9",
			RootDir:  root,
			Entry:    filepath.Join(root, "python.exe"),
			PathDirs: []string{root, filepath.Join(root, "Scripts")},
			Env:      map[string]string{"PYTHONHOME_NEUTRAL": "{root}"},
		}},
		Envs: []EnvLocation{{
			Kind: KindPython, Dir: envDir,
			BinDirs:   []string{filepath.Join(envDir, "Scripts")},
			Variables: map[string]string{"VIRTUAL_ENV": "{env}"},
		}},
		WritableDir: envDir,
	})
	if err != nil {
		t.Fatalf("构造 overlay 失败：%v", err)
	}

	// PATH 前置顺序：runtime 的两个目录 → env 的 Scripts
	if len(overlay.PathDirs) != 3 {
		t.Fatalf("PATH 目录数量不对：%v", overlay.PathDirs)
	}
	if overlay.PathDirs[0] != root {
		t.Fatalf("第一个应当是 runtime 根：%v", overlay.PathDirs)
	}
	// 占位展开
	if overlay.Env["PYTHONHOME_NEUTRAL"] != root {
		t.Fatalf("{root} 没展开：%q", overlay.Env["PYTHONHOME_NEUTRAL"])
	}
	if overlay.Env["VIRTUAL_ENV"] != envDir {
		t.Fatalf("{env} 没展开：%q", overlay.Env["VIRTUAL_ENV"])
	}
	// R3：写入重定向到可写目录
	for _, key := range []string{"NPM_CONFIG_PREFIX", "PIP_CACHE_DIR", "UV_CACHE_DIR"} {
		if !IsWithin(envDir, overlay.Env[key]) {
			t.Fatalf("%s 应当指向 env 目录：%q", key, overlay.Env[key])
		}
	}
	// 危险变量必须被清理（overlay 不把它们加回来）
	cleared := strings.Join(overlay.Cleared, ",")
	for _, key := range []string{"PYTHONPATH", "NODE_OPTIONS", "JAVA_TOOL_OPTIONS"} {
		if !strings.Contains(cleared, key) {
			t.Fatalf("%s 应当在清理列表里：%v", key, overlay.Cleared)
		}
	}
}

func TestBuildOverlayRejectsEscape(t *testing.T) {
	layout, root := setupRuntimeTree(t)
	// 指向工作区外（这里用系统目录）必须被拒
	_, err := BuildOverlay(OverlayOptions{
		RuntimesRoot: layout.Root(),
		EnvsRoot:     layout.EnvRoot(),
		Runtimes: []RuntimeLocation{{
			Kind: KindPython, Version: "3.12.9",
			RootDir: root, Entry: filepath.Join(root, "python.exe"),
			PathDirs: []string{`C:\Windows\System32`},
		}},
	})
	if err == nil {
		t.Fatal("越界 PATH 目录必须被拒绝（R1）")
	}
	if !strings.Contains(err.Error(), "受信根") {
		t.Fatalf("错误应当说明原因：%v", err)
	}
}

func TestBuildOverlayRejectsMissingDir(t *testing.T) {
	layout, root := setupRuntimeTree(t)
	_, err := BuildOverlay(OverlayOptions{
		RuntimesRoot: layout.Root(),
		EnvsRoot:     layout.EnvRoot(),
		Runtimes: []RuntimeLocation{{
			Kind: KindPython, Version: "3.12.9",
			RootDir: root, Entry: filepath.Join(root, "python.exe"),
			PathDirs: []string{filepath.Join(root, "does-not-exist")},
		}},
	})
	if err == nil || !strings.Contains(err.Error(), "不存在") {
		t.Fatalf("不存在的目录必须被拒绝：%v", err)
	}
}

func TestApplyPrependsPathAndOverrides(t *testing.T) {
	base := map[string]string{
		"PATH": `C:\Windows`, "PYTHONPATH": `C:\sneaky`, "JAVA_HOME": `D:\old`,
	}
	out := Apply(base, Overlay{
		Env:      map[string]string{"JAVA_HOME": `D:\new`},
		PathDirs: []string{`D:\rt\bin`},
		Cleared:  []string{"PYTHONPATH"},
	})
	if out["PATH"] != `D:\rt\bin`+string(filepath.ListSeparator)+`C:\Windows` {
		t.Fatalf("PATH 应当前置：%q", out["PATH"])
	}
	if out["JAVA_HOME"] != `D:\new` {
		t.Fatalf("应当覆盖：%q", out["JAVA_HOME"])
	}
	if _, exists := out["PYTHONPATH"]; exists {
		t.Fatal("清理列表里的变量必须被删掉")
	}
	// 不改动入参
	if base["JAVA_HOME"] != `D:\old` {
		t.Fatal("Apply 不该修改入参")
	}
}

func TestShiftedExecutableIsReported(t *testing.T) {
	layout, root := setupRuntimeTree(t)
	// 在两个目录里放同名 exe，检测冲突
	other := filepath.Join(layout.Root(), "node", "22.11.0", "bin")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFileAt(t, filepath.Join(root, "tool.exe"))
	writeFileAt(t, filepath.Join(other, "tool.exe"))

	overlay, err := BuildOverlay(OverlayOptions{
		RuntimesRoot: layout.Root(),
		EnvsRoot:     layout.EnvRoot(),
		Runtimes: []RuntimeLocation{
			{Kind: KindPython, Version: "3.12.9", RootDir: root, PathDirs: []string{root}},
			{Kind: KindNode, Version: "22.11.0", RootDir: other, PathDirs: []string{other}},
		},
	})
	if err != nil {
		t.Fatalf("构造失败：%v", err)
	}
	if len(overlay.Shadowed) == 0 {
		t.Fatal("同名 exe 应当被报告（S5）")
	}
	summary := BuildSummary("abc", overlay, []RuntimeLocation{
		{Kind: KindPython, Version: "3.12.9", Entry: filepath.Join(root, "python.exe")},
	}, "")
	dict := summary.Dict()
	if _, ok := dict["runtime_shadowed"]; !ok {
		t.Fatalf("摘要应当带 runtime_shadowed：%+v", dict)
	}
}

func TestPreflightRequiresExpectedVersions(t *testing.T) {
	layout, root := setupRuntimeTree(t)
	overlay := Overlay{PathDirs: []string{root}}
	actual := []RuntimeLocation{{Kind: KindPython, Version: "3.12.9", RootDir: root}}

	// 与锁一致：通过
	if _, err := Preflight(PreflightOptions{
		Overlay: overlay, RuntimesRoot: layout.Root(), EnvsRoot: layout.EnvRoot(),
		Expected: []RuntimeRef{{Kind: KindPython, Version: "3.12.9"}},
		Actual:   actual,
	}); err != nil {
		t.Fatalf("一致时不该报错：%v", err)
	}

	// 版本不符：必须拒绝，且错误说明差异
	_, err := Preflight(PreflightOptions{
		Overlay: overlay, RuntimesRoot: layout.Root(), EnvsRoot: layout.EnvRoot(),
		Expected: []RuntimeRef{{Kind: KindPython, Version: "3.13.0"}},
		Actual:   actual,
	})
	if err == nil || !strings.Contains(err.Error(), "版本不符") {
		t.Fatalf("版本不符必须拒绝：%v", err)
	}

	// 锁要求但未注入：必须拒绝
	_, err = Preflight(PreflightOptions{
		Overlay: overlay, RuntimesRoot: layout.Root(), EnvsRoot: layout.EnvRoot(),
		Expected: []RuntimeRef{{Kind: KindJDK, Version: "21.0.5+11"}},
		Actual:   actual,
	})
	if err == nil || !strings.Contains(err.Error(), "未注入") {
		t.Fatalf("缺 kind 必须拒绝：%v", err)
	}
}

func TestPreflightRejectsOverlayEscape(t *testing.T) {
	layout := NewLayout(t.TempDir())
	_, err := Preflight(PreflightOptions{
		Overlay:      Overlay{PathDirs: []string{`C:\Windows\System32`}},
		RuntimesRoot: layout.Root(), EnvsRoot: layout.EnvRoot(),
	})
	if err == nil {
		t.Fatal("越界 overlay 必须先被 Preflight 拦住（R2 的兜底）")
	}
}

func TestBuildSummaryPriority(t *testing.T) {
	summary := BuildSummary("k", Overlay{Env: map[string]string{"JAVA_HOME": `D:\jdk`}},
		[]RuntimeLocation{
			{Kind: KindJDK, Version: "21.0.5+11", Entry: `D:\jdk\bin\java.exe`},
			{Kind: KindPython, Version: "3.12.9", Entry: `D:\py\python.exe`},
		}, `D:\envs\k`)
	// Interpreter 优先 Python（agent 最常跑它）
	if summary.Interpreter != `D:\py\python.exe` {
		t.Fatalf("解释器优先级不对：%q", summary.Interpreter)
	}
	dict := summary.Dict()
	if dict["runtime_profile"] != "k" || dict["env_dir"] != `D:\envs\k` {
		t.Fatalf("摘要字段不对：%+v", dict)
	}
	runtimes, ok := dict["runtimes"].(map[string]any)
	if !ok || runtimes["jdk"] != "21.0.5+11" {
		t.Fatalf("应当包含 jdk 版本：%+v", dict["runtimes"])
	}
	// 没有冲突时不该出现该字段（不塞噪声）
	if _, exists := dict["runtime_shadowed"]; exists {
		t.Fatal("无冲突时不该有 runtime_shadowed")
	}
}
