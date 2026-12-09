package agent

import (
	"fmt"
	"sort"
	"strings"
)

// 提示段的名字。对应 agent/prompt_sections.py:7-21。
const (
	// SectionStablePrefix 是最稳定的前缀段。
	//
	// **它必须排在最前**：这是整份提示的缓存锚点。
	// 排到中间的话，它前面任何一段变化都会让后面全部失效。
	SectionStablePrefix = "stable_prefix"
	// SectionPersona 是人格段。
	SectionPersona = "persona"
	// SectionHarnessSuffix 是宿主补充段。
	SectionHarnessSuffix = "harness_suffix"
	// SectionTenantSuffix 是租户补充段。
	SectionTenantSuffix = "tenant_suffix"
	// SectionControlsSuffix 是控制项补充段。
	SectionControlsSuffix = "controls_suffix"
	// SectionPlanningSuffix 是规划补充段。
	SectionPlanningSuffix = "planning_suffix"
	// SectionNarrationSuffix 是叙述补充段。
	SectionNarrationSuffix = "narration_suffix"
	// SectionDataPlanePolicy 是数据面策略段。
	SectionDataPlanePolicy = "data_plane_policy"
	// SectionGoalContext 是自动续跑的目标上下文段。
	SectionGoalContext = "goal_context"
	// SectionMemory 是记忆段。
	SectionMemory = "memory"
	// SectionKnowledge 是知识库段。
	SectionKnowledge = "knowledge"
	// SectionHookContext 是钩子补充上下文段。
	SectionHookContext = "hook_context"
	// SectionReport 是报告段。
	SectionReport = "report"
	// SectionShadowWorkspace 是影子工作区段。
	SectionShadowWorkspace = "shadow_workspace"
	// SectionToolChangeNotice 是工具清单变更通知段。
	SectionToolChangeNotice = "tool_change_notice"
)

// InlineOrder 是**内联段**的拼装顺序。
//
// 对应 INLINE_ORDER。**顺序是缓存设计的一部分**：
//
//	stable_prefix → persona → harness_suffix → tenant_suffix
//	→ controls_suffix → planning_suffix → narration_suffix
//	→ data_plane_policy
//
// 从最稳定到最易变。前缀缓存按最长公共前缀命中，
// 所以稳定的段必须在前——把易变的 goal_context 放前面，
// 会让每次续跑都命中不到缓存。
var InlineOrder = []string{
	SectionStablePrefix,
	SectionPersona,
	SectionHarnessSuffix,
	SectionTenantSuffix,
	SectionControlsSuffix,
	SectionPlanningSuffix,
	SectionNarrationSuffix,
	SectionDataPlanePolicy,
}

// StandaloneOrder 是**独立段**的拼装顺序。
//
// 对应 STANDALONE_ORDER。这些段**不内联进系统提示**，
// 而是作为独立消息附在后面——它们每次请求都可能不同，
// 内联进来会摧毁缓存前缀。
var StandaloneOrder = []string{
	SectionShadowWorkspace,
	SectionGoalContext,
	SectionMemory,
	SectionKnowledge,
	SectionHookContext,
	SectionReport,
	SectionToolChangeNotice,
}

// AllSectionNames 返回全部段名（内联在前，独立在后）。
func AllSectionNames() []string {
	out := make([]string, 0, len(InlineOrder)+len(StandaloneOrder))
	out = append(out, InlineOrder...)
	out = append(out, StandaloneOrder...)
	return out
}

// PromptSections 是一次请求的提示段集合。
type PromptSections struct {
	// Inline 是内联段。
	Inline map[string]string
	// Standalone 是独立段。
	Standalone map[string]string
}

// NewPromptSections 返回空段集合。
func NewPromptSections() *PromptSections {
	return &PromptSections{Inline: map[string]string{}, Standalone: map[string]string{}}
}

// Merged 返回合并后的全部段。
//
// 对应 `merged()`。**缺失的段给空串而不是省略键**：
// 消费者可能要用完整的键集做 diff 或对齐。
//
// 这与 RenderInline 不同：后者跳过空段（为了不产生多余分隔符），
// 前者保留空段（为了形状稳定）。
func (s PromptSections) Merged() map[string]string {
	out := make(map[string]string, len(InlineOrder)+len(StandaloneOrder))
	for _, name := range InlineOrder {
		out[name] = s.Inline[name]
	}
	for _, name := range StandaloneOrder {
		out[name] = s.Standalone[name]
	}
	return out
}

// RenderInline 拼装内联段。
//
// 对应 `render_inline`。**空段要跳过**：
// `"\n\n".join` 里含空串会产生 `\n\n\n\n`——两倍的段间空白，
// 在多段缺失时会很显眼。
func (s PromptSections) RenderInline() string {
	parts := make([]string, 0, len(InlineOrder))
	for _, name := range InlineOrder {
		if text := s.Inline[name]; text != "" {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, "\n\n")
}

// StandaloneTexts 返回独立段的非空内容（按顺序）。
func (s PromptSections) StandaloneTexts() []string {
	parts := make([]string, 0, len(StandaloneOrder))
	for _, name := range StandaloneOrder {
		if text := s.Standalone[name]; text != "" {
			parts = append(parts, text)
		}
	}
	return parts
}

// RenderStandalone 拼装独立段。
//
// 源实现只导出 `standalone_texts`（列表），由调用方决定
// 怎么变成消息。这里额外给一个拼装函数，但**保留列表形式
// 作为主接口**：一段独立段对应一条独立消息时才符合缓存设计。
func (s PromptSections) RenderStandalone() string {
	return strings.Join(s.StandaloneTexts(), "\n\n")
}

// SectionPatch 是一次段变更。
//
// 对应 `dict[str, str | None]`。**nil 表示「删除这段」**，
// 非 nil 表示「设为这个内容」。
//
// 「设为空串」与「删除」在渲染上等价（空段被跳过），
// 但对 patch 的消费者不同：前者是一次覆盖，后者是移除指令。
// 用指针就是为了保住这个区别。
type SectionPatch map[string]*string

// IsEmpty 判断 patch 是否没有变更。
func (p SectionPatch) IsEmpty() bool { return len(p) == 0 }

// Removed 返回被删除的段名（排序）。
func (p SectionPatch) Removed() []string {
	out := make([]string, 0, len(p))
	for name, value := range p {
		if value == nil {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// Changed 返回被设置的段名（排序）。
func (p SectionPatch) Changed() []string {
	out := make([]string, 0, len(p))
	for name, value := range p {
		if value != nil {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// DiffSections 比较两次的段集合。
//
// 对应 `diff_sections`。**三处语义**：
//
//  1. 遍历**两次键的并集**（排序后）——新增与删除都要看到
//  2. **`previous.get(name) or ""`**：缺失与 None 都归成空串
//  3. **`current.get(name) or ""` 为空 → 记为 nil（删除）**
//
// 第 3 条容易写成「设为空串」。那会让 patch 的消费者
// 无法区分「这段被移除」与「这段改成空」——在需要精确
// 追踪变更来源的场景里，这两者是不同的事件。
func DiffSections(previous, current map[string]string) SectionPatch {
	keys := make([]string, 0, len(previous)+len(current))
	seen := make(map[string]struct{}, len(previous)+len(current))

	for name := range previous {
		if _, exists := seen[name]; !exists {
			seen[name] = struct{}{}
			keys = append(keys, name)
		}
	}
	for name := range current {
		if _, exists := seen[name]; !exists {
			seen[name] = struct{}{}
			keys = append(keys, name)
		}
	}
	sort.Strings(keys)

	patch := make(SectionPatch, len(keys))
	for _, name := range keys {
		before := previous[name]
		after := current[name]
		if before == after {
			continue
		}
		if after == "" {
			// **空值记为删除**
			patch[name] = nil
			continue
		}
		value := after
		patch[name] = &value
	}
	return patch
}

// ---------- 顺序校验 ----------

// ValidateSectionOrders 校验段顺序表的自洽性。
//
// **三条规则**：
//
//  1. 没有重名的段
//  2. 两个顺序表**不重叠**（同一段不能既内联又独立）
//  3. `stable_prefix` 必须是内联的第一个
//
// 第 2 条是最要紧的：同一段同时在两个表里会被拼装两次，
// 那会产生重复内容——模型会看到两遍同样的指令。
//
// 第 3 条是缓存正确性：稳定前缀不在最前面，前缀缓存就失效。
func ValidateSectionOrders() []string {
	problems := make([]string, 0)
	seen := map[string]string{}

	for _, name := range InlineOrder {
		if existing, exists := seen[name]; exists {
			problems = append(problems, fmt.Sprintf(
				"section %q appears twice (%s and inline)", name, existing))
			continue
		}
		seen[name] = "inline"
	}
	for _, name := range StandaloneOrder {
		if existing, exists := seen[name]; exists {
			problems = append(problems, fmt.Sprintf(
				"section %q appears in both %s and standalone", name, existing))
			continue
		}
		seen[name] = "standalone"
	}

	if len(InlineOrder) == 0 {
		problems = append(problems, "inline order is empty")
	} else if InlineOrder[0] != SectionStablePrefix {
		problems = append(problems, fmt.Sprintf(
			"inline order must start with %q, starts with %q",
			SectionStablePrefix, InlineOrder[0]))
	}
	return problems
}

// DescribeSections 返回段集合的一行摘要。
func DescribeSections(s PromptSections) string {
	inlinePresent := 0
	for _, name := range InlineOrder {
		if s.Inline[name] != "" {
			inlinePresent++
		}
	}
	standalonePresent := 0
	for _, name := range StandaloneOrder {
		if s.Standalone[name] != "" {
			standalonePresent++
		}
	}
	return fmt.Sprintf("prompt sections: %d/%d inline, %d/%d standalone",
		inlinePresent, len(InlineOrder), standalonePresent, len(StandaloneOrder))
}
