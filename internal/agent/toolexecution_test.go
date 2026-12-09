package agent

import (
	"strings"
	"testing"
)

func TestTruncationRecoveryHint(t *testing.T) {
	// write_file：分块 + append
	hint := TruncationRecoveryHint("write_file")
	if !strings.Contains(hint, "Do NOT resend") {
		t.Fatalf("应先劝阻：%q", hint)
	}
	if !strings.Contains(hint, "append=true") {
		t.Fatalf("应给出 append 做法：%q", hint)
	}
	if !strings.Contains(hint, "Split the file") {
		t.Fatalf("应给出分块：%q", hint)
	}

	// edit_file：拆小片段
	hint = TruncationRecoveryHint("edit_file")
	if !strings.Contains(hint, "smaller") {
		t.Fatalf("应给拆小：%q", hint)
	}
	if !strings.Contains(hint, "unique snippet") {
		t.Fatalf("应说唯一片段：%q", hint)
	}

	// todo_write：减少条目
	hint = TruncationRecoveryHint("todo_write")
	if !strings.Contains(hint, "fewer items") {
		t.Fatalf("应说减少条目：%q", hint)
	}

	// 其他工具：通用
	hint = TruncationRecoveryHint("unknown_tool")
	if !strings.Contains(hint, "Reduce the payload") {
		t.Fatalf("应给通用建议：%q", hint)
	}

	// **四个分支各不相同**
	hints := []string{
		TruncationRecoveryHint("write_file"),
		TruncationRecoveryHint("edit_file"),
		TruncationRecoveryHint("todo_write"),
		TruncationRecoveryHint("other"),
	}
	seen := map[string]bool{}
	for _, h := range hints {
		if seen[h] {
			t.Fatalf("提示重复：%q", h)
		}
		seen[h] = true
	}
}

// 每个提示都以「不要重发」开头。
func TestTruncationHintsStartWithWarning(t *testing.T) {
	for _, name := range []string{"write_file", "edit_file", "todo_write", "other"} {
		hint := TruncationRecoveryHint(name)
		if !strings.HasPrefix(hint, "Do NOT") {
			t.Errorf("%s 应以 Do NOT 开头：%q", name, hint[:30])
		}
	}
}

func TestInvalidToolArgumentsMessage(t *testing.T) {
	msg := InvalidToolArgumentsMessage("write_file")

	if !strings.Contains(msg, "write_file") {
		t.Fatalf("应含工具名：%q", msg)
	}
	// **应说明可能被 max_tokens 截断**
	if !strings.Contains(msg, "max_tokens") {
		t.Fatalf("应说明截断原因：%q", msg)
	}
	if !strings.Contains(msg, "not executed") {
		t.Fatalf("应说明未执行：%q", msg)
	}
	// 应附上针对性指引
	if !strings.Contains(msg, "append=true") {
		t.Fatalf("应含恢复指引：%q", msg)
	}
}

// ---------- 参数解析 ----------

func TestParseToolArguments(t *testing.T) {
	// 字符串形态
	args, ok := ParseToolArguments(`{"path":"a.txt","content":"x"}`)
	if !ok {
		t.Fatal("应成功")
	}
	if args["path"] != "a.txt" {
		t.Fatalf("内容不对：%v", args)
	}

	// 对象形态
	args, ok = ParseToolArguments(map[string]any{"path": "b.txt"})
	if !ok || args["path"] != "b.txt" {
		t.Fatalf("对象应直接返回：%v", args)
	}

	// nil
	args, ok = ParseToolArguments(nil)
	if !ok {
		t.Fatal("nil 应成功")
	}
	if len(args) != 0 {
		t.Fatalf("应是空字典：%v", args)
	}

	// 空字符串
	args, ok = ParseToolArguments("   ")
	if !ok {
		t.Fatal("空白应成功")
	}
	if len(args) != 0 {
		t.Fatalf("应是空字典：%v", args)
	}
}

// **非法 JSON 要拒绝**，不能退回空参数。
func TestParseToolArgumentsInvalidJSON(t *testing.T) {
	for _, raw := range []string{`{"path":`, `{bad}`, `not json`} {
		args, ok := ParseToolArguments(raw)
		if ok {
			t.Errorf("%q 应失败", raw)
		}
		if args != nil {
			t.Errorf("%q 不该返回参数", raw)
		}
	}

	// 非字符串非对象
	_, ok := ParseToolArguments([]any{"a"})
	if ok {
		t.Fatal("数组应失败")
	}
	_, ok = ParseToolArguments(42)
	if ok {
		t.Fatal("数字应失败")
	}
}

// ---------- 恢复记录 ----------

// **只有字典里非空 error 才算失败**。
func TestRecordToolRecovery(t *testing.T) {
	state := NewRecoveryState()
	args := map[string]any{"path": "a.txt"}

	// 成功
	RecordToolRecovery(state, "write_file", LevelWrite, args, map[string]any{"ok": true})
	if state.LastFailure != nil {
		t.Fatal("成功不该有失败记录")
	}

	// 失败
	RecordToolRecovery(state, "write_file", LevelWrite, args,
		map[string]any{"error": "权限拒绝"})
	if state.LastFailure == nil {
		t.Fatal("应有失败记录")
	}
	if state.LastFailure.ToolName != "write_file" {
		t.Fatalf("工具名不对：%q", state.LastFailure.ToolName)
	}
	if state.LastFailure.Level != LevelWrite {
		t.Fatalf("等级不对：%q", state.LastFailure.Level)
	}
	if state.LastFailure.Reason != "权限拒绝" {
		t.Fatalf("原因不对：%q", state.LastFailure.Reason)
	}
}

// 空 error 或 nil error 算成功。
func TestRecordToolRecoveryEmptyError(t *testing.T) {
	for _, result := range []any{
		map[string]any{"error": ""},
		map[string]any{"error": nil},
		map[string]any{},
		"字符串结果",
		nil,
	} {
		state := NewRecoveryState()
		RecordToolRecovery(state, "tool", LevelWrite, nil, result)
		if state.LastFailure != nil {
			t.Errorf("%v 应算成功", result)
		}
	}
}

// 原因要截断到 200。
func TestRecordToolRecoveryTruncatesReason(t *testing.T) {
	state := NewRecoveryState()
	long := strings.Repeat("x", ToolRecoveryReasonMaxChars+100)

	RecordToolRecovery(state, "tool", LevelWrite, nil, map[string]any{"error": long})

	if len([]rune(state.LastFailure.Reason)) > ToolRecoveryReasonMaxChars {
		t.Fatalf("原因应截断：%d", len([]rune(state.LastFailure.Reason)))
	}
}

// nil 状态不 panic。
func TestRecordToolRecoveryNilState(t *testing.T) {
	RecordToolRecovery(nil, "tool", LevelWrite, nil, map[string]any{"error": "x"})
}

// ---------- broker ----------

func TestBrokerUnavailableMessage(t *testing.T) {
	msg := BrokerUnavailableMessage("write_file", "连接超时")

	if !strings.Contains(msg, "write_file") {
		t.Fatalf("应含工具名：%q", msg)
	}
	// **应明确「未执行」**
	if !strings.Contains(msg, "NOT executed") {
		t.Fatalf("应说明未执行：%q", msg)
	}
	if !strings.Contains(msg, "连接超时") {
		t.Fatalf("应含详情：%q", msg)
	}
}

func TestBrokerDeniedMessage(t *testing.T) {
	msg := BrokerDeniedMessage("delete_file", "策略禁止")

	if !strings.Contains(msg, "delete_file") {
		t.Fatalf("应含工具名：%q", msg)
	}
	if !strings.Contains(msg, "server policy") {
		t.Fatalf("应说明策略：%q", msg)
	}
	if !strings.Contains(msg, "策略禁止") {
		t.Fatalf("应含理由：%q", msg)
	}

	// 空理由用兜底
	msg = BrokerDeniedMessage("tool", "")
	if !strings.Contains(msg, BrokerDefaultDenyReason) {
		t.Fatalf("应用兜底：%q", msg)
	}
}

// **broker 只能收紧不能放松**。
func TestApplyBrokerAuthorization(t *testing.T) {
	// 1. 不允许 → 拒绝
	action, errMsg, denied := ApplyBrokerAuthorization("tool", "allow",
		BrokerAuthorization{Allowed: false, Reason: "禁止"})
	if !denied {
		t.Fatal("应拒绝")
	}
	if errMsg == "" {
		t.Fatal("应有错误消息")
	}
	if action != "allow" {
		t.Fatalf("拒绝时不该改 action：%q", action)
	}

	// 2. 要求确认 + 本地允许 → **收紧为 confirm**
	action, errMsg, denied = ApplyBrokerAuthorization("tool", "allow",
		BrokerAuthorization{Allowed: true, RequiresUserApproval: true})
	if denied {
		t.Fatal("不该拒绝")
	}
	if action != "confirm" {
		t.Fatalf("应收紧为 confirm：%q", action)
	}
	if errMsg != "" {
		t.Fatal("不该有错误消息")
	}

	// 3. 要求确认 + 本地已 confirm → 保持不变
	action, _, denied = ApplyBrokerAuthorization("tool", "confirm",
		BrokerAuthorization{Allowed: true, RequiresUserApproval: true})
	if denied {
		t.Fatal("不该拒绝")
	}
	if action != "confirm" {
		t.Fatalf("应保持：%q", action)
	}

	// 4. 允许且不要求确认 → 保持
	action, _, denied = ApplyBrokerAuthorization("tool", "allow",
		BrokerAuthorization{Allowed: true})
	if denied || action != "allow" {
		t.Fatalf("应保持 allow：%q", action)
	}
}

// **broker 不能把 confirm 放松成 allow**。
func TestApplyBrokerAuthorizationNoRelax(t *testing.T) {
	action, _, _ := ApplyBrokerAuthorization("tool", "confirm",
		BrokerAuthorization{Allowed: true})

	if action != "confirm" {
		t.Fatalf("不该放松：%q", action)
	}
}

func TestBrokerTightened(t *testing.T) {
	if !BrokerTightened("allow", "confirm") {
		t.Fatal("应判为收紧")
	}
	if BrokerTightened("allow", "allow") {
		t.Fatal("不该判为收紧")
	}
	if BrokerTightened("confirm", "confirm") {
		t.Fatal("不该判为收紧")
	}
}

func TestBrokerAuthorizationDictless(t *testing.T) {
	// 结构体字段语义检查
	auth := BrokerAuthorization{
		Allowed:              true,
		Reason:               "理由",
		RequiresUserApproval: true,
		Enforced:             true,
	}

	if !auth.Allowed || !auth.RequiresUserApproval || !auth.Enforced {
		t.Fatal("字段不对")
	}
}

func TestDescribeToolRecovery(t *testing.T) {
	// 无失败
	desc := DescribeToolRecovery(NewRecoveryState())
	if !strings.Contains(desc, "no active failure") {
		t.Fatalf("应说明无失败：%q", desc)
	}
	if !strings.Contains(DescribeToolRecovery(nil), "no active failure") {
		t.Fatal("nil 应说明无失败")
	}

	// 有失败
	state := NewRecoveryState()
	RecordToolRecovery(state, "write_file", LevelWrite, nil,
		map[string]any{"error": "失败"})

	desc = DescribeToolRecovery(state)
	if !strings.Contains(desc, "write_file") {
		t.Fatalf("应含工具名：%q", desc)
	}
}

// ---------- 端到端 ----------

// 截断 → 拒绝 → 指引 → 重试的完整链路。
func TestToolExecutionTruncationEndToEnd(t *testing.T) {
	// 1. 模型发了个被截断的参数
	args, ok := ParseToolArguments(`{"path":"a.txt","content":"很长的内容`)
	if ok {
		t.Fatal("应拒绝非法 JSON")
	}

	// 2. 构造拒绝消息
	msg := InvalidToolArgumentsMessage("write_file")
	if !strings.Contains(msg, "append=true") {
		t.Fatalf("应含指引：%q", msg)
	}

	// 3. 这次不记录恢复状态——它根本没执行
	state := NewRecoveryState()
	if state.LastFailure != nil {
		t.Fatal("未执行不该有失败记录")
	}

	// 4. 模型按指引分块，参数合法
	args, ok = ParseToolArguments(`{"path":"a.txt","content":"第一块"}`)
	if !ok {
		t.Fatal("应成功")
	}
	if args["content"] != "第一块" {
		t.Fatalf("参数不对：%v", args)
	}

	// 5. 执行成功 → 记录成功
	RecordToolRecovery(state, "write_file", LevelWrite, args, map[string]any{"ok": true})
	if state.LastFailure != nil {
		t.Fatal("成功不该有失败")
	}
}

// 权限失败 → 恢复决策 → broker 收紧的完整链路。
func TestToolExecutionPermissionEndToEnd(t *testing.T) {
	state := NewRecoveryState()
	args := map[string]any{"path": "secret.env"}

	// 1. 首次调用：无失败，允许
	decision := DecideRecovery("write_file", LevelWrite, args, state)
	if decision.Action != RecoveryAllow {
		t.Fatalf("应允许：%q", decision.Action)
	}

	// 2. 执行失败（凭据文件被拒）
	RecordToolRecovery(state, "write_file", LevelWrite, args,
		map[string]any{"error": "credential file denied"})

	// 3. 同操作重试：仍允许一次
	decision = DecideRecovery("write_file", LevelWrite, args, state)
	if decision.Action != RecoveryAllow {
		t.Fatalf("安全重试应允许：%q", decision.Action)
	}

	// 4. 又失败
	RecordToolRecovery(state, "write_file", LevelWrite, args,
		map[string]any{"error": "credential file denied"})

	// 5. 预算用尽 → 复核
	decision = DecideRecovery("write_file", LevelWrite, args, state)
	if decision.Action != RecoveryReview {
		t.Fatalf("应复核：%q", decision.Action)
	}

	// 6. 服务端也收紧
	action, _, denied := ApplyBrokerAuthorization("write_file", "allow",
		BrokerAuthorization{Allowed: true, RequiresUserApproval: true})
	if denied {
		t.Fatal("不该拒绝")
	}
	if action != "confirm" {
		t.Fatalf("应收紧：%q", action)
	}
	if !BrokerTightened("allow", action) {
		t.Fatal("应判为收紧")
	}
}
