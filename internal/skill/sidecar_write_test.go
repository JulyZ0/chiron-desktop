package skill

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// writeSkillDir 在临时根下造一个技能目录。
func writeSkillDir(t *testing.T, root, name, description string) string {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	md := "---\nname: " + name + "\ndescription: " + description + "\n---\n\n正文\n"
	if err := os.WriteFile(filepath.Join(dir, SkillMdFileName), []byte(md), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// **停用的技能仍然能被加载**：`enabled=false` 只是状态，不是「不存在」。
//
// 这是「停用之后从列表里消失」那个 bug 的回归测试：`LoadSkillDir` 曾经
// 硬编码 `Enabled: true`，sidecar 里的 `enabled` 被完全忽略。
func TestLoadSkillDirHonoursSidecarEnabled(t *testing.T) {
	root := t.TempDir()
	dir := writeSkillDir(t, root, "demo", "演示技能")

	if _, err := UpdateSkillSidecar(dir, map[string]any{"enabled": false}); err != nil {
		t.Fatalf("写 sidecar 失败：%v", err)
	}

	def, err := LoadSkillDir(dir)
	if err != nil {
		t.Fatalf("停用的技能必须仍然可加载：%v", err)
	}
	if def.Name != "demo" {
		t.Fatalf("name 不对：%q", def.Name)
	}
	if def.Enabled {
		t.Fatal("sidecar 里 enabled=false 应当生效")
	}
}

// **没有 sidecar 时默认启用**。
func TestLoadSkillDirEnabledByDefault(t *testing.T) {
	root := t.TempDir()
	dir := writeSkillDir(t, root, "fresh", "新装的技能")

	def, err := LoadSkillDir(dir)
	if err != nil {
		t.Fatalf("加载失败：%v", err)
	}
	if !def.Enabled {
		t.Fatal("缺省应当启用")
	}
	if !def.AutoInject {
		t.Fatal("auto_inject 缺省应当为真")
	}
}

// **改 enabled 不冲掉其它字段**（origin / version / auto_inject 必须留住）。
//
// 用「切一次开关就把市场来源写成空」的方式能换掉来源分组，也会让升级
// 失去来源——所以 sidecar 必须是读-改-写。
func TestUpdateSkillSidecarMergesInsteadOfReplacing(t *testing.T) {
	root := t.TempDir()
	dir := writeSkillDir(t, root, "merged", "合并测试")

	original := map[string]any{
		"origin":      "market:builtin/merged",
		"auto_inject": false,
		"version":     "2.0.0",
	}
	if _, err := UpdateSkillSidecar(dir, original); err != nil {
		t.Fatalf("写 sidecar 失败：%v", err)
	}
	if _, err := UpdateSkillSidecar(dir, map[string]any{"enabled": false}); err != nil {
		t.Fatalf("第二次写 sidecar 失败：%v", err)
	}

	raw, err := os.ReadFile(filepath.Join(dir, SkillMetaFileName))
	if err != nil {
		t.Fatal(err)
	}
	var meta map[string]any
	if err := json.Unmarshal(raw, &meta); err != nil {
		t.Fatalf("sidecar 不是合法 JSON：%v", err)
	}
	if meta["origin"] != "market:builtin/merged" {
		t.Fatalf("origin 被冲掉了：%v", meta["origin"])
	}
	if meta["version"] != "2.0.0" {
		t.Fatalf("version 被冲掉了：%v", meta["version"])
	}
	if meta["auto_inject"] != false {
		t.Fatalf("auto_inject 被冲掉了：%v", meta["auto_inject"])
	}
	if meta["enabled"] != false {
		t.Fatalf("enabled 没写进去：%v", meta["enabled"])
	}

	// **加载结果三处覆盖都生效**
	def, err := LoadSkillDir(dir)
	if err != nil {
		t.Fatalf("加载失败：%v", err)
	}
	if def.Enabled {
		t.Fatal("enabled 应是 false")
	}
	if def.AutoInject {
		t.Fatal("auto_inject 应是 false")
	}
	if def.Origin != "market:builtin/merged" {
		t.Fatalf("origin 不对：%q", def.Origin)
	}
	if def.Version != "2.0.0" {
		t.Fatalf("version 不对：%q", def.Version)
	}
}

// **坏 JSON 不覆盖**：那是一份别人写坏的数据，静默丢弃等于毁掉它。
func TestUpdateSkillSidecarRejectsInvalidJSON(t *testing.T) {
	root := t.TempDir()
	dir := writeSkillDir(t, root, "broken", "坏 sidecar")
	sidecar := filepath.Join(dir, SkillMetaFileName)
	if err := os.WriteFile(sidecar, []byte(`{not json`), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := UpdateSkillSidecar(dir, map[string]any{"enabled": false}); err == nil {
		t.Fatal("坏 JSON 应当报错")
	}
	raw, err := os.ReadFile(sidecar)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != `{not json` {
		t.Fatalf("原文件被改写了：%q", string(raw))
	}
}

// **空更新直接报错**：写一份「什么都没改」的文件没有意义。
func TestUpdateSkillSidecarRejectsEmptyUpdate(t *testing.T) {
	dir := writeSkillDir(t, t.TempDir(), "empty", "空更新")
	if _, err := UpdateSkillSidecar(dir, nil); err == nil {
		t.Fatal("空更新应当报错")
	}
}
