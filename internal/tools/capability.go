package tools

import (
	"fmt"
	"strings"
)

// 能力调用的常量。对应 use_capability.py:9 与 registry 的来源标记。
const (
	// UseCapabilityName 是工具名。
	UseCapabilityName = "use_capability"
	// SourceBuiltin 表示工具来自内置注册表。
	SourceBuiltin = "builtin"
	// SourceMCP 表示工具来自 MCP 服务器。
	SourceMCP = "mcp"
	// SourcePlugin 表示工具来自插件。
	SourcePlugin = "plugin"
)

// HiddenSources 是只能通过 use_capability 调用的来源。
//
// 对应 HIDDEN_SOURCES。**内置工具不在此列**：它们直接调用。
// 这个集合的含义是「这些工具不在默认工具列表里露面，
// 必须先经 use_capability 转发」。
var HiddenSources = map[string]struct{}{
	SourceMCP:    {},
	SourcePlugin: {},
}

// IsHiddenSource 判断来源是否属于隐藏来源。
func IsHiddenSource(source string) bool {
	_, ok := HiddenSources[source]
	return ok
}

// Capability 是一个可调用的外部能力。
type Capability struct {
	Name        string
	Source      string
	Description string
}

// CapabilityRegistry 是能力注册表接口。
type CapabilityRegistry interface {
	// ListCapabilities 返回全部外部能力。
	ListCapabilities() []Capability
	// Get 按名字取工具（可能是内置的）。
	Get(name string) (Capability, bool)
	// Execute 执行一个能力。
	Execute(name string, args map[string]any) (map[string]any, error)
}

// CapabilityAllowed 判断能力是否在选定插件范围内。
//
// 对应 _allowed。**没有选定插件时全部允许**：
// 空选择表示「不限定」，不是「一个都不许」。
//
// 有选定时按前缀匹配：`browser_navigate` 归 `browser` 插件。
func CapabilityAllowed(name string, selected []string) bool {
	if len(selected) == 0 {
		return true
	}
	for _, plugin := range selected {
		if plugin != "" && strings.HasPrefix(name, plugin+"_") {
			return true
		}
	}
	return false
}

// UseCapabilityListNote 是列表模式的提示。
//
// **核心是把「外部能力」与「内置工具」的路由说清楚**：
// 混用会让模型调错入口。
const UseCapabilityListNote = "Pass {'capability': '<name>', 'arguments': {...}} to invoke one. " +
	"These are external integrations; built-in tools are called directly. " +
	"If a built-in tool is not in the current tool list, activate it with " +
	"tool_search first, then call it directly on the next turn."

// UseCapabilityScopedNote 是有插件范围时的追加说明。
func UseCapabilityScopedNote(selected []string) string {
	return " This conversation is scoped to plugins: " + strings.Join(selected, ", ") + "."
}

// BuiltinToolMessage 构造「这是内置工具」的错误。
//
// **给出两步走的具体做法**：只说「直接调用」不够，
// 因为工具可能根本不在当前列表里。
func BuiltinToolMessage(name string) string {
	return fmt.Sprintf("'%s' is a built-in tool; call it directly instead of via %s. "+
		"If it is not in the current tool list, call tool_search with a query like 'browser' "+
		"to activate it first, then call it directly on the next turn.",
		name, UseCapabilityName)
}

// PluginNotEnabledMessage 构造「插件未启用」的错误。
func PluginNotEnabledMessage(name string) string {
	return fmt.Sprintf("'%s' belongs to a plugin that is not enabled for this conversation", name)
}

// UnknownCapabilityMessage 构造「未知能力」的错误。
func UnknownCapabilityMessage(name string) string {
	return fmt.Sprintf("unknown capability '%s'", name)
}

// UseCapabilityResult 是一次能力调用的结果。
type UseCapabilityResult struct {
	// IsList 表示这是列表模式的返回。
	IsList       bool
	Capabilities []Capability
	Count        int
	Note         string
	ScopedTo     []string
	// Execution 是执行模式的返回。
	Execution map[string]any
	ErrMsg    string
	// Available 是错误时附带的可用列表。
	Available []string
}

// Dict 转成对外字典。
func (r UseCapabilityResult) Dict() map[string]any {
	if r.ErrMsg != "" {
		out := map[string]any{"error": r.ErrMsg}
		if len(r.Available) > 0 {
			out["available"] = r.Available
		}
		if len(r.ScopedTo) > 0 {
			out["scoped_to_plugins"] = r.ScopedTo
		}
		return out
	}

	if r.IsList {
		items := make([]map[string]any, 0, len(r.Capabilities))
		for _, cap := range r.Capabilities {
			items = append(items, map[string]any{
				"name":        cap.Name,
				"source":      cap.Source,
				"description": cap.Description,
			})
		}
		out := map[string]any{
			"capabilities": items,
			"count":        r.Count,
			"note":         r.Note,
		}
		if len(r.ScopedTo) > 0 {
			out["scoped_to_plugins"] = r.ScopedTo
		}
		return out
	}

	if r.Execution == nil {
		return map[string]any{}
	}
	return r.Execution
}

// ListCapabilities 返回按插件范围过滤后的能力列表。
//
// 对应列表模式。**范围过滤在列表与执行两处都做**：
// 列表里看得到但执行时被拒是很差的体验。
func ListCapabilities(registry CapabilityRegistry, selected []string) UseCapabilityResult {
	if registry == nil {
		return UseCapabilityResult{IsList: true, Note: UseCapabilityListNote}
	}

	all := registry.ListCapabilities()
	filtered := make([]Capability, 0, len(all))
	for _, capability := range all {
		if CapabilityAllowed(capability.Name, selected) {
			filtered = append(filtered, capability)
		}
	}

	note := UseCapabilityListNote
	if len(selected) > 0 {
		note += UseCapabilityScopedNote(selected)
	}

	return UseCapabilityResult{
		IsList:       true,
		Capabilities: filtered,
		Count:        len(filtered),
		Note:         note,
		ScopedTo:     selected,
	}
}

// UseCapability 调用一个外部能力。
//
// 对应 use_capability。**四道分支，顺序不可换**：
//
//  1. 名字为空 → 列表模式
//  2. 找不到 → 未知能力
//  3. **来源不是隐藏来源 → 内置工具，拒绝并指路**
//  4. 不在插件范围 → 拒绝并给出可用列表
//
// 第 3 条是整个工具的立身之本：`use_capability` 只转发外部能力。
// 内置工具经这里转发会丢掉类型校验与策略检查——那些在
// 直接调用路径上有，转发路径上没有。
func UseCapability(capability string, arguments map[string]any,
	registry CapabilityRegistry, selected []string) UseCapabilityResult {

	name := strings.TrimSpace(capability)

	if name == "" {
		return ListCapabilities(registry, selected)
	}

	if registry == nil {
		return UseCapabilityResult{ErrMsg: UnknownCapabilityMessage(name)}
	}

	tool, ok := registry.Get(name)
	if !ok {
		available := make([]string, 0)
		for _, candidate := range registry.ListCapabilities() {
			if CapabilityAllowed(candidate.Name, selected) {
				available = append(available, candidate.Name)
			}
		}
		return UseCapabilityResult{
			ErrMsg:    UnknownCapabilityMessage(name),
			Available: available,
		}
	}

	// **内置工具不能走这里**
	if !IsHiddenSource(tool.Source) {
		return UseCapabilityResult{ErrMsg: BuiltinToolMessage(name)}
	}

	// 插件范围
	if !CapabilityAllowed(name, selected) {
		available := make([]string, 0)
		for _, candidate := range registry.ListCapabilities() {
			if CapabilityAllowed(candidate.Name, selected) {
				available = append(available, candidate.Name)
			}
		}
		return UseCapabilityResult{
			ErrMsg:    PluginNotEnabledMessage(name),
			Available: available,
			ScopedTo:  selected,
		}
	}

	args := arguments
	if args == nil {
		args = map[string]any{}
	}

	result, err := registry.Execute(name, args)
	if err != nil {
		return UseCapabilityResult{ErrMsg: err.Error()}
	}
	if result == nil {
		result = map[string]any{}
	}
	return UseCapabilityResult{Execution: result}
}

// ---------- glob ----------

// GlobResult 是一次 glob 的结果。
type GlobResult struct {
	Count  int
	Files  []GlobMatch
	ErrMsg string
}

// GlobMatch 是一个匹配到的文件。
type GlobMatch struct {
	Path string
	Size int64
}

// Dict 转成对外字典。
func (r GlobResult) Dict() map[string]any {
	if r.ErrMsg != "" {
		return map[string]any{"error": r.ErrMsg, "count": 0, "files": []map[string]any{}}
	}
	files := make([]map[string]any, 0, len(r.Files))
	for _, match := range r.Files {
		files = append(files, map[string]any{
			"path": match.Path,
			"size": match.Size,
		})
	}
	return map[string]any{
		"count": r.Count,
		"files": files,
	}
}

// ErrGlobEscapesSandbox 是路径越界的错误。
const ErrGlobEscapesSandbox = "path escapes sandbox"

// NormalizeGlobRoot 归一搜索根目录。
//
// 对应 `root or "."`。空串用当前目录，而不是空路径——
// 空路径在不同后端上含义不同。
func NormalizeGlobRoot(root string) string {
	if strings.TrimSpace(root) == "" {
		return "."
	}
	return root
}

// BuildGlobResult 把候选路径与 stat 结果组合成最终结果。
//
// 对应 glob_files 的后半段。**两道过滤**：
//
//  1. stat 失败（nil）→ 跳过
//  2. **不是文件（目录、符号链接等）→ 跳过**
//
// 第 2 条容易被忽略：glob 的 `**` 会匹配到目录，
// 不过滤的话结果里会混进一堆目录，调用方还得自己筛。
func BuildGlobResult(candidates []string, stats map[string]*GlobStat) GlobResult {
	files := make([]GlobMatch, 0, len(candidates))
	for _, path := range candidates {
		info, exists := stats[path]
		if !exists || info == nil {
			continue
		}
		if !info.IsFile {
			continue
		}
		files = append(files, GlobMatch{Path: info.Path, Size: info.Size})
	}
	return GlobResult{Count: len(files), Files: files}
}

// GlobStat 是一次 stat 的结果。
type GlobStat struct {
	Path   string
	Size   int64
	IsFile bool
}

// BuildGlobError 构造 glob 的错误结果。
func BuildGlobError(message string) GlobResult {
	return GlobResult{ErrMsg: message, Files: []GlobMatch{}}
}

// DescribeGlob 返回一行描述。
func DescribeGlob(result GlobResult) string {
	if result.ErrMsg != "" {
		return "glob error: " + result.ErrMsg
	}
	return fmt.Sprintf("glob matched %d file(s)", result.Count)
}
