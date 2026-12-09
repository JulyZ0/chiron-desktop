package agent

import (
	"errors"
	"strings"
	"testing"
)

// ---------- 常量 ----------

func TestRemoteWaitConstants(t *testing.T) {
	if RemoteWaitPollIntervalSeconds != 1.5 {
		t.Fatalf("轮询间隔应为 1.5，实际 %v", RemoteWaitPollIntervalSeconds)
	}

	// 档案默认值
	if DefaultProfileMaxTurns != 5 {
		t.Fatalf("默认轮数应为 5，实际 %d", DefaultProfileMaxTurns)
	}
	if DefaultProfileTimeoutSeconds != 120 {
		t.Fatalf("默认超时应为 120，实际 %d", DefaultProfileTimeoutSeconds)
	}
	if DefaultProfileMaxDepth != 1 {
		t.Fatalf("默认深度应为 1，实际 %d", DefaultProfileMaxDepth)
	}
	if DefaultProfileOutputMaxChars != 2000 {
		t.Fatalf("输出上限应为 2000，实际 %d", DefaultProfileOutputMaxChars)
	}
	if DefaultProfileSummaryMaxChars != 4000 {
		t.Fatalf("摘要上限应为 4000，实际 %d", DefaultProfileSummaryMaxChars)
	}
	if ProfileKind != "subagent" {
		t.Fatalf("类型不对：%q", ProfileKind)
	}
}

// ---------- 审批键 ----------

func TestApprovalScope(t *testing.T) {
	if got := ApprovalScope("  u1  "); got != "u1" {
		t.Fatalf("应去空白：%q", got)
	}
	if got := ApprovalScope(""); got != "" {
		t.Fatalf("空串应是空：%q", got)
	}
}

// **有用户时带用户段**：不同用户的审批不能互相看到。
func TestApprovalKey(t *testing.T) {
	// 有用户
	if got := ApprovalKey("call-1", "u1"); got != "approval:u1:call-1" {
		t.Fatalf("键不对：%q", got)
	}

	// 无用户
	if got := ApprovalKey("call-1", ""); got != "approval:call-1" {
		t.Fatalf("无用户时应省略用户段：%q", got)
	}

	// 空白用户视同无
	if got := ApprovalKey("call-1", "   "); got != "approval:call-1" {
		t.Fatalf("空白应视同无：%q", got)
	}
}

func TestApprovalWakeChannel(t *testing.T) {
	if got := ApprovalWakeChannel("call-1", "u1"); got != "approval:wake:u1:call-1" {
		t.Fatalf("频道不对：%q", got)
	}
	if got := ApprovalWakeChannel("call-1", ""); got != "approval:wake:call-1" {
		t.Fatalf("无用户时应省略：%q", got)
	}
}

// 审批键与唤醒频道不能相同。
func TestApprovalKeyDiffersFromChannel(t *testing.T) {
	key := ApprovalKey("call-1", "u1")
	channel := ApprovalWakeChannel("call-1", "u1")

	if key == channel {
		t.Fatal("键与频道不该相同")
	}
}

// ---------- 取出策略 ----------

// stubStore 是测试用的存储。
type stubStore struct {
	value        any
	getDelOK     bool
	getDelErr    error
	evalErr      error
	getErr       error
	deleteCalled bool
}

func (s *stubStore) SupportsGetDel() bool { return s.getDelOK }

func (s *stubStore) GetDel() (any, error) {
	return s.value, s.getDelErr
}

func (s *stubStore) EvalTake() (any, error) {
	return s.value, s.evalErr
}

func (s *stubStore) Get() (any, error) {
	return s.value, s.getErr
}

func (s *stubStore) Delete() error {
	s.deleteCalled = true
	return nil
}

// 第一级：原生 GETDEL。
func TestTakeKeyOnceGetDel(t *testing.T) {
	store := &stubStore{value: "decision", getDelOK: true}

	value, strategy := TakeKeyOnce(store)
	if value != "decision" {
		t.Fatalf("值不对：%v", value)
	}
	if strategy != TakeStrategyGetDel {
		t.Fatalf("应用 GETDEL，实际 %q", strategy)
	}
}

// GETDEL 失败要降级。
func TestTakeKeyOnceGetDelFails(t *testing.T) {
	store := &stubStore{
		value:     "decision",
		getDelOK:  true,
		getDelErr: errors.New("老服务端不支持"),
	}

	value, strategy := TakeKeyOnce(store)
	if value != "decision" {
		t.Fatalf("应降级成功：%v", value)
	}
	if strategy != TakeStrategyLua {
		t.Fatalf("应降级到 Lua，实际 %q", strategy)
	}
}

// 第二级：Lua。
func TestTakeKeyOnceLua(t *testing.T) {
	store := &stubStore{value: "decision", getDelOK: false}

	_, strategy := TakeKeyOnce(store)
	if strategy != TakeStrategyLua {
		t.Fatalf("应用 Lua，实际 %q", strategy)
	}
}

// **第三级：GET+DEL，不保证单次消费**。
func TestTakeKeyOnceDegraded(t *testing.T) {
	store := &stubStore{
		value:    "decision",
		getDelOK: false,
		evalErr:  errors.New("EVAL 不可用"),
	}

	value, strategy := TakeKeyOnce(store)

	if value != "decision" {
		t.Fatalf("应还能取到：%v", value)
	}
	if strategy != TakeStrategyDegraded {
		t.Fatalf("应是降级策略，实际 %q", strategy)
	}
	// 应真的删了
	if !store.deleteCalled {
		t.Fatal("降级路径也要删除")
	}
}

// nil store。
func TestTakeKeyOnceNilStore(t *testing.T) {
	value, strategy := TakeKeyOnce(nil)
	if value != nil {
		t.Fatalf("应返回 nil：%v", value)
	}
	if strategy != TakeStrategyDegraded {
		t.Fatalf("应是降级：%q", strategy)
	}
}

// 值的键不存在时不删。
func TestTakeKeyOnceNilValue(t *testing.T) {
	store := &stubStore{
		value:    nil,
		getDelOK: false,
		evalErr:  errors.New("不可用"),
	}

	_, strategy := TakeKeyOnce(store)
	if strategy != TakeStrategyDegraded {
		t.Fatalf("应是降级：%q", strategy)
	}
	// 值为 nil 时不该调 Delete
	if store.deleteCalled {
		t.Fatal("nil 值不该删除")
	}
}

// ---------- 所有权校验 ----------

// **不限定用户时任何决策都接受**。
func TestValidateDecisionOwnership(t *testing.T) {
	decision := ApprovalDecision{Decision: DecisionApprove, UserID: "u1"}

	// 匹配
	if !ValidateDecisionOwnership(decision, "u1") {
		t.Fatal("应匹配")
	}

	// 不匹配
	if ValidateDecisionOwnership(decision, "u2") {
		t.Fatal("不该匹配")
	}

	// 不限定用户
	if !ValidateDecisionOwnership(decision, "") {
		t.Fatal("不限定用户应接受任何决策")
	}
}

func TestMismatchMessage(t *testing.T) {
	message := MismatchMessage("call-1", "u1", "u2")

	if !strings.Contains(message, "mismatch") {
		t.Fatalf("应说明不匹配：%q", message)
	}
	if !strings.Contains(message, "call-1") {
		t.Fatalf("应含调用 ID：%q", message)
	}
	if !strings.Contains(message, "u1") || !strings.Contains(message, "u2") {
		t.Fatalf("应含两个用户：%q", message)
	}
	if !strings.Contains(message, "dropped") {
		t.Fatalf("应说明已丢弃：%q", message)
	}
}

// **解析失败不能被当成「用户拒绝了」**。
func TestParseRemoteDecision(t *testing.T) {
	// 成功
	decision, ok := ParseRemoteDecision(`{"decision":"approve"}`)
	if !ok {
		t.Fatal("应能解析")
	}
	if decision.Decision != DecisionApprove {
		t.Fatalf("决策不对：%q", decision.Decision)
	}

	// 失败时返回 false（而不是「拒绝」）
	for _, raw := range []any{nil, "", "bogus"} {
		if _, ok := ParseRemoteDecision(raw); ok {
			t.Errorf("%v 不该被接受", raw)
		}
	}
}

// ---------- 档案：字符串切片 ----------

func TestAsStringSlice(t *testing.T) {
	// 逗号分隔的字符串
	got := AsStringSlice("a, b , c")
	if len(got) != 3 {
		t.Fatalf("应有 3 个：%v", got)
	}
	if got[0] != "a" || got[1] != "b" || got[2] != "c" {
		t.Fatalf("内容不对：%v", got)
	}

	// 数组
	got = AsStringSlice([]any{"x", "y"})
	if len(got) != 2 {
		t.Fatalf("应有 2 个：%v", got)
	}

	// 字符串数组
	got = AsStringSlice([]string{"p", "q"})
	if len(got) != 2 {
		t.Fatalf("应有 2 个：%v", got)
	}

	// nil
	if got := AsStringSlice(nil); got != nil {
		t.Fatalf("nil 应返回 nil：%v", got)
	}

	// 空字符串
	if got := AsStringSlice(""); got != nil {
		t.Fatalf("空串应返回 nil：%v", got)
	}

	// 全是空白
	if got := AsStringSlice(" , , "); got != nil {
		t.Fatalf("全空白应返回 nil：%v", got)
	}

	// 其他类型
	if got := AsStringSlice(42); got != nil {
		t.Fatalf("数字应返回 nil：%v", got)
	}
}

// ---------- 档案：整数 ----------

// **有下限**：max_turns 为 0 会让子代理立刻结束。
func TestAsIntWithDefault(t *testing.T) {
	cases := []struct {
		value    any
		def      int
		min      int
		expected int
	}{
		{10, 5, 1, 10},
		{"20", 5, 1, 20},
		{0, 5, 1, 5},     // 低于下限 → 默认值
		{-1, 5, 1, 5},    // 负数 → 默认值
		{"abc", 5, 1, 5}, // 非法 → 默认值
		{nil, 5, 1, 5},
		{0, 1, 0, 0},    // 下限 0 时 0 是合法的
		{true, 5, 1, 5}, // bool 不算
	}

	for _, c := range cases {
		if got := AsIntWithDefault(c.value, c.def, c.min); got != c.expected {
			t.Errorf("AsIntWithDefault(%v, %d, %d) = %d，期望 %d",
				c.value, c.def, c.min, got, c.expected)
		}
	}
}

// ---------- 档案：布尔 ----------

// 认四种真值与四种假值。
func TestAsBoolWithDefault(t *testing.T) {
	trues := []any{true, "true", "TRUE", "1", "yes", "on", " True "}
	for _, value := range trues {
		if got := AsBoolWithDefault(value, false); got != true {
			t.Errorf("%v 应转 true", value)
		}
	}

	falses := []any{false, "false", "FALSE", "0", "no", "off"}
	for _, value := range falses {
		if got := AsBoolWithDefault(value, true); got != false {
			t.Errorf("%v 应转 false", value)
		}
	}

	// 无法判断时用默认值
	unknown := []any{nil, "maybe", 42, []any{1}}
	for _, value := range unknown {
		if got := AsBoolWithDefault(value, true); got != true {
			t.Errorf("%v 应用默认值 true", value)
		}
		if got := AsBoolWithDefault(value, false); got != false {
			t.Errorf("%v 应用默认值 false", value)
		}
	}
}

// ---------- 档案：字典 ----------

func TestAsMapping(t *testing.T) {
	// 字典
	got := AsMapping(map[string]any{"a": 1})
	if got["a"] != 1 {
		t.Fatalf("应取到值：%v", got)
	}

	// JSON 字符串
	got = AsMapping(`{"b":2}`)
	if got["b"] != float64(2) {
		t.Fatalf("应解析 JSON：%v", got)
	}

	// 坏 JSON
	if got := AsMapping("not json"); len(got) != 0 {
		t.Fatalf("坏 JSON 应返回空：%v", got)
	}

	// 空字符串
	if got := AsMapping(""); len(got) != 0 {
		t.Fatalf("空串应返回空：%v", got)
	}

	// 其他类型
	if got := AsMapping(42); len(got) != 0 {
		t.Fatalf("数字应返回空：%v", got)
	}

	// nil
	if got := AsMapping(nil); len(got) != 0 {
		t.Fatalf("nil 应返回空：%v", got)
	}
}

// ---------- 档案解析 ----------

func TestParseProfileRow(t *testing.T) {
	row := map[string]any{
		"id":              "prof-1",
		"name":            "代码审查员",
		"description":     "审查代码质量",
		"system_prompt":   "你是审查员",
		"max_turns":       float64(10),
		"timeout_seconds": float64(300),
		"llm_config": map[string]any{
			"model":  "gpt-4o",
			"effort": "high",
		},
		"skills":  []any{"review", "lint"},
		"plugins": []any{"git"},
		"kb_id":   "kb-1",
	}

	spec := ParseProfileRow(row)

	if spec.ID != "prof-1" || spec.Name != "代码审查员" {
		t.Fatalf("基础字段不对：%+v", spec)
	}
	if spec.MaxTurns != 10 || spec.TimeoutSeconds != 300 {
		t.Fatalf("轮数或超时不对：%+v", spec)
	}
	if spec.Model != "gpt-4o" || spec.Effort != "high" {
		t.Fatalf("模型配置不对：%+v", spec)
	}
	if len(spec.Skills) != 2 {
		t.Fatalf("技能不对：%v", spec.Skills)
	}
}

// **`llm_config.subagent` 优先于顶层**。
func TestParseProfileRowSubagentOverrides(t *testing.T) {
	row := map[string]any{
		"llm_config": map[string]any{
			"model": "top-model",
			"subagent": map[string]any{
				"model": "sub-model",
			},
		},
	}

	spec := ParseProfileRow(row)
	if spec.Model != "sub-model" {
		t.Fatalf("子配置应覆盖：%q", spec.Model)
	}
}

// 子配置没有的字段回落到顶层。
func TestParseProfileRowFallback(t *testing.T) {
	row := map[string]any{
		"llm_config": map[string]any{
			"model":  "top-model",
			"effort": "high",
			"subagent": map[string]any{
				"allowed_tools": "read_file, grep_files",
			},
		},
	}

	spec := ParseProfileRow(row)

	// 子配置里的
	if len(spec.AllowedTools) != 2 {
		t.Fatalf("工具列表不对：%v", spec.AllowedTools)
	}
	// 回落到顶层的
	if spec.Model != "top-model" {
		t.Fatalf("应回落到顶层：%q", spec.Model)
	}
	if spec.Effort != "high" {
		t.Fatalf("应回落到顶层：%q", spec.Effort)
	}
}

// 空行用默认值。
func TestParseProfileRowEmpty(t *testing.T) {
	spec := ParseProfileRow(map[string]any{})

	if spec.MaxTurns != DefaultProfileMaxTurns {
		t.Fatalf("应用默认轮数：%d", spec.MaxTurns)
	}
	if spec.Isolation != DefaultProfileIsolation {
		t.Fatalf("应用默认隔离：%q", spec.Isolation)
	}
}

func TestParseProfileRowNil(t *testing.T) {
	spec := ParseProfileRow(nil)

	if spec.MaxTurns != DefaultProfileMaxTurns {
		t.Fatalf("nil 也应有默认值：%d", spec.MaxTurns)
	}
}

// **max_depth 的下限是 0**：0 表示不能派子代理，是合法值。
func TestParseProfileRowMaxDepth(t *testing.T) {
	// 显式 0
	row := map[string]any{
		"llm_config": map[string]any{"max_depth": float64(0)},
	}
	spec := ParseProfileRow(row)
	if spec.MaxDepth != 0 {
		t.Fatalf("0 应被接受：%d", spec.MaxDepth)
	}

	// 负数 → 默认值
	row = map[string]any{
		"llm_config": map[string]any{"max_depth": float64(-1)},
	}
	spec = ParseProfileRow(row)
	if spec.MaxDepth != DefaultProfileMaxDepth {
		t.Fatalf("负数应用默认值：%d", spec.MaxDepth)
	}
}

// ---------- 档案方法 ----------

// **空字段不输出**：让调用方用默认值而不是被空串覆盖。
func TestProfileSpecLLMConfig(t *testing.T) {
	// 都有值
	spec := ProfileSpec{Model: "gpt-4o", Effort: "high"}
	cfg := spec.LLMConfig()
	if cfg["model"] != "gpt-4o" {
		t.Fatalf("model 不对：%v", cfg)
	}
	if cfg["effort"] != "high" {
		t.Fatalf("effort 不对：%v", cfg)
	}

	// 都是空
	spec = ProfileSpec{}
	cfg = spec.LLMConfig()
	if len(cfg) != 0 {
		t.Fatalf("空档案不该输出配置：%v", cfg)
	}
}

func TestProfileSpecDict(t *testing.T) {
	spec := ProfileSpec{
		ID:       "p1",
		Name:     "测试",
		MaxTurns: 5,
	}

	dict := spec.Dict()
	if dict["id"] != "p1" {
		t.Fatalf("id 不对：%v", dict)
	}

	// nil 切片应变空数组
	if len(dict["allowed_tools"].([]string)) != 0 {
		t.Fatal("nil 工具列表应是空数组")
	}
}

// **名字缺失时用 ID 兜底**：没有名字的档案在日志里无法辨识。
func TestFinalizeProfile(t *testing.T) {
	spec := FinalizeProfile(ProfileSpec{ID: "prof-1"})
	if spec.Name != "prof-1" {
		t.Fatalf("应用 ID 兜底：%q", spec.Name)
	}

	// 已有名字不改
	spec = FinalizeProfile(ProfileSpec{ID: "prof-1", Name: "已有名字"})
	if spec.Name != "已有名字" {
		t.Fatalf("不该覆盖：%q", spec.Name)
	}
}

// SQL 里有四个条件。
func TestProfileLoadSQL(t *testing.T) {
	sql := ProfileLoadSQL

	checks := []string{
		"kind = $1",            // 只查子代理
		"id = $2 OR name = $2", // 两种引用
		"tenant_id = $3",       // 租户隔离
		"user_id IS NULL OR visibility = 'public'", // 用户或公开
	}
	for _, check := range checks {
		if !strings.Contains(sql, check) {
			t.Errorf("SQL 应含 %q", check)
		}
	}
}

// ---------- 端到端 ----------

// 完整链路：档案解析 → 能力边界 → 审批键。
func TestRemoteWaitEndToEnd(t *testing.T) {
	// 1. 解析档案
	row := map[string]any{
		"id":   "reviewer",
		"name": "审查员",
		"llm_config": map[string]any{
			"subagent": map[string]any{
				"allowed_tools": "read_file,grep_files",
				"read_only":     true,
				"max_depth":     float64(0),
			},
			"model": "gpt-4o",
		},
		"max_turns": float64(5),
	}

	spec := FinalizeProfile(ParseProfileRow(row))

	// 2. 验证能力边界
	if !spec.ReadOnly {
		t.Fatal("应是只读")
	}
	if spec.MaxDepth != 0 {
		t.Fatalf("不该能派子代理：%d", spec.MaxDepth)
	}
	if len(spec.AllowedTools) != 2 {
		t.Fatalf("工具列表不对：%v", spec.AllowedTools)
	}
	if spec.Model != "gpt-4o" {
		t.Fatalf("模型应从顶层回落：%q", spec.Model)
	}

	// 3. 审批键
	key := ApprovalKey("call-1", "user-1")
	if !strings.Contains(key, "user-1") {
		t.Fatalf("键应含用户：%q", key)
	}

	// 4. 决策所有权
	decision := ApprovalDecision{Decision: DecisionApprove, UserID: "user-1"}
	if !ValidateDecisionOwnership(decision, "user-1") {
		t.Fatal("所有权应匹配")
	}
	if ValidateDecisionOwnership(decision, "other-user") {
		t.Fatal("不该匹配其他用户")
	}
}
