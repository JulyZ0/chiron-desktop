package agent

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// stubLoader 是测试用的覆盖加载器。
type stubLoader struct {
	data map[string]any
	err  error
}

func (s stubLoader) Load() (map[string]any, error) {
	if s.err != nil {
		return nil, s.err
	}
	return s.data, nil
}

// ---------- 模式归一化 ----------

// **`minimal` 是 `normal` 的别名**（历史遗留）。
func TestNormalizeAgentMode(t *testing.T) {
	cases := map[string]string{
		"":         ModeNormal,
		"normal":   ModeNormal,
		"code":     ModeCode,
		"  CODE  ": ModeCode,
		"minimal":  ModeNormal, // 别名
		"MINIMAL":  ModeNormal,
		"bogus":    ModeNormal, // 未知退回 normal
	}

	for input, want := range cases {
		if got := NormalizeAgentMode(input); got != want {
			t.Errorf("NormalizeAgentMode(%q) = %q，期望 %q", input, got, want)
		}
	}
}

func TestIsValidAgentMode(t *testing.T) {
	if !IsValidAgentMode(ModeNormal) || !IsValidAgentMode(ModeCode) {
		t.Fatal("两个模式都该合法")
	}
	if IsValidAgentMode("minimal") {
		t.Fatal("minimal 不是独立模式")
	}
	if IsValidAgentMode("") || IsValidAgentMode("bogus") {
		t.Fatal("非法模式不该通过")
	}
}

// ---------- 基础配置 ----------

func TestBaseModes(t *testing.T) {
	// normal 模式
	normal := DefaultModeConfig(ModeNormal)
	if normal.Mode != ModeNormal {
		t.Fatalf("模式不对：%q", normal.Mode)
	}
	if normal.Persona != "" {
		t.Fatal("normal 不该有 persona")
	}
	if !normal.IncludeContext || !normal.EnableCompaction {
		t.Fatal("normal 应启用上下文与压缩")
	}
	if len(normal.IncludeTools) != 45 {
		t.Fatalf("normal 应有 45 个工具，实际 %d", len(normal.IncludeTools))
	}

	// code 模式
	code := DefaultModeConfig(ModeCode)
	if code.Mode != ModeCode {
		t.Fatalf("模式不对：%q", code.Mode)
	}
	if code.Persona == "" {
		t.Fatal("code 应有 persona")
	}
	if len(code.IncludeTools) != 24 {
		t.Fatalf("code 应有 24 个工具，实际 %d", len(code.IncludeTools))
	}
}

// normal 的工具集不含重复。
func TestCoreToolNamesUnique(t *testing.T) {
	seen := map[string]struct{}{}
	for _, name := range CoreToolNames {
		if _, exists := seen[name]; exists {
			t.Errorf("重复：%q", name)
		}
		seen[name] = struct{}{}
	}
}

func TestCodeToolNamesUnique(t *testing.T) {
	seen := map[string]struct{}{}
	for _, name := range CodeToolNames {
		if _, exists := seen[name]; exists {
			t.Errorf("重复：%q", name)
		}
		seen[name] = struct{}{}
	}
}

// **code 模式去掉的是浏览器与桌面控制**：编码时用不到它们。
func TestCodeModeExcludesBrowserAndComputer(t *testing.T) {
	code := DefaultModeConfig(ModeCode)

	for _, name := range code.IncludeTools {
		if strings.HasPrefix(name, "browser_") {
			t.Errorf("code 模式不该含 %q", name)
		}
		if strings.HasPrefix(name, "computer_") {
			t.Errorf("code 模式不该含 %q", name)
		}
	}

	// normal 模式应该含
	normal := DefaultModeConfig(ModeNormal)
	if !normal.HasTool("browser_navigate") {
		t.Fatal("normal 应含浏览器工具")
	}
	if !normal.HasTool("computer_click") {
		t.Fatal("normal 应含桌面工具")
	}
}

// code 模式有 normal 没有的工具。
func TestCodeModeAddsTools(t *testing.T) {
	code := DefaultModeConfig(ModeCode)

	// 这些是 code 独有（normal 里没有）
	for _, name := range []string{"edit_file", "glob_files", "persistent_shell", "run_code", "git_diff"} {
		if !code.HasTool(name) {
			t.Errorf("code 应含 %q", name)
		}
		if DefaultModeConfig(ModeNormal).HasTool(name) {
			t.Errorf("%q 不该在 normal 里", name)
		}
	}
}

// 工具集差异能被正确计算。
func TestToolNamesDiff(t *testing.T) {
	removed, added := ToolNamesDiff(CoreToolNames, CodeToolNames)

	// 去掉了浏览器与桌面
	if len(removed) == 0 {
		t.Fatal("应有被移除的工具")
	}
	foundBrowser := false
	for _, name := range removed {
		if strings.HasPrefix(name, "browser_") {
			foundBrowser = true
		}
	}
	if !foundBrowser {
		t.Fatalf("移除列表应含浏览器工具：%v", removed)
	}

	// 新增了编辑类工具
	if len(added) == 0 {
		t.Fatal("应有新增的工具")
	}
	hasEdit := false
	for _, name := range added {
		if name == "edit_file" {
			hasEdit = true
		}
	}
	if !hasEdit {
		t.Fatalf("新增列表应含 edit_file：%v", added)
	}
}

// ---------- 配置方法 ----------

func TestModeConfigAllTools(t *testing.T) {
	config := ModeConfig{
		IncludeTools: []string{"a", "b"},
		ExtraTools:   []string{"c", "a"}, // a 重复
	}

	all := config.AllTools()
	if len(all) != 3 {
		t.Fatalf("应去重后 3 个，实际 %v", all)
	}
	// 保留顺序：先 include 后 extra
	if all[0] != "a" || all[1] != "b" || all[2] != "c" {
		t.Fatalf("顺序不对：%v", all)
	}
}

func TestModeConfigHasTool(t *testing.T) {
	config := ModeConfig{
		IncludeTools: []string{"a"},
		ExtraTools:   []string{"b"},
	}

	if !config.HasTool("a") || !config.HasTool("b") {
		t.Fatal("两个都该有")
	}
	if config.HasTool("c") {
		t.Fatal("c 不该有")
	}
}

func TestModeConfigDict(t *testing.T) {
	config := ModeConfig{
		Mode:             ModeCode,
		Persona:          "人格",
		IncludeContext:   true,
		IncludeTools:     []string{"a"},
		EnableCompaction: true,
	}

	dict := config.Dict()
	if dict["mode"] != ModeCode {
		t.Fatalf("mode 不对：%v", dict)
	}
	if dict["persona"] != "人格" {
		t.Fatalf("persona 不对：%v", dict)
	}

	// 空字段不该出现
	empty := ModeConfig{Mode: ModeNormal, IncludeTools: []string{"a"}}
	dict = empty.Dict()
	if _, ok := dict["persona"]; ok {
		t.Fatalf("空 persona 不该输出：%v", dict)
	}
	if _, ok := dict["extra_tools"]; ok {
		t.Fatalf("空 extra_tools 不该输出：%v", dict)
	}
}

func TestDescribeMode(t *testing.T) {
	normal := DescribeMode(DefaultModeConfig(ModeNormal))
	if !strings.Contains(normal, "normal") || !strings.Contains(normal, "45 个工具") {
		t.Fatalf("描述不对：%q", normal)
	}
	if !strings.Contains(normal, "persona 无") {
		t.Fatalf("应说明无 persona：%q", normal)
	}

	code := DescribeMode(DefaultModeConfig(ModeCode))
	if !strings.Contains(code, "code") || !strings.Contains(code, "24 个工具") {
		t.Fatalf("描述不对：%q", code)
	}
}

// ---------- 覆盖加载 ----------

func TestGetModeConfigNoLoader(t *testing.T) {
	config := GetModeConfig(ModeCode, nil)
	if len(config.IncludeTools) != 24 {
		t.Fatalf("应用基础配置，实际 %d", len(config.IncludeTools))
	}
}

// **加载失败时退回基础配置**：模式系统不该因为配置文件坏了就不可用。
func TestGetModeConfigLoaderError(t *testing.T) {
	config := GetModeConfig(ModeCode, stubLoader{err: errors.New("读取失败")})
	if len(config.IncludeTools) != 24 {
		t.Fatalf("应退回基础配置，实际 %d", len(config.IncludeTools))
	}
	if config.Persona != CodeModePersona {
		t.Fatal("persona 应是基础的")
	}
}

func TestGetModeConfigWithOverrides(t *testing.T) {
	loader := stubLoader{data: map[string]any{
		"code": map[string]any{
			"persona": "自定义人格",
		},
	}}

	config := GetModeConfig(ModeCode, loader)
	if config.Persona != "自定义人格" {
		t.Fatalf("persona 应被覆盖：%q", config.Persona)
	}
	// 未覆盖的字段保持
	if len(config.IncludeTools) != 24 {
		t.Fatalf("工具集不该变：%d", len(config.IncludeTools))
	}
}

// ---------- 覆盖应用 ----------

// 每个字段独立覆盖：只改 persona 不影响工具集。
func TestApplyOverridesIndependentFields(t *testing.T) {
	base := DefaultModeConfig(ModeCode)

	// 只改 persona
	config := ApplyOverrides(base, map[string]any{
		"code": map[string]any{"persona": "新人格"},
	})
	if config.Persona != "新人格" {
		t.Fatalf("persona 不对：%q", config.Persona)
	}
	if len(config.IncludeTools) != 24 {
		t.Fatal("工具集不该变")
	}
	if !config.IncludeContext {
		t.Fatal("上下文开关不该变")
	}

	// 只改工具
	config = ApplyOverrides(base, map[string]any{
		"code": map[string]any{"include_tools": []any{"x", "y"}},
	})
	if len(config.IncludeTools) != 2 {
		t.Fatalf("工具集应被替换：%v", config.IncludeTools)
	}
	if config.Persona != CodeModePersona {
		t.Fatal("persona 不该变")
	}
}

func TestApplyOverridesExtraTools(t *testing.T) {
	base := DefaultModeConfig(ModeCode)

	config := ApplyOverrides(base, map[string]any{
		"code": map[string]any{"extra_tools": []any{"custom_tool"}},
	})
	if len(config.ExtraTools) != 1 || config.ExtraTools[0] != "custom_tool" {
		t.Fatalf("extra_tools 不对：%v", config.ExtraTools)
	}
	// AllTools 应包含它
	if !config.HasTool("custom_tool") {
		t.Fatal("AllTools 应含追加项")
	}
}

func TestApplyOverridesBooleans(t *testing.T) {
	base := DefaultModeConfig(ModeNormal)

	config := ApplyOverrides(base, map[string]any{
		"normal": map[string]any{
			"include_context":   false,
			"enable_compaction": false,
		},
	})

	if config.IncludeContext {
		t.Fatal("include_context 应被关闭")
	}
	if config.EnableCompaction {
		t.Fatal("enable_compaction 应被关闭")
	}
}

func TestApplyOverridesCompaction(t *testing.T) {
	base := DefaultModeConfig(ModeNormal)

	config := ApplyOverrides(base, map[string]any{
		"normal": map[string]any{
			"compaction": map[string]any{"max_context_tokens": 4096},
		},
	})

	if config.Compaction == nil {
		t.Fatal("compaction 应被设置")
	}
	if config.Compaction["max_context_tokens"] != 4096 {
		t.Fatalf("值不对：%v", config.Compaction)
	}
}

// 没有对应模式的覆盖时原样返回。
func TestApplyOverridesNoMatch(t *testing.T) {
	base := DefaultModeConfig(ModeNormal)

	// 覆盖里只有 code
	config := ApplyOverrides(base, map[string]any{
		"code": map[string]any{"persona": "x"},
	})
	if config.Persona != "" {
		t.Fatal("normal 不该被 code 的覆盖影响")
	}

	// 空覆盖
	config = ApplyOverrides(base, map[string]any{})
	if len(config.IncludeTools) != 45 {
		t.Fatal("空覆盖不该改配置")
	}

	// 覆盖项不是对象
	config = ApplyOverrides(base, map[string]any{"normal": "not an object"})
	if len(config.IncludeTools) != 45 {
		t.Fatal("非对象覆盖应被忽略")
	}
}

// ---------- 文件加载器 ----------

func TestFileOverridesLoader(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "overrides.json")

	content := `{"code":{"persona":"文件人格"}}`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("准备失败：%v", err)
	}

	loader := FileOverridesLoader{Path: path}
	data, err := loader.Load()
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if len(data) == 0 {
		t.Fatal("应读到覆盖")
	}
}

// **文件不存在视为无覆盖**（不是错误）：覆盖是可选的。
func TestFileOverridesLoaderMissing(t *testing.T) {
	loader := FileOverridesLoader{Path: filepath.Join(t.TempDir(), "nope.json")}
	data, err := loader.Load()

	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if len(data) != 0 {
		t.Fatalf("应是空：%v", data)
	}
}

// **JSON 损坏也返回空**：一个坏文件不该让整个模式系统失效。
func TestFileOverridesLoaderCorrupt(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(path, []byte("not json {{{"), 0o600); err != nil {
		t.Fatalf("准备失败：%v", err)
	}

	loader := FileOverridesLoader{Path: path}
	data, err := loader.Load()

	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if len(data) != 0 {
		t.Fatalf("应是空：%v", data)
	}
}

// 空路径返回空覆盖。
func TestFileOverridesLoaderEmptyPath(t *testing.T) {
	data, err := FileOverridesLoader{Path: ""}.Load()
	if err != nil || len(data) != 0 {
		t.Fatalf("应返回空且无错：%v %v", data, err)
	}
}

// ---------- 人格提示 ----------

// code 模式的 persona 要包含关键约束。
func TestCodeModePersona(t *testing.T) {
	prompt := CodeModePersona

	// 小步验证
	if !strings.Contains(prompt, "small verified steps") {
		t.Fatal("应要求小步验证")
	}
	// 定位 → 读 → 改 → 检查 → 看 diff
	for _, step := range []string{"locate", "read", "edit", "run the check", "git_diff"} {
		if !strings.Contains(prompt, step) {
			t.Errorf("应含步骤 %q", step)
		}
	}
	// **没跑过就不要说能work**
	if !strings.Contains(prompt, "Never claim a change works") {
		t.Fatal("应禁止未验证就声称成功")
	}
	// 验证不了就直说
	if !strings.Contains(prompt, "say so plainly") {
		t.Fatal("应要求坦率说明")
	}
	// edit_file vs write_file 的选择
	if !strings.Contains(prompt, "Prefer edit_file") {
		t.Fatal("应说明优先用 edit_file")
	}
	// 批量改动用 run_code
	if !strings.Contains(prompt, "Batch mechanical multi-file edits") {
		t.Fatal("应说明批量改动策略")
	}
	// 修根因不修症状
	if !strings.Contains(prompt, "root cause") {
		t.Fatal("应要求修根因")
	}
}

// ---------- 覆盖与基础的一致性 ----------

// 覆盖后的配置仍要能正确计算 AllTools。
func TestOverridesPreserveAllTools(t *testing.T) {
	base := DefaultModeConfig(ModeCode)

	config := ApplyOverrides(base, map[string]any{
		"code": map[string]any{"extra_tools": []any{"x", "y"}},
	})

	all := config.AllTools()
	if len(all) != 26 {
		t.Fatalf("应是 24+2=26，实际 %d", len(all))
	}
	// 去重后仍能查到
	if !config.HasTool("x") {
		t.Fatal("应含 x")
	}
}
