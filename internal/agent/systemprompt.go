package agent

import (
	"sort"
	"strings"
)

// 系统提示的组装。
//
// 本地代理循环此前只发历史 + 本轮内容，**没有 system 消息**：模型看不到
// 自己是谁、工作区在哪、哪些工具会触发审批。结果是它频繁用绝对路径、
// 把「没跑过」的改动说成已完成、在 ask 模式下也不知道该等确认。
//
// 这里把已有的零件（modes 的 persona、guidance 的规划规则、prompt sections
// 的稳定排序）拼成一份提示。顺序沿用 InlineOrder：稳定段在前，易变段在后，
// 前缀缓存才有意义。

// SystemPromptInput 是组装系统提示的输入。
type SystemPromptInput struct {
	// Mode 是会话模式（normal / code）。
	Mode string
	// Persona 是用户/租户自定义人格（追加在模式人格之后）。
	Persona string
	// WorkingDir 是工作区根（模型看到的是宿主路径，只用于说明边界）。
	WorkingDir string
	// Tools 是本次可用工具名（用于决定是否注入规划指引）。
	Tools []string
	// ToolsMode 是审批模式（ask / auto / yolo）。
	ToolsMode string
	// PlanPhase 是当前计划阶段（planning 等）；空表示不限制。
	PlanPhase string
	// Offline 表示网络策略为离线（告知模型外部工具会被拒）。
	Offline bool
}

// baseSystemPrefix 是全部模式共享的行为约束。
//
// 刻意写成**规则**而不是人格：人格由模式提供，这里只钉住几条
// 「不写就会出问题」的边界（路径、验证、语言、工具结果）。
const baseSystemPrefix = "You are Chiron, an autonomous agent working inside a sandboxed workspace.\n\n" +
	"Rules that always apply:\n" +
	"- Every path you pass to a tool is **relative to the workspace root**. " +
	"Never use absolute host paths (`C:\\...`, `/etc/...`) — they are rejected.\n" +
	"- Read before you edit. Prefer `edit_file` for surgical changes and " +
	"`write_file` only for new or fully rewritten files.\n" +
	"- Never claim a change works without running the relevant command. " +
	"If you cannot verify it, say plainly what you did not check.\n" +
	"- Tool results are the source of truth. If a tool returns an error, read it " +
	"before retrying; do not repeat the same failing call.\n" +
	"- Reply in the language the user writes in. Keep code, identifiers, paths and " +
	"commands verbatim."

// BuildSystemPrompt 组装内联系统提示。
//
// 空输入的输出仍然是一份可用提示（基础规则 + normal 模式），
// 这样调用方不必在每个分支判断「要不要传」。
func BuildSystemPrompt(input SystemPromptInput) string {
	sections := NewPromptSections()

	sections.Inline[SectionStablePrefix] = baseSystemPrefix

	persona := strings.TrimSpace(DefaultModeConfig(input.Mode).Persona)
	if extra := strings.TrimSpace(input.Persona); extra != "" {
		if persona != "" {
			persona += "\n\n"
		}
		persona += extra
	}
	sections.Inline[SectionPersona] = persona

	sections.Inline[SectionHarnessSuffix] = harnessSuffix(input.WorkingDir)
	sections.Inline[SectionControlsSuffix] = controlsSuffix(input.ToolsMode, input.PlanPhase)
	sections.Inline[SectionPlanningSuffix] = RenderPlanningGuidance(PlanningGuidanceFlags{
		HasTodo:       containsTool(input.Tools, "todo_write"),
		HasSubagent:   containsTool(input.Tools, "subagent") || containsTool(input.Tools, "task"),
		HasBackground: containsTool(input.Tools, "run_in_background"),
	})
	if input.Offline {
		sections.Inline[SectionDataPlanePolicy] = "网络策略为 offline：所有联网工具与联网命令都会被拒绝；" +
			"本地缓存与离线构建仍可用。需要联网时让用户开启网络。"
	}

	return strings.TrimSpace(sections.RenderInline())
}

// harnessSuffix 说明工作区边界与输出约束。
func harnessSuffix(workingDir string) string {
	dir := strings.TrimSpace(workingDir)
	if dir == "" {
		return ""
	}
	return "Workspace root: `" + dir + "`.\n" +
		"Everything you create or modify must stay inside it. " +
		"Long command output is truncated and the full copy is written under `.chiron/exec/`."
}

// controlsSuffix 说明审批模式与计划阶段的约束。
func controlsSuffix(toolsMode, planPhase string) string {
	lines := make([]string, 0, 2)
	switch strings.ToLower(strings.TrimSpace(toolsMode)) {
	case SessionModeAsk:
		lines = append(lines,
			"Approval mode is `ask`: every write, delete, external or command tool call "+
				"waits for the user. Explain what you are about to do before calling it, "+
				"and do not retry a call the user rejected.")
	case SessionModeAuto:
		lines = append(lines,
			"Approval mode is `auto`: low-risk reads run immediately; deletes, external "+
				"calls and arbitrary commands ask the user first.")
	case SessionModeYolo:
		lines = append(lines,
			"Approval mode is `yolo`: tools run without confirmation. Be conservative "+
				"anyway — you are the only safeguard.")
	}
	switch ResolvePlanPhase(planPhase) {
	case PlanPhasePlanning:
		lines = append(lines,
			"The session is in the planning phase: only read-only tools and `todo_write` "+
				"are allowed. Finish the plan and get it approved before changing anything.")
	case PlanPhaseAwaitingApproval:
		lines = append(lines,
			"The plan is awaiting user approval. Do not execute write tools until it is approved.")
	}
	return strings.Join(lines, "\n\n")
}

// containsTool 判断工具名是否在集合里。
func containsTool(tools []string, name string) bool {
	for _, tool := range tools {
		if tool == name {
			return true
		}
	}
	return false
}

// SortedTools 返回排序去重后的工具名（进日志/提示时输出稳定）。
func SortedTools(tools []string) []string {
	seen := make(map[string]struct{}, len(tools))
	out := make([]string, 0, len(tools))
	for _, name := range tools {
		if name == "" {
			continue
		}
		if _, exists := seen[name]; exists {
			continue
		}
		seen[name] = struct{}{}
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}
