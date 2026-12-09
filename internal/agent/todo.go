package agent

import (
	"fmt"
	"sort"
	"strings"
)

// 待办列表的常量。对应 todo.py:9 与 22。
const (
	// MaxTodos 是待办项的数量上限。
	//
	// 50 与 MaxPlanSteps 一致：计划与待办是同一份数据的两种投影。
	MaxTodos = MaxPlanSteps
	// WriteTodosTool 是工具名。
	WriteTodosTool = "todo_write"
)

// TodoStatusAliases 是状态别名到规范状态的映射。
//
// 对应 STATUS_ALIASES。**中英文都认**：模型可能用任何一种。
// 中文标签被源文件编码破坏过，这里按语义恢复。
var TodoStatusAliases = map[string]string{
	// 待处理
	"pending": "pending",
	"todo":    "pending",
	"待处理":     "pending",
	"待办":      "pending",
	"未开始":     "pending",
	// 进行中
	"in_progress": "in_progress",
	"in-progress": "in_progress",
	"doing":       "in_progress",
	"开始":          "in_progress",
	"进行中":         "in_progress",
	// 已完成
	"completed": "completed",
	"done":      "completed",
	"完成":        "completed",
	"已完成":       "completed",
}

// ValidTodoStatuses 是三个规范状态。
var ValidTodoStatuses = []string{"pending", "in_progress", "completed"}

// NormalizeTodoStatus 把状态值归一。
//
// 对应 normalize_status。空或未知返回空串——调用方据此判断非法，
// 而不是拿到一个猜测的状态。
func NormalizeTodoStatus(value any) string {
	text := strings.ToLower(strings.TrimSpace(fmt.Sprint(value)))
	if text == "" || text == "<nil>" {
		return ""
	}
	if status, ok := TodoStatusAliases[text]; ok {
		return status
	}
	return ""
}

// todoMarks 是三种状态在渲染时的标记。
var todoMarks = map[string]string{
	"pending":     "[ ]",
	"in_progress": "[~]",
	"completed":   "[x]",
}

// RenderTodos 渲染待办列表。
//
// 对应 _render。未知状态用 `[ ]` 兜底。
func RenderTodos(todos []map[string]any) string {
	lines := make([]string, 0, len(todos))
	for _, todo := range todos {
		mark, ok := todoMarks[stringValue(todo["status"])]
		if !ok {
			mark = "[ ]"
		}
		lines = append(lines, fmt.Sprintf("%s %s", mark, stringValue(todo["content"])))
	}
	return strings.Join(lines, "\n")
}

// TodoWriteContext 是写入待办所需的上下文。
//
// 对应 get_tool_context 里读的四个键（subagent_depth / subagent_run_id 等）。
type TodoWriteContext struct {
	TenantID  string
	SessionID string
	// SubagentDepth 是子代理嵌套深度。
	SubagentDepth int
	// SubagentRunID 是子代理的运行 ID（主代理为空）。
	SubagentRunID string
}

// TodoBoardStore 是待办看板的后端接口。
//
// 对应 taskboard 的 write 与 local_board。
// 注意与 taskboard.go 里的 TodoBoard **结构体**区分开。
type TodoBoardStore interface {
	// Write 写入待办列表，返回（可能被合并后的）载荷。
	Write(todos []map[string]any) (map[string]any, error)
	// LocalBoard 取本地缓存的看板。
	LocalBoard(key string) (map[string]any, bool)
}

// ValidateTodoInput 校验并归一待办输入。
//
// 对应 todo_write 前半段的校验循环。**每项三道检查**：
//   - 必须是对象
//   - content 必需且非空
//   - status 必需且能归一
//
// 错误信息带上 `todos[i]` 索引：一次返回全部问题，
// 让模型一次改完而不是逐个试。
func ValidateTodoInput(raw []any) ([]map[string]any, []string) {
	normalized := make([]map[string]any, 0, len(raw))
	problems := make([]string, 0)

	for index, item := range raw {
		object, ok := item.(map[string]any)
		if !ok {
			problems = append(problems, fmt.Sprintf("todos[%d] must be an object", index))
			continue
		}

		content := strings.TrimSpace(stringValue(object["content"]))
		if content == "" {
			problems = append(problems,
				fmt.Sprintf("todos[%d] is missing required field 'content'", index))
		}

		rawStatus := strings.TrimSpace(stringValue(object["status"]))
		if rawStatus == "" {
			problems = append(problems,
				fmt.Sprintf("todos[%d] is missing required field 'status'", index))
			continue
		}

		status := NormalizeTodoStatus(rawStatus)
		if status == "" {
			sorted := make([]string, len(ValidTodoStatuses))
			copy(sorted, ValidTodoStatuses)
			sort.Strings(sorted)
			problems = append(problems, fmt.Sprintf(
				"todos[%d] has invalid status %q (allowed: %v)", index, rawStatus, sorted))
			continue
		}

		// 复制一份再改：不要污染调用方的对象
		entry := make(map[string]any, len(object)+1)
		for key, value := range object {
			entry[key] = value
		}
		entry["content"] = content
		entry["status"] = status
		normalized = append(normalized, entry)
	}

	return normalized, problems
}

// TodoWriteResult 是一次写入的结果。对应 todo_write 的返回值。
type TodoWriteResult struct {
	Output   string
	Todos    []map[string]any
	Count    int
	Summary  map[string]int
	Revision int
	Error    string
}

// Dict 转成对外字典。
func (r TodoWriteResult) Dict() map[string]any {
	if r.Error != "" {
		return map[string]any{"error": r.Error}
	}
	todos := r.Todos
	if todos == nil {
		todos = []map[string]any{}
	}
	summary := r.Summary
	if summary == nil {
		summary = map[string]int{}
	}
	return map[string]any{
		"output":   r.Output,
		"todos":    todos,
		"count":    r.Count,
		"summary":  summary,
		"revision": r.Revision,
	}
}

// AssignTodoOwners 按深度分配待办项的所有者。
//
// 对应 todo_write 里的 owner 循环。**只有子代理会被强制改所有者**：
// 主代理（depth == 0）保留模型自己给的所有者，缺失时才兜底。
//
// 子代理强制覆盖的理由：多个子代理共享同一块看板，
// 如果各自声明所有者，认领信息会被互相覆盖。
func AssignTodoOwners(steps []PlanStep, depth int, subagentRunID string) []PlanStep {
	hostOwner := subagentRunID
	if hostOwner == "" {
		if depth == 0 {
			hostOwner = "main"
		} else {
			hostOwner = "subagent"
		}
	}

	out := make([]PlanStep, len(steps))
	copy(out, steps)

	if depth > 0 {
		for index := range out {
			out[index].Owner = hostOwner
		}
	} else {
		for index := range out {
			if out[index].Owner == "" {
				out[index].Owner = hostOwner
			}
		}
	}
	return out
}

// TodoWrite 写入待办列表。
//
// 对应 todo_write。流程：
//
//  1. 校验输入（非空列表 + 每项三道检查）
//  2. 计划归一（复用 NormalizePlan）
//  3. **按深度分配所有者**
//  4. 投影成待办并写看板
//  5. 返回渲染文本与摘要
//
// 第 4 步「写板后用它返回的列表」：看板可能做了合并（子代理只发
// 自己的项），那时存下来的与传进去的不同，返回值要用存下来的。
func TodoWrite(todos []any, ctx TodoWriteContext, board TodoBoardStore) TodoWriteResult {
	if len(todos) == 0 {
		return TodoWriteResult{Error: "todos must be a non-empty list"}
	}

	normalized, problems := ValidateTodoInput(todos)
	if len(problems) > 0 {
		return TodoWriteResult{Error: "invalid todos: " + strings.Join(problems, "; ")}
	}

	// NormalizePlan 接 `any` 并按 []any 断言，这里转一层。
	asAny := make([]any, len(normalized))
	for index, item := range normalized {
		asAny[index] = item
	}
	plan, planErrors := NormalizePlan(asAny, 0)
	if len(planErrors) > 0 {
		return TodoWriteResult{Error: "invalid todos: " + strings.Join(planErrors, "; ")}
	}

	plan.Steps = AssignTodoOwners(plan.Steps, ctx.SubagentDepth, ctx.SubagentRunID)

	projection := ToTodos(plan)

	stored := projection
	revision := 0
	if board != nil {
		payload, err := board.Write(projection)
		if err != nil {
			return TodoWriteResult{Error: "taskboard write failed: " + err.Error()}
		}
		if payload != nil {
			if rawTodos, ok := payload["todos"].([]map[string]any); ok {
				stored = rawTodos
			} else if rawTodos, ok := payload["todos"].([]any); ok {
				converted := make([]map[string]any, 0, len(rawTodos))
				for _, item := range rawTodos {
					if entry, ok := item.(map[string]any); ok {
						converted = append(converted, entry)
					}
				}
				stored = converted
			}
			revision = toIntOrZero(payload["revision"])
		}
	}

	return TodoWriteResult{
		Output:   RenderPlan(plan),
		Todos:    stored,
		Count:    len(stored),
		Summary:  SummarizeTodos(stored),
		Revision: revision,
	}
}

// CurrentTodos 读取当前的待办列表。
//
// 对应 current_todos。**三级回落**：
//  1. 本地看板缓存
//  2. 上下文里的 todos（dict 形态）
//  3. 上下文里的 todos（list 形态）
func CurrentTodos(ctx TodoWriteContext, board TodoBoardStore, contextTodos any) []map[string]any {
	// 第 1 级：本地看板
	if board != nil {
		key := BoardKey("taskboard", ctx.TenantID, ctx.SessionID)
		if cached, ok := board.LocalBoard(key); ok && cached != nil {
			if rawTodos, ok := cached["todos"].([]map[string]any); ok {
				return rawTodos
			}
			if rawTodos, ok := cached["todos"].([]any); ok {
				return asDictSliceFromAny(rawTodos)
			}
		}
	}

	// 第 2 级：上下文 dict
	if object, ok := contextTodos.(map[string]any); ok {
		if rawTodos, ok := object["todos"].([]map[string]any); ok {
			return rawTodos
		}
		if rawTodos, ok := object["todos"].([]any); ok {
			return asDictSliceFromAny(rawTodos)
		}
		return nil
	}

	// 第 3 级：上下文 list
	if list, ok := contextTodos.([]any); ok {
		return asDictSliceFromAny(list)
	}
	if list, ok := contextTodos.([]map[string]any); ok {
		return list
	}

	return nil
}

// asDictSliceFromAny 把 any 切片转成字典切片。
func asDictSliceFromAny(items []any) []map[string]any {
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		if entry, ok := item.(map[string]any); ok {
			out = append(out, entry)
		}
	}
	return out
}

// WriteTodosDescription 是工具的说明文本。
//
// 对应 registry.register 里的 description。**强调三点**：
// 每次传完整列表、开始时就标 in_progress、完成立刻标 completed。
const WriteTodosDescription = "Create or update your task list. " +
	"Pass the FULL list every time — it replaces the previous one. " +
	"Every item MUST have both `content` and `status`. " +
	"Call this FIRST, before any other tool, whenever the work needs more than about three " +
	"steps or touches more than one file: write the whole plan, then start executing. " +
	"Skipping it is the single most common cause of losing the goal halfway through a long " +
	"task — the list is what you re-read each turn to know what is still owed. " +
	"Use it for multi-step work: mark an item `in_progress` when you START it and switch " +
	"it to `completed` IMMEDIATELY when you finish it — do not batch several completions " +
	"into one late update. When delegated to a subagent, you may send only your own items " +
	"with their `id`s; they are merged into the shared board instead of replacing it. " +
	"Optional: `owner` (assigned by the host), `depends_on` (ids of steps that must finish " +
	"first), `files`/`verified` (candidate and actually-verified files). " +
	"Do not call it more than once per message — parallel writes would just overwrite each other."
