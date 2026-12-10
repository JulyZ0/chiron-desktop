package runtime

import (
	"context"
	"path/filepath"
	"testing"
)

// P8-4b 端到端：monorepo 两个子根各用不同 Python 版本，互不干扰。

func TestMonorepoTwoRootsDifferentPythonVersions(t *testing.T) {
	prefix := t.TempDir()
	manager := newTestManager(t, prefix)

	// 造两个子根的运行时（3.11 与 3.12），各自一个 zip
	spec311, _ := fakePythonSpec(t, map[string]string{
		"cpython-3.11.9/python.cmd": "@echo off\r\necho Python 3.11.9\r\n",
	})
	spec311.Version = "3.11.9"
	// zip 里的目录层跟着版本走，否则解包后找不到入口
	spec311.Root = "cpython-3.11.9"
	spec312, _ := fakePythonSpec(t, map[string]string{
		"cpython-3.12.9/python.cmd": "@echo off\r\necho Python 3.12.9\r\n",
	})
	manifest := Manifest{Schema: ManifestSchema, Runtimes: []Spec{spec311, spec312}}

	workspace := t.TempDir()
	for _, dir := range []string{"services/api", "services/api-common"} {
		if err := osMkdir(filepath.Join(workspace, filepath.FromSlash(dir))); err != nil {
			t.Fatal(err)
		}
	}
	writeProjectFile(t, workspace, filepath.Join(chironDirName, fileChironRuntimes), `{
  "roots": {
    "services/api":        {"python": "3.11"},
    "services/api-common": {"python": "3.12"}
  }
}`)
	config, err := ReadRootsConfig(workspace)
	if err != nil {
		t.Fatal(err)
	}
	entries := RootEntries(workspace, config)
	byRelative := map[string]RootEntry{}
	for _, entry := range entries {
		byRelative[entry.Relative] = entry
	}

	prepare := func(root RootEntry) *Session {
		t.Helper()
		session, prepareErr := Prepare(context.Background(), SessionOptions{
			Manager:     manager,
			Workspace:   workspace,
			Scope:       LockProfile{ScopeKind: "project-root", ScopeID: root.Absolute},
			Root:        &root,
			Manifest:    manifest,
			AutoInstall: true,
		})
		if prepareErr != nil {
			t.Fatalf("%s 准备失败：%v", root.Relative, prepareErr)
		}
		return session
	}

	api := prepare(byRelative["services/api"])
	common := prepare(byRelative["services/api-common"])

	// 版本不同
	if len(api.Locations) != 1 || api.Locations[0].Version != "3.11.9" {
		t.Fatalf("api 应当是 3.11.9：%+v", api.Locations)
	}
	if len(common.Locations) != 1 || common.Locations[0].Version != "3.12.9" {
		t.Fatalf("api-common 应当是 3.12.9：%+v", common.Locations)
	}
	// profile 键不同（env 目录分开，互不污染）
	if api.EnvKey() == common.EnvKey() {
		t.Fatalf("两个根的 profile 键必须不同：%q", api.EnvKey())
	}
	// 不干扰：api 的 overlay 里只该有 3.11.9 的目录
	overlay, err := api.Overlay(workspace)
	if err != nil {
		t.Fatalf("api overlay 失败：%v", err)
	}
	for _, dir := range overlay.PathDirs {
		if !containsPath(dir, "3.12.9") {
			continue
		}
		t.Fatalf("api 的 PATH 里不该出现 3.12.9：%v", overlay.PathDirs)
	}
}

// containsPath 判断路径里是否包含某段（用于断言"没混进别的版本"）。
func containsPath(path, fragment string) bool {
	for index := 0; index+len(fragment) <= len(path); index++ {
		if path[index:index+len(fragment)] == fragment {
			return true
		}
	}
	return false
}
