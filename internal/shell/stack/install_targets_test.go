package stack

import "testing"

// 这组测试钉住"删除 python-engine 时安装目标自动消失"这条契约。
// 不真的删目录，只喂一个没有 engine 的组件表。

func TestBuildRuntimeTargetsFromComponents(t *testing.T) {
	components := []PythonSideComponent{
		{ID: "core", SourceDir: "desktop-local", EntryRel: "app/launcher.py"},
		{ID: "pageindex", SourceDir: "pageindex-service", EntryRel: "app/search_api.py"},
	}
	targets := buildRuntimeTargets(components)
	if len(targets) != 2 {
		t.Fatalf("应当生成 2 个安装目标：%+v", targets)
	}
	for _, target := range targets {
		if target.ID == "engine" {
			t.Fatal("组件表里没有 engine 时不该生成 engine 安装目标")
		}
		if target.SourcesDir == "" || target.RootName == "" {
			t.Fatalf("安装目标字段不全：%+v", target)
		}
	}
	// ID 顺序跟随组件表，便于界面稳定显示。
	if targets[0].ID != "core" || targets[1].ID != "pageindex" {
		t.Fatalf("顺序应当跟随组件表：%+v", targets)
	}
}

func TestBuildRuntimeTargetsSkipsUnknownMeta(t *testing.T) {
	// 组件表新增但元信息没补：跳过，不生成半成品安装项。
	components := []PythonSideComponent{
		{ID: "core", SourceDir: "desktop-local", EntryRel: "app/launcher.py"},
		{ID: "brand-new", SourceDir: "new-service", EntryRel: "app/main.py"},
	}
	targets := buildRuntimeTargets(components)
	if len(targets) != 1 || targets[0].ID != "core" {
		t.Fatalf("未知组件应当被跳过：%+v", targets)
	}
}

func TestRuntimeTargetsMatchesComponents(t *testing.T) {
	// 全局表必须与组件表一致（两处 ID 集合相同）。
	componentIDs := map[string]bool{}
	for _, component := range PythonSideComponents {
		componentIDs[component.ID] = true
	}
	for _, target := range RuntimeTargets {
		if !componentIDs[target.ID] {
			t.Fatalf("安装目标 %s 在组件表里找不到对应项", target.ID)
		}
	}
	if len(RuntimeTargets) != len(componentIDs) {
		t.Fatalf("数量不一致：目标 %d / 组件 %d", len(RuntimeTargets), len(componentIDs))
	}
}

func TestResolveTargetAfterEngineRemoval(t *testing.T) {
	// 逐个验证：表格里每个 ID 都能解析，未知 ID 会报错且错误信息列出可选项。
	for _, target := range RuntimeTargets {
		if _, err := ResolveTarget(target.ID); err != nil {
			t.Fatalf("%s 应当可解析：%v", target.ID, err)
		}
	}
	if _, err := ResolveTarget("nope"); err == nil {
		t.Fatal("未知目标应当报错")
	}
}
