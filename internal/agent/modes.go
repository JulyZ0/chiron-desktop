package agent

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
)

// CoreToolNames 是常规模式的工具集。对应 CORE_TOOL_NAMES（45 个）。
//
// 这是"一个通用助手需要的全部能力"：记忆、技能、网络、文件、
// 命令、后台任务、浏览器、桌面。数量多但都是日常会用到的。
var CoreToolNames = []string{
	"recall", "remember", "skill_list", "skill_run",
	"web_search", "web_fetch",
	"search_files", "shell_exec", "execute_python",
	"git_status", "read_file", "ls", "write_file", "replace_in_files",
	"delete_file", "grep_files", "media_create",
	"subagent", "run_in_background",
	"job_output", "job_kill", "job_list",
	"use_capability",
	"browser_navigate", "browser_click", "browser_type", "browser_read",
	"browser_screenshot", "browser_scroll", "browser_get_state",
	"browser_tab_list", "browser_tab_create", "browser_tab_switch", "browser_tab_close",
	"computer_list_windows", "computer_get_app_state", "computer_click",
	"computer_type", "computer_set_value", "computer_key", "computer_scroll",
	"computer_screenshot",
	"best_of_n", "compact_conversation", "todo_write",
}

// CodeToolNames 是代码模式的工具集。对应 CODE_TOOL_NAMES（24 个）。
//
// **去掉的是浏览器与桌面控制**：编码时用不到它们，
// 而每多一个工具就多一份模型选错的概率与一份提示词开销。
var CodeToolNames = []string{
	"read_file", "write_file", "edit_file", "replace_in_files",
	"ls", "grep_files", "glob_files",
	"shell_exec", "persistent_shell", "run_in_background",
	"job_output", "job_kill", "job_list",
	"run_code",
	"git_status", "git_diff",
	"use_capability",
	"subagent", "skill_list", "skill_run",
	"compact_conversation", "todo_write",
	"web_search", "web_fetch",
}

// 代理模式。对应 AgentMode。
const (
	// ModeNormal 是通用助手模式。
	ModeNormal = "normal"
	// ModeCode 是编码助手模式。
	ModeCode = "code"
)

// ValidAgentModes 是全部合法模式。
var ValidAgentModes = []string{ModeNormal, ModeCode}

// IsValidAgentMode 判断模式是否合法。
func IsValidAgentMode(mode string) bool {
	for _, known := range ValidAgentModes {
		if mode == known {
			return true
		}
	}
	return false
}

// CodeModePersona 是编码模式的人格提示。
//
// 对应 _BASE_MODES 里 CODE 的 persona。原文完整保留：
//
//   - 小步验证：定位 → 读 → 改 → 跑检查 → 看 diff
//   - **没跑过就不要说改了能work**；验证不了就直说
//   - 外科手术式改动用 edit_file，整文件重写才用 write_file
//   - 批量机械改动用一个 run_code 程序，而不是多次往返
//   - 命令报错时先读真实错误再动手，修根因不修症状
const CodeModePersona = "You are a coding agent working inside a sandboxed workspace.\n\n" +
	"Work in small verified steps: locate (grep_files/glob_files) → read → edit → " +
	"run the check → inspect the diff with git_diff. Never claim a change works " +
	"without running the relevant command; if you cannot verify it, say so plainly.\n\n" +
	"Prefer edit_file for surgical changes and write_file only for new or fully " +
	"rewritten files. Batch mechanical multi-file edits in one run_code program " +
	"instead of many separate round trips.\n\n" +
	"When a command fails, read the actual error before changing anything, and fix " +
	"the root cause rather than the symptom."

// ModeConfig 是一个模式的完整配置。对应 ModeConfig。
type ModeConfig struct {
	Mode string
	// Persona 是人格提示，空表示不注入。
	Persona string
	// IncludeContext 表示是否注入项目上下文。
	IncludeContext bool
	// IncludeTools 是该模式可用的工具。
	IncludeTools []string
	// ExtraTools 是覆盖追加的工具。
	ExtraTools []string
	// EnableCompaction 表示是否启用上下文压缩。
	EnableCompaction bool
	// Compaction 是压缩参数覆盖，nil 表示用默认。
	Compaction map[string]any
}

// ToolSet 返回工具集合，便于 O(1) 查找。
func (c ModeConfig) ToolSet() map[string]struct{} {
	out := make(map[string]struct{}, len(c.IncludeTools)+len(c.ExtraTools))
	for _, name := range c.IncludeTools {
		out[name] = struct{}{}
	}
	for _, name := range c.ExtraTools {
		out[name] = struct{}{}
	}
	return out
}

// AllTools 返回该模式的全部工具（含追加项，去重保序）。
func (c ModeConfig) AllTools() []string {
	out := make([]string, 0, len(c.IncludeTools)+len(c.ExtraTools))
	seen := make(map[string]struct{}, cap(out))

	for _, name := range c.IncludeTools {
		if _, exists := seen[name]; exists {
			continue
		}
		seen[name] = struct{}{}
		out = append(out, name)
	}
	for _, name := range c.ExtraTools {
		if _, exists := seen[name]; exists {
			continue
		}
		seen[name] = struct{}{}
		out = append(out, name)
	}
	return out
}

// HasTool 判断该模式是否提供某个工具。
func (c ModeConfig) HasTool(name string) bool {
	if _, ok := c.ToolSet()[name]; ok {
		return true
	}
	return false
}

// Dict 转成对外字典。
func (c ModeConfig) Dict() map[string]any {
	out := map[string]any{
		"mode":              c.Mode,
		"include_context":   c.IncludeContext,
		"include_tools":     c.AllTools(),
		"enable_compaction": c.EnableCompaction,
	}
	if c.Persona != "" {
		out["persona"] = c.Persona
	}
	if len(c.ExtraTools) > 0 {
		out["extra_tools"] = c.ExtraTools
	}
	if c.Compaction != nil {
		out["compaction"] = c.Compaction
	}
	return out
}

// baseModes 是两个基础模式配置。
var baseModes = map[string]ModeConfig{
	ModeNormal: {
		Mode:             ModeNormal,
		IncludeContext:   true,
		IncludeTools:     CoreToolNames,
		EnableCompaction: true,
	},
	ModeCode: {
		Mode:             ModeCode,
		Persona:          CodeModePersona,
		IncludeContext:   true,
		IncludeTools:     CodeToolNames,
		EnableCompaction: true,
	},
}

// NormalizeAgentMode 归一化模式名。
//
// 对应 get_mode_config 里的归一化。三处：
//   - 空 → normal
//   - **`minimal` 是 `normal` 的别名**（历史遗留，保留兼容）
//   - 未知 → normal
func NormalizeAgentMode(mode string) string {
	raw := strings.ToLower(strings.TrimSpace(mode))
	if raw == "" {
		return ModeNormal
	}
	if raw == "minimal" {
		return ModeNormal
	}
	if IsValidAgentMode(raw) {
		return raw
	}
	return ModeNormal
}

// ModeOverridesLoader 读取模式覆盖。
//
// 注入而不是直接读文件：测试与部署环境的路径不同，
// 而且覆盖内容应该可以来自配置中心而不只是本地文件。
type ModeOverridesLoader interface {
	Load() (map[string]any, error)
}

// FileOverridesLoader 从 JSON 文件读取覆盖。
type FileOverridesLoader struct {
	Path string
}

// Load 实现 ModeOverridesLoader。
//
// **文件不存在视为无覆盖**（不是错误）：覆盖是可选的。
// 但 JSON 损坏也返回空——一个坏文件不该让整个模式系统失效。
func (l FileOverridesLoader) Load() (map[string]any, error) {
	if l.Path == "" {
		return map[string]any{}, nil
	}
	raw, err := os.ReadFile(l.Path)
	if err != nil {
		return map[string]any{}, nil
	}
	var parsed map[string]any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return map[string]any{}, nil
	}
	return parsed, nil
}

// ApplyOverrides 把覆盖应用到配置上。
//
// 对应 _apply_overrides。覆盖按模式名索引；没有对应项时原样返回。
//
// 每个字段独立覆盖：只改 persona 不影响工具集。
func ApplyOverrides(config ModeConfig, overrides map[string]any) ModeConfig {
	if len(overrides) == 0 {
		return config
	}

	raw, exists := overrides[config.Mode]
	if !exists {
		return config
	}
	section, ok := raw.(map[string]any)
	if !ok || len(section) == 0 {
		return config
	}

	out := config
	if value, ok := section["persona"].(string); ok {
		out.Persona = value
	}
	if value, ok := section["include_context"].(bool); ok {
		out.IncludeContext = value
	}
	if value, ok := section["enable_compaction"].(bool); ok {
		out.EnableCompaction = value
	}
	if value, ok := section["compaction"].(map[string]any); ok {
		out.Compaction = value
	}

	// 工具列表覆盖：给了就整个替换
	if names, ok := toStringList(section["include_tools"]); ok {
		out.IncludeTools = names
	}
	if names, ok := toStringList(section["extra_tools"]); ok {
		out.ExtraTools = names
	}

	return out
}

// toStringList 把 JSON 数组转成字符串切片。
func toStringList(value any) ([]string, bool) {
	items, ok := value.([]any)
	if !ok {
		if list, ok := value.([]string); ok {
			return list, true
		}
		return nil, false
	}

	out := make([]string, 0, len(items))
	for _, item := range items {
		text, ok := item.(string)
		if !ok {
			continue
		}
		out = append(out, text)
	}
	return out, true
}

// GetModeConfig 返回某个模式的完整配置。
//
// 对应 get_mode_config。**覆盖加载失败时退回基础配置**：
// 模式系统是基础设施，它不该因为一个配置文件坏了就不可用。
func GetModeConfig(mode string, loader ModeOverridesLoader) ModeConfig {
	base := baseModes[NormalizeAgentMode(mode)]

	if loader == nil {
		return base
	}

	overrides, err := loader.Load()
	if err != nil {
		return base
	}
	return ApplyOverrides(base, overrides)
}

// DefaultModeConfig 返回不加载覆盖的配置。
func DefaultModeConfig(mode string) ModeConfig {
	return baseModes[NormalizeAgentMode(mode)]
}

// ToolNamesDiff 返回两份工具集的差异。
//
// 用于回答「code 模式比 normal 少了什么」这类问题。
func ToolNamesDiff(from, to []string) (removed, added []string) {
	fromSet := make(map[string]struct{}, len(from))
	for _, name := range from {
		fromSet[name] = struct{}{}
	}
	toSet := make(map[string]struct{}, len(to))
	for _, name := range to {
		toSet[name] = struct{}{}
	}

	for _, name := range from {
		if _, ok := toSet[name]; !ok {
			removed = append(removed, name)
		}
	}
	for _, name := range to {
		if _, ok := fromSet[name]; !ok {
			added = append(added, name)
		}
	}
	sort.Strings(removed)
	sort.Strings(added)
	return removed, added
}

// DescribeMode 返回模式的一行摘要。
func DescribeMode(config ModeConfig) string {
	persona := "无"
	if config.Persona != "" {
		persona = fmt.Sprintf("%d 字符", len([]rune(config.Persona)))
	}
	return fmt.Sprintf("%s：%d 个工具，persona %s，压缩 %v",
		config.Mode, len(config.AllTools()), persona, config.EnableCompaction)
}
