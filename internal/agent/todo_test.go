package agent

import (
	"errors"
	"strings"
	"testing"
)

// ---------- 待办常量 ----------

func TestTodoConstants(t *testing.T) {
	// 与 todo.py:9 一致
	if MaxTodos != 50 {
		t.Fatalf("上限应为 50，实际 %d", MaxTodos)
	}
	if WriteTodosTool != "todo_write" {
		t.Fatalf("工具名不对：%q", WriteTodosTool)
	}

	// 三个规范状态
	if len(ValidTodoStatuses) != 3 {
		t.Fatalf("应有 3 个状态：%v", ValidTodoStatuses)
	}

	// 14 个别名
	if len(TodoStatusAliases) != 14 {
		t.Fatalf("应有 14 个别名，实际 %d", len(TodoStatusAliases))
	}
	// 所有别名都映射到合法状态
	for alias, status := range TodoStatusAliases {
		found := false
		for _, valid := range ValidTodoStatuses {
			if status == valid {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("别名 %q 映射到非法状态 %q", alias, status)
		}
	}
}

// ---------- 状态归一 ----------

func TestNormalizeTodoStatus(t *testing.T) {
	// 英文
	english := map[string]string{
		"pending":     "pending",
		"todo":        "pending",
		"in_progress": "in_progress",
		"in-progress": "in_progress",
		"doing":       "in_progress",
		"completed":   "completed",
		"done":        "completed",
	}
	for input, want := range english {
		if got := NormalizeTodoStatus(input); got != want {
			t.Errorf("%q 应归一成 %q，实际 %q", input, want, got)
		}
	}

	// 中文
	chinese := map[string]string{
		"待处理": "pending",
		"待办":  "pending",
		"未开始": "pending",
		"开始":  "in_progress",
		"进行中": "in_progress",
		"完成":  "completed",
		"已完成": "completed",
	}
	for input, want := range chinese {
		if got := NormalizeTodoStatus(input); got != want {
			t.Errorf("%q 应归一成 %q，实际 %q", input, want, got)
		}
	}
}

// 大小写与空白不敏感。
func TestNormalizeTodoStatusCase(t *testing.T) {
	for _, input := range []string{"PENDING", " Pending ", "  done  ", "DONE"} {
		if got := NormalizeTodoStatus(input); got == "" {
			t.Errorf("%q 应能归一", input)
		}
	}
}

// **空或未知返回空串**。
func TestNormalizeTodoStatusInvalid(t *testing.T) {
	for _, input := range []any{"", "   ", "unknown", nil, 42, "maybe"} {
		if got := NormalizeTodoStatus(input); got != "" {
			t.Errorf("%v 应返回空串，实际 %q", input, got)
		}
	}
}

// ---------- 渲染 ----------

func TestRenderTodos(t *testing.T) {
	todos := []map[string]any{
		{"content": "第一项", "status": "pending"},
		{"content": "第二项", "status": "in_progress"},
		{"content": "第三项", "status": "completed"},
	}

	rendered := RenderTodos(todos)

	if !strings.Contains(rendered, "[ ] 第一项") {
		t.Fatalf("待处理标记不对：%q", rendered)
	}
	if !strings.Contains(rendered, "[~] 第二项") {
		t.Fatalf("进行中标记不对：%q", rendered)
	}
	if !strings.Contains(rendered, "[x] 第三项") {
		t.Fatalf("已完成标记不对：%q", rendered)
	}
}

// 未知状态用 `[ ]` 兜底。
func TestRenderTodosUnknownStatus(t *testing.T) {
	todos := []map[string]any{
		{"content": "未知状态", "status": "bogus"},
	}

	rendered := RenderTodos(todos)
	if !strings.Contains(rendered, "[ ] 未知状态") {
		t.Fatalf("应用兜底标记：%q", rendered)
	}
}

func TestRenderTodosEmpty(t *testing.T) {
	if got := RenderTodos(nil); got != "" {
		t.Fatalf("空列表应返回空串：%q", got)
	}
}

// ---------- 输入校验 ----------

func TestValidateTodoInput(t *testing.T) {
	raw := []any{
		map[string]any{"content": "任务一", "status": "pending"},
		map[string]any{"content": "任务二", "status": "doing"},
	}

	normalized, problems := ValidateTodoInput(raw)

	if len(problems) != 0 {
		t.Fatalf("不该有问题：%v", problems)
	}
	if len(normalized) != 2 {
		t.Fatalf("应有 2 个：%v", normalized)
	}
	if normalized[0]["content"] != "任务一" {
		t.Fatalf("内容不对：%v", normalized[0])
	}
	// 状态被归一
	if normalized[1]["status"] != "in_progress" {
		t.Fatalf("状态应被归一：%v", normalized[1])
	}
}

// **错误信息带索引**：一次返回全部问题，让模型一次改完。
func TestValidateTodoInputMultipleProblems(t *testing.T) {
	raw := []any{
		"not an object",                                   // 不是对象
		map[string]any{"status": "pending"},               // 缺 content
		map[string]any{"content": "有内容"},                  // 缺 status
		map[string]any{"content": "x", "status": "bogus"}, // 非法状态
		map[string]any{"content": "好的", "status": "done"}, // 合法
	}

	normalized, problems := ValidateTodoInput(raw)

	if len(problems) != 4 {
		t.Fatalf("应有 4 个问题：%v", problems)
	}
	// 每个问题都带索引
	for _, problem := range problems {
		if !strings.Contains(problem, "todos[") {
			t.Errorf("问题应带索引：%q", problem)
		}
	}
	// 注意：源实现在「缺 content」时**不 continue**，
	// 所以空 content 且 status 合法的项也会进 normalized。
	// 那无害：有错误时整体提前返回，normalized 不会被用到。
	if len(normalized) != 2 {
		t.Fatalf("应有 2 个：%v", normalized)
	}
}

// 非法状态的错误应列出允许值。
func TestValidateTodoInputInvalidStatusMessage(t *testing.T) {
	raw := []any{map[string]any{"content": "x", "status": "bogus"}}

	_, problems := ValidateTodoInput(raw)

	if len(problems) != 1 {
		t.Fatalf("应有 1 个问题：%v", problems)
	}
	for _, allowed := range []string{"pending", "in_progress", "completed"} {
		if !strings.Contains(problems[0], allowed) {
			t.Errorf("应列出允许值 %q：%q", allowed, problems[0])
		}
	}
}

// **不污染调用方的对象**。
func TestValidateTodoInputDoesNotMutate(t *testing.T) {
	original := map[string]any{"content": " 空格内容 ", "status": "DONE"}
	raw := []any{original}

	normalized, _ := ValidateTodoInput(raw)

	if len(normalized) != 1 {
		t.Fatalf("应有 1 个：%v", normalized)
	}
	// 原始对象不该被改
	if original["content"] != " 空格内容 " {
		t.Fatalf("原始对象被改了：%v", original)
	}
	if original["status"] != "DONE" {
		t.Fatalf("原始对象被改了：%v", original)
	}
	// 归一化后的才对
	if normalized[0]["content"] != "空格内容" {
		t.Fatalf("应去空白：%v", normalized[0]["content"])
	}
	if normalized[0]["status"] != "completed" {
		t.Fatalf("状态应归一：%v", normalized[0]["status"])
	}
}

// ---------- 所有者分配 ----------

// **只有子代理会被强制改所有者**。
func TestAssignTodoOwners(t *testing.T) {
	steps := []PlanStep{
		{ID: "t1", Content: "a", Owner: "declared"},
		{ID: "t2", Content: "b", Owner: ""},
	}

	// 主代理：保留声明的，兜底空的
	out := AssignTodoOwners(steps, 0, "")
	if out[0].Owner != "declared" {
		t.Fatalf("主代理应保留声明：%q", out[0].Owner)
	}
	if out[1].Owner != "main" {
		t.Fatalf("空所有者应用 main 兜底：%q", out[1].Owner)
	}

	// 子代理：强制覆盖
	out = AssignTodoOwners(steps, 1, "")
	if out[0].Owner != "subagent" {
		t.Fatalf("子代理应强制覆盖：%q", out[0].Owner)
	}
	if out[1].Owner != "subagent" {
		t.Fatalf("子代理应强制覆盖：%q", out[1].Owner)
	}

	// 有运行 ID 时用运行 ID
	out = AssignTodoOwners(steps, 2, "run-123")
	if out[0].Owner != "run-123" {
		t.Fatalf("应用运行 ID：%q", out[0].Owner)
	}
}

// 不修改入参切片。
func TestAssignTodoOwnersNoMutation(t *testing.T) {
	steps := []PlanStep{{ID: "t1", Owner: "original"}}

	_ = AssignTodoOwners(steps, 1, "")

	if steps[0].Owner != "original" {
		t.Fatalf("入参不该被改：%q", steps[0].Owner)
	}
}

// ---------- 写入 ----------

// stubTodoBoard 是测试用的看板。
type stubTodoBoard struct {
	writeResult map[string]any
	writeErr    error
	calls       int
	lastWritten []map[string]any
	localBoard  map[string]any
	localExists bool
}

func (b *stubTodoBoard) Write(todos []map[string]any) (map[string]any, error) {
	b.calls++
	b.lastWritten = todos
	if b.writeErr != nil {
		return nil, b.writeErr
	}
	if b.writeResult != nil {
		return b.writeResult, nil
	}
	return map[string]any{"todos": todos, "revision": float64(1)}, nil
}

func (b *stubTodoBoard) LocalBoard(key string) (map[string]any, bool) {
	return b.localBoard, b.localExists
}

func TestTodoWrite(t *testing.T) {
	board := &stubTodoBoard{}
	ctx := TodoWriteContext{SessionID: "s1", TenantID: "1"}

	result := TodoWrite([]any{
		map[string]any{"content": "任务一", "status": "pending"},
		map[string]any{"content": "任务二", "status": "in_progress"},
	}, ctx, board)

	if result.Error != "" {
		t.Fatalf("不该有错误：%q", result.Error)
	}
	if result.Count != 2 {
		t.Fatalf("应有 2 项：%d", result.Count)
	}
	if board.calls != 1 {
		t.Fatalf("应写 1 次：%d", board.calls)
	}
	// 渲染文本
	if !strings.Contains(result.Output, "任务一") {
		t.Fatalf("应含内容：%q", result.Output)
	}
	// 摘要
	if result.Summary["pending"] != 1 {
		t.Fatalf("摘要不对：%v", result.Summary)
	}
}

// 空列表直接报错。
func TestTodoWriteEmpty(t *testing.T) {
	result := TodoWrite(nil, TodoWriteContext{}, nil)

	if !strings.Contains(result.Error, "non-empty") {
		t.Fatalf("应说明需要非空：%q", result.Error)
	}
}

// 校验失败不写板。
func TestTodoWriteValidationFails(t *testing.T) {
	board := &stubTodoBoard{}

	result := TodoWrite([]any{
		map[string]any{"content": "x", "status": "bogus"},
	}, TodoWriteContext{}, board)

	if result.Error == "" {
		t.Fatal("应有错误")
	}
	if !strings.Contains(result.Error, "invalid todos") {
		t.Fatalf("应说明非法：%q", result.Error)
	}
	// **不该写板**
	if board.calls != 0 {
		t.Fatalf("校验失败不该写板：%d", board.calls)
	}
}

// 写板失败要报错。
func TestTodoWriteBoardFails(t *testing.T) {
	board := &stubTodoBoard{writeErr: errors.New("Redis 不可用")}

	result := TodoWrite([]any{
		map[string]any{"content": "x", "status": "pending"},
	}, TodoWriteContext{}, board)

	if result.Error == "" {
		t.Fatal("应有错误")
	}
	if !strings.Contains(result.Error, "taskboard write failed") {
		t.Fatalf("应说明：%q", result.Error)
	}
}

// **返回值用看板存下来的，不是传进去的**。
//
// 子代理只发自己的项，看板会合并——那时两者不同。
func TestTodoWriteUsesStoredTodos(t *testing.T) {
	// 看板返回一个合并后的列表（3 项）
	board := &stubTodoBoard{
		writeResult: map[string]any{
			"todos": []map[string]any{
				{"id": "t1", "content": "别人的项", "status": "completed"},
				{"id": "t2", "content": "我的项", "status": "in_progress"},
				{"id": "t3", "content": "另一项", "status": "pending"},
			},
			"revision": float64(5),
		},
	}

	// 只传 1 项
	result := TodoWrite([]any{
		map[string]any{"content": "我的项", "status": "in_progress"},
	}, TodoWriteContext{}, board)

	if result.Count != 3 {
		t.Fatalf("应用合并后的 3 项：%d", result.Count)
	}
	if result.Revision != 5 {
		t.Fatalf("修订号不对：%d", result.Revision)
	}
	// 传进去的是 1 项
	if len(board.lastWritten) != 1 {
		t.Fatalf("写入的应是 1 项：%d", len(board.lastWritten))
	}
}

// nil 看板时用投影本地返回。
func TestTodoWriteNilBoard(t *testing.T) {
	result := TodoWrite([]any{
		map[string]any{"content": "x", "status": "pending"},
	}, TodoWriteContext{}, nil)

	if result.Error != "" {
		t.Fatalf("不该有错误：%q", result.Error)
	}
	if result.Count != 1 {
		t.Fatalf("应有 1 项：%d", result.Count)
	}
}

// ---------- 读取 ----------

// **三级回落**。
func TestCurrentTodos(t *testing.T) {
	ctx := TodoWriteContext{TenantID: "1", SessionID: "s1"}

	// 第 1 级：本地看板
	board := &stubTodoBoard{
		localBoard: map[string]any{
			"todos": []map[string]any{{"content": "本地项", "status": "pending"}},
		},
		localExists: true,
	}
	todos := CurrentTodos(ctx, board, nil)
	if len(todos) != 1 || todos[0]["content"] != "本地项" {
		t.Fatalf("应用本地看板：%v", todos)
	}

	// 第 2 级：上下文 dict
	board = &stubTodoBoard{localExists: false}
	contextTodos := map[string]any{
		"todos": []map[string]any{{"content": "上下文项", "status": "pending"}},
	}
	todos = CurrentTodos(ctx, board, contextTodos)
	if len(todos) != 1 || todos[0]["content"] != "上下文项" {
		t.Fatalf("应用上下文 dict：%v", todos)
	}

	// 第 3 级：上下文 list
	todos = CurrentTodos(ctx, board, []any{
		map[string]any{"content": "列表项", "status": "pending"},
	})
	if len(todos) != 1 || todos[0]["content"] != "列表项" {
		t.Fatalf("应用上下文 list：%v", todos)
	}

	// 全空
	todos = CurrentTodos(ctx, nil, nil)
	if len(todos) != 0 {
		t.Fatalf("应返回空：%v", todos)
	}
}

// ---------- 描述 ----------

// **强调三点**：完整列表、开始标 in_progress、完成立刻标 completed。
func TestWriteTodosDescription(t *testing.T) {
	desc := WriteTodosDescription

	checks := []string{
		"FULL list",                    // 每次传完整列表
		"in_progress",                  // 开始时标
		"IMMEDIATELY",                  // 完成立刻标（源文本是大写）
		"most common cause",            // 跳过是最常见原因
		"merged into the shared board", // 子代理合并
	}
	for _, check := range checks {
		if !strings.Contains(desc, check) {
			t.Errorf("说明应含 %q", check)
		}
	}
}

func TestTodoWriteResultDict(t *testing.T) {
	// 成功
	result := TodoWriteResult{
		Output: "渲染", Count: 2, Revision: 3,
		Summary: map[string]int{"pending": 1},
	}
	dict := result.Dict()
	if dict["count"] != 2 {
		t.Fatalf("count 不对：%v", dict)
	}

	// 失败时只输出 error
	failed := TodoWriteResult{Error: "出错了"}
	failedDict := failed.Dict()
	if failedDict["error"] != "出错了" {
		t.Fatalf("error 不对：%v", failedDict)
	}
	if _, exists := failedDict["todos"]; exists {
		t.Fatalf("失败时不该有 todos：%v", failedDict)
	}
}

// ---------- 嵌套作用域常量 ----------

func TestNestedScopeConstants(t *testing.T) {
	if ScopeContextKey != "run_code_capabilities" {
		t.Fatalf("作用域键不对：%q", ScopeContextKey)
	}
	if GrantContextKey != "run_code_grants" {
		t.Fatalf("授权键不对：%q", GrantContextKey)
	}

	// **31 个能力**
	if len(RunCodeCapabilities) != 31 {
		t.Fatalf("应有 31 个能力，实际 %d", len(RunCodeCapabilities))
	}

	// 白名单里不该有危险工具
	forbidden := []string{
		"delete_file", "web_fetch", "web_search", "subagent",
		"run_code", "execute_python", "persistent_shell",
		"ask_user", "tool_search", "forget", "job_kill",
	}
	for _, name := range forbidden {
		for _, allowed := range RunCodeCapabilities {
			if allowed == name {
				t.Errorf("%q 不该在 run_code 白名单里", name)
			}
		}
	}

	// 排除说明应提到这些
	if !strings.Contains(ExcludedFamiliesNote, "delete_file") {
		t.Fatalf("说明应提到 delete_file：%q", ExcludedFamiliesNote)
	}
	if !strings.Contains(ExcludedFamiliesNote, "web_fetch") {
		t.Fatalf("说明应提到 web_fetch：%q", ExcludedFamiliesNote)
	}
}

// ---------- 上下文名字集合 ----------

// **nil 与空集合意义不同**。
func TestContextNameSet(t *testing.T) {
	// nil → nil（不收窄）
	if got := ContextNameSet(nil); got != nil {
		t.Fatalf("nil 应返回 nil：%v", got)
	}

	// 字符串数组
	got := ContextNameSet([]string{"a", " b ", ""})
	if len(got) != 2 {
		t.Fatalf("应有 2 个：%v", got)
	}
	if _, exists := got["b"]; !exists {
		t.Fatalf("应去空白：%v", got)
	}

	// any 数组
	got = ContextNameSet([]any{"x", "y"})
	if len(got) != 2 {
		t.Fatalf("应有 2 个：%v", got)
	}

	// 空数组 → 空集合（收窄到没有），不是 nil
	got = ContextNameSet([]string{})
	if got == nil {
		t.Fatal("空数组应返回空集合而不是 nil")
	}
	if len(got) != 0 {
		t.Fatalf("应是空集合：%v", got)
	}

	// 不支持的类型 → nil
	for _, raw := range []any{42, "string", map[string]any{}} {
		if got := ContextNameSet(raw); got != nil {
			t.Errorf("%v 应返回 nil：%v", raw, got)
		}
	}
}

// ---------- 作用域计算 ----------

// **三重收窄**。
func TestScopedToolNames(t *testing.T) {
	// 只有白名单（available 为 nil）
	names := ScopedToolNames(nil, nil)
	if len(names) != 31 {
		t.Fatalf("应是 31 个：%d", len(names))
	}

	// 与 available 的交集
	available := []string{"read_file", "write_file", "not_in_whitelist"}
	names = ScopedToolNames(available, nil)
	if len(names) != 2 {
		t.Fatalf("应是 2 个：%v", names)
	}

	// 再加收窄
	narrowed := map[string]struct{}{"read_file": {}}
	names = ScopedToolNames(available, narrowed)
	if len(names) != 1 {
		t.Fatalf("应是 1 个：%v", names)
	}
	if names[0] != "read_file" {
		t.Fatalf("不对：%v", names)
	}

	// available 为空数组 → 交集为空
	names = ScopedToolNames([]string{}, nil)
	if len(names) != 0 {
		t.Fatalf("应是空：%v", names)
	}
}

// 收窄到没有。
func TestScopedToolNamesNarrowedToEmpty(t *testing.T) {
	names := ScopedToolNames(nil, map[string]struct{}{})

	if len(names) != 0 {
		t.Fatalf("应被收窄到空：%v", names)
	}
}

func TestScopedToolSet(t *testing.T) {
	set := ScopedToolSet([]string{"read_file"}, nil)

	if len(set) != 1 {
		t.Fatalf("应有 1 个：%v", set)
	}
	if _, exists := set["read_file"]; !exists {
		t.Fatal("应含 read_file")
	}
}

// ---------- 等级检查 ----------

// **分级失败要 fail-closed**。
func TestLevelDenialResolverFails(t *testing.T) {
	failing := func(name string, args map[string]any) (string, error) {
		return "", errors.New("策略表缺失")
	}

	denial := LevelDenial("some_tool", nil, nil, failing)

	if denial == "" {
		t.Fatal("分级失败应拒绝")
	}
	if !strings.Contains(denial, "fail-closed") {
		t.Fatalf("应说明 fail-closed：%q", denial)
	}
}

// 读/写等级不需要额外授权。
func TestLevelDenialSafeLevels(t *testing.T) {
	resolver := func(name string, args map[string]any) (string, error) {
		return LevelRead, nil
	}

	if denial := LevelDenial("read_file", nil, nil, resolver); denial != "" {
		t.Fatalf("读等级不该拒绝：%q", denial)
	}

	resolver = func(name string, args map[string]any) (string, error) {
		return LevelWrite, nil
	}
	if denial := LevelDenial("write_file", nil, nil, resolver); denial != "" {
		t.Fatalf("写等级不该拒绝：%q", denial)
	}
}

// **删除/外部等级需要逐个授权**。
func TestLevelDenialDangerousLevels(t *testing.T) {
	for _, level := range []string{LevelDelete, LevelExternal} {
		resolver := func(name string, args map[string]any) (string, error) {
			return level, nil
		}

		// 无授权
		denial := LevelDenial("dangerous_tool", nil, nil, resolver)
		if denial == "" {
			t.Errorf("%s 等级应拒绝", level)
		}
		if !strings.Contains(denial, "per-tool authorization") {
			t.Errorf("应说明需要逐个授权：%q", denial)
		}
		if !strings.Contains(denial, "does not inherit") {
			t.Errorf("应说明不继承外层审批：%q", denial)
		}

		// 有授权
		grants := map[string]struct{}{"dangerous_tool": {}}
		if denial := LevelDenial("dangerous_tool", nil, grants, resolver); denial != "" {
			t.Errorf("%s 有授权时不该拒绝：%q", level, denial)
		}
	}
}

// nil resolver 用默认的 ToolLevel。
func TestLevelDenialDefaultResolver(t *testing.T) {
	// read_file 应是读等级
	if denial := LevelDenial("read_file", nil, nil, nil); denial != "" {
		t.Fatalf("read_file 不该拒绝：%q", denial)
	}

	// delete_file 应是删除等级
	denial := LevelDenial("delete_file", nil, nil, nil)
	if denial == "" {
		t.Fatal("delete_file 应拒绝")
	}
}

// ---------- 嵌套调用授权 ----------

// **两道门**。
func TestAuthorizeNestedCall(t *testing.T) {
	scope := map[string]struct{}{"read_file": {}, "write_file": {}}

	// 作用域内 + 安全等级 → 允许
	if denial := AuthorizeNestedCall("read_file", nil, scope, nil, nil); denial != "" {
		t.Fatalf("应允许：%q", denial)
	}

	// **作用域外 → 拒绝**
	denial := AuthorizeNestedCall("web_fetch", nil, scope, nil, nil)
	if denial == "" {
		t.Fatal("作用域外应拒绝")
	}
	if !strings.Contains(denial, "outside the run_code capability scope") {
		t.Fatalf("应说明作用域：%q", denial)
	}
	// 应给出可用数量
	if !strings.Contains(denial, "2 scoped capabilities") {
		t.Fatalf("应说明可用数量：%q", denial)
	}

	// 作用域内 + 危险等级无授权 → 拒绝
	dangerous := func(name string, args map[string]any) (string, error) {
		return LevelDelete, nil
	}
	denial = AuthorizeNestedCall("write_file", nil, scope, nil, dangerous)
	if denial == "" {
		t.Fatal("危险等级应拒绝")
	}

	// 有授权 → 允许
	grants := map[string]struct{}{"write_file": {}}
	if denial := AuthorizeNestedCall("write_file", nil, scope, grants, dangerous); denial != "" {
		t.Fatalf("有授权应允许：%q", denial)
	}
}

// nil 作用域用默认的完整白名单。
func TestAuthorizeNestedCallDefaultScope(t *testing.T) {
	// 白名单内的允许
	if denial := AuthorizeNestedCall("read_file", nil, nil, nil, nil); denial != "" {
		t.Fatalf("白名单内应允许：%q", denial)
	}

	// 白名单外的拒绝
	if denial := AuthorizeNestedCall("delete_file", nil, nil, nil, nil); denial == "" {
		t.Fatal("白名单外应拒绝")
	}
}

func TestDescribeScope(t *testing.T) {
	// 空
	if desc := DescribeScope(nil); !strings.Contains(desc, "empty") {
		t.Fatalf("应说明为空：%q", desc)
	}

	// 有内容
	scope := map[string]struct{}{"a": {}, "b": {}, "c": {}}
	desc := DescribeScope(scope)
	if !strings.Contains(desc, "3 capabilities") {
		t.Fatalf("应说明数量：%q", desc)
	}
}

// ---------- 端到端 ----------

// 待办写入的完整链路（含子代理合并）。
func TestTodoEndToEnd(t *testing.T) {
	board := &stubTodoBoard{
		writeResult: map[string]any{
			"todos": []map[string]any{
				{"id": "t1", "content": "主代理的项", "status": "completed"},
				{"id": "t2", "content": "子代理的项", "status": "in_progress"},
			},
			"revision": float64(2),
		},
	}

	// 子代理只发自己的项
	ctx := TodoWriteContext{
		SessionID:     "s1",
		TenantID:      "1",
		SubagentDepth: 1,
		SubagentRunID: "run-abc",
	}

	result := TodoWrite([]any{
		map[string]any{"content": "子代理的项", "status": "doing"},
	}, ctx, board)

	if result.Error != "" {
		t.Fatalf("不该有错误：%q", result.Error)
	}

	// 写入的项应有强制所有者
	if len(board.lastWritten) != 1 {
		t.Fatalf("应写入 1 项：%d", len(board.lastWritten))
	}
	if board.lastWritten[0]["owner"] != "run-abc" {
		t.Fatalf("所有者应被强制：%v", board.lastWritten[0]["owner"])
	}

	// 返回的是合并后的
	if result.Count != 2 {
		t.Fatalf("应用合并后的 2 项：%d", result.Count)
	}
}

// 嵌套调用的完整授权链路。
func TestNestedScopeEndToEnd(t *testing.T) {
	// 1. 计算作用域（只注册了 3 个工具）
	available := []string{"read_file", "write_file", "delete_file"}
	scope := ScopedToolSet(available, nil)

	// delete_file 不在白名单里
	if len(scope) != 2 {
		t.Fatalf("应是 2 个：%v", scope)
	}

	// 2. 读操作放行
	if denial := AuthorizeNestedCall("read_file", nil, scope, nil, nil); denial != "" {
		t.Fatalf("读应放行：%q", denial)
	}

	// 3. 删除操作根本不在作用域里
	denial := AuthorizeNestedCall("delete_file", nil, scope, nil, nil)
	if denial == "" {
		t.Fatal("删除应拒绝")
	}
	if !strings.Contains(denial, "outside") {
		t.Fatalf("应先被作用域拦住：%q", denial)
	}

	// 4. 即使 delete_file 在白名单里，也需要逐个授权
	//    （白名单里确实没有，这里用 write_file 模拟）
	dangerousWrite := func(name string, args map[string]any) (string, error) {
		return LevelExternal, nil
	}
	denial = AuthorizeNestedCall("write_file", nil, scope, nil, dangerousWrite)
	if denial == "" {
		t.Fatal("外部等级应拒绝")
	}
	if !strings.Contains(denial, "does not inherit") {
		t.Fatalf("应说明不继承审批：%q", denial)
	}

	// 5. 逐个授权后放行
	grants := map[string]struct{}{"write_file": {}}
	if denial := AuthorizeNestedCall("write_file", nil, scope, grants, dangerousWrite); denial != "" {
		t.Fatalf("授权后应放行：%q", denial)
	}
}
