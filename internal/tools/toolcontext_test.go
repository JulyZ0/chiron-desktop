package tools

import (
	"context"
	"strings"
	"sync"
	"testing"
)

func TestToolContextKeys(t *testing.T) {
	// 与 context.py 里的字符串一致
	cases := map[string]string{
		CtxKeySessionID:      "session_id",
		CtxKeyUserID:         "user_id",
		CtxKeyTenantID:       "tenant_id",
		CtxKeyProject:        "project",
		CtxKeyProjectLocator: "project_locator",
		CtxKeyPluginNames:    "plugin_names",
		CtxKeyGateway:        "gateway",
		CtxKeyActivatedTools: "activated_tools",
		CtxKeyToolCallID:     "tool_call_id",
		CtxKeyToolSpanID:     "tool_span_id",
	}

	for constant, want := range cases {
		if constant != want {
			t.Errorf("键名不对：%q vs %q", constant, want)
		}
	}

	// 租户 ID 上限是 SMALLINT
	if TenantIDMax != 32767 {
		t.Fatalf("上限应为 32767，实际 %d", TenantIDMax)
	}
}

// ---------- 基本读写 ----------

func TestToolContextSetGet(t *testing.T) {
	c := NewToolContext()

	c.Set(map[string]any{CtxKeySessionID: "s1"})

	if got := c.Get(CtxKeySessionID, ""); got != "s1" {
		t.Fatalf("取不到：%v", got)
	}

	// 默认值
	if got := c.Get("missing", "default"); got != "default" {
		t.Fatalf("应用默认值：%v", got)
	}
}

// **合并而不是替换**。
func TestToolContextSetMerges(t *testing.T) {
	c := NewToolContext()

	c.Set(map[string]any{CtxKeySessionID: "s1"})
	c.Set(map[string]any{CtxKeyUserID: "u1"})

	// 两个都在
	if c.SessionID() != "s1" {
		t.Fatalf("会话丢失：%q", c.SessionID())
	}
	if c.UserID() != "u1" {
		t.Fatalf("用户丢失：%q", c.UserID())
	}
}

// 覆盖同键。
func TestToolContextSetOverwrites(t *testing.T) {
	c := NewToolContext()

	c.Set(map[string]any{CtxKeySessionID: "s1"})
	c.Set(map[string]any{CtxKeySessionID: "s2"})

	if c.SessionID() != "s2" {
		t.Fatalf("应覆盖：%q", c.SessionID())
	}
}

// nil 上下文不 panic。
func TestToolContextNil(t *testing.T) {
	var c *ToolContext

	c.Set(map[string]any{"a": 1})
	if got := c.Get("a", "default"); got != "default" {
		t.Fatalf("nil 应返回默认值：%v", got)
	}
	if c.SessionID() != "" {
		t.Fatal("nil 应返回空")
	}
	if len(c.All()) != 0 {
		t.Fatal("nil 应返回空 map")
	}
}

// **All 返回副本**。
func TestToolContextAllIsCopy(t *testing.T) {
	c := NewToolContext()
	c.Set(map[string]any{CtxKeySessionID: "s1"})

	snapshot := c.All()
	snapshot[CtxKeySessionID] = "modified"

	if c.SessionID() != "s1" {
		t.Fatalf("修改副本不该影响原值：%q", c.SessionID())
	}
}

// **Restore 替换而不是合并**。
func TestToolContextRestore(t *testing.T) {
	c := NewToolContext()
	c.Set(map[string]any{CtxKeySessionID: "s1", CtxKeyUserID: "u1"})

	c.Restore(map[string]any{CtxKeySessionID: "s2"})

	if c.SessionID() != "s2" {
		t.Fatalf("会话应更新：%q", c.SessionID())
	}
	// **用户键应被删除**
	if c.UserID() != "" {
		t.Fatalf("未在快照里的键应消失：%q", c.UserID())
	}
}

// ---------- 租户 ID ----------

// **两段校验：转不了 → 0；越界 → 0**。
func TestToTenantInt(t *testing.T) {
	cases := []struct {
		value any
		want  int
	}{
		{42, 42},
		{int64(7), 7},
		{float64(9), 9},
		{"5", 5},
		{"abc", 0}, // 转不了
		{true, 0},  // bool 不算数字
		{nil, 0},
		{-1, 0},        // 负数越界
		{32767, 32767}, // 恰好上限
		{32768, 0},     // 超上限
		{1000000, 0},   // 远超
		{"50000", 0},   // 字符串超限
	}

	for _, c := range cases {
		if got := ToTenantInt(c.value); got != c.want {
			t.Errorf("ToTenantInt(%v) = %d，期望 %d", c.value, got, c.want)
		}
	}
}

// **0 时返回空串**：空串在 URL 与日志里比 "0" 更清楚。
func TestTenantID(t *testing.T) {
	c := NewToolContext()

	// 无租户
	if got := c.TenantID(); got != "" {
		t.Fatalf("无租户应返回空串：%q", got)
	}

	// 有租户
	c.Set(map[string]any{CtxKeyTenantID: 42})
	if got := c.TenantID(); got != "42" {
		t.Fatalf("应返回数字串：%q", got)
	}

	// 非法租户 → 空串
	c.Set(map[string]any{CtxKeyTenantID: 99999})
	if got := c.TenantID(); got != "" {
		t.Fatalf("非法应返回空串：%q", got)
	}
}

// ---------- 项目定位 ----------

// **只保留非空字符串值**。
func TestProjectLocator(t *testing.T) {
	c := NewToolContext()
	c.Set(map[string]any{
		CtxKeyProjectLocator: map[string]any{
			"repo":  "a/b",
			"empty": "",
			"num":   42,
			"valid": "x",
		},
	})

	locator := c.ProjectLocator()

	if len(locator) != 2 {
		t.Fatalf("应只剩 2 个：%v", locator)
	}
	if locator["repo"] != "a/b" {
		t.Fatalf("值不对：%v", locator)
	}
	if _, exists := locator["empty"]; exists {
		t.Fatal("空值不该保留")
	}
	if _, exists := locator["num"]; exists {
		t.Fatal("非字符串不该保留")
	}

	// 非 map 输入
	c.Set(map[string]any{CtxKeyProjectLocator: "not a map"})
	if len(c.ProjectLocator()) != 0 {
		t.Fatal("非 map 应返回空")
	}
}

// ---------- 插件名 ----------

func TestPluginNames(t *testing.T) {
	c := NewToolContext()

	// 字符串数组
	c.Set(map[string]any{CtxKeyPluginNames: []string{"a", " b ", ""}})
	names := c.PluginNames()
	if len(names) != 2 {
		t.Fatalf("应剩 2 个：%v", names)
	}
	if names[1] != "b" {
		t.Fatalf("应去空白：%q", names[1])
	}

	// any 数组
	c.Set(map[string]any{CtxKeyPluginNames: []any{"x", "y"}})
	names = c.PluginNames()
	if len(names) != 2 {
		t.Fatalf("应有 2 个：%v", names)
	}

	// 缺失
	c = NewToolContext()
	if names := c.PluginNames(); names != nil {
		t.Fatalf("缺失应返回 nil：%v", names)
	}

	// 不支持的类型
	c.Set(map[string]any{CtxKeyPluginNames: 42})
	if names := c.PluginNames(); names != nil {
		t.Fatalf("不支持类型应返回 nil：%v", names)
	}
}

// ---------- 已激活工具 ----------

func TestActivateTools(t *testing.T) {
	c := NewToolContext()

	activated := c.ActivateTools([]string{"read_file", "write_file"})
	if len(activated) != 2 {
		t.Fatalf("应激活 2 个：%v", activated)
	}

	// 再次激活只增不减
	activated = c.ActivateTools([]string{"grep_files", "read_file"})
	if len(activated) != 3 {
		t.Fatalf("应累计 3 个：%v", activated)
	}

	// 空名被忽略
	activated = c.ActivateTools([]string{"", "  "})
	if len(activated) != 3 {
		t.Fatalf("空名不该增加：%v", activated)
	}
}

func TestIsToolActivated(t *testing.T) {
	c := NewToolContext()
	c.ActivateTools([]string{"read_file"})

	if !c.IsToolActivated("read_file") {
		t.Fatal("应已激活")
	}
	if c.IsToolActivated("write_file") {
		t.Fatal("不该激活")
	}
}

// 空上下文的激活集合为空。
func TestActivatedToolsEmpty(t *testing.T) {
	c := NewToolContext()

	if names := c.ActivatedToolNames(); len(names) != 0 {
		t.Fatalf("应是空：%v", names)
	}
	// ActivatedTools 应懒创建
	tools := c.ActivatedTools()
	if tools == nil {
		t.Fatal("不该是 nil")
	}
}

// ---------- context.Context 桥接 ----------

func TestWithToolContext(t *testing.T) {
	c := NewToolContext()
	c.Set(map[string]any{CtxKeySessionID: "s1"})

	ctx := WithToolContext(context.Background(), c)
	retrieved := FromContext(ctx)

	if retrieved.SessionID() != "s1" {
		t.Fatalf("应取到：%q", retrieved.SessionID())
	}

	// **是同一个指针**：修改要能生效
	retrieved.Set(map[string]any{CtxKeyUserID: "u1"})
	if c.UserID() != "u1" {
		t.Fatal("应是同一个上下文")
	}
}

// 没有时返回空上下文（不是 nil）。
func TestFromContextMissing(t *testing.T) {
	c := FromContext(context.Background())

	if c == nil {
		t.Fatal("不该是 nil")
	}
	if c.SessionID() != "" {
		t.Fatal("应是空的")
	}

	// nil ctx 也安全
	if FromContext(nil) == nil { //nolint:staticcheck // 验证 nil ctx 安全
		t.Fatal("nil ctx 也不该返回 nil")
	}
}

// **私有键类型**：不会被其他包的同名键覆盖。
func TestToolContextKeyIsolation(t *testing.T) {
	c := NewToolContext()
	c.Set(map[string]any{CtxKeySessionID: "mine"})

	// 用字符串键塞一个值
	ctx := context.WithValue(context.Background(), "tool_context", "not mine") //nolint:staticcheck // 故意用字符串键验证隔离
	ctx = WithToolContext(ctx, c)

	// 应取到自己的
	if FromContext(ctx).SessionID() != "mine" {
		t.Fatal("不该被字符串键覆盖")
	}
}

// ---------- 调用作用域 ----------

// 正常设置与恢复。
func TestToolCallScope(t *testing.T) {
	c := NewToolContext()
	c.Set(map[string]any{CtxKeySessionID: "s1"})

	restore := c.ToolCallScope("call-1", "span-1")

	if c.ToolCallID() != "call-1" {
		t.Fatalf("应设置调用 ID：%q", c.ToolCallID())
	}
	if c.ToolSpanID() != "span-1" {
		t.Fatalf("应设置 span：%q", c.ToolSpanID())
	}

	restore()

	// **恢复后应删除**（之前不存在）
	if c.ToolCallID() != "" {
		t.Fatalf("应恢复为空：%q", c.ToolCallID())
	}
	if c.ToolSpanID() != "" {
		t.Fatalf("应恢复为空：%q", c.ToolSpanID())
	}
	// 会话不受影响
	if c.SessionID() != "s1" {
		t.Fatalf("其他键不该受影响：%q", c.SessionID())
	}
}

// **之前存在的值要被恢复，不是删除**。
//
// 这里的关键是用 present 布尔区分「之前不存在」与「之前是空串」。
// 用空串代替会污染下游的存在性判断。
func TestToolCallScopeRestoresPrevious(t *testing.T) {
	c := NewToolContext()
	c.Set(map[string]any{CtxKeyToolCallID: "outer-call"})

	restore := c.ToolCallScope("inner-call", "")
	if c.ToolCallID() != "inner-call" {
		t.Fatalf("应设置内层：%q", c.ToolCallID())
	}

	restore()

	// **恢复到外层的值**
	if c.ToolCallID() != "outer-call" {
		t.Fatalf("应恢复到外层：%q", c.ToolCallID())
	}
}

// 空调用 ID 不覆盖已有值。
func TestToolCallScopeEmptyDoesNotOverwrite(t *testing.T) {
	c := NewToolContext()
	c.Set(map[string]any{CtxKeyToolCallID: "existing"})

	restore := c.ToolCallScope("", "")
	defer restore()

	if c.ToolCallID() != "existing" {
		t.Fatalf("空值不该覆盖：%q", c.ToolCallID())
	}
}

// 嵌套作用域。
func TestToolCallScopeNested(t *testing.T) {
	c := NewToolContext()

	restore1 := c.ToolCallScope("call-1", "")
	if c.ToolCallID() != "call-1" {
		t.Fatalf("第一层不对：%q", c.ToolCallID())
	}

	restore2 := c.ToolCallScope("call-2", "")
	if c.ToolCallID() != "call-2" {
		t.Fatalf("第二层不对：%q", c.ToolCallID())
	}

	restore2()
	if c.ToolCallID() != "call-1" {
		t.Fatalf("应回到第一层：%q", c.ToolCallID())
	}

	restore1()
	if c.ToolCallID() != "" {
		t.Fatalf("应回到空：%q", c.ToolCallID())
	}
}

// nil 上下文的 scope 不 panic。
func TestToolCallScopeNil(t *testing.T) {
	var c *ToolContext

	restore := c.ToolCallScope("call", "span")
	restore()
	// 不 panic 即通过
}

// ---------- 并发安全 ----------

// **可并发读写**：激活工具会在运行中被修改。
func TestToolContextConcurrency(t *testing.T) {
	c := NewToolContext()
	c.Set(map[string]any{CtxKeySessionID: "s1"})

	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			c.ActivateTools([]string{string(rune('a' + n%5))})
			_ = c.ActivatedToolNames()
			_ = c.SessionID()
			_ = c.All()
		}(i)
	}
	wg.Wait()

	// 最多 5 个不同的名字
	if count := len(c.ActivatedToolNames()); count != 5 {
		t.Fatalf("应有 5 个：%d", count)
	}
}

// ---------- 描述 ----------

func TestDescribeToolContext(t *testing.T) {
	// 空
	if desc := DescribeToolContext(nil); !strings.Contains(desc, "empty") {
		t.Fatalf("nil 应说明为空：%q", desc)
	}
	if desc := DescribeToolContext(NewToolContext()); !strings.Contains(desc, "empty") {
		t.Fatalf("空上下文应说明为空：%q", desc)
	}

	// 有内容
	c := NewToolContext()
	c.Set(map[string]any{
		CtxKeySessionID: "s1",
		CtxKeyTenantID:  42,
	})
	c.ActivateTools([]string{"a", "b"})

	desc := DescribeToolContext(c)
	if !strings.Contains(desc, "session=s1") {
		t.Fatalf("应含会话：%q", desc)
	}
	if !strings.Contains(desc, "tenant=42") {
		t.Fatalf("应含租户：%q", desc)
	}
	if !strings.Contains(desc, "activated=2") {
		t.Fatalf("应含激活数：%q", desc)
	}
}

// ---------- 端到端 ----------

// 完整链路：建立上下文 → 进作用域 → 激活工具 → 恢复。
func TestToolContextEndToEnd(t *testing.T) {
	// 1. 建立上下文
	c := NewToolContext()
	c.Set(map[string]any{
		CtxKeySessionID: "session-1",
		CtxKeyUserID:    "user-1",
		CtxKeyTenantID:  42,
		CtxKeyProject:   "my-project",
	})

	// 2. 放进 context.Context
	ctx := WithToolContext(context.Background(), c)

	// 3. 从下游取出
	downstream := FromContext(ctx)
	if downstream.TenantIDInt() != 42 {
		t.Fatalf("租户丢失：%d", downstream.TenantIDInt())
	}

	// 4. 进入工具调用作用域
	restore := downstream.ToolCallScope("call-1", "span-1")

	// 5. 激活工具
	downstream.ActivateTools([]string{"read_file", "grep_files"})
	if !downstream.IsToolActivated("read_file") {
		t.Fatal("应已激活")
	}

	// 6. 退出作用域
	restore()

	// 调用 ID 应被清理，但会话与激活集合保留
	if downstream.ToolCallID() != "" {
		t.Fatalf("调用 ID 应清理：%q", downstream.ToolCallID())
	}
	if downstream.SessionID() != "session-1" {
		t.Fatalf("会话应保留：%q", downstream.SessionID())
	}
	if len(downstream.ActivatedToolNames()) != 2 {
		t.Fatalf("激活集合应保留：%v", downstream.ActivatedToolNames())
	}
}

// 租户 ID 的边界在上下文里的表现。
func TestToolContextTenantBoundary(t *testing.T) {
	c := NewToolContext()

	// 合法
	for _, value := range []any{0, 1, 32767, "42", float64(100)} {
		c.Set(map[string]any{CtxKeyTenantID: value})
		got := c.TenantIDInt()
		if got < 0 || got > TenantIDMax {
			t.Errorf("%v 的归一结果越界：%d", value, got)
		}
	}

	// 非法一律 0
	for _, value := range []any{-1, 32768, 999999, "abc", true, nil} {
		c.Set(map[string]any{CtxKeyTenantID: value})
		if got := c.TenantIDInt(); got != 0 {
			t.Errorf("%v 应归一为 0，实际 %d", value, got)
		}
	}
}
