package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNormalizeTodoStatus(t *testing.T) {
	cases := map[string]string{
		"pending":     TodoStatusPending,
		"TODO":        TodoStatusPending,
		"待处理":         TodoStatusPending,
		"待办":          TodoStatusPending,
		"未开始":         TodoStatusPending,
		"in-progress": TodoStatusInProgress,
		"doing":       TodoStatusInProgress,
		"开始":          TodoStatusInProgress,
		"进行中":         TodoStatusInProgress,
		"done":        TodoStatusCompleted,
		"完成":          TodoStatusCompleted,
		"已完成":         TodoStatusCompleted,
	}
	for input, want := range cases {
		if got := NormalizeTodoStatus(input); got != want {
			t.Fatalf("%q 应当归一成 %q，实际 %q", input, want, got)
		}
	}
	for _, bad := range []string{"", "  ", "unknown", "donee"} {
		if got := NormalizeTodoStatus(bad); got != "" {
			t.Fatalf("%q 应当返回空，实际 %q", bad, got)
		}
	}
	if got := NormalizeTodoStatus(nil); got != "" {
		t.Fatalf("nil 应当返回空：%q", got)
	}
}

func TestRenderAndSummarize(t *testing.T) {
	todos := []map[string]any{
		{"content": "a", "status": TodoStatusPending},
		{"content": "b", "status": TodoStatusInProgress},
		{"content": "c", "status": TodoStatusCompleted},
	}
	rendered := RenderTodos(todos)
	lines := strings.Split(rendered, "\n")
	if len(lines) != 3 {
		t.Fatalf("应当渲染 3 行：%q", rendered)
	}
	if !strings.HasPrefix(lines[0], "[ ] a") || !strings.HasPrefix(lines[1], "[~] b") ||
		!strings.HasPrefix(lines[2], "[x] c") {
		t.Fatalf("渲染标记不对：%q", rendered)
	}

	counts := SummarizeTodos(todos)
	if counts[TodoStatusPending] != 1 || counts[TodoStatusInProgress] != 1 || counts[TodoStatusCompleted] != 1 {
		t.Fatalf("统计不对：%+v", counts)
	}
	// 未知状态不计入任何一类。
	counts = SummarizeTodos([]map[string]any{{"status": "bogus"}})
	for _, key := range []string{TodoStatusPending, TodoStatusInProgress, TodoStatusCompleted} {
		if counts[key] != 0 {
			t.Fatalf("未知状态不该计入 %s：%+v", key, counts)
		}
	}
}

func TestTodoWriteBasic(t *testing.T) {
	exec := newTestWorkspace(t)
	exec.todoBoard = NewMemoryTodoBoard()
	exec.sessionID = "s1"

	result, err := exec.Execute("todo_write", map[string]any{"todos": []any{
		map[string]any{"content": "写测试", "status": "进行中"},
		map[string]any{"content": "跑验证", "status": "pending"},
	}})
	if err != nil {
		t.Fatalf("失败：%v", err)
	}
	if result["error"] != nil {
		t.Fatalf("不该失败：%+v", result)
	}
	if result["count"] != 2 {
		t.Fatalf("count 不对：%v", result["count"])
	}
	todos := result["todos"].([]map[string]any)
	if todos[0]["status"] != TodoStatusInProgress {
		t.Fatalf("中文状态应当被归一：%+v", todos[0])
	}
	if !strings.Contains(result["output"].(string), "[~] 写测试") {
		t.Fatalf("output 不对：%q", result["output"])
	}
	summary := result["summary"].(map[string]int)
	if summary[TodoStatusInProgress] != 1 || summary[TodoStatusPending] != 1 {
		t.Fatalf("summary 不对：%+v", summary)
	}
	if result["revision"] != 1 {
		t.Fatalf("首次写入 revision 应当是 1：%v", result["revision"])
	}

	// 再写一次：整块替换 + revision 递增。
	second, err := exec.Execute("todo_write", map[string]any{"todos": []any{
		map[string]any{"content": "只剩一件", "status": "completed"},
	}})
	if err != nil {
		t.Fatalf("失败：%v", err)
	}
	if second["count"] != 1 || second["revision"] != 2 {
		t.Fatalf("第二次写入不对：%+v", second)
	}
}

func TestTodoWriteValidation(t *testing.T) {
	exec := newTestWorkspace(t)

	cases := []struct {
		name string
		args map[string]any
		want string
	}{
		{"缺 todos", map[string]any{}, "non-empty list"},
		{"空列表", map[string]any{"todos": []any{}}, "non-empty list"},
		{"不是数组", map[string]any{"todos": "x"}, "non-empty list"},
		{"缺 content", map[string]any{"todos": []any{map[string]any{"status": "pending"}}}, "missing required field 'content'"},
		{"缺 status", map[string]any{"todos": []any{map[string]any{"content": "a"}}}, "missing required field 'status'"},
		{"非法状态", map[string]any{"todos": []any{map[string]any{"content": "a", "status": "bogus"}}}, "invalid status"},
	}
	for _, tc := range cases {
		result, err := exec.Execute("todo_write", tc.args)
		if err != nil {
			t.Fatalf("%s：不该抛 Go 错误：%v", tc.name, err)
		}
		if result["error"] == nil {
			t.Fatalf("%s 应当报错：%+v", tc.name, result)
		}
		if !strings.Contains(result["error"].(string), tc.want) {
			t.Fatalf("%s 错误文案不对：%v", tc.name, result["error"])
		}
	}
}

func TestTodoWriteReportsAllProblems(t *testing.T) {
	exec := newTestWorkspace(t)
	result, _ := exec.Execute("todo_write", map[string]any{"todos": []any{
		map[string]any{"content": "a"},
		map[string]any{"status": "pending"},
	}})
	message := result["error"].(string)
	if !strings.Contains(message, "todos[0]") || !strings.Contains(message, "todos[1]") {
		t.Fatalf("一次应当报出全部问题：%v", message)
	}
}

func TestTodoWriteTooMany(t *testing.T) {
	exec := newTestWorkspace(t)
	items := make([]any, MaxTodos+1)
	for i := range items {
		items[i] = map[string]any{"content": "x", "status": "pending"}
	}
	result, _ := exec.Execute("todo_write", map[string]any{"todos": items})
	if result["error"] == nil || !strings.Contains(result["error"].(string), "too many todos") {
		t.Fatalf("超上限应当报错：%+v", result)
	}
}

func TestTodoBoardIsolatedBySession(t *testing.T) {
	exec := newTestWorkspace(t)
	board := NewMemoryTodoBoard()
	exec.todoBoard = board
	exec.sessionID = "s1"
	if _, err := exec.Execute("todo_write", map[string]any{"todos": []any{
		map[string]any{"content": "a", "status": "pending"},
	}}); err != nil {
		t.Fatalf("失败：%v", err)
	}

	exec.sessionID = "s2"
	result, _ := exec.Execute("todo_write", map[string]any{"todos": []any{
		map[string]any{"content": "b", "status": "pending"},
	}})
	if result["count"] != 1 {
		t.Fatalf("另一个会话应当独立：%+v", result)
	}
	if len(board.Read(context.TODO(), "", "s1")) != 1 || len(board.Read(context.TODO(), "", "s2")) != 1 {
		t.Fatal("两个会话应当各自一块板")
	}
}

// TestTodoStatusAliasesMatchAgent 防止状态词表与 agent 侧漂移。
func TestTodoStatusAliasesMatchAgent(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "agent", "taskboard.go"))
	if err != nil {
		t.Skipf("读不到 agent/taskboard.go：%v", err)
	}
	source := string(raw)
	for _, wanted := range []string{`StepPending`, `StepInProgress`, `StepCompleted`} {
		if !strings.Contains(source, wanted) {
			t.Fatalf("agent 侧常量 %s 不见了，tools 的映射需要同步检查", wanted)
		}
	}
}
