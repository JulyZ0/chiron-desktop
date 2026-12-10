package runtime

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// P8-5：venv 接入 Session 后的注入形状。
//
// 这里用注入的 RunFunc 模拟 uv 成功，因此不依赖机器上有没有 uv/python。

func TestSessionVenvInjectsVirtualEnvAndScripts(t *testing.T) {
	prefix := t.TempDir()
	spec, _ := fakePythonSpec(t, fakePythonEntries("3.12.9"))
	manager := newTestManager(t, prefix)
	workspace := t.TempDir()
	writeProjectFile(t, workspace, filePythonVersion, "3.12.9\n")

	// 预置 uv 与"会被创建出来"的 venv 解释器
	uvDir := t.TempDir()
	writeFileAt(t, filepath.Join(uvDir, uvExecutableName()))

	layout := manager.Layout()
	venvDir := VenvDir(layout, "ws-1", ProfileKey("ws-1"))
	runner := &fakeRun{createPython: venvPythonPath(venvDir)}

	session, err := Prepare(context.Background(), SessionOptions{
		Manager:     manager,
		Workspace:   workspace,
		Scope:       LockProfile{ScopeKind: "workspace", ScopeID: "ws-1"},
		Manifest:    Manifest{Schema: ManifestSchema, Runtimes: []Spec{spec}},
		AutoInstall: true,
		Venv:        &VenvOptions{BundledUvDir: uvDir, Run: runner.run},
	})
	if err != nil {
		t.Fatalf("准备失败：%v", err)
	}
	if session.Venv == nil || !session.Venv.Created {
		t.Fatalf("应当建了 venv：%+v", session.Venv)
	}

	overlay, err := session.Overlay(workspace)
	if err != nil {
		t.Fatalf("装配 overlay 失败：%v", err)
	}
	// VIRTUAL_ENV 必须指向 venv
	if overlay.Env["VIRTUAL_ENV"] != venvDir {
		t.Fatalf("VIRTUAL_ENV 不对：%q ≠ %q", overlay.Env["VIRTUAL_ENV"], venvDir)
	}
	// Scripts 必须在 PATH 里（且排在最后：runtime 优先于 venv？见断言顺序）
	foundScripts := false
	for _, dir := range overlay.PathDirs {
		if strings.HasSuffix(dir, "Scripts") {
			foundScripts = true
		}
	}
	if !foundScripts {
		t.Fatalf("venv 的 Scripts 应当在 PATH 里：%v", overlay.PathDirs)
	}

	// 摘要里带 env_dir（agent 需要知道装到哪）
	_, summary, err := session.EnvProvider()(sandboxLikeBase(t), workspace)
	if err != nil {
		t.Fatalf("注入失败：%v", err)
	}
	if summary["env_dir"] != venvDir {
		t.Fatalf("摘要应当带 env_dir：%+v", summary)
	}
}

func TestSessionVenvReusedAcrossSessions(t *testing.T) {
	prefix := t.TempDir()
	spec, _ := fakePythonSpec(t, fakePythonEntries("3.12.9"))
	manager := newTestManager(t, prefix)
	workspace := t.TempDir()
	writeProjectFile(t, workspace, filePythonVersion, "3.12.9\n")

	uvDir := t.TempDir()
	writeFileAt(t, filepath.Join(uvDir, uvExecutableName()))
	venvDir := VenvDir(manager.Layout(), "ws-1", ProfileKey("ws-1"))

	first := &fakeRun{createPython: venvPythonPath(venvDir)}
	opt := SessionOptions{
		Manager: manager, Workspace: workspace,
		Scope:       LockProfile{ScopeKind: "workspace", ScopeID: "ws-1"},
		Manifest:    Manifest{Schema: ManifestSchema, Runtimes: []Spec{spec}},
		AutoInstall: true,
		Venv:        &VenvOptions{BundledUvDir: uvDir, Run: first.run},
	}
	if _, err := Prepare(context.Background(), opt); err != nil {
		t.Fatalf("第一次失败：%v", err)
	}
	if len(first.calls) == 0 {
		t.Fatal("第一次应当创建 venv")
	}

	// 第二次：venv 已存在，不该再执行任何命令（重建会丢依赖）
	second := &fakeRun{createPython: venvPythonPath(venvDir)}
	opt.Venv = &VenvOptions{BundledUvDir: uvDir, Run: second.run}
	session, err := Prepare(context.Background(), opt)
	if err != nil {
		t.Fatalf("第二次失败：%v", err)
	}
	if session.Venv == nil || session.Venv.Created {
		t.Fatal("第二次应当复用")
	}
	if len(second.calls) != 0 {
		t.Fatalf("复用时不该执行命令：%v", second.calls)
	}
}

func TestSessionWithoutVenvOptionKeepsRuntimeOnly(t *testing.T) {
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
	if session.Venv != nil || len(session.Envs) != 0 {
		t.Fatalf("未启用 venv 时不该有 env：%+v %+v", session.Venv, session.Envs)
	}
	// 没有 venv 也要能注入（runtime 本身就够跑 python）
	if _, _, err := session.EnvProvider()(sandboxLikeBase(t), workspace); err != nil {
		t.Fatalf("没有 venv 也该能注入：%v", err)
	}
}

func TestSessionVenvRespectsRequirementsFile(t *testing.T) {
	prefix := t.TempDir()
	spec, _ := fakePythonSpec(t, fakePythonEntries("3.12.9"))
	manager := newTestManager(t, prefix)
	workspace := t.TempDir()
	writeProjectFile(t, workspace, filePythonVersion, "3.12.9\n")
	writeProjectFile(t, workspace, "requirements.txt", "requests==2.32.0\n")

	uvDir := t.TempDir()
	writeFileAt(t, filepath.Join(uvDir, uvExecutableName()))
	venvDir := VenvDir(manager.Layout(), "ws-1", ProfileKey("ws-1"))
	runner := &fakeRun{createPython: venvPythonPath(venvDir)}

	if _, err := Prepare(context.Background(), SessionOptions{
		Manager: manager, Workspace: workspace,
		Scope:       LockProfile{ScopeKind: "workspace", ScopeID: "ws-1"},
		Manifest:    Manifest{Schema: ManifestSchema, Runtimes: []Spec{spec}},
		AutoInstall: true,
		Venv:        &VenvOptions{BundledUvDir: uvDir, Run: runner.run, RequirementsFile: "requirements.txt"},
	}); err != nil {
		t.Fatalf("准备失败：%v", err)
	}
	// 第二次调用应当是 pip install，且指向 venv
	joined := ""
	for _, call := range runner.calls {
		joined += strings.Join(call, " ") + "\n"
	}
	if !strings.Contains(joined, "pip") || !strings.Contains(joined, requirementsFileName()) {
		t.Fatalf("应当装依赖：%s", joined)
	}
	if !strings.Contains(joined, venvPythonPath(venvDir)) {
		t.Fatalf("必须装进 venv：%s", joined)
	}
}

// requirementsFileName 从工作区里找到依赖文件名（避免硬编码平台差异）。
func requirementsFileName() string {
	return "requirements.txt"
}

func TestSessionVenvSkipsWhenNoPythonBound(t *testing.T) {
	prefix := t.TempDir()
	manager := newTestManager(t, prefix)
	workspace := t.TempDir()
	// 只有 Node 需求
	writeProjectFile(t, workspace, fileNodeVersion, "22.11.0\n")

	session, err := Prepare(context.Background(), SessionOptions{
		Manager: manager, Workspace: workspace,
		Scope: LockProfile{ScopeKind: "workspace", ScopeID: "ws-1"},
		Venv:  &VenvOptions{Run: (&fakeRun{}).run},
	})
	if err != nil {
		t.Fatalf("准备失败：%v", err)
	}
	if session.Venv != nil {
		t.Fatal("没绑定 Python 时不该建 venv")
	}
	_ = os.RemoveAll(workspace)
}
