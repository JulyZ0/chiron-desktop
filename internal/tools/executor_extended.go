package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"strings"
	"time"
)

// executeExtended 分发 P8 新接入的工具。
//
// 返回 (nil, false) 表示不是扩展工具，交回 executeCore 的原有 switch。
// 所有错误都转成 {"error": ...} 字典：模型能看到并换做法，而不是让
// 整轮 loop 以 runner error 结束。
func (e *Executor) executeExtended(ctx context.Context, name string, args map[string]any) (map[string]any, bool) {
	switch name {
	case "ask_user", "best_of_n", "read_tool_result", "read_archive", "compact_conversation":
		return e.execContextTool(ctx, name, args), true
	case "list_subagent_runs", "read_subagent_result", "rerun_subagent", "resume_subagent":
		return e.execSubagent(ctx, name, args), true
	case "remember", "recall", "forget", "memory_search":
		return e.execMemory(ctx, name, args), true
	case "kb_list", "kb_search":
		return e.execKnowledge(ctx, name, args), true
	case "skill_discover", "skill_list", "skill_run", "skill_install", "skill_generate":
		return e.execSkill(ctx, name, args), true
	case "tool_search", "use_capability":
		return e.execCapability(ctx, name, args), true
	case "report_blocked":
		return e.execReportBlocked(args), true
	case "prd_generate", "task_decompose", "tech_design", "requirement_validate":
		return e.execWorkflow(ctx, name, args), true
	case "execute_python", "run_code", "replace_in_files", "outline_file", "persistent_shell":
		return e.execCodeTool(ctx, name, args), true
	case "read_image", "file_analyzer", "media_create", "vision_analyze",
		"image_generate", "speech_to_text", "text_to_speech", "video_analyze":
		return e.execMediaTool(ctx, name, args), true
	}
	return nil, false
}

// execReportBlocked 让模型显式宣告阻塞。
//
// 返回 `blocked=true` 是给循环看的信号：RunLoop 会以 StopBlocked 结束，
// 不再花一轮让模型重复解释。缺 reason 时返回普通工具错误，模型可以重试。
func (e *Executor) execReportBlocked(args map[string]any) map[string]any {
	reason := strings.TrimSpace(stringArg(args, "reason", ""))
	if reason == "" {
		return toolError("report_blocked requires a non-empty reason")
	}
	out := map[string]any{"blocked": true, "reason": reason}
	if details := strings.TrimSpace(stringArg(args, "details", "")); details != "" {
		out["details"] = details
	}
	if suggestions := stringListArg(args["suggestions"]); len(suggestions) > 0 {
		out["suggestions"] = suggestions
	}
	return out
}

// toolError 生成统一的工具错误字典。
func toolError(format string, a ...any) map[string]any {
	return map[string]any{"error": fmt.Sprintf(format, a...)}
}

// resultSessionID 返回结果落盘用的会话键。
func (e *Executor) resultSessionID() string {
	if strings.TrimSpace(e.sessionID) != "" {
		return e.sessionID
	}
	if e.Deps != nil && strings.TrimSpace(e.Deps.SessionID) != "" {
		return e.Deps.SessionID
	}
	return "default"
}

// storeResult 把 store 的 (map, error) 统一成工具结果。
func storeResult(res map[string]any, err error) map[string]any {
	if err != nil {
		return toolError("%v", err)
	}
	if res == nil {
		return map[string]any{}
	}
	return res
}

// stringListArg 解析字符串数组（[]any / []string / 逗号分隔字符串）。
func stringListArg(value any) []string {
	switch typed := value.(type) {
	case nil:
		return nil
	case []string:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			if trimmed := strings.TrimSpace(item); trimmed != "" {
				out = append(out, trimmed)
			}
		}
		return out
	case []any:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			text := valueString(item)
			if trimmed := strings.TrimSpace(text); trimmed != "" {
				out = append(out, trimmed)
			}
		}
		return out
	case string:
		out := make([]string, 0, 4)
		for _, item := range strings.Split(typed, ",") {
			if trimmed := strings.TrimSpace(item); trimmed != "" {
				out = append(out, trimmed)
			}
		}
		return out
	default:
		text := valueString(value)
		if strings.TrimSpace(text) == "" {
			return nil
		}
		return []string{text}
	}
}

// valueString 把任意 JSON 值转成字符串。
func valueString(value any) string {
	switch typed := value.(type) {
	case nil:
		return ""
	case string:
		return typed
	case json.Number:
		return typed.String()
	case float64:
		return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%f", typed), "0"), ".")
	case bool:
		if typed {
			return "true"
		}
		return "false"
	default:
		encoded, err := json.Marshal(typed)
		if err == nil {
			return string(encoded)
		}
		return fmt.Sprint(typed)
	}
}

// mapArg 解析对象参数（map 或 JSON 字符串）。
func mapArg(value any) map[string]any {
	switch typed := value.(type) {
	case nil:
		return map[string]any{}
	case map[string]any:
		return typed
	case string:
		var out map[string]any
		if err := json.Unmarshal([]byte(typed), &out); err == nil && out != nil {
			return out
		}
	}
	return map[string]any{}
}

func clampInt(value, low, high int) int {
	if value < low {
		return low
	}
	if value > high {
		return high
	}
	return value
}

// -------------------- 会话 / 上下文 --------------------

func (e *Executor) execContextTool(ctx context.Context, name string, args map[string]any) map[string]any {
	switch name {
	case "ask_user":
		question := strings.TrimSpace(stringArg(args, "question", ""))
		if question == "" {
			return toolError("question is required")
		}
		if e.Deps == nil || e.Deps.AskUser == nil {
			return toolError("ask_user unavailable: no interactive session is attached")
		}
		options := stringListArg(args["options"])
		answer, err := e.Deps.AskUser(ctx, question, options)
		if err != nil {
			return toolError("ask_user failed: %v", err)
		}
		return map[string]any{
			"question": question,
			"answer":   answer,
			"answered": strings.TrimSpace(answer) != "",
		}

	case "best_of_n":
		return e.execBestOfN(ctx, args)

	case "read_tool_result":
		ref := stringArg(args, "result_ref", stringArg(args, "ref", ""))
		if ref == "" {
			return toolError("result_ref is required")
		}
		offset := intArg(args, "offset", 0)
		limit := intArg(args, "limit", ReadToolResultDefaultLimit)
		if e.Deps != nil && e.Deps.ReadResult != nil {
			return storeResult(e.Deps.ReadResult(ref, offset, limit))
		}
		return storeResult(ReadStoredResult(e.Root, e.resultSessionID(), ref, offset, limit))

	case "read_archive":
		ref := stringArg(args, "ref", stringArg(args, "archive_ref", stringArg(args, "message_id", "")))
		if ref == "" {
			return toolError("ref is required")
		}
		offset := intArg(args, "offset", 0)
		limit := intArg(args, "limit", ArchiveDefaultLimit)
		if e.Deps != nil && e.Deps.ReadArchive != nil {
			return storeResult(e.Deps.ReadArchive(ref, offset, limit))
		}
		return storeResult(ReadArchivedMessage(e.Root, ref, offset, limit))

	case "compact_conversation":
		// 压缩必须作用于 loop 持有的完整历史，执行器看不到它。
		// 正常路径由 agent.RunLoop 拦截；到这里说明被直接调用了。
		return map[string]any{
			"compacted": false,
			"note":      "compact_conversation is handled by the agent loop; no action was taken",
		}
	}
	return toolError("unknown context tool: %s", name)
}

// execBestOfN 生成/评判多个候选答案。
func (e *Executor) execBestOfN(ctx context.Context, args map[string]any) map[string]any {
	task := strings.TrimSpace(stringArg(args, "task", ""))
	if task == "" {
		return toolError("task is required")
	}
	candidates := stringListArg(args["candidates"])
	criteria := strings.TrimSpace(stringArg(args, "criteria", ""))

	if e.Deps != nil && e.Deps.BestOfN != nil {
		return storeResult(e.Deps.BestOfN(ctx, task, candidates, criteria))
	}
	if e.Deps == nil || e.Deps.Chat == nil {
		return toolError("best_of_n unavailable: no chat backend configured")
	}

	if len(candidates) == 0 {
		count := clampInt(intArg(args, "n", 3), 2, 5)
		for i := 0; i < count; i++ {
			out, err := e.Deps.Chat(ctx,
				"你是候选方案生成器。只输出方案正文，不要解释。",
				fmt.Sprintf("任务：%s\n请给出第 %d/%d 个独立方案，刻意与其它方案采用不同角度。", task, i+1, count),
				"", 2048)
			if err != nil {
				return toolError("candidate generation failed: %v", err)
			}
			if strings.TrimSpace(out) != "" {
				candidates = append(candidates, strings.TrimSpace(out))
			}
		}
	}
	if len(candidates) == 0 {
		return toolError("no candidates were generated")
	}

	var numbered strings.Builder
	for i, candidate := range candidates {
		fmt.Fprintf(&numbered, "\n### 候选 %d\n%s\n", i+1, candidate)
	}
	judge, err := e.Deps.Chat(ctx,
		"你是严格的方案评审。只输出一行：WINNER: <序号>，不要输出其它内容。",
		fmt.Sprintf("任务：%s\n评审标准：%s\n%s", task, criteria, numbered.String()),
		"", 512)
	if err != nil {
		return toolError("judging failed: %v", err)
	}
	winner := 0
	if match := regexp.MustCompile(`(?i)WINNER\s*[:：]?\s*(\d+)`).FindStringSubmatch(judge); len(match) == 2 {
		var parsed int
		if _, scanErr := fmt.Sscanf(match[1], "%d", &parsed); scanErr == nil && parsed >= 1 && parsed <= len(candidates) {
			winner = parsed - 1
		}
	}
	return map[string]any{
		"task":         task,
		"candidates":   candidates,
		"winner_index": winner,
		"winner":       candidates[winner],
		"reason":       strings.TrimSpace(judge),
	}
}

// -------------------- 子代理 --------------------

func (e *Executor) execSubagent(ctx context.Context, name string, args map[string]any) map[string]any {
	if e.Deps == nil || e.Deps.Subagents == nil {
		return toolError("%s unavailable: subagent store is not configured", name)
	}
	store := e.Deps.Subagents
	switch name {
	case "list_subagent_runs":
		return storeResult(store.List(ctx, clampInt(intArg(args, "limit", 20), 1, 100)))
	case "read_subagent_result":
		runID := stringArg(args, "run_id", stringArg(args, "id", ""))
		if runID == "" {
			return toolError("run_id is required")
		}
		includeSteps := boolArg(args, "include_steps", true)
		return storeResult(store.Read(ctx, runID, includeSteps, clampInt(intArg(args, "max_steps", 20), 1, 200)))
	case "rerun_subagent":
		runID := stringArg(args, "run_id", stringArg(args, "id", ""))
		if runID == "" {
			return toolError("run_id is required")
		}
		return storeResult(store.Rerun(ctx, runID, stringArg(args, "task_override", "")))
	case "resume_subagent":
		runID := stringArg(args, "run_id", stringArg(args, "id", ""))
		if runID == "" {
			return toolError("run_id is required")
		}
		return storeResult(store.Resume(ctx, runID, stringArg(args, "instruction", ""), intArg(args, "at_step", -1)))
	}
	return toolError("unknown subagent tool: %s", name)
}

// -------------------- 记忆 --------------------

// memorySlots 与 internal/memory.Slot* 保持一致。
var memorySlots = map[string]bool{"identity": true, "preference": true, "decision": true, "fact": true}

func normalizeMemorySlot(slot string) string {
	trimmed := strings.ToLower(strings.TrimSpace(slot))
	if trimmed == "" {
		return "fact"
	}
	if memorySlots[trimmed] {
		return trimmed
	}
	return "fact"
}

func (e *Executor) execMemory(ctx context.Context, name string, args map[string]any) map[string]any {
	if e.Deps == nil || e.Deps.Memory == nil {
		return toolError("%s unavailable: memory store is not configured", name)
	}
	store := e.Deps.Memory
	slot := normalizeMemorySlot(stringArg(args, "slot", ""))
	switch name {
	case "remember":
		key := strings.TrimSpace(stringArg(args, "key", stringArg(args, "item_key", "")))
		if key == "" {
			return toolError("key is required")
		}
		raw, ok := args["value"]
		if !ok {
			raw = args["item_value"]
		}
		return storeResult(store.Remember(ctx, key, valueString(raw), slot))
	case "recall":
		return storeResult(store.Recall(ctx, stringArg(args, "query", stringArg(args, "q", "")), slot))
	case "forget":
		key := strings.TrimSpace(stringArg(args, "key", stringArg(args, "item_key", "")))
		if key == "" {
			return toolError("key is required")
		}
		return storeResult(store.Forget(ctx, key, slot))
	case "memory_search":
		query := strings.TrimSpace(stringArg(args, "query", stringArg(args, "q", "")))
		if query == "" {
			return toolError("query is required")
		}
		return storeResult(store.Search(ctx, query, clampInt(intArg(args, "limit", 10), 1, 100)))
	}
	return toolError("unknown memory tool: %s", name)
}

// -------------------- 知识库 --------------------

func (e *Executor) execKnowledge(ctx context.Context, name string, args map[string]any) map[string]any {
	if e.Deps == nil || e.Deps.Knowledge == nil {
		return toolError("%s unavailable: knowledge store is not configured", name)
	}
	store := e.Deps.Knowledge
	switch name {
	case "kb_list":
		return storeResult(store.List(ctx, stringArg(args, "query", stringArg(args, "q", "")), clampInt(intArg(args, "limit", 20), 1, 100)))
	case "kb_search":
		kbID := stringArg(args, "kb_id", stringArg(args, "knowledge_base_id", ""))
		query := strings.TrimSpace(stringArg(args, "query", stringArg(args, "q", "")))
		if query == "" {
			return toolError("query is required")
		}
		return storeResult(store.Search(ctx, kbID, query, clampInt(intArg(args, "top_k", 5), 1, 50)))
	}
	return toolError("unknown knowledge tool: %s", name)
}

// -------------------- 技能 --------------------

func (e *Executor) execSkill(ctx context.Context, name string, args map[string]any) map[string]any {
	if e.Deps == nil || e.Deps.Skills == nil {
		return toolError("%s unavailable: skill store is not configured", name)
	}
	store := e.Deps.Skills
	switch name {
	case "skill_list":
		return storeResult(store.List(ctx))
	case "skill_discover":
		url := strings.TrimSpace(stringArg(args, "url", ""))
		if url == "" {
			return toolError("url is required")
		}
		return storeResult(store.Discover(ctx, url))
	case "skill_install":
		url := stringArg(args, "url", "")
		inline := stringArg(args, "inline", stringArg(args, "content", ""))
		file := stringArg(args, "file", stringArg(args, "path", ""))
		if url == "" && inline == "" && file == "" {
			return toolError("one of url / inline / file is required")
		}
		return storeResult(store.Install(ctx, url, inline, file))
	case "skill_run":
		skillName := strings.TrimSpace(stringArg(args, "name", stringArg(args, "skill", "")))
		if skillName == "" {
			return toolError("name is required")
		}
		return storeResult(store.Run(ctx, skillName, mapArg(args["params"])))
	case "skill_generate":
		description := strings.TrimSpace(stringArg(args, "description", ""))
		if description == "" {
			return toolError("description is required")
		}
		return storeResult(store.Generate(ctx, description, stringArg(args, "name", ""), boolArg(args, "install", false)))
	}
	return toolError("unknown skill tool: %s", name)
}

// -------------------- 工作流 --------------------

func (e *Executor) execWorkflow(ctx context.Context, name string, args map[string]any) map[string]any {
	_ = ctx
	if e.Deps == nil || e.Deps.PM == nil {
		return toolError("%s unavailable: LLM gateway is not configured", name)
	}
	var result PMResult
	switch name {
	case "prd_generate":
		result = GeneratePRD(stringArg(args, "description", ""), stringArg(args, "context", ""), e.Deps.PM)
	case "tech_design":
		result = GenerateTechDesign(stringArg(args, "prd", ""), e.Deps.PM)
	case "task_decompose":
		result = DecomposeTasks(stringArg(args, "prd", ""), e.Deps.PM)
	case "requirement_validate":
		result = ValidateRequirements(stringArg(args, "requirements", ""), e.Deps.PM)
	default:
		return toolError("unknown workflow tool: %s", name)
	}
	if result.ErrMsg != "" {
		return map[string]any{"error": result.ErrMsg}
	}
	if strings.HasPrefix(result.Output, PMUnavailablePrefix) || strings.HasPrefix(result.Output, PMErrorPrefix) {
		return map[string]any{"output": result.Output, "written": false}
	}

	rel := path.Join(".chiron", "artifacts", fmt.Sprintf("%s-%s.md", name, time.Now().Format("20060102-150405")))
	written, err := e.writeFile(rel, result.Output, false)
	if err != nil {
		return map[string]any{"output": result.Output, "written": false, "warning": err.Error()}
	}
	if msg, ok := written["error"].(string); ok {
		return map[string]any{"output": result.Output, "written": false, "warning": msg}
	}
	out := result.Dict()
	out["written"] = true
	if pathValue, ok := written["path"]; ok {
		out["artifact_path"] = pathValue
	}
	return out
}

// -------------------- 工具发现 / 能力 --------------------

func (e *Executor) execCapability(ctx context.Context, name string, args map[string]any) map[string]any {
	switch name {
	case "tool_search":
		return e.execToolSearch(args)
	case "use_capability":
		capability := strings.TrimSpace(stringArg(args, "name", stringArg(args, "capability", "")))
		callArgs := mapArg(args["arguments"])
		if len(callArgs) == 0 {
			callArgs = mapArg(args["args"])
		}
		if e.Deps == nil || e.Deps.UseCapability == nil {
			return toolError("use_capability unavailable: no capability registry is configured")
		}
		return storeResult(e.Deps.UseCapability(ctx, capability, callArgs))
	}
	return toolError("unknown capability tool: %s", name)
}

// execToolSearch 在工具目录里按名称/描述搜索。
//
// 用 SearchTools 而不是简单 contains：中文别名（「子代理」→ subagent）、
// 评分排序与 20 条上限都在那里，少一项模型就搜不到工具。
func (e *Executor) execToolSearch(args map[string]any) map[string]any {
	catalog, err := Catalog()
	if err != nil {
		return toolError("tool catalog unavailable: %v", err)
	}
	visible := make([]SearchableTool, 0, len(catalog))
	for _, def := range catalog {
		visible = append(visible, SearchableTool{Name: def.Name, Description: def.Description})
	}
	query := stringArg(args, "query", stringArg(args, "q", ""))
	limit := intArg(args, "limit", ToolSearchDefaultLimit)
	result := SearchTools(query, limit, visible, nil)
	out := result.Dict()
	matches, _ := out["matches"].([]map[string]any)
	for _, match := range matches {
		name, _ := match["name"].(string)
		// task/subagent 由委派 runner 执行，IsRoutableTool 已覆盖这种情况。
		match["available"] = IsRoutableTool(name)
	}
	return out
}
