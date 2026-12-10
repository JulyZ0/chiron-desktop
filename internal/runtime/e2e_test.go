package runtime

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// P8-4 端到端：注入之后，`python --version` 必须**真的能跑**。
//
// 用 `python.cmd` 当假解释器：它是 Windows 上真实可执行的批处理，
// 所以这条测试走的是完整的 子进程 → PATH 查找 → 执行 → 输出 路径，
// 而不是"断言环境变量里有某个字符串"这种间接证据。

// fakePythonEntries 造一个含 python.cmd 的 zip。
func fakePythonEntries(version string) map[string]string {
	return map[string]string{
		"cpython-3.12.9/python.cmd": "@echo off\r\necho Python " + version + "\r\n",
		"cpython-3.12.9/Lib/os.py":  "print(1)",
	}
}

func fakePythonSpec(t *testing.T, entries map[string]string) (Spec, *countingServer) {
	t.Helper()
	holder, base := newCountingServer(t, entries)
	spec := base
	spec.Entry = "python.cmd"
	spec.PathDirs = []string{"."}
	return spec, holder
}

// sandboxLikeBase 模拟 `tools.SandboxedEnv` 的输出形状（只含白名单变量）。
func sandboxLikeBase(t *testing.T) map[string]string {
	t.Helper()
	base := map[string]string{}
	for _, key := range []string{"PATH", "SYSTEMROOT", "WINDIR", "COMSPEC", "TEMP", "TMP", "USERPROFILE"} {
		if value, ok := os.LookupEnv(key); ok {
			base[key] = value
		}
	}
	// 故意塞一个危险变量，验证 overlay 不会让它活下来
	base["PYTHONPATH"] = `C:\sneaky`
	return base
}

func TestEndToEndInjectedPythonRuns(t *testing.T) {
	prefix := t.TempDir()
	entries := fakePythonEntries("3.12.9")
	spec, _ := fakePythonSpec(t, entries)
	manager := newTestManager(t, prefix)

	workspace := t.TempDir()
	writeProjectFile(t, workspace, filePythonVersion, "3.12.9\n")

	manifest := Manifest{Schema: ManifestSchema, Runtimes: []Spec{spec}}
	session, err := Prepare(context.Background(), SessionOptions{
		Manager:     manager,
		Workspace:   workspace,
		Scope:       LockProfile{ScopeKind: "workspace", ScopeID: "ws-1"},
		Manifest:    manifest,
		AutoInstall: true, // 测试里允许自动安装
	})
	if err != nil {
		t.Fatalf("准备失败：%v", err)
	}
	if len(session.Locations) != 1 {
		t.Fatalf("应当绑定一个运行时：%+v", session.Locations)
	}

	// 走真实注入路径
	provider := session.EnvProvider()
	env, summary, err := provider(sandboxLikeBase(t), workspace)
	if err != nil {
		t.Fatalf("注入失败：%v", err)
	}
	if summary == nil {
		t.Fatal("应当有摘要（R6）")
	}
	if _, leaked := env["PYTHONPATH"]; leaked {
		t.Fatal("危险变量必须被清掉")
	}

	// 真跑一把：python --version
	command := exec.Command("cmd", "/c", "python --version")
	command.Dir = workspace
	command.Env = envMapSlice(env)
	output, runErr := command.CombinedOutput()
	if runErr != nil {
		t.Fatalf("注入后 python 应当可执行：%v（输出 %q）", runErr, string(output))
	}
	if !strings.Contains(string(output), "Python 3.12.9") {
		t.Fatalf("应当是注入的那个 python：%q", string(output))
	}
}

func TestEndToEndWithoutDeclarationLeavesEnvUntouched(t *testing.T) {
	prefix := t.TempDir()
	manager := newTestManager(t, prefix)
	workspace := t.TempDir() // 没有任何声明文件

	session, err := Prepare(context.Background(), SessionOptions{
		Manager:   manager,
		Workspace: workspace,
		Scope:     LockProfile{ScopeKind: "workspace", ScopeID: "ws-1"},
	})
	if err != nil {
		t.Fatalf("准备失败：%v", err)
	}
	if len(session.Locations) != 0 {
		t.Fatalf("没有声明不该绑定：%+v", session.Locations)
	}
	// EnvProvider 返回 nil 三件套 → tools 侧完全走原路径
	env, summary, err := session.EnvProvider()(sandboxLikeBase(t), workspace)
	if err != nil || env != nil || summary != nil {
		t.Fatalf("未绑定时必须完全不动：%v %v %v", env, summary, err)
	}
}

func TestPrepareRefusesSilentInstall(t *testing.T) {
	prefix := t.TempDir()
	entries := fakePythonEntries("3.12.9")
	spec, holder := fakePythonSpec(t, entries)
	manager := newTestManager(t, prefix)
	workspace := t.TempDir()
	writeProjectFile(t, workspace, filePythonVersion, "3.12.9\n")

	_, err := Prepare(context.Background(), SessionOptions{
		Manager:   manager,
		Workspace: workspace,
		Scope:     LockProfile{ScopeKind: "workspace", ScopeID: "ws-1"},
		Manifest:  Manifest{Schema: ManifestSchema, Runtimes: []Spec{spec}},
		// AutoInstall 默认 false
	})
	if err == nil {
		t.Fatal("未允许自动安装时必须报错（不能静默下载）")
	}
	if !strings.Contains(err.Error(), "python 3.12.9") ||
		!strings.Contains(err.Error(), filePythonVersion) {
		t.Fatalf("错误应当说明要装什么、为什么：%v", err)
	}
	if holder.hits.Load() != 0 {
		t.Fatal("拒绝时必须一次都没下载")
	}
}

func TestPrepareReportsBlockedWithoutInstalling(t *testing.T) {
	prefix := t.TempDir()
	spec, holder := fakePythonSpec(t, fakePythonEntries("3.12.9"))
	manager := newTestManager(t, prefix)
	workspace := t.TempDir()
	writeProjectFile(t, workspace, filePythonVersion, "3.12.9\n")

	session, err := Prepare(context.Background(), SessionOptions{
		Manager:   manager,
		Workspace: workspace,
		Scope:     LockProfile{ScopeKind: "workspace", ScopeID: "ws-1"},
		Manifest:  Manifest{Schema: ManifestSchema, Runtimes: []Spec{spec}},
		Policy: Policy{Rules: []PolicyRule{
			{Kind: KindPython, Version: "3.12.9", State: PolicyDisabled, Note: "EOL"},
		}},
		HasPolicy:   true,
		AutoInstall: true,
	})
	if err != nil {
		t.Fatalf("被禁不该让 Prepare 直接失败（要能报给用户）：%v", err)
	}
	if len(session.Resolved.Blocked) != 1 {
		t.Fatalf("应当记录被禁：%+v", session.Resolved.Items)
	}
	if holder.hits.Load() != 0 {
		t.Fatal("被禁版本不该被下载")
	}
	if len(session.Locations) != 0 {
		t.Fatal("被禁版本不该被注入")
	}
}

func TestSessionLockfileRoundTrip(t *testing.T) {
	prefix := t.TempDir()
	spec, _ := fakePythonSpec(t, fakePythonEntries("3.12.9"))
	manager := newTestManager(t, prefix)
	workspace := t.TempDir()
	writeProjectFile(t, workspace, filePythonVersion, "3.12.9\n")

	session, err := Prepare(context.Background(), SessionOptions{
		Manager:     manager,
		Workspace:   workspace,
		Scope:       LockProfile{ScopeKind: "workspace", ScopeID: "ws-1"},
		Manifest:    Manifest{Schema: ManifestSchema, Runtimes: []Spec{spec}},
		AutoInstall: true,
	})
	if err != nil {
		t.Fatalf("准备失败：%v", err)
	}
	if err := session.WriteLock(LockProject{Language: "python"}); err != nil {
		t.Fatalf("写锁文件失败：%v", err)
	}
	lock, err := ReadLockfile(workspace)
	if err != nil || lock == nil {
		t.Fatalf("应当读回锁文件：%v", err)
	}
	if len(lock.Runtimes) != 1 || lock.Runtimes[0].Version != "3.12.9" {
		t.Fatalf("锁内容不对：%+v", lock.Runtimes)
	}
	// 与当前状态一致 → 无 mismatch
	mismatches, err := session.VerifyAgainstLock()
	if err != nil {
		t.Fatalf("校验失败：%v", err)
	}
	if len(mismatches) != 0 {
		t.Fatalf("不该有不一致：%+v", mismatches)
	}
}

func TestEnvProviderFailsClosedWhenRuntimeVanishes(t *testing.T) {
	prefix := t.TempDir()
	spec, _ := fakePythonSpec(t, fakePythonEntries("3.12.9"))
	manager := newTestManager(t, prefix)
	workspace := t.TempDir()
	writeProjectFile(t, workspace, filePythonVersion, "3.12.9\n")

	session, err := Prepare(context.Background(), SessionOptions{
		Manager:     manager,
		Workspace:   workspace,
		Scope:       LockProfile{ScopeKind: "workspace", ScopeID: "ws-1"},
		Manifest:    Manifest{Schema: ManifestSchema, Runtimes: []Spec{spec}},
		AutoInstall: true,
	})
	if err != nil {
		t.Fatalf("准备失败：%v", err)
	}
	// 把运行时目录删掉 → 注入必须失败（而不是让命令跑在半个环境里）
	if err := os.RemoveAll(manager.Layout().Dir(KindPython, "3.12.9")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := session.EnvProvider()(sandboxLikeBase(t), workspace); err == nil {
		t.Fatal("运行时消失后注入必须 fail-closed")
	}
}

// envMapSlice 把 map 转成 exec.Cmd 需要的形式（测试专用，避免依赖 tools）。
func envMapSlice(env map[string]string) []string {
	out := make([]string, 0, len(env))
	for key, value := range env {
		out = append(out, key+"="+value)
	}
	return out
}

var _ = filepath.Join
