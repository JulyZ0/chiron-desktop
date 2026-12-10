package tools

import (
	"context"
	"fmt"
	"strings"
	"sync"
)

// todo_write：写入/替换任务列表。
//
// 与 Python `todo.py` 的对齐点：
//
//	上限       50 条
//	状态别名   中英文都认（待处理/待办/未开始 → pending；doing/开始/进行中 → in_progress；
//	           done/完成/已完成 → completed）
//	必填       content 与 status 都要有；缺了就把**所有**问题一次列全，不是遇到第一个就返回
//	结果       {output, todos, count, summary, revision}
//	渲染       `[ ]` / `[~]` / `[x]` 前缀
//
// 存储走 `TodoBoardStore` 接口：真正的任务板（Redis + 租户/会话隔离 +
// 子代理共享根会话）在 `internal/agent/taskboard.go`，而 agent 反向依赖
// tools，所以这里只定义接口，由上层注入。测试与默认实现用进程内的
// `memoryTodoBoard`，语义等价（替换整块板 + revision 递增）。
const (
	// MaxTodos 是单块任务板的条目上限。
	MaxTodos = 50
	// TodoStatusPending 待处理。
	TodoStatusPending = "pending"
	// TodoStatusInProgress 进行中。
	TodoStatusInProgress = "in_progress"
	// TodoStatusCompleted 已完成。
	TodoStatusCompleted = "completed"
)

// todoStatusAliases 是状态别名表（与 Python STATUS_ALIASES 一致）。
var todoStatusAliases = map[string]string{
	"pending":     TodoStatusPending,
	"todo":        TodoStatusPending,
	"待处理":         TodoStatusPending,
	"待办":          TodoStatusPending,
	"未开始":         TodoStatusPending,
	"in_progress": TodoStatusInProgress,
	"in-progress": TodoStatusInProgress,
	"doing":       TodoStatusInProgress,
	"开始":          TodoStatusInProgress,
	"进行中":         TodoStatusInProgress,
	"completed":   TodoStatusCompleted,
	"done":        TodoStatusCompleted,
	"完成":          TodoStatusCompleted,
	"已完成":         TodoStatusCompleted,
}

// NormalizeTodoStatus 把别名归一成三种规范状态；不认识返回空串。
func NormalizeTodoStatus(value any) string {
	text := strings.ToLower(strings.TrimSpace(fmt.Sprint(value)))
	if text == "" || text == "<nil>" {
		return ""
	}
	return todoStatusAliases[text]
}

// RenderTodos 渲染任务列表（`[ ]` / `[~]` / `[x]`）。
func RenderTodos(todos []map[string]any) string {
	lines := make([]string, 0, len(todos))
	for _, item := range todos {
		mark := "[ ]"
		switch fmt.Sprint(item["status"]) {
		case TodoStatusInProgress:
			mark = "[~]"
		case TodoStatusCompleted:
			mark = "[x]"
		}
		lines = append(lines, mark+" "+fmt.Sprint(item["content"]))
	}
	return strings.Join(lines, "\n")
}

// SummarizeTodos 统计三种状态的条数。
func SummarizeTodos(todos []map[string]any) map[string]int {
	counts := map[string]int{
		TodoStatusPending:    0,
		TodoStatusInProgress: 0,
		TodoStatusCompleted:  0,
	}
	for _, item := range todos {
		status := fmt.Sprint(item["status"])
		if status == "<nil>" || status == "" {
			status = TodoStatusPending
		}
		if _, known := counts[status]; known {
			counts[status]++
		}
	}
	return counts
}

// TodoBoardStore 是任务板的存储抽象。
type TodoBoardStore interface {
	// Write 整块替换并返回新的 revision。
	Write(ctx context.Context, tenantID, sessionID string, todos []map[string]any) (int, error)
	// Read 读出当前任务板。
	Read(ctx context.Context, tenantID, sessionID string) []map[string]any
}

// memoryTodoBoard 是进程内实现（默认）。
type memoryTodoBoard struct {
	mu     sync.Mutex
	boards map[string][]map[string]any
	revs   map[string]int
}

// NewMemoryTodoBoard 构造进程内任务板。
func NewMemoryTodoBoard() TodoBoardStore {
	return &memoryTodoBoard{boards: map[string][]map[string]any{}, revs: map[string]int{}}
}

func (m *memoryTodoBoard) key(tenantID, sessionID string) string {
	if tenantID == "" {
		tenantID = "default"
	}
	return tenantID + ":" + sessionID
}

func (m *memoryTodoBoard) Write(_ context.Context, tenantID, sessionID string,
	todos []map[string]any) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := m.key(tenantID, sessionID)
	copied := make([]map[string]any, len(todos))
	copy(copied, todos)
	m.boards[key] = copied
	m.revs[key]++
	return m.revs[key], nil
}

func (m *memoryTodoBoard) Read(_ context.Context, tenantID, sessionID string) []map[string]any {
	m.mu.Lock()
	defer m.mu.Unlock()
	board := m.boards[m.key(tenantID, sessionID)]
	out := make([]map[string]any, len(board))
	copy(out, board)
	return out
}

// todoWrite 实现 todo_write 工具。
func (e *Executor) todoWrite(args map[string]any) (map[string]any, error) {
	rawList, ok := args["todos"]
	if !ok {
		return map[string]any{"error": "todos must be a non-empty list"}, nil
	}
	items, ok := rawList.([]any)
	if !ok || len(items) == 0 {
		return map[string]any{"error": "todos must be a non-empty list"}, nil
	}
	if len(items) > MaxTodos {
		return map[string]any{
			"error": fmt.Sprintf("too many todos: %d (max %d)", len(items), MaxTodos),
		}, nil
	}

	normalized := make([]map[string]any, 0, len(items))
	problems := make([]string, 0)
	for index, entry := range items {
		item, isObject := entry.(map[string]any)
		if !isObject {
			problems = append(problems, fmt.Sprintf("todos[%d] must be an object", index))
			continue
		}
		content := strings.TrimSpace(fmt.Sprint(item["content"]))
		if content == "" || content == "<nil>" {
			problems = append(problems, fmt.Sprintf("todos[%d] is missing required field 'content'", index))
		}
		rawStatus, hasStatus := item["status"]
		if !hasStatus || strings.TrimSpace(fmt.Sprint(rawStatus)) == "" || fmt.Sprint(rawStatus) == "<nil>" {
			problems = append(problems, fmt.Sprintf("todos[%d] is missing required field 'status'", index))
			continue
		}
		status := NormalizeTodoStatus(rawStatus)
		if status == "" {
			problems = append(problems, fmt.Sprintf(
				"todos[%d] has invalid status %q (allowed: pending, in_progress, completed)",
				index, fmt.Sprint(rawStatus)))
			continue
		}
		copied := make(map[string]any, len(item)+1)
		for key, value := range item {
			copied[key] = value
		}
		copied["content"] = content
		copied["status"] = status
		normalized = append(normalized, copied)
	}
	if len(problems) > 0 {
		return map[string]any{"error": "invalid todos: " + strings.Join(problems, "; ")}, nil
	}

	board := e.todoBoard
	if board == nil {
		board = NewMemoryTodoBoard()
	}
	revision, err := board.Write(context.Background(), e.tenantID, e.sessionID, normalized)
	if err != nil {
		return map[string]any{"error": "taskboard write failed: " + err.Error()}, nil
	}
	stored := board.Read(context.Background(), e.tenantID, e.sessionID)

	return map[string]any{
		"output":   RenderTodos(stored),
		"todos":    stored,
		"count":    len(stored),
		"summary":  SummarizeTodos(stored),
		"revision": revision,
	}, nil
}
