package skill

import (
	"os"
	"path/filepath"
	"testing"
)

// ---------- IterSkillSidecarFiles ----------

// **只匹配直系子文件里的 *.skill.json**。
func TestIterSkillSidecarFiles(t *testing.T) {
	root := t.TempDir()

	// **两个单文件技能**
	for _, name := range []string{"alpha.skill.json", "beta.skill.json"} {
		path := filepath.Join(root, name)
		if err := os.WriteFile(path, []byte(`{"name":"x"}`), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// **一个技能目录（不该被列出）**
	if err := os.MkdirAll(filepath.Join(root, "gamma"), 0o755); err != nil {
		t.Fatal(err)
	}
	// **一个无关文件（不该被列出）**
	if err := os.WriteFile(filepath.Join(root, "notes.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	got := IterSkillSidecarFiles(root)

	if len(got) != 2 {
		t.Fatalf("应有 2 个：%v", got)
	}
	// **按名字排序**
	if filepath.Base(got[0]) != "alpha.skill.json" {
		t.Fatalf("首个应是 alpha：%v", got)
	}
	if filepath.Base(got[1]) != "beta.skill.json" {
		t.Fatalf("次个应是 beta：%v", got)
	}
}

// **名字恰好是 `.skill.json` 时跳过**。
//
// 那是目录级侧车的标志文件名，不是一个技能（没有前缀）。
func TestIterSkillSidecarFilesSkipsBareName(t *testing.T) {
	root := t.TempDir()

	// **裸名（应跳过）**
	if err := os.WriteFile(
		filepath.Join(root, SkillSidecarSuffix), []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	// **有前缀（应保留）**
	if err := os.WriteFile(
		filepath.Join(root, "real.skill.json"), []byte(`{"name":"real"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	got := IterSkillSidecarFiles(root)

	if len(got) != 1 {
		t.Fatalf("应只留带前缀的：%v", got)
	}
	if filepath.Base(got[0]) != "real.skill.json" {
		t.Fatalf("不对：%v", got)
	}
}

// **不递归**。
func TestIterSkillSidecarFilesNotRecursive(t *testing.T) {
	root := t.TempDir()
	nested := filepath.Join(root, "sub")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	// **嵌套目录里的文件不该被列出**
	if err := os.WriteFile(
		filepath.Join(nested, "deep.skill.json"), []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}

	got := IterSkillSidecarFiles(root)

	if len(got) != 0 {
		t.Fatalf("不该递归：%v", got)
	}
}

// 根不存在。
func TestIterSkillSidecarFilesMissingRoot(t *testing.T) {
	got := IterSkillSidecarFiles(filepath.Join(t.TempDir(), "nope"))

	if len(got) != 0 {
		t.Fatalf("应是空：%v", got)
	}
}

// ---------- LoadSkillSidecarFile ----------

// helper：写一个技能单文件。
func writeSidecar(t *testing.T, root, name, content string) string {
	t.Helper()
	path := filepath.Join(root, name)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// **16 个字段**。
func TestLoadSkillSidecarFileFull(t *testing.T) {
	root := t.TempDir()
	path := writeSidecar(t, root, "full.skill.json", `{
		"name": "full-skill",
		"description": "一个完整的技能",
		"version": "2.1.0",
		"author": "someone",
		"tags": ["a", "b"],
		"exec": {"type": "python", "source": "main.py"},
		"parameters": [{"name": "p1"}],
		"installed_at": 1700000000.5,
		"enabled": false,
		"license": "MIT",
		"compatibility": ">=1.0",
		"allowed_tools": ["bash", "read"],
		"metadata": {"k": "v"},
		"attachments": ["attach.txt"],
		"source_dir": "/src/here",
		"auto_inject": false,
		"origin": "market:foo"
	}`)

	def, err := LoadSkillSidecarFile(path)

	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if def.Name != "full-skill" {
		t.Fatalf("name 不对：%q", def.Name)
	}
	if def.Description != "一个完整的技能" {
		t.Fatalf("description 不对：%q", def.Description)
	}
	if def.Version != "2.1.0" {
		t.Fatalf("version 不对：%q", def.Version)
	}
	if def.Author != "someone" {
		t.Fatalf("author 不对：%q", def.Author)
	}
	if len(def.Tags) != 2 {
		t.Fatalf("tags 不对：%v", def.Tags)
	}
	// **exec 是嵌套对象**
	if def.ExecType != "python" {
		t.Fatalf("exec.type 不对：%q", def.ExecType)
	}
	if def.Source != "main.py" {
		t.Fatalf("exec.source 不对：%q", def.Source)
	}
	if len(def.Parameters) != 1 {
		t.Fatalf("parameters 不对：%v", def.Parameters)
	}
	if def.InstalledAt != 1700000000.5 {
		t.Fatalf("installed_at 不对：%v", def.InstalledAt)
	}
	// **显式 false 生效**
	if def.Enabled {
		t.Fatal("enabled 应是 false")
	}
	if def.License != "MIT" {
		t.Fatalf("license 不对：%q", def.License)
	}
	if def.Compatibility != ">=1.0" {
		t.Fatalf("compatibility 不对：%q", def.Compatibility)
	}
	if len(def.AllowedTools) != 2 {
		t.Fatalf("allowed_tools 不对：%v", def.AllowedTools)
	}
	if def.Metadata["k"] != "v" {
		t.Fatalf("metadata 不对：%v", def.Metadata)
	}
	if len(def.Attachments) != 1 {
		t.Fatalf("attachments 不对：%v", def.Attachments)
	}
	// **source_dir 取自 JSON，不从路径推断**
	if def.SourceDir != "/src/here" {
		t.Fatalf("source_dir 不对：%q", def.SourceDir)
	}
	if def.AutoInject {
		t.Fatal("auto_inject 应是 false")
	}
	if def.Origin != "market:foo" {
		t.Fatalf("origin 不对：%q", def.Origin)
	}
}

// **缺省值**。
func TestLoadSkillSidecarFileDefaults(t *testing.T) {
	root := t.TempDir()
	path := writeSidecar(t, root, "min.skill.json", `{"name": "minimal"}`)

	def, err := LoadSkillSidecarFile(path)

	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	// **exec_type 缺省 prompt**
	if def.ExecType != "prompt" {
		t.Fatalf("exec_type 缺省应是 prompt：%q", def.ExecType)
	}
	// **version 缺省 SkillDefaultVersion**
	if def.Version != SkillDefaultVersion {
		t.Fatalf("version 缺省应是 %q：%q", SkillDefaultVersion, def.Version)
	}
	// **两个布尔缺省 true**
	if !def.Enabled {
		t.Fatal("enabled 应缺省 true")
	}
	if !def.AutoInject {
		t.Fatal("auto_inject 应缺省 true")
	}
	// **空集合不是 nil**
	if def.Tags == nil || def.Attachments == nil || def.AllowedTools == nil {
		t.Fatal("空集合不该是 nil")
	}
	if def.Metadata == nil {
		t.Fatal("metadata 不该是 nil")
	}
}

// **name 缺失报错**。
func TestLoadSkillSidecarFileMissingName(t *testing.T) {
	root := t.TempDir()

	for _, content := range []string{
		`{}`,
		`{"description": "no name"}`,
		`{"name": ""}`,
		`{"name": "   "}`,
		`{"name": 42}`,
	} {
		path := writeSidecar(t, root, "bad.skill.json", content)
		if _, err := LoadSkillSidecarFile(path); err == nil {
			t.Errorf("应报错：%s", content)
		}
	}
}

// **非法 JSON 报错**。
func TestLoadSkillSidecarFileInvalidJSON(t *testing.T) {
	root := t.TempDir()
	path := writeSidecar(t, root, "bad.skill.json", `{not json`)

	if _, err := LoadSkillSidecarFile(path); err == nil {
		t.Fatal("应报错")
	}
}

// **文件不存在报错**。
func TestLoadSkillSidecarFileMissing(t *testing.T) {
	if _, err := LoadSkillSidecarFile(
		filepath.Join(t.TempDir(), "nope.skill.json")); err == nil {
		t.Fatal("应报错")
	}
}

// **exec 不是对象时用缺省**。
func TestLoadSkillSidecarFileBadExec(t *testing.T) {
	root := t.TempDir()
	path := writeSidecar(t, root, "x.skill.json",
		`{"name": "x", "exec": "not-an-object"}`)

	def, err := LoadSkillSidecarFile(path)

	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if def.ExecType != "prompt" {
		t.Fatalf("应退回缺省：%q", def.ExecType)
	}
	if def.Source != "" {
		t.Fatalf("source 应是空：%q", def.Source)
	}
}

// **SourceDir 不从路径推断**。
func TestLoadSkillSidecarFileSourceDirFromJSON(t *testing.T) {
	root := t.TempDir()
	// **JSON 里没有 source_dir**
	path := writeSidecar(t, root, "nosrc.skill.json", `{"name": "nosrc"}`)

	def, err := LoadSkillSidecarFile(path)

	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	// **是空串，不是文件所在目录**
	if def.SourceDir != "" {
		t.Fatalf("不该从路径推断：%q", def.SourceDir)
	}
}

// ---------- 与 Python 语义的对照 ----------

// **两种技能形式都能枚举到**。
//
// 这是切片可行性的核心：Python 的 `_iter_search` 有两个来源——
// `d.glob("*.skill.json")` 与 `iter_skill_dirs(d)`。Go 侧两者现在都有。
func TestBothSkillFormsEnumerated(t *testing.T) {
	root := t.TempDir()

	// **形式一：单文件**
	if err := os.WriteFile(filepath.Join(root, "from-json.skill.json"),
		[]byte(`{"name":"from-json"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	// **形式二：SKILL.md 目录**
	dir := filepath.Join(root, "from-md")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	md := "---\nname: from-md\ndescription: 一个目录技能\n---\n\n正文\n"
	if err := os.WriteFile(filepath.Join(dir, SkillMdFileName),
		[]byte(md), 0o644); err != nil {
		t.Fatal(err)
	}

	// **两种形式各自枚举**
	sidecars := IterSkillSidecarFiles(root)
	dirs := IterSkillDirs(root)

	if len(sidecars) != 1 {
		t.Fatalf("单文件应有 1 个：%v", sidecars)
	}
	if len(dirs) != 1 {
		t.Fatalf("目录应有 1 个：%v", dirs)
	}

	// **各自的 name**
	jsonDef, err := LoadSkillSidecarFile(sidecars[0])
	if err != nil {
		t.Fatalf("解析单文件失败：%v", err)
	}
	mdDef, err := LoadSkillDir(dirs[0])
	if err != nil {
		t.Fatalf("解析目录失败：%v", err)
	}

	if jsonDef.Name != "from-json" {
		t.Fatalf("单文件 name 不对：%q", jsonDef.Name)
	}
	if mdDef.Name != "from-md" {
		t.Fatalf("目录 name 不对：%q", mdDef.Name)
	}

	// **合起来是两个不同的技能**
	names := map[string]bool{jsonDef.Name: true, mdDef.Name: true}
	if len(names) != 2 {
		t.Fatal("应有两个不同技能")
	}
}

// **去重语义与 Python 的 `seen` 一致：先出现的赢**。
func TestSidecarDedupeFirstWins(t *testing.T) {
	root := t.TempDir()

	// **两种形式同名**
	if err := os.WriteFile(filepath.Join(root, "dup.skill.json"),
		[]byte(`{"name":"dup","description":"来自单文件"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "dup")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	md := "---\nname: dup\ndescription: 来自目录\n---\n"
	if err := os.WriteFile(filepath.Join(dir, SkillMdFileName), []byte(md), 0o644); err != nil {
		t.Fatal(err)
	}

	// **模拟 Python 的遍历顺序：先单文件，后目录**
	seen := map[string]*SkillDef{}
	for _, path := range IterSkillSidecarFiles(root) {
		def, err := LoadSkillSidecarFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if _, exists := seen[def.Name]; !exists {
			seen[def.Name] = def
		}
	}
	for _, dirPath := range IterSkillDirs(root) {
		def, err := LoadSkillDir(dirPath)
		if err != nil {
			t.Fatal(err)
		}
		if _, exists := seen[def.Name]; !exists {
			seen[def.Name] = def
		}
	}

	if len(seen) != 1 {
		t.Fatalf("应去重成 1 个：%v", seen)
	}
	// **单文件先出现，所以它的描述赢**
	if seen["dup"].Description != "来自单文件" {
		t.Fatalf("应是先出现的赢：%q", seen["dup"].Description)
	}
}
