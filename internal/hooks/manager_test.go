package hooks

import (
	"regexp"
	"strings"
	"testing"
)

func TestHookManagerConstants(t *testing.T) {
	if HookOwnerDeployment != "deployment" {
		t.Fatalf("owner 不对：%q", HookOwnerDeployment)
	}
	if HookOwnerUser != "user" {
		t.Fatalf("owner 不对：%q", HookOwnerUser)
	}
	// **三种处理器**
	if len(HookHandlers) != 3 {
		t.Fatalf("应有 3 种：%d", len(HookHandlers))
	}
	// **只有两种守卫决定**
	if len(HookGuardDecisions) != 2 {
		t.Fatalf("应有 2 种：%d", len(HookGuardDecisions))
	}
	// **没有 allow**
	if _, exists := HookGuardDecisions["allow"]; exists {
		t.Fatal("不该有 allow")
	}
}

// ---------- 守卫决定 ----------

// **`allow` 必须被拒**。
func TestNewHookDecision(t *testing.T) {
	// deny
	decision, err := NewHookDecision("nope", HookDecisionDeny)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if decision.Kind != HookDecisionDeny || decision.Reason != "nope" {
		t.Fatalf("内容不对：%+v", decision)
	}

	// ask
	if _, err := NewHookDecision("sure?", HookDecisionAsk); err != nil {
		t.Fatalf("不该报错：%v", err)
	}

	// **allow 被拒**
	_, err = NewHookDecision("ok", "allow")
	if err == nil {
		t.Fatal("allow 应被拒")
	}
	// **错误消息要说明原因**
	if !strings.Contains(err.Error(), "覆盖前面的拒绝") {
		t.Fatalf("应说明原因：%v", err)
	}

	// 其他非法值
	for _, kind := range []string{"", "ALLOW", "permit", "yes"} {
		if _, err := NewHookDecision("x", kind); err == nil {
			t.Errorf("%q 应被拒", kind)
		}
	}
}

// ---------- 注册表 ----------

// **同事件内保持注册顺序**。
func TestHookRegistryOrder(t *testing.T) {
	registry := NewHookRegistry()

	for _, name := range []string{"first", "second", "third"} {
		registry.Add(Hook{Event: HookEventPreToolUse, Name: name})
	}

	hooks := registry.ForEvent(HookEventPreToolUse)

	if len(hooks) != 3 {
		t.Fatalf("应有 3 条：%d", len(hooks))
	}
	// **顺序即拒绝优先级**
	if hooks[0].Name != "first" || hooks[2].Name != "third" {
		t.Fatalf("顺序不对：%v", hooks)
	}
}

// **返回副本**。
func TestHookRegistryForEventCopy(t *testing.T) {
	registry := NewHookRegistry()
	registry.Add(Hook{Event: HookEventStop, Name: "a"})

	first := registry.ForEvent(HookEventStop)
	first[0].Name = "mutated"

	// **原注册表不受影响**
	second := registry.ForEvent(HookEventStop)
	if second[0].Name != "a" {
		t.Fatalf("应是副本：%q", second[0].Name)
	}
}

// 不同事件隔离。
func TestHookRegistryIsolation(t *testing.T) {
	registry := NewHookRegistry()
	registry.Add(Hook{Event: HookEventPreToolUse, Name: "pre"})
	registry.Add(Hook{Event: HookEventStop, Name: "stop"})

	if got := registry.ForEvent(HookEventPreToolUse); len(got) != 1 || got[0].Name != "pre" {
		t.Fatalf("pre 不对：%v", got)
	}
	if got := registry.ForEvent(HookEventStop); len(got) != 1 || got[0].Name != "stop" {
		t.Fatalf("stop 不对：%v", got)
	}
	// 未注册的事件
	if got := registry.ForEvent(HookEventSessionStart); len(got) != 0 {
		t.Fatalf("应是空：%v", got)
	}
}

func TestHookRegistryAllAndClear(t *testing.T) {
	registry := NewHookRegistry()
	registry.Add(Hook{Event: HookEventPreToolUse, Name: "a"})
	registry.Add(Hook{Event: HookEventStop, Name: "b"})

	if got := len(registry.All()); got != 2 {
		t.Fatalf("应有 2 条：%d", got)
	}
	if got := registry.Count(); got != 2 {
		t.Fatalf("计数不对：%d", got)
	}

	registry.Clear()

	if got := registry.Count(); got != 0 {
		t.Fatalf("清空后应是 0：%d", got)
	}
}

// ---------- 钩子 ----------

// **命令优先**。
func TestHookTarget(t *testing.T) {
	if got := (Hook{Command: "ls", URL: "https://x"}).Target(); got != "ls" {
		t.Fatalf("应命令优先：%q", got)
	}
	if got := (Hook{URL: "https://x"}).Target(); got != "https://x" {
		t.Fatalf("应是 URL：%q", got)
	}
	if got := (Hook{}).Target(); got != "" {
		t.Fatalf("应是空：%q", got)
	}
}

// **无 matcher 总是命中**。
func TestHookMatchesHookSubject(t *testing.T) {
	// 无 matcher
	hook := Hook{Name: "h"}
	if !hook.MatchesHookSubject("anything") {
		t.Fatal("无 matcher 应总是命中")
	}

	// 有 matcher 且编译
	compiled := mustCompile(t, `^read_`)
	hook = Hook{Matcher: `^read_`, MatcherRe: compiled}
	if !hook.MatchesHookSubject("read_file") {
		t.Fatal("应命中 read_file")
	}
	if hook.MatchesHookSubject("write_file") {
		t.Fatal("不该命中 write_file")
	}

	// **有 matcher 但没编译 → 仍命中**（多触发而非漏触发）
	hook = Hook{Matcher: `^read_`}
	if !hook.MatchesHookSubject("write_file") {
		t.Fatal("未编译时应命中")
	}
}

// mustCompile 编译一个正则，失败则终止测试。
func mustCompile(t *testing.T, pattern string) *regexp.Regexp {
	t.Helper()
	compiled, err := regexp.Compile(pattern)
	if err != nil {
		t.Fatalf("正则不对：%v", err)
	}
	return compiled
}

// ---------- 参数解析 ----------

// **字符串尝试 JSON，失败返回原串**。
func TestParseHookArguments(t *testing.T) {
	// **JSON 字符串 → 解析成对象**
	toolCall := map[string]any{"arguments": `{"path":"a.txt"}`}
	parsed := ParseHookArguments(toolCall)

	dict, ok := parsed.(map[string]any)
	if !ok {
		t.Fatalf("应解析成对象：%T", parsed)
	}
	if dict["path"] != "a.txt" {
		t.Fatalf("内容不对：%v", dict)
	}

	// **非 JSON 字符串 → 原字符串**
	toolCall = map[string]any{"arguments": "not json"}
	if got := ParseHookArguments(toolCall); got != "not json" {
		t.Fatalf("应返回原串：%v", got)
	}

	// **非字符串 → 原值**
	toolCall = map[string]any{"arguments": map[string]any{"a": 1}}
	if got, ok := ParseHookArguments(toolCall).(map[string]any); !ok || got["a"] != 1 {
		t.Fatalf("应原样返回：%v", got)
	}

	// **缺失 → nil**
	if got := ParseHookArguments(map[string]any{}); got != nil {
		t.Fatalf("缺失应是 nil：%v", got)
	}
}

// ---------- 结果标签 ----------

// **超时优先**。
func TestHookOutcomeLabel(t *testing.T) {
	if got := HookOutcomeLabel(true, false); got != "timeout" {
		t.Fatalf("应是 timeout：%q", got)
	}
	// **超时且 success 为真也报 timeout**（矛盾数据时超时更有用）
	if got := HookOutcomeLabel(true, true); got != "timeout" {
		t.Fatalf("超时应优先：%q", got)
	}
	if got := HookOutcomeLabel(false, false); got != "error" {
		t.Fatalf("应是 error：%q", got)
	}
	if got := HookOutcomeLabel(false, true); got != "ok" {
		t.Fatalf("应是 ok：%q", got)
	}
}

// ---------- 守卫决定提取 ----------

// **四支**。
func TestDecisionOf(t *testing.T) {
	// 1. **不成功 → 无决定**
	if _, ok := DecisionOf(false, map[string]any{"decision": "deny"}); ok {
		t.Fatal("失败不该有决定")
	}

	// 2. **output 为 nil → 无决定**
	if _, ok := DecisionOf(true, nil); ok {
		t.Fatal("nil 不该有决定")
	}

	// 3. **deny**
	decision, ok := DecisionOf(true, map[string]any{"decision": "deny", "reason": "no"})
	if !ok {
		t.Fatal("应有决定")
	}
	if decision.Kind != HookDecisionDeny || decision.Reason != "no" {
		t.Fatalf("内容不对：%+v", decision)
	}

	// **block（decision 字段）**
	decision, ok = DecisionOf(true, map[string]any{"decision": "block"})
	if !ok || decision.Kind != HookDecisionDeny {
		t.Fatalf("block 应是 deny：%+v", decision)
	}

	// **block（布尔字段）**
	decision, ok = DecisionOf(true, map[string]any{"block": true})
	if !ok || decision.Kind != HookDecisionDeny {
		t.Fatalf("block:true 应是 deny：%+v", decision)
	}

	// 4. **ask**
	decision, ok = DecisionOf(true, map[string]any{"decision": "ask"})
	if !ok || decision.Kind != HookDecisionAsk {
		t.Fatalf("应是 ask：%+v", decision)
	}

	// 无决定字段
	if _, ok := DecisionOf(true, map[string]any{"other": 1}); ok {
		t.Fatal("不该有决定")
	}
}

// **原因的三级回退**。
func TestDecisionOfReasonFallback(t *testing.T) {
	// reason 优先
	decision, _ := DecisionOf(true, map[string]any{
		"decision": "deny", "reason": "from-reason", "message": "from-message",
	})
	if decision.Reason != "from-reason" {
		t.Fatalf("应 reason 优先：%q", decision.Reason)
	}

	// **reason 为空 → message**
	decision, _ = DecisionOf(true, map[string]any{
		"decision": "deny", "reason": "", "message": "from-message",
	})
	if decision.Reason != "from-message" {
		t.Fatalf("应退到 message：%q", decision.Reason)
	}

	// **都空 → 固定文案**
	decision, _ = DecisionOf(true, map[string]any{"decision": "deny"})
	if decision.Reason != "denied by hook" {
		t.Fatalf("应用固定文案：%q", decision.Reason)
	}

	// ask 的固定文案不同
	decision, _ = DecisionOf(true, map[string]any{"decision": "ask"})
	if decision.Reason != "hook requests confirmation" {
		t.Fatalf("ask 文案不对：%q", decision.Reason)
	}
}

// **`block: false` 不算拒绝**。
func TestDecisionOfBlockFalse(t *testing.T) {
	if _, ok := DecisionOf(true, map[string]any{"block": false}); ok {
		t.Fatal("block:false 不该有决定")
	}
	// **非布尔的 block 也不算**
	if _, ok := DecisionOf(true, map[string]any{"block": "true"}); ok {
		t.Fatal("字符串 true 不该算")
	}
}

// ---------- 注册校验 ----------

// **六道**。
func TestValidateHookRegistration(t *testing.T) {
	allowAll := HookRegisterPolicy{AllowUserDefined: true}

	// 1. **未知事件**
	reason, ok := ValidateHookRegistration(HookRegisterInput{
		Event: "Unknown", Handler: HookHandlerPython,
	}, allowAll)
	if ok {
		t.Fatal("应被拒")
	}
	if !strings.Contains(reason, "unknown event") {
		t.Fatalf("消息不对：%q", reason)
	}

	// 2. **未知 handler**
	reason, ok = ValidateHookRegistration(HookRegisterInput{
		Event: HookEventStop, Handler: "shell",
	}, allowAll)
	if ok || !strings.Contains(reason, "unknown handler") {
		t.Fatalf("应有 handler 错误：%q %v", reason, ok)
	}

	// 3. **command 策略**
	reason, ok = ValidateHookRegistration(HookRegisterInput{
		Event: HookEventStop, Handler: HookHandlerCommand,
	}, HookRegisterPolicy{
		AllowUserDefined: true, CommandPolicyError: "command blocked",
	})
	if ok || reason != "command blocked" {
		t.Fatalf("应有策略错误：%q %v", reason, ok)
	}

	// **webhook 策略**
	reason, ok = ValidateHookRegistration(HookRegisterInput{
		Event: HookEventStop, Handler: HookHandlerWebhook,
	}, HookRegisterPolicy{
		AllowUserDefined: true, WebhookPolicyError: "url blocked",
	})
	if ok || reason != "url blocked" {
		t.Fatalf("应有策略错误：%q %v", reason, ok)
	}

	// 4. **matcher 在非工具事件上**
	reason, ok = ValidateHookRegistration(HookRegisterInput{
		Event: HookEventSessionStart, Handler: HookHandlerPython, Matcher: "^x",
	}, allowAll)
	if ok || !strings.Contains(reason, "only valid on tool events") {
		t.Fatalf("应拒 matcher：%q %v", reason, ok)
	}

	// 5. **非法正则**
	reason, ok = ValidateHookRegistration(HookRegisterInput{
		Event: HookEventPreToolUse, Handler: HookHandlerPython, Matcher: "[",
	}, allowAll)
	if ok || !strings.Contains(reason, "invalid matcher regex") {
		t.Fatalf("应拒正则：%q %v", reason, ok)
	}

	// 6. **用户钩子被禁**
	reason, ok = ValidateHookRegistration(HookRegisterInput{
		Event: HookEventStop, Handler: HookHandlerPython, Owner: HookOwnerUser,
	}, HookRegisterPolicy{AllowUserDefined: false})
	if ok || !strings.Contains(reason, "hooks_allow_user_defined") {
		t.Fatalf("应拒用户钩子：%q %v", reason, ok)
	}

	// 通过
	if _, ok := ValidateHookRegistration(HookRegisterInput{
		Event: HookEventPreToolUse, Handler: HookHandlerPython, Matcher: "^read_",
	}, allowAll); !ok {
		t.Fatal("应通过")
	}
}

// **第 6 道在最后**：允许用户钩子时其他检查仍然生效。
func TestValidateHookRegistrationOwnerLast(t *testing.T) {
	// 用户钩子 + 未知事件 → 报未知事件（第 1 道）
	reason, ok := ValidateHookRegistration(HookRegisterInput{
		Event: "Unknown", Handler: HookHandlerPython, Owner: HookOwnerUser,
	}, HookRegisterPolicy{AllowUserDefined: false})

	if ok {
		t.Fatal("应被拒")
	}
	if !strings.Contains(reason, "unknown event") {
		t.Fatalf("应优先报事件错误：%q", reason)
	}
}

// **允许用户钩子时通过**。
func TestValidateHookRegistrationUserAllowed(t *testing.T) {
	_, ok := ValidateHookRegistration(HookRegisterInput{
		Event: HookEventStop, Handler: HookHandlerPython, Owner: HookOwnerUser,
	}, HookRegisterPolicy{AllowUserDefined: true})

	if !ok {
		t.Fatal("应通过")
	}
}

// **deployment 钩子不受用户开关影响**。
func TestValidateHookRegistrationDeployment(t *testing.T) {
	_, ok := ValidateHookRegistration(HookRegisterInput{
		Event: HookEventStop, Handler: HookHandlerPython, Owner: HookOwnerDeployment,
	}, HookRegisterPolicy{AllowUserDefined: false})

	if !ok {
		t.Fatal("deployment 钩子不该受开关影响")
	}
}

// 空 matcher 跳过第 4、5 道。
func TestValidateHookRegistrationEmptyMatcher(t *testing.T) {
	// **SessionStart 上空的 matcher 是合法的**
	_, ok := ValidateHookRegistration(HookRegisterInput{
		Event: HookEventSessionStart, Handler: HookHandlerPython, Matcher: "",
	}, HookRegisterPolicy{AllowUserDefined: true})

	if !ok {
		t.Fatal("空 matcher 应通过")
	}
}

// ---------- 描述 ----------

func TestDescribeHookRegistry(t *testing.T) {
	if got := DescribeHookRegistry(nil); !strings.Contains(got, "none") {
		t.Fatalf("应说无：%q", got)
	}

	registry := NewHookRegistry()
	if got := DescribeHookRegistry(registry); !strings.Contains(got, "empty") {
		t.Fatalf("应说空：%q", got)
	}

	registry.Add(Hook{Event: HookEventStop, Name: "a"})
	if got := DescribeHookRegistry(registry); !strings.Contains(got, "1 hook") {
		t.Fatalf("应含数量：%q", got)
	}
}

func TestDescribeHookDecision(t *testing.T) {
	desc := DescribeHookDecision(HookDecision{Kind: HookDecisionDeny, Reason: "nope"})

	if !strings.Contains(desc, "deny") || !strings.Contains(desc, "nope") {
		t.Fatalf("描述不对：%q", desc)
	}
}

// ---------- 端到端 ----------

// 一次钩子注册的完整校验链。
func TestHookRegistrationEndToEnd(t *testing.T) {
	registry := NewHookRegistry()

	// 1. **matcher 校验通过**
	input := HookRegisterInput{
		Event: HookEventPreToolUse, Name: "guard-rm",
		Owner: HookOwnerDeployment, Handler: HookHandlerCommand,
		Matcher: `^run_command$`, Command: "check-rm.sh",
	}
	if reason, ok := ValidateHookRegistration(input, HookRegisterPolicy{}); !ok {
		t.Fatalf("应通过：%q", reason)
	}

	// 2. **注册**
	compiled := mustCompile(t, input.Matcher)
	registry.Add(Hook{
		Event: input.Event, Name: input.Name, Owner: input.Owner,
		Matcher: input.Matcher, MatcherRe: compiled,
		Handler: input.Handler, Command: input.Command,
	})

	// 3. **匹配**
	hooks := registry.ForEvent(HookEventPreToolUse)
	if len(hooks) != 1 {
		t.Fatalf("应有 1 条：%d", len(hooks))
	}
	if !hooks[0].MatchesHookSubject("run_command") {
		t.Fatal("应命中")
	}
	if hooks[0].MatchesHookSubject("read_file") {
		t.Fatal("不该命中")
	}

	// 4. **命令策略拒 → 不注册**
	bad := HookRegisterInput{
		Event: HookEventPreToolUse, Name: "bad",
		Handler: HookHandlerCommand, Command: "rm -rf /",
	}
	if _, ok := ValidateHookRegistration(bad, HookRegisterPolicy{
		CommandPolicyError: "dangerous command",
	}); ok {
		t.Fatal("应被拒")
	}

	// 5. 注册表没变
	if got := registry.Count(); got != 1 {
		t.Fatalf("应仍是 1 条：%d", got)
	}
}

// 守卫决定的完整链。
func TestHookGuardDecisionEndToEnd(t *testing.T) {
	// 钩子返回拒绝
	decision, ok := DecisionOf(true, map[string]any{
		"decision": "deny", "reason": "rm -rf is not allowed",
	})
	if !ok {
		t.Fatal("应有决定")
	}

	// **构造守卫决定**
	guard, err := NewHookDecision(decision.Reason, decision.Kind)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if guard.Kind != HookDecisionDeny {
		t.Fatalf("应是 deny：%q", guard.Kind)
	}

	// **描述**
	desc := DescribeHookDecision(guard)
	if !strings.Contains(desc, "rm -rf") {
		t.Fatalf("应含原因：%q", desc)
	}

	// **试图构造 allow → 失败**
	if _, err := NewHookDecision("ok", "allow"); err == nil {
		t.Fatal("allow 应被拒")
	}
}
