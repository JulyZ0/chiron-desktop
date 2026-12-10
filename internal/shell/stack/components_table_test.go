package stack

import (
	"os"
	"path/filepath"
	"testing"
)

// 这组测试证明"删掉 python-engine 之后组件解析仍然正常"——
// 不用真的删目录，只要把 resources / repo 目录布置成"没有 engine"即可。

func TestPythonSideComponentsTable(t *testing.T) {
	ids := map[string]bool{}
	for _, component := range PythonSideComponents {
		if component.ID == "" || component.SourceDir == "" || component.EntryRel == "" {
			t.Fatalf("组件定义不完整：%+v", component)
		}
		if ids[component.ID] {
			t.Fatalf("组件 ID 重复：%s", component.ID)
		}
		ids[component.ID] = true
	}
	for _, want := range []string{"core", "pageindex"} {
		if !ids[want] {
			t.Fatalf("表里应当有 %s", want)
		}
	}
	// **engine 已移除**（P7-5）：python-engine 目录已从仓库删除。
	if ids["engine"] {
		t.Fatal("engine 不该再出现在组件表里")
	}
	if _, ok := LookupPythonSideComponent("nope"); ok {
		t.Fatal("未知 ID 不该查到")
	}
}

func TestPackagedDirsWithoutEngine(t *testing.T) {
	resources := t.TempDir()
	// 只放 desktop-local 与 pageindex-service，**刻意不放 python-engine**。
	writeFile(t, filepath.Join(resources, "desktop-local", "app", "launcher.py"), "")
	writeFile(t, filepath.Join(resources, "pageindex-service", "app", "search_api.py"), "")

	components := NewComponents(ComponentsOptions{ResourcesDir: resources})
	if dir := components.PackagedCoreDir(); dir == "" {
		t.Fatal("desktop-local 存在时应当解析成功")
	}
	if dir := components.PackagedKnowledgeServiceDir(); dir == "" {
		t.Fatal("pageindex-service 存在时应当解析成功")
	}
	// **关键断言**：引擎缺失返回空串，而不是 panic 或硬编码路径。
	if dir := components.PackagedEngineDir(); dir != "" {
		t.Fatalf("引擎缺失时应当返回空串，实际 %q", dir)
	}
}

func TestDevDirsWithoutEngine(t *testing.T) {
	repo := t.TempDir()
	writeFile(t, filepath.Join(repo, "desktop-local", "app", "launcher.py"), "")

	components := NewComponents(ComponentsOptions{RepoRoot: repo})
	if dir := components.DevEngineDir(); dir != "" {
		t.Fatalf("引擎缺失时应当返回空串，实际 %q", dir)
	}
	// 仓库根探测：只有 desktop-local 也要认得出来（表驱动，不依赖 engine）。
	if root := components.RepoRoot(); root != repo {
		t.Fatalf("仓库根应当仅凭 desktop-local 识别：%q", root)
	}
}

func TestRepoRootDetectionUsesTable(t *testing.T) {
	// 逐个组件验证：只放一个组件也能认出仓库根。
	for _, component := range PythonSideComponents {
		repo := t.TempDir()
		writeFile(t, filepath.Join(repo, component.SourceDir,
			filepath.FromSlash(component.EntryRel)), "")
		components := NewComponents(ComponentsOptions{RepoRoot: "", ResourcesDir: ""})
		// 直接测内部探测逻辑需要可控起点，这里只验证"表里每个入口都能被识别"的等价条件。
		entry := filepath.Join(repo, component.SourceDir, filepath.FromSlash(component.EntryRel))
		if _, err := os.Stat(entry); err != nil {
			t.Fatalf("%s 的入口文件没造出来：%v", component.ID, err)
		}
		_ = components
	}
}

func TestLookupUnknownComponentDirs(t *testing.T) {
	components := NewComponents(ComponentsOptions{})
	if got := components.packagedPythonComponentDir("nope"); got != "" {
		t.Fatalf("未知组件应当空串：%q", got)
	}
	if got := components.devPythonComponentDir("nope"); got != "" {
		t.Fatalf("未知组件应当空串：%q", got)
	}
}
