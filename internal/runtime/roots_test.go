package runtime

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// P8-4b：multi-root 归属（用户 D 的场景）。

func setupMonorepo(t *testing.T) (workspace string, config RootsConfig) {
	t.Helper()
	workspace = t.TempDir()
	// 三个根：api、api-common（相邻且前缀相同，专门钉住"最长前缀"）、web
	for _, dir := range []string{"services/api", "services/api-common", "web"} {
		if err := osMkdir(filepath.Join(workspace, filepath.FromSlash(dir))); err != nil {
			t.Fatal(err)
		}
	}
	writeProjectFile(t, workspace, filepath.Join(chironDirName, fileChironRuntimes), `{
  "roots": {
    "services/api":        {"python": "3.11"},
    "services/api-common": {"python": "3.12"},
    "web":                 {"node": "20"}
  }
}`)
	config, err := ReadRootsConfig(workspace)
	if err != nil {
		t.Fatalf("读配置失败：%v", err)
	}
	return workspace, config
}

func osMkdir(path string) error { return os.MkdirAll(path, 0o755) }

func TestAttributeRootUsesLongestPrefix(t *testing.T) {
	workspace, config := setupMonorepo(t)
	entries := RootEntries(workspace, config)
	if len(entries) != 3 {
		t.Fatalf("应当有三个根：%+v", entries)
	}

	// services/api-common 下的文件必须归属 api-common，而不是 api
	cwd := filepath.Join(workspace, "services", "api-common", "pkg")
	entry, matched := AttributeRoot(cwd, entries)
	if !matched {
		t.Fatal("应当命中某个根")
	}
	if entry.Relative != "services/api-common" {
		t.Fatalf("最长前缀归属不对：%q（若是 services/api 就是 bug）", entry.Relative)
	}

	// 边界：api 根自身
	entry, matched = AttributeRoot(filepath.Join(workspace, "services", "api"), entries)
	if !matched || entry.Relative != "services/api" {
		t.Fatalf("根自身应当命中：%+v %v", entry, matched)
	}
}

func TestAttributeRootFallsBackWhenOutside(t *testing.T) {
	workspace, config := setupMonorepo(t)
	entries := RootEntries(workspace, config)
	// 工作区根不属于任何子根
	if _, matched := AttributeRoot(workspace, entries); matched {
		t.Fatal("工作区根不该命中子根（应由默认 profile 承接）")
	}
	// 兄弟目录（名字前缀相同但不同目录）也不该命中
	if _, matched := AttributeRoot(filepath.Join(workspace, "services", "api-extra"), entries); matched {
		t.Fatal("`api-extra` 不是 `api` 的子目录")
	}
}

func TestDetectForRootUsesRootSpecificDeclarations(t *testing.T) {
	workspace, config := setupMonorepo(t)
	entries := RootEntries(workspace, config)

	byRelative := map[string]RootEntry{}
	for _, entry := range entries {
		byRelative[entry.Relative] = entry
	}

	api := DetectForRoot(workspace, byRelative["services/api"])
	if len(api) != 1 || api[0].Kind != KindPython || api[0].Constraint != "3.11" {
		t.Fatalf("api 应当要求 python 3.11：%+v", api)
	}
	common := DetectForRoot(workspace, byRelative["services/api-common"])
	if len(common) != 1 || common[0].Constraint != "3.12" {
		t.Fatalf("api-common 应当要求 python 3.12：%+v", common)
	}
	// 来源里要能看出是哪个根的声明
	if common[0].Source == "" || !strings.Contains(common[0].Source, "roots.services/api-common") {
		t.Fatalf("来源应当指向 roots 段：%q", common[0].Source)
	}
}

func TestDetectForRootPrefersRootConfigOverFiles(t *testing.T) {
	workspace, config := setupMonorepo(t)
	entries := RootEntries(workspace, config)
	var api RootEntry
	for _, entry := range entries {
		if entry.Relative == "services/api" {
			api = entry
		}
	}
	// 根里再放一个 .python-version，应当被 roots 段覆盖
	writeProjectFile(t, filepath.Join(workspace, "services", "api"), filePythonVersion, "3.10.0\n")
	detected := DetectForRoot(workspace, api)
	if len(detected) != 1 || detected[0].Constraint != "3.11" {
		t.Fatalf("roots 段应当覆盖文件声明：%+v", detected)
	}
	if !detected[0].Explicit {
		t.Fatal("应当标记为显式")
	}
}

func TestProfileKeyForRoot(t *testing.T) {
	if got := ProfileKeyForRoot("/ws", "."); got != DefaultProfileKey {
		t.Fatalf("工作区根应当用默认键：%q", got)
	}
	a := ProfileKeyForRoot("/ws", "services/api")
	b := ProfileKeyForRoot("/ws", "services/api-common")
	if a == b {
		t.Fatal("不同根必须有不同的 profile 键（否则 env 会互相污染）")
	}
	// 同一根永远同一键
	if ProfileKeyForRoot("/ws", "services/api") != a {
		t.Fatal("同一根应当稳定")
	}
}

func TestRootsConfigReportsBrokenJSON(t *testing.T) {
	workspace := t.TempDir()
	writeProjectFile(t, workspace, filepath.Join(chironDirName, fileChironRuntimes), "{oops")
	if _, err := ReadRootsConfig(workspace); err == nil {
		t.Fatal("坏 JSON 必须报错")
	}
	// 没有配置文件 → 空配置不报错
	if config, err := ReadRootsConfig(t.TempDir()); err != nil || len(config.Roots) != 0 {
		t.Fatalf("缺失应当返回空配置：%v %+v", err, config)
	}
}
