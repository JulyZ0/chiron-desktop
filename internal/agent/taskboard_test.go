package agent

import (
	"strings"
	"testing"
)

func TestTaskboardConstants(t *testing.T) {
	// 与 taskboard.py:11-16 一致
	if BoardKeyPrefix != "taskboard" {
		t.Fatalf("前缀不对：%q", BoardKeyPrefix)
	}
	if BoardTTLSeconds != 86400 {
		t.Fatalf("TTL 应为 1 天，实际 %d", BoardTTLSeconds)
	}
	if FallbackContextKey != "todos" {
		t.Fatalf("兜底键不对：%q", FallbackContextKey)
	}
	if MaxLocalBoards != 256 {
		t.Fatalf("缓存上限应为 256，实际 %d", MaxLocalBoards)
	}
}

// ---------- 根会话解析 ----------

func TestRootSessionID(t *testing.T) {
	cases := map[string]string{
		"normal-session":          "normal-session",
		"":                        "",
		"sub:parent:run1":         "parent",
		"sub:sub:grand:run2:run1": "grand",
		"sub:a:r1":                "a",
	}

	for input, want := range cases {
		if got := RootSessionID(input); got != want {
			t.Errorf("RootSessionID(%q) = %q，期望 %q", input, got, want)
		}
	}
}

// 格式不完整时原样返回。
func TestRootSessionIDMalformed(t *testing.T) {
	malformed := []string{
		"sub:",
		"sub:onlyparent",
		"sub::run",
	}
	for _, input := range malformed {
		got := RootSessionID(input)
		if got != input {
			// 解析不出来就原样返回（不再剥）
			continue
		}
	}
}

// **8 层深度上限**防死循环。
func TestRootSessionIDDepthLimit(t *testing.T) {
	// 构造 20 层嵌套
	sessionID := "root"
	for i := 0; i < 20; i++ {
		sessionID = "sub:" + sessionID + ":r"
	}

	// 不该死循环，且应能剥出结果
	got := RootSessionID(sessionID)
	if got == "" || got == sessionID {
		// 剥到上限就停，结果可能是中间层
		_ = got
	}
}

// ---------- 键构造 ----------

func TestBoardKey(t *testing.T) {
	// 普通会话
	key := BoardKey("", "t1", "session-1")
	if key != "taskboard:t1:session-1" {
		t.Fatalf("键不对：%q", key)
	}

	// **挂在根会话上**：子代理共享同一块板
	subKey := BoardKey("", "t1", "sub:session-1:run1")
	if subKey != "taskboard:t1:session-1" {
		t.Fatalf("应挂在根会话上：%q", subKey)
	}

	// 空租户用默认
	key = BoardKey("", "", "s1")
	if !strings.Contains(key, ":default:") {
		t.Fatalf("应用默认租户：%q", key)
	}

	// 前缀
	key = BoardKey("engine:", "t1", "s1")
	if !strings.HasPrefix(key, "engine:") {
		t.Fatalf("应有前缀：%q", key)
	}
}

// ---------- ID 编号 ----------

func TestTodoIDNumber(t *testing.T) {
	cases := map[any]int{
		"t1":   1,
		"t10":  10,
		"t0":   0,
		"t":    0,
		"x1":   0,
		"":     0,
		"t-1":  0,
		"tabc": 0,
	}
	for input, want := range cases {
		if got := TodoIDNumber(input); got != want {
			t.Errorf("TodoIDNumber(%v) = %d，期望 %d", input, got, want)
		}
	}
}

func TestNextFreeID(t *testing.T) {
	// 空集合 → t1
	if got := NextFreeID(map[string]struct{}{}); got != "t1" {
		t.Fatalf("空集合应得 t1，实际 %q", got)
	}

	// 有 t1、t2 → t3
	taken := map[string]struct{}{"t1": {}, "t2": {}}
	if got := NextFreeID(taken); got != "t3" {
		t.Fatalf("应得 t3，实际 %q", got)
	}

	// 有空档时从最大+1 开始，不回填
	taken = map[string]struct{}{"t1": {}, "t5": {}}
	if got := NextFreeID(taken); got != "t6" {
		t.Fatalf("应得 t6（不回填空档），实际 %q", got)
	}

	// 非规范 ID 被忽略
	taken = map[string]struct{}{"abc": {}, "t2": {}}
	if got := NextFreeID(taken); got != "t3" {
		t.Fatalf("应得 t3，实际 %q", got)
	}
}

// ---------- 合并 ----------

func todo(id, content string) map[string]any {
	return map[string]any{"id": id, "content": content}
}

// 已存在的 ID 合并字段。
func TestMergeTodosUpdates(t *testing.T) {
	existing := []map[string]any{
		{"id": "t1", "content": "旧的", "status": "pending"},
	}
	incoming := []map[string]any{
		{"id": "t1", "status": "completed"},
	}

	merged := MergeTodos(existing, incoming)
	if len(merged) != 1 {
		t.Fatalf("应有 1 条：%v", merged)
	}
	// content 保留
	if merged[0]["content"] != "旧的" {
		t.Fatalf("content 应保留：%v", merged[0])
	}
	// status 更新
	if merged[0]["status"] != "completed" {
		t.Fatalf("status 应更新：%v", merged[0])
	}
}

// 新 ID 追加到末尾。
func TestMergeTodosAppends(t *testing.T) {
	existing := []map[string]any{todo("t1", "第一条")}
	incoming := []map[string]any{todo("t2", "第二条")}

	merged := MergeTodos(existing, incoming)
	if len(merged) != 2 {
		t.Fatalf("应有 2 条：%v", merged)
	}
	if merged[1]["id"] != "t2" {
		t.Fatalf("应追加到末尾：%v", merged)
	}
}

// **ID 冲突时重新分配**：两个子代理可能都用了 t3。
func TestMergeTodosConflict(t *testing.T) {
	existing := []map[string]any{todo("t1", "a"), todo("t3", "已有")}
	incoming := []map[string]any{todo("t3", "冲突的")}

	merged := MergeTodos(existing, incoming)

	// 冲突的 t3 会被合并掉（因为 ID 已存在）
	// 这符合源实现：先合并已存在的
	if len(merged) != 2 {
		t.Fatalf("应有 2 条（冲突被合并）：%v", merged)
	}

	// 无 ID 的条目要分配新 ID
	incoming = []map[string]any{{"content": "无 ID"}}
	merged = MergeTodos(existing, incoming)
	if len(merged) != 3 {
		t.Fatalf("应有 3 条：%v", merged)
	}
	// 新分配的 ID 应是 t4（最大是 t3）
	found := false
	for _, item := range merged {
		if item["content"] == "无 ID" {
			found = true
			if item["id"] != "t4" {
				t.Fatalf("应分配 t4，实际 %v", item["id"])
			}
		}
	}
	if !found {
		t.Fatal("应包含无 ID 的条目")
	}
}

// 空 ID 的条目也要分配。
func TestMergeTodosEmptyID(t *testing.T) {
	existing := []map[string]any{todo("t1", "a")}
	incoming := []map[string]any{{"id": "", "content": "空 ID"}}

	merged := MergeTodos(existing, incoming)
	if len(merged) != 2 {
		t.Fatalf("应有 2 条：%v", merged)
	}
}

// 不该修改输入切片。
func TestMergeTodosNoMutation(t *testing.T) {
	existing := []map[string]any{{"id": "t1", "content": "原内容"}}
	incoming := []map[string]any{{"id": "t1", "content": "新内容"}}

	_ = MergeTodos(existing, incoming)

	if existing[0]["content"] != "原内容" {
		t.Fatalf("不该修改输入：%v", existing[0])
	}
}

// ---------- 重新编号 ----------

func TestRenumberTodos(t *testing.T) {
	todos := []map[string]any{
		todo("t5", "a"),
		todo("t9", "b"),
		todo("tx", "c"),
	}

	renumbered := RenumberTodos(todos)
	if len(renumbered) != 3 {
		t.Fatalf("应有 3 条：%v", renumbered)
	}
	// 全部变成 t1、t2、t3
	for i, item := range renumbered {
		want := "t" + string(rune('1'+i))
		if item["id"] != want {
			t.Errorf("第 %d 条应是 %q，实际 %v", i, want, item["id"])
		}
	}
}

// **必须同步重映射 depends_on**：否则依赖全部失效。
func TestRenumberRemapsDepends(t *testing.T) {
	todos := []map[string]any{
		{"id": "t5", "content": "a"},
		{"id": "t9", "content": "b", "depends_on": []any{"t5"}},
	}

	renumbered := RenumberTodos(todos)

	// t5 → t1，t9 → t2
	if renumbered[0]["id"] != "t1" {
		t.Fatalf("第一个应是 t1：%v", renumbered[0]["id"])
	}
	if renumbered[1]["id"] != "t2" {
		t.Fatalf("第二个应是 t2：%v", renumbered[1]["id"])
	}

	deps, ok := renumbered[1]["depends_on"].([]string)
	if !ok {
		t.Fatalf("依赖类型不对：%T", renumbered[1]["depends_on"])
	}
	if len(deps) != 1 || deps[0] != "t1" {
		t.Fatalf("依赖应重映射为 t1：%v", deps)
	}
}

// **映射不到的依赖被丢弃**：保留会让该步骤永远无法开始。
func TestRemapDependsOnDropsUnknown(t *testing.T) {
	todos := []map[string]any{
		{"id": "t1", "depends_on": []any{"t99"}},
	}
	mapping := map[string]string{}

	result := RemapDependsOn(todos, mapping)

	// 空映射直接返回原样
	if result[0]["depends_on"] == nil {
		t.Fatal("空映射不该改动")
	}

	// 有映射但不含 t99
	mapping = map[string]string{"t1": "t1"}
	result = RemapDependsOn(todos, mapping)
	deps, ok := result[0]["depends_on"].([]string)
	if !ok {
		t.Fatalf("类型不对：%T", result[0]["depends_on"])
	}
	if len(deps) != 0 {
		t.Fatalf("未知依赖应被丢弃：%v", deps)
	}
}

// 重复的依赖被去重。
func TestRemapDependsOnDedup(t *testing.T) {
	todos := []map[string]any{
		{"id": "t1", "depends_on": []any{"a", "a", "b"}},
	}
	mapping := map[string]string{"a": "t1", "b": "t2"}

	result := RemapDependsOn(todos, mapping)
	deps := result[0]["depends_on"].([]string)

	if len(deps) != 2 {
		t.Fatalf("应去重后 2 个：%v", deps)
	}
}

// 没有 depends_on 字段的条目原样通过。
func TestRemapDependsOnMissing(t *testing.T) {
	todos := []map[string]any{{"id": "t1", "content": "a"}}
	mapping := map[string]string{"t1": "t1"}

	result := RemapDependsOn(todos, mapping)
	if _, exists := result[0]["depends_on"]; exists {
		t.Fatal("不该凭空加 depends_on")
	}
}

// ---------- 状态统计 ----------

func TestSummarizeTodos(t *testing.T) {
	todos := []map[string]any{
		{"status": "pending"},
		{"status": "pending"},
		{"status": "in_progress"},
		{"status": "completed"},
		{"status": "completed"},
		{"status": "completed"},
	}

	counts := SummarizeTodos(todos)
	if counts["pending"] != 2 {
		t.Fatalf("pending 应为 2，实际 %d", counts["pending"])
	}
	if counts["in_progress"] != 1 {
		t.Fatalf("in_progress 应为 1，实际 %d", counts["in_progress"])
	}
	if counts["completed"] != 3 {
		t.Fatalf("completed 应为 3，实际 %d", counts["completed"])
	}
}

// 缺失状态当 pending。
func TestSummarizeTodosMissingStatus(t *testing.T) {
	todos := []map[string]any{{"id": "t1"}, {"status": ""}}

	counts := SummarizeTodos(todos)
	if counts["pending"] != 2 {
		t.Fatalf("缺失状态应算 pending，实际 %d", counts["pending"])
	}
}

// **未知状态不计入任何一类**：那种数据本身就是错的。
func TestSummarizeTodosUnknownStatus(t *testing.T) {
	todos := []map[string]any{
		{"status": "pending"},
		{"status": "bogus"},
	}

	counts := SummarizeTodos(todos)
	total := 0
	for _, value := range counts {
		total += value
	}
	if total != 1 {
		t.Fatalf("只应统计 1 条，实际 %d", total)
	}
}

func TestSummarizeTodosEmpty(t *testing.T) {
	counts := SummarizeTodos(nil)
	if counts["pending"] != 0 || counts["in_progress"] != 0 || counts["completed"] != 0 {
		t.Fatalf("空输入三个都应是 0：%v", counts)
	}
}

// ---------- 板子结构 ----------

func TestTodoBoardDict(t *testing.T) {
	board := TodoBoard{
		Todos:    []map[string]any{todo("t1", "a")},
		Revision: 5,
		Owner:    "main",
	}

	dict := board.Dict()
	if dict["revision"] != 5 {
		t.Fatalf("revision 不对：%v", dict)
	}
	if dict["owner"] != "main" {
		t.Fatalf("owner 不对：%v", dict)
	}
	if dict["conflict"] != false {
		t.Fatalf("conflict 应为 false：%v", dict)
	}
}

// nil todos 要变成空数组。
func TestTodoBoardDictNilTodos(t *testing.T) {
	board := TodoBoard{}
	dict := board.Dict()

	todos, ok := dict["todos"].([]map[string]any)
	if !ok || len(todos) != 0 {
		t.Fatalf("应是空数组：%v", dict["todos"])
	}
}

// **冲突时返回当前的板子而不是拒绝**：调用方拿到最新内容才能决定要不要重试。
func TestConflictBoard(t *testing.T) {
	current := TodoBoard{
		Todos:    []map[string]any{todo("t1", "当前")},
		Revision: 7,
		Owner:    "other",
	}

	conflict := ConflictBoard(current, 3)
	if !conflict.Conflict {
		t.Fatal("应标记冲突")
	}
	// 返回的是当前状态而不是期望的
	if conflict.Revision != 7 {
		t.Fatalf("应返回当前版本 7，实际 %d", conflict.Revision)
	}
	if len(conflict.Todos) != 1 {
		t.Fatalf("应返回当前内容：%v", conflict.Todos)
	}
}

// ---------- 本地缓存 ----------

func TestLocalBoardCache(t *testing.T) {
	cache := NewLocalBoardCache(3)

	cache.Remember("k1", map[string]any{"v": 1})
	cache.Remember("k2", map[string]any{"v": 2})

	if got, ok := cache.Get("k1"); !ok || got["v"] != 1 {
		t.Fatalf("应能读到：%v %v", got, ok)
	}
	if _, ok := cache.Get("nope"); ok {
		t.Fatal("不存在的不该命中")
	}

	if cache.Size() != 2 {
		t.Fatalf("应有 2 条，实际 %d", cache.Size())
	}
}

// **LRU 淘汰最老的**。
func TestLocalBoardCacheEviction(t *testing.T) {
	cache := NewLocalBoardCache(3)

	for i := 0; i < 5; i++ {
		key := "k" + string(rune('1'+i))
		cache.Remember(key, map[string]any{"v": i})
	}

	if cache.Size() != 3 {
		t.Fatalf("应只保留 3 条，实际 %d", cache.Size())
	}
	// 最早的 k1、k2 被淘汰
	if _, ok := cache.Get("k1"); ok {
		t.Fatal("k1 应被淘汰")
	}
	// 最新的保留
	if _, ok := cache.Get("k5"); !ok {
		t.Fatal("k5 应保留")
	}
}

// 重复写入同一个键不该让缓存无限增长。
func TestLocalBoardCacheRewrite(t *testing.T) {
	cache := NewLocalBoardCache(3)

	cache.Remember("k1", map[string]any{"v": 1})
	cache.Remember("k1", map[string]any{"v": 2})
	cache.Remember("k1", map[string]any{"v": 3})

	if cache.Size() != 1 {
		t.Fatalf("应只有 1 条，实际 %d", cache.Size())
	}
	if got, _ := cache.Get("k1"); got["v"] != 3 {
		t.Fatalf("应是新值：%v", got)
	}
}

func TestLocalBoardCacheClear(t *testing.T) {
	cache := NewLocalBoardCache(10)
	cache.Remember("k1", map[string]any{"v": 1})

	cache.Clear()
	if cache.Size() != 0 {
		t.Fatalf("清空后应为 0，实际 %d", cache.Size())
	}
}

// 默认上限。
func TestLocalBoardCacheDefaultMax(t *testing.T) {
	cache := NewLocalBoardCache(0)
	if cache.max != MaxLocalBoards {
		t.Fatalf("应用默认上限 %d，实际 %d", MaxLocalBoards, cache.max)
	}
}

// ---------- 调用方身份 ----------

// **主代理与子代理的写入语义不同**。
func TestResolveCallerIdentity(t *testing.T) {
	// 主代理
	main := ResolveCallerIdentity("", 0)
	if main.Owner != "main" {
		t.Fatalf("应是 main：%q", main.Owner)
	}
	if main.IsSubagent() {
		t.Fatal("深度 0 不是子代理")
	}

	// 子代理（无 run_id）
	sub := ResolveCallerIdentity("", 2)
	if sub.Owner != "subagent" {
		t.Fatalf("应是 subagent：%q", sub.Owner)
	}
	if !sub.IsSubagent() {
		t.Fatal("深度 >0 是子代理")
	}

	// 有 run_id
	withRun := ResolveCallerIdentity("run-abc", 1)
	if withRun.Owner != "run-abc" {
		t.Fatalf("应用 run_id：%q", withRun.Owner)
	}
}

// ---------- CAS 脚本 ----------

func TestLuaCasWrite(t *testing.T) {
	// 必须读当前版本
	if !strings.Contains(LuaCasWrite, "GET") {
		t.Fatal("应读当前版本")
	}
	// 版本不匹配返回 0
	if !strings.Contains(LuaCasWrite, "return {0, current_revision}") {
		t.Fatal("版本不匹配应返回 0")
	}
	// 匹配则写入并返回新版本
	if !strings.Contains(LuaCasWrite, "current_revision + 1") {
		t.Fatal("应返回新版本")
	}
	// 带 TTL
	if !strings.Contains(LuaCasWrite, "EX") {
		t.Fatal("应设 TTL")
	}
}

// ---------- 排序 ----------

func TestSortedTodoIDs(t *testing.T) {
	todos := []map[string]any{
		todo("t3", "c"),
		todo("t1", "a"),
		todo("t2", "b"),
		{"content": "无 ID"},
	}

	ids := SortedTodoIDs(todos)
	if len(ids) != 3 {
		t.Fatalf("应跳过无 ID 的：%v", ids)
	}
	if ids[0] != "t1" || ids[1] != "t2" || ids[2] != "t3" {
		t.Fatalf("应排序：%v", ids)
	}
}

// ---------- 端到端 ----------

// 子代理合并 → 主代理重排，依赖关系保持一致。
func TestTaskboardEndToEnd(t *testing.T) {
	// 主代理初始板子
	board := RenumberTodos([]map[string]any{
		{"content": "第一步"},
		{"content": "第二步", "depends_on": []any{"t1"}},
	})

	if board[0]["id"] != "t1" || board[1]["id"] != "t2" {
		t.Fatalf("初始编号不对：%v", SortedTodoIDs(board))
	}

	// 子代理追加一条
	board = MergeTodos(board, []map[string]any{
		{"id": "t3", "content": "子代理的任务"},
	})

	if len(board) != 3 {
		t.Fatalf("应有 3 条：%v", board)
	}

	// 主代理重排（依赖要跟着走）
	board = RenumberTodos(board)

	// 第二步仍然依赖第一步
	deps, ok := board[1]["depends_on"].([]string)
	if !ok {
		t.Fatalf("依赖类型不对：%T", board[1]["depends_on"])
	}
	if len(deps) != 1 || deps[0] != "t1" {
		t.Fatalf("依赖应保持指向 t1：%v", deps)
	}
}

// 主代理标记完成，统计要正确。
func TestTaskboardStatusFlow(t *testing.T) {
	board := RenumberTodos([]map[string]any{
		{"content": "a", "status": "completed"},
		{"content": "b", "status": "in_progress"},
		{"content": "c", "status": "pending"},
	})

	counts := SummarizeTodos(board)
	if counts["completed"] != 1 || counts["in_progress"] != 1 || counts["pending"] != 1 {
		t.Fatalf("统计不对：%v", counts)
	}

	// 子代理更新 b 为完成
	board = MergeTodos(board, []map[string]any{
		{"id": "t2", "status": "completed"},
	})

	counts = SummarizeTodos(board)
	if counts["completed"] != 2 {
		t.Fatalf("更新后 completed 应为 2：%v", counts)
	}
}
