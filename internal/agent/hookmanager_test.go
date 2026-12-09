package agent

import (
	"regexp"
	"strings"
	"testing"
)

func TestHookManagerConstants(t *testing.T) {
	// 两种所有者
	if HookOwnerDeployment != "deployment" || HookOwnerUser != "user" {
		t.Fatal("所有者常量不对")
	}

	// 三种处理器
	if len(HookHandlers) != 3 {
		t.Fatalf("应有 3 种处理器：%v", HookHandlers)
	}

	// **只有两个守卫决策**
	if len(GuardDecisions) != 2 {
		t.Fatalf("应有 2 个决策：%v", GuardDecisions)
	}
	if !IsValidGuardDecision(HookDecisionDeny) {
		t.Fatal("deny 应合法")
	}
	if !IsValidGuardDecision(HookDecisionAsk) {
		t.Fatal("ask 应合法")
	}
	// **allow 不合法**
	if IsValidGuardDecision("allow") {
		t.Fatal("allow 不该合法")
	}
}

// **非法决策构造要报错**。
func TestNewHookGuardDecision(t *testing.T) {
	// 正常
	decision, err := NewHookGuardDecision("原因", HookDecisionDeny)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if decision.Kind != HookDecisionDeny || decision.Reason != "原因" {
		t.Fatalf("内容不对：%+v", decision)
	}

	// 空 kind 默认 deny
	decision, err = NewHookGuardDecision("原因", "")
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if decision.Kind != HookDecisionDeny {
		t.Fatalf("应默认 deny：%q", decision.Kind)
	}

	// **allow 要报错**
	_, err = NewHookGuardDecision("放行", "allow")
	if err == nil {
		t.Fatal("allow 应报错")
	}
	if !strings.Contains(err.Error(), "覆盖前面的拒绝") {
		t.Fatalf("应说明原因：%v", err)
	}
}

func TestHookGuardDecisionString(t *testing.T) {
	decision, _ := NewHookGuardDecision("这是原因", HookDecisionDeny)

	if decision.String() != "这是原因" {
		t.Fatalf("应返回原因：%q", decision.String())
	}
	if !decision.IsDeny() {
		t.Fatal("应是 deny")
	}

	ask, _ := NewHookGuardDecision("", HookDecisionAsk)
	if ask.IsDeny() {
		t.Fatal("ask 不该是 deny")
	}
}

// ---------- 钩子定义 ----------

func TestHookTarget(t *testing.T) {
	// 命令优先
	hook := Hook{Command: "git status", URL: "https://x.com"}
	if hook.Target() != "git status" {
		t.Fatalf("应返回命令：%q", hook.Target())
	}

	// 只有 URL
	hook = Hook{URL: "https://x.com"}
	if hook.Target() != "https://x.com" {
		t.Fatalf("应返回 URL：%q", hook.Target())
	}

	// 都空
	hook = Hook{}
	if hook.Target() != "" {
		t.Fatalf("应返回空：%q", hook.Target())
	}
}

// **matcher 用 fullmatch 不是 search**。
func TestHookMatchesSubject(t *testing.T) {
	// 没有 matcher 时全匹配
	hook := Hook{}
	if !hook.MatchesSubject("anything") {
		t.Fatal("无 matcher 应匹配")
	}

	// 精确匹配
	hook = Hook{Matcher: "write_file", MatcherRe: mustCompile("write_file")}
	if !hook.MatchesSubject("write_file") {
		t.Fatal("应匹配")
	}
	if hook.MatchesSubject("read_file") {
		t.Fatal("不该匹配")
	}

	// **部分匹配不算**
	hook = Hook{Matcher: "file", MatcherRe: mustCompile("file")}
	if hook.MatchesSubject("read_file") {
		t.Fatal("部分匹配不该成功")
	}

	// 正则模式
	hook = Hook{Matcher: ".*_file", MatcherRe: mustCompile(".*_file")}
	if !hook.MatchesSubject("write_file") {
		t.Fatal("正则应匹配")
	}
}

// mustCompile 是测试用的正则编译。
func mustCompile(pattern string) *regexp.Regexp {
	return regexp.MustCompile(pattern)
}

// ---------- 注册表 ----------

func TestHookRegistry(t *testing.T) {
	registry := NewHookRegistry()

	registry.Add(Hook{Event: HookEventPreToolUse, Name: "h1"})
	registry.Add(Hook{Event: HookEventPreToolUse, Name: "h2"})
	registry.Add(Hook{Event: HookEventStop, Name: "h3"})

	// 按事件查
	hooks := registry.ForEvent(HookEventPreToolUse)
	if len(hooks) != 2 {
		t.Fatalf("应有 2 个：%d", len(hooks))
	}

	// 全部
	if len(registry.All()) != 3 {
		t.Fatalf("应有 3 个：%d", len(registry.All()))
	}
	if registry.Count() != 3 {
		t.Fatalf("count 不对：%d", registry.Count())
	}

	// 不存在的事件
	if len(registry.ForEvent("Unknown")) != 0 {
		t.Fatal("应返回空")
	}

	// 清空
	registry.Clear()
	if registry.Count() != 0 {
		t.Fatalf("应清空：%d", registry.Count())
	}
}

// **ForEvent 返回副本**。
func TestHookRegistryReturnsCopy(t *testing.T) {
	registry := NewHookRegistry()
	registry.Add(Hook{Event: HookEventStop, Name: "h1"})

	hooks := registry.ForEvent(HookEventStop)
	hooks[0].Name = "modified"

	// 原注册表不该被改
	if registry.ForEvent(HookEventStop)[0].Name != "h1" {
		t.Fatal("不该污染注册表")
	}
}

// ---------- 注册校验 ----------

func makeRegisterPolicy() HookRegisterPolicy {
	return HookRegisterPolicy{
		AllowUserDefined: true,
		RunnerPolicy: HookRunnerPolicy{
			AllowCommands:    true,
			CommandAllowlist: "git",
			AllowWebhooks:    true,
			WebhookAllowlist: "hooks.example.com",
		},
	}
}

func TestRegisterHookSuccess(t *testing.T) {
	registry := NewHookRegistry()

	err := RegisterHook(registry, Hook{
		Event:   HookEventPreToolUse,
		Name:    "my-hook",
		Handler: HookHandlerPython,
	}, makeRegisterPolicy(), true, noAbs, nil, identityNormalize)

	if err != nil {
		t.Fatalf("不该拒绝：%+v", err)
	}
	if registry.Count() != 1 {
		t.Fatalf("应注册 1 个：%d", registry.Count())
	}
}

// **未知事件不写审计**。
func TestRegisterHookUnknownEvent(t *testing.T) {
	registry := NewHookRegistry()

	err := RegisterHook(registry, Hook{
		Event: "UnknownEvent", Name: "h",
	}, makeRegisterPolicy(), true, noAbs, nil, identityNormalize)

	if err == nil {
		t.Fatal("应拒绝")
	}
	if !strings.Contains(err.Reason, "unknown event") {
		t.Fatalf("应说明：%q", err.Reason)
	}
	// **不写审计**
	if err.Audit {
		t.Fatal("未知事件不该写审计")
	}
}

// 未知处理器类型要写审计。
func TestRegisterHookUnknownHandler(t *testing.T) {
	registry := NewHookRegistry()

	err := RegisterHook(registry, Hook{
		Event: HookEventStop, Name: "h", Handler: "bogus",
	}, makeRegisterPolicy(), true, noAbs, nil, identityNormalize)

	if err == nil {
		t.Fatal("应拒绝")
	}
	if !strings.Contains(err.Reason, "unknown handler") {
		t.Fatalf("应说明：%q", err.Reason)
	}
	if !err.Audit {
		t.Fatal("应写审计")
	}
}

// 命令策略要生效。
func TestRegisterHookCommandPolicy(t *testing.T) {
	registry := NewHookRegistry()

	// 不在允许列表
	err := RegisterHook(registry, Hook{
		Event: HookEventStop, Name: "h",
		Handler: HookHandlerCommand, Command: "curl http://x",
	}, makeRegisterPolicy(), true, noAbs, nil, identityNormalize)

	if err == nil {
		t.Fatal("应拒绝")
	}
	if !strings.Contains(err.Reason, "not in hooks_command_allowlist") {
		t.Fatalf("应说明：%q", err.Reason)
	}

	// 允许列表内
	err = RegisterHook(registry, Hook{
		Event: HookEventStop, Name: "h2",
		Handler: HookHandlerCommand, Command: "git status",
	}, makeRegisterPolicy(), true, noAbs, nil, identityNormalize)

	if err != nil {
		t.Fatalf("应允许：%+v", err)
	}
}

// webhook 策略要生效。
func TestRegisterHookWebhookPolicy(t *testing.T) {
	registry := NewHookRegistry()

	err := RegisterHook(registry, Hook{
		Event: HookEventStop, Name: "h",
		Handler: HookHandlerWebhook, URL: "https://evil.com/x",
	}, makeRegisterPolicy(), true, noAbs, nil, identityNormalize)

	if err == nil {
		t.Fatal("应拒绝")
	}
	if !strings.Contains(err.Reason, "not in hooks_webhook_allowlist") {
		t.Fatalf("应说明：%q", err.Reason)
	}
}

// **matcher 只能用在工具事件上**。
func TestRegisterHookMatcherWrongEvent(t *testing.T) {
	registry := NewHookRegistry()

	err := RegisterHook(registry, Hook{
		Event: HookEventStop, Name: "h", Matcher: "write_file",
	}, makeRegisterPolicy(), true, noAbs, nil, identityNormalize)

	if err == nil {
		t.Fatal("应拒绝")
	}
	if !strings.Contains(err.Reason, "only valid on tool events") {
		t.Fatalf("应说明：%q", err.Reason)
	}

	// 工具事件上允许
	err = RegisterHook(registry, Hook{
		Event: HookEventPreToolUse, Name: "h2", Matcher: "write_file",
	}, makeRegisterPolicy(), true, noAbs, nil, identityNormalize)
	if err != nil {
		t.Fatalf("工具事件应允许：%+v", err)
	}
}

// 非法 matcher 正则。
func TestRegisterHookInvalidMatcher(t *testing.T) {
	registry := NewHookRegistry()

	err := RegisterHook(registry, Hook{
		Event: HookEventPreToolUse, Name: "h", Matcher: "[invalid",
	}, makeRegisterPolicy(), true, noAbs, nil, identityNormalize)

	if err == nil {
		t.Fatal("应拒绝")
	}
	if !strings.Contains(err.Reason, "invalid matcher regex") {
		t.Fatalf("应说明：%q", err.Reason)
	}
}

// **用户钩子开关**。
func TestRegisterHookUserDefined(t *testing.T) {
	registry := NewHookRegistry()

	// 关闭时拒绝
	policy := makeRegisterPolicy()
	policy.AllowUserDefined = false

	err := RegisterHook(registry, Hook{
		Event: HookEventStop, Name: "h", Owner: HookOwnerUser,
	}, policy, true, noAbs, nil, identityNormalize)

	if err == nil {
		t.Fatal("应拒绝")
	}
	if !strings.Contains(err.Reason, "hooks_allow_user_defined=false") {
		t.Fatalf("应说明：%q", err.Reason)
	}

	// 开启时允许
	err = RegisterHook(registry, Hook{
		Event: HookEventStop, Name: "h2", Owner: HookOwnerUser,
	}, makeRegisterPolicy(), true, noAbs, nil, identityNormalize)
	if err != nil {
		t.Fatalf("应允许：%+v", err)
	}
}

// 默认值：handler=python, owner=deployment。
func TestRegisterHookDefaults(t *testing.T) {
	registry := NewHookRegistry()

	RegisterHook(registry, Hook{
		Event: HookEventStop, Name: "h",
	}, makeRegisterPolicy(), true, noAbs, nil, identityNormalize)

	hooks := registry.ForEvent(HookEventStop)
	if hooks[0].Handler != HookHandlerPython {
		t.Fatalf("默认处理器不对：%q", hooks[0].Handler)
	}
	if hooks[0].Owner != HookOwnerDeployment {
		t.Fatalf("默认所有者不对：%q", hooks[0].Owner)
	}
}

// ---------- 参数解析 ----------

func TestParseHookArguments(t *testing.T) {
	// 字符串形态
	got := ParseHookArguments(map[string]any{"arguments": `{"path":"a.txt"}`})
	object, ok := got.(map[string]any)
	if !ok {
		t.Fatalf("应解析成字典：%T", got)
	}
	if object["path"] != "a.txt" {
		t.Fatalf("内容不对：%v", object)
	}

	// 已是对象
	original := map[string]any{"path": "b.txt"}
	if got := ParseHookArguments(map[string]any{"arguments": original}); got == nil {
		t.Fatal("不该丢掉")
	}

	// **坏 JSON 原样返回**
	bad := `{bad json`
	if got := ParseHookArguments(map[string]any{"arguments": bad}); got != bad {
		t.Fatalf("应原样返回：%v", got)
	}

	// 没有 arguments 字段
	if got := ParseHookArguments(map[string]any{}); got != nil {
		t.Fatalf("应返回 nil：%v", got)
	}
}

// ---------- 结果标签 ----------

func TestHookOutcomeLabel(t *testing.T) {
	if got := HookOutcomeLabel(HookOutcomeFull{TimedOut: true}); got != "timeout" {
		t.Fatalf("应是 timeout：%q", got)
	}
	if got := HookOutcomeLabel(HookOutcomeFull{Error: "失败"}); got != "error" {
		t.Fatalf("应是 error：%q", got)
	}
	if got := HookOutcomeLabel(HookOutcomeFull{Success: true}); got != "ok" {
		t.Fatalf("应是 ok：%q", got)
	}
}

// ---------- 决策提取 ----------

func TestDecisionOfOutcome(t *testing.T) {
	// deny
	decision, err := DecisionOfOutcome(HookOutcomeFull{
		Success: true,
		Output:  map[string]any{"decision": "deny", "reason": "危险"},
	})
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if decision == nil || decision.Kind != HookDecisionDeny {
		t.Fatalf("应是 deny：%+v", decision)
	}
	if decision.Reason != "危险" {
		t.Fatalf("原因不对：%q", decision.Reason)
	}

	// block 是同义
	decision, _ = DecisionOfOutcome(HookOutcomeFull{
		Success: true,
		Output:  map[string]any{"decision": "block"},
	})
	if decision == nil || decision.Kind != HookDecisionDeny {
		t.Fatalf("block 应是 deny：%+v", decision)
	}

	// **block 布尔字段也是同义**
	decision, _ = DecisionOfOutcome(HookOutcomeFull{
		Success: true,
		Output:  map[string]any{"block": true},
	})
	if decision == nil || decision.Kind != HookDecisionDeny {
		t.Fatalf("block 布尔应是 deny：%+v", decision)
	}

	// ask
	decision, _ = DecisionOfOutcome(HookOutcomeFull{
		Success: true,
		Output:  map[string]any{"decision": "ask"},
	})
	if decision == nil || decision.Kind != HookDecisionAsk {
		t.Fatalf("应是 ask：%+v", decision)
	}

	// 无决策
	decision, _ = DecisionOfOutcome(HookOutcomeFull{
		Success: true,
		Output:  map[string]any{"decision": "allow"},
	})
	if decision != nil {
		t.Fatalf("不该有决策：%+v", decision)
	}
}

// **失败与非字典都返回无决策**。
func TestDecisionOfOutcomeInvalid(t *testing.T) {
	// 钩子失败
	decision, _ := DecisionOfOutcome(HookOutcomeFull{Success: false})
	if decision != nil {
		t.Fatalf("失败不该有决策：%+v", decision)
	}

	// 非字典
	decision, _ = DecisionOfOutcome(HookOutcomeFull{Success: true, Output: "string"})
	if decision != nil {
		t.Fatalf("非字典不该有决策：%+v", decision)
	}

	// nil
	decision, _ = DecisionOfOutcome(HookOutcomeFull{Success: true})
	if decision != nil {
		t.Fatalf("nil 不该有决策：%+v", decision)
	}
}

// 理由的取值顺序 reason → message → 默认。
func TestDecisionOfOutcomeReasonFallback(t *testing.T) {
	// message 兜底
	decision, _ := DecisionOfOutcome(HookOutcomeFull{
		Success: true,
		Output:  map[string]any{"decision": "deny", "message": "来自 message"},
	})
	if decision.Reason != "来自 message" {
		t.Fatalf("应用 message：%q", decision.Reason)
	}

	// 默认文案
	decision, _ = DecisionOfOutcome(HookOutcomeFull{
		Success: true,
		Output:  map[string]any{"decision": "deny"},
	})
	if decision.Reason != "denied by hook" {
		t.Fatalf("应用默认：%q", decision.Reason)
	}

	// ask 的默认
	decision, _ = DecisionOfOutcome(HookOutcomeFull{
		Success: true,
		Output:  map[string]any{"decision": "ask"},
	})
	if decision.Reason != "hook requests confirmation" {
		t.Fatalf("ask 默认不对：%q", decision.Reason)
	}
}

// ---------- 预算 ----------

func TestHookBudgetState(t *testing.T) {
	current := 100.0
	clock := func() float64 { return current }

	budget := NewHookBudgetState(10, clock)

	if budget.Remaining() != 10 {
		t.Fatalf("初始剩余应是 10：%v", budget.Remaining())
	}
	if budget.Exhausted() {
		t.Fatal("不该耗尽")
	}

	current = 105
	if budget.Remaining() != 5 {
		t.Fatalf("应是 5：%v", budget.Remaining())
	}

	current = 110
	if !budget.Exhausted() {
		t.Fatal("应耗尽")
	}
	// **耗尽后剩余是 0 不是负数**
	if budget.Remaining() != 0 {
		t.Fatalf("应是 0：%v", budget.Remaining())
	}
}

// **单个钩子超时取较小值**。
func TestHookTimeout(t *testing.T) {
	// 剩余充足
	if got := HookTimeout(5, 10); got != 5 {
		t.Fatalf("应用 5：%v", got)
	}
	// 剩余不足
	if got := HookTimeout(5, 2); got != 2 {
		t.Fatalf("应用 2：%v", got)
	}
	// 相等
	if got := HookTimeout(5, 5); got != 5 {
		t.Fatalf("应是 5：%v", got)
	}
}

// ---------- 决策聚合 ----------

// **ask 在 UserPromptSubmit 上降级为 deny**。
func TestNormalizeUserPromptDecision(t *testing.T) {
	ask, _ := NewHookGuardDecision("请求确认", HookDecisionAsk)

	normalized := NormalizeUserPromptDecision(ask)

	if normalized.Kind != HookDecisionDeny {
		t.Fatalf("应降级为 deny：%q", normalized.Kind)
	}
	if !strings.Contains(normalized.Reason, "按拒绝处理") {
		t.Fatalf("应说明降级：%q", normalized.Reason)
	}

	// deny 保持不变
	deny, _ := NewHookGuardDecision("危险", HookDecisionDeny)
	normalized = NormalizeUserPromptDecision(deny)
	if normalized.Kind != HookDecisionDeny || normalized.Reason != "危险" {
		t.Fatalf("deny 不该变：%+v", normalized)
	}
}

// **第一个命中就返回**。
func TestFirstGuardDecision(t *testing.T) {
	outcomes := []HookOutcomeFull{
		{Success: true, Output: map[string]any{}}, // 无决策
		{Success: true, Output: map[string]any{"decision": "deny", "reason": "第一个拒绝"}},
		{Success: true, Output: map[string]any{"decision": "deny", "reason": "第二个拒绝"}},
	}

	decision, err := FirstGuardDecision(outcomes)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if decision == nil {
		t.Fatal("应有决策")
	}
	// **应是第一个**
	if decision.Reason != "第一个拒绝" {
		t.Fatalf("应取第一个：%q", decision.Reason)
	}
}

// 全无决策。
func TestFirstGuardDecisionNone(t *testing.T) {
	outcomes := []HookOutcomeFull{
		{Success: true, Output: map[string]any{}},
		{Success: false},
	}

	decision, err := FirstGuardDecision(outcomes)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if decision != nil {
		t.Fatalf("不该有决策：%+v", decision)
	}

	// 空列表
	if d, _ := FirstGuardDecision(nil); d != nil {
		t.Fatalf("空列表不该有决策：%+v", d)
	}
}

func TestFormatBlockedMessage(t *testing.T) {
	decision, _ := NewHookGuardDecision("危险命令", HookDecisionDeny)

	msg := FormatBlockedMessage(HookEventPreToolUse, "safety", decision)

	if !strings.Contains(msg, "PreToolUse") {
		t.Fatalf("应含事件：%q", msg)
	}
	if !strings.Contains(msg, "safety") {
		t.Fatalf("应含钩子名：%q", msg)
	}
	if !strings.Contains(msg, "危险命令") {
		t.Fatalf("应含原因：%q", msg)
	}
}

func TestDescribeHook(t *testing.T) {
	hook := Hook{
		Event:   HookEventPreToolUse,
		Name:    "my-hook",
		Owner:   HookOwnerDeployment,
		Handler: HookHandlerCommand,
	}

	desc := DescribeHook(hook)

	if !strings.Contains(desc, "PreToolUse") || !strings.Contains(desc, "my-hook") {
		t.Fatalf("描述不对：%q", desc)
	}
	if !strings.Contains(desc, "command") {
		t.Fatalf("应含处理器：%q", desc)
	}
}

// ---------- 端到端 ----------

// 注册 → 匹配 → 决策的完整链路。
func TestHookManagerEndToEnd(t *testing.T) {
	registry := NewHookRegistry()

	// 1. 注册一个只对 write_file 生效的钩子
	err := RegisterHook(registry, Hook{
		Event:     HookEventPreToolUse,
		Name:      "block-writes",
		Handler:   HookHandlerPython,
		Matcher:   "write_file",
		MatcherRe: mustCompile("write_file"),
	}, makeRegisterPolicy(), true, noAbs, nil, identityNormalize)

	if err != nil {
		t.Fatalf("注册失败：%+v", err)
	}

	// 2. 查该事件的钩子
	hooks := registry.ForEvent(HookEventPreToolUse)
	if len(hooks) != 1 {
		t.Fatalf("应有 1 个：%d", len(hooks))
	}

	// 3. matcher 匹配
	if !hooks[0].MatchesSubject("write_file") {
		t.Fatal("应匹配 write_file")
	}
	if hooks[0].MatchesSubject("read_file") {
		t.Fatal("不该匹配 read_file")
	}

	// 4. 决策提取
	outcome := HookOutcomeFull{
		Success: true,
		Output:  map[string]any{"decision": "deny", "reason": "禁止写入"},
	}

	decision, decErr := DecisionOfOutcome(outcome)
	if decErr != nil {
		t.Fatalf("提取失败：%v", decErr)
	}
	if decision == nil || decision.Kind != HookDecisionDeny {
		t.Fatalf("应是 deny：%+v", decision)
	}

	// 5. 构造阻断消息
	msg := FormatBlockedMessage(HookEventPreToolUse, "block-writes", *decision)
	if !strings.Contains(msg, "禁止写入") {
		t.Fatalf("消息不对：%q", msg)
	}
}

// UserPromptSubmit 的 ask 降级链路。
func TestHookManagerUserPromptAskDowngrade(t *testing.T) {
	// 钩子要求确认
	outcome := HookOutcomeFull{
		Success: true,
		Output:  map[string]any{"decision": "ask", "reason": "需要确认"},
	}

	decision, decErr := DecisionOfOutcome(outcome)
	if decErr != nil {
		t.Fatalf("提取失败：%v", decErr)
	}
	if decision.Kind != HookDecisionAsk {
		t.Fatalf("应是 ask：%q", decision.Kind)
	}

	// 在 UserPromptSubmit 上降级
	normalized := NormalizeUserPromptDecision(*decision)

	if normalized.Kind != HookDecisionDeny {
		t.Fatalf("应降级为 deny：%q", normalized.Kind)
	}

	// 消息里应说明原因
	msg := FormatBlockedMessage(HookEventUserPromptSubmit, "guard", normalized)
	if !strings.Contains(msg, "按拒绝处理") {
		t.Fatalf("应说明降级：%q", msg)
	}
}
