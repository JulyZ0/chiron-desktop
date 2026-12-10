package runtime

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// P8-5b：同一 node 22 能挂不同版本的 pnpm，两个 profile 互不影响。

func fakeNodeSpec(t *testing.T) Spec {
	t.Helper()
	spec, _ := fakePythonSpec(t, map[string]string{
		"node-v22.11.0/node.cmd": "@echo off\r\necho v22.11.0\r\n",
	})
	spec.Kind = KindNode
	spec.Version = "22.11.0"
	spec.Root = "node-v22.11.0"
	spec.Entry = "node.cmd"
	spec.PathDirs = []string{"."}
	return spec
}

func fakePnpmSpec(t *testing.T, version string) Spec {
	t.Helper()
	spec, _ := fakePythonSpec(t, map[string]string{
		"pnpm-" + version + "/pnpm.cmd": "@echo off\r\necho " + version + "\r\n",
	})
	spec.Kind = KindNode
	spec.Name = "pnpm"
	spec.Version = version
	spec.Root = "pnpm-" + version
	spec.Entry = "pnpm.cmd"
	spec.PathDirs = []string{"."}
	return spec
}

func TestComponentInstallsToComponentsDir(t *testing.T) {
	prefix := t.TempDir()
	manager := newTestManager(t, prefix)
	spec := fakePnpmSpec(t, "9.12.3")

	if _, err := manager.Ensure(context.Background(), spec); err != nil {
		t.Fatalf("安装组件失败：%v", err)
	}
	want := manager.Layout().ComponentDir("pnpm", "9.12.3")
	if _, err := os.Stat(filepath.Join(want, "pnpm-9.12.3", "pnpm.cmd")); err != nil {
		t.Fatalf("组件应当装在 components 目录：%v", err)
	}
	// **不能**污染 node 运行时目录
	if _, err := os.Stat(manager.Layout().Dir(KindNode, "9.12.3")); err == nil {
		t.Fatal("组件不该装成 node 运行时")
	}
}

func TestManifestLookupSkipsComponents(t *testing.T) {
	node := fakeNodeSpec(t)
	pnpm := fakePnpmSpec(t, "9.12.3")
	manifest := Manifest{Schema: ManifestSchema, Runtimes: []Spec{node, pnpm}}

	// 组件版本号不能命中运行时
	if _, ok := manifest.Lookup(KindNode, "9.12.3", platform()); ok {
		t.Fatal("pnpm 的版本号不该被当成 node 运行时")
	}
	// 运行时版本列表里也不该出现组件版本
	versions := manifest.Versions(KindNode)
	for _, version := range versions {
		if version == "9.12.3" {
			t.Fatalf("组件版本混进运行时版本列表：%v", versions)
		}
	}
	// 组件可以单独查到
	got, ok := manifest.LookupComponent("pnpm", "9.12.3", platform())
	if !ok || got.Name != "pnpm" {
		t.Fatalf("应当查到组件：%+v %v", got, ok)
	}
	if len(manifest.Components()) != 1 {
		t.Fatalf("组件列表应当只有一条：%+v", manifest.Components())
	}
}

func TestTwoProfilesShareNodeButDifferentPnpm(t *testing.T) {
	prefix := t.TempDir()
	manager := newTestManager(t, prefix)
	workspace := t.TempDir()
	writeProjectFile(t, workspace, fileNodeVersion, "22.11.0\n")

	node := fakeNodeSpec(t)
	pnpmOld := fakePnpmSpec(t, "9.12.3")
	pnpmNew := fakePnpmSpec(t, "9.13.0")
	manifest := Manifest{Schema: ManifestSchema, Runtimes: []Spec{node, pnpmOld, pnpmNew}}

	// 两个 profile 共享同一个 node 运行时，只组件版本不同
	build := func(profileKey, pnpmVersion string) *Session {
		t.Helper()
		session, err := Prepare(context.Background(), SessionOptions{
			Manager:     manager,
			Workspace:   workspace,
			Scope:       LockProfile{ScopeKind: "workspace", ScopeID: "ws-" + profileKey},
			ProfileKey:  profileKey,
			Manifest:    manifest,
			AutoInstall: true,
		})
		if err != nil {
			t.Fatalf("准备 %s 失败：%v", profileKey, err)
		}
		// 模拟解析阶段把组件版本带进 Profile（实际由锁文件驱动）
		session.Resolved.Profile.Runtimes[0].Components = map[string]string{"pnpm": pnpmVersion}
		if err := session.installComponents(context.Background()); err != nil {
			t.Fatalf("安装组件 %s 失败：%v", pnpmVersion, err)
		}
		return session
	}

	first := build("a", "9.12.3")
	second := build("b", "9.13.0")

	// 运行时共享：同一个 node 版本、同一个目录
	if first.Locations[0].RootDir != second.Locations[0].RootDir {
		t.Fatalf("node 运行时应当共享：%q ≠ %q", first.Locations[0].RootDir, second.Locations[0].RootDir)
	}
	// 组件不同：各自只挂自己的 pnpm
	firstPaths := strings.Join(componentPaths(first), ",")
	secondPaths := strings.Join(componentPaths(second), ",")
	if !strings.Contains(firstPaths, "9_12_3") && !strings.Contains(firstPaths, "9.12.3") {
		t.Fatalf("a 应当挂 9.12.3：%s", firstPaths)
	}
	if strings.Contains(firstPaths, "9.13.0") || strings.Contains(firstPaths, "9_13_0") {
		t.Fatalf("a 不该挂 9.13.0：%s", firstPaths)
	}
	if !strings.Contains(secondPaths, "9.13.0") && !strings.Contains(secondPaths, "9_13_0") {
		t.Fatalf("b 应当挂 9.13.0：%s", secondPaths)
	}
	// env 目录不同（profile 键不同）
	if first.EnvKey() == second.EnvKey() {
		t.Fatal("两个 profile 的键必须不同")
	}
}

// componentPaths 收集会话里除第一个（运行时）之外的 PATH 目录。
func componentPaths(session *Session) []string {
	overlay, err := session.Overlay(session.opts.Workspace)
	if err != nil {
		return nil
	}
	if len(overlay.PathDirs) <= 1 {
		return nil
	}
	return overlay.PathDirs[1:]
}

func TestLockfileKeepsComponentVersions(t *testing.T) {
	refs := []RuntimeRef{{
		Kind: KindNode, Version: "22.11.0",
		Components: map[string]string{"pnpm": "9.12.3", "corepack": "0.29.4"},
	}}
	lock := NewLockfile(LockProfile{ScopeKind: "workspace", ScopeID: "ws"}, refs, LockProject{})
	// 三个维度都影响哈希：换组件版本必须改变环境指纹
	other := NewLockfile(LockProfile{ScopeKind: "workspace", ScopeID: "ws"},
		[]RuntimeRef{{Kind: KindNode, Version: "22.11.0",
			Components: map[string]string{"pnpm": "9.13.0", "corepack": "0.29.4"}}},
		LockProject{})
	if lock.Hash == other.Hash {
		t.Fatal("组件版本变化必须改变环境哈希")
	}
	// round-trip 后组件版本仍在
	root := t.TempDir()
	if err := WriteLockfile(root, lock); err != nil {
		t.Fatal(err)
	}
	read, err := ReadLockfile(root)
	if err != nil || read == nil {
		t.Fatalf("读回失败：%v", err)
	}
	if read.Runtimes[0].Components["pnpm"] != "9.12.3" {
		t.Fatalf("组件版本丢了：%+v", read.Runtimes[0].Components)
	}
}
