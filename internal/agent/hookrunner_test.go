package agent

import (
	"strings"
	"testing"
)

func TestHookRunnerConstants(t *testing.T) {
	if HookMaxMemoryMB != 128 {
		t.Fatalf("内存上限应为 128，实际 %d", HookMaxMemoryMB)
	}
	if HookMaxCPUSeconds != 5.0 {
		t.Fatalf("CPU 上限应为 5.0，实际 %v", HookMaxCPUSeconds)
	}
	if MaxHookOutputBytes != 262144 {
		t.Fatalf("输出上限应为 262144，实际 %d", MaxHookOutputBytes)
	}
	// **阻断码是 2 不是 1**
	if BlockExitCode != 2 {
		t.Fatalf("阻断码应为 2，实际 %d", BlockExitCode)
	}
	if MaxWebhookBytes != 65536 {
		t.Fatalf("webhook 上限应为 65536，实际 %d", MaxWebhookBytes)
	}
	if MaxStderrTailChars != 1000 {
		t.Fatalf("stderr 尾部应为 1000，实际 %d", MaxStderrTailChars)
	}
}

// ---------- 引号处理 ----------

func TestStripWrappingQuotes(t *testing.T) {
	if got := StripWrappingQuotes(`"quoted"`); got != "quoted" {
		t.Fatalf("应去双引号：%q", got)
	}
	if got := StripWrappingQuotes(`'single'`); got != "single" {
		t.Fatalf("应去单引号：%q", got)
	}
	// 不成对不去
	if got := StripWrappingQuotes(`"mixed'`); got != `"mixed'` {
		t.Fatalf("不成对不该去：%q", got)
	}
	// 太短
	if got := StripWrappingQuotes(`"`); got != `"` {
		t.Fatalf("单字符不该去：%q", got)
	}
	if got := StripWrappingQuotes(""); got != "" {
		t.Fatalf("空串：%q", got)
	}
}

// ---------- 命令切分 ----------

func TestSplitHookCommand(t *testing.T) {
	// 简单切分
	parts, reason := SplitHookCommand("git status --short", true)
	if reason != "" {
		t.Fatalf("不该报错：%q", reason)
	}
	if len(parts) != 3 {
		t.Fatalf("应有 3 个：%v", parts)
	}
	if parts[0] != "git" || parts[2] != "--short" {
		t.Fatalf("参数不对：%v", parts)
	}
}

// **双引号保持为一整个参数**。
func TestSplitHookCommandQuoted(t *testing.T) {
	parts, reason := SplitHookCommand(`echo "hello world"`, true)
	if reason != "" {
		t.Fatalf("不该报错：%q", reason)
	}
	if len(parts) != 2 {
		t.Fatalf("应有 2 个：%v", parts)
	}
	if parts[1] != "hello world" {
		t.Fatalf("引号内应保持：%q", parts[1])
	}
}

// 单引号不解释转义。
func TestSplitHookCommandSingleQuote(t *testing.T) {
	parts, _ := SplitHookCommand(`echo 'a\nb'`, true)

	if parts[1] != `a\nb` {
		t.Fatalf("单引号内不该转义：%q", parts[1])
	}
}

// 双引号内反斜杠转义。
func TestSplitHookCommandEscapes(t *testing.T) {
	parts, _ := SplitHookCommand(`echo "a\"b"`, true)

	if parts[1] != `a"b` {
		t.Fatalf("应转义引号：%q", parts[1])
	}
}

// **未闭合引号要报错**。
func TestSplitHookCommandUnclosed(t *testing.T) {
	for _, command := range []string{`echo "unclosed`, `echo 'unclosed`} {
		_, reason := SplitHookCommand(command, true)
		if reason == "" {
			t.Errorf("%q 应报错", command)
		}
		if !strings.Contains(reason, "closing quotation") {
			t.Errorf("应说明：%q", reason)
		}
	}
}

// 空命令。
func TestSplitHookCommandEmpty(t *testing.T) {
	for _, command := range []string{"", "   ", "\t"} {
		_, reason := SplitHookCommand(command, true)
		if reason != "empty command" {
			t.Errorf("%q 应是空命令：%q", command, reason)
		}
	}
}

// **非 posix 模式会去成对引号**。
func TestSplitHookCommandWindows(t *testing.T) {
	parts, reason := SplitHookCommand(`"C:\Program Files\git.exe" status`, false)
	if reason != "" {
		t.Fatalf("不该报错：%q", reason)
	}
	if len(parts) != 2 {
		t.Fatalf("应有 2 个：%v", parts)
	}
	// 应去掉引号
	if strings.HasPrefix(parts[0], `"`) {
		t.Fatalf("应去引号：%q", parts[0])
	}
}

// 多个空格不产生空参数。
func TestSplitHookCommandWhitespace(t *testing.T) {
	parts, _ := SplitHookCommand("git    status", true)

	if len(parts) != 2 {
		t.Fatalf("应是 2 个：%v", parts)
	}
}

// ---------- CSV ----------

func TestCSVEntries(t *testing.T) {
	// 正常
	entries := CSVEntries("git,node,python")
	if len(entries) != 3 {
		t.Fatalf("应有 3 个：%v", entries)
	}

	// 去空白与空项
	entries = CSVEntries(" git , , node ,")
	if len(entries) != 2 {
		t.Fatalf("应剩 2 个：%v", entries)
	}
	if entries[0] != "git" || entries[1] != "node" {
		t.Fatalf("没去空白：%v", entries)
	}

	// 空配置
	if entries := CSVEntries(""); len(entries) != 0 {
		t.Fatalf("空配置应返回空：%v", entries)
	}
}

// ---------- 可执行文件身份 ----------

func TestExeIdentity(t *testing.T) {
	isAbs := func(token string) bool { return strings.HasPrefix(token, "/") }
	absIdentity := func(token string) string { return "ABS:" + strings.ToLower(token) }
	normalize := func(token string) string { return "NORM:" + token }

	// 绝对路径走 absIdentity
	if got := ExeIdentity("/usr/bin/git", isAbs, absIdentity, normalize); got != "ABS:/usr/bin/git" {
		t.Fatalf("绝对路径不对：%q", got)
	}

	// 裸名走 normalize
	if got := ExeIdentity("git", isAbs, absIdentity, normalize); got != "NORM:git" {
		t.Fatalf("裸名不对：%q", got)
	}

	// nil 函数不 panic
	if got := ExeIdentity("git", nil, nil, nil); got != "git" {
		t.Fatalf("应返回原值：%q", got)
	}
}

// ---------- 命令策略 ----------

// makePolicy 构造一个允许 git 的策略。
func makePolicy() HookRunnerPolicy {
	return HookRunnerPolicy{
		AllowCommands:    true,
		CommandAllowlist: "git,node",
	}
}

func noAbs(string) bool                     { return false }
func identityNormalize(token string) string { return token }

func TestCommandPolicyErrorAllowed(t *testing.T) {
	policy := makePolicy()

	reason := CommandPolicyError("git status", policy, true, noAbs, nil, identityNormalize)

	if reason != "" {
		t.Fatalf("应允许：%q", reason)
	}
}

// **开关关闭 → 拒绝**。
func TestCommandPolicyErrorDisabled(t *testing.T) {
	policy := makePolicy()
	policy.AllowCommands = false

	reason := CommandPolicyError("git status", policy, true, noAbs, nil, identityNormalize)

	if !strings.Contains(reason, "disabled") {
		t.Fatalf("应说明关闭：%q", reason)
	}
}

// **允许列表为空 → 拒绝**（fail-closed）。
func TestCommandPolicyErrorEmptyAllowlist(t *testing.T) {
	policy := HookRunnerPolicy{AllowCommands: true}

	reason := CommandPolicyError("git status", policy, true, noAbs, nil, identityNormalize)

	if !strings.Contains(reason, "allowlist is empty") {
		t.Fatalf("应说明列表为空：%q", reason)
	}
	// **不是「允许全部」**
	if reason == "" {
		t.Fatal("空列表不该允许")
	}
}

// 不在列表 → 拒绝。
func TestCommandPolicyErrorNotAllowed(t *testing.T) {
	policy := makePolicy()

	reason := CommandPolicyError("curl http://x", policy, true, noAbs, nil, identityNormalize)

	if !strings.Contains(reason, "not in hooks_command_allowlist") {
		t.Fatalf("应说明：%q", reason)
	}
	if !strings.Contains(reason, "curl") {
		t.Fatalf("应含命令名：%q", reason)
	}
}

// 命令语法错 → 拒绝。
func TestCommandPolicyErrorSyntax(t *testing.T) {
	policy := makePolicy()

	reason := CommandPolicyError(`git "unclosed`, policy, true, noAbs, nil, identityNormalize)

	if !strings.Contains(reason, "closing quotation") {
		t.Fatalf("应说明语法错：%q", reason)
	}
}

// ---------- stderr 尾部 ----------

// **取最后 1000 字符**。
func TestStderrTail(t *testing.T) {
	// 短文本原样
	if got := StderrTail("短错误"); got != "短错误" {
		t.Fatalf("不该截断：%q", got)
	}

	// 长文本取尾部
	long := strings.Repeat("a", 2000) + "TAIL"
	got := StderrTail(long)

	if !strings.HasSuffix(got, "TAIL") {
		t.Fatalf("应保留尾部：%q", got[len(got)-20:])
	}
	if len([]rune(got)) != MaxStderrTailChars {
		t.Fatalf("应是 %d 字符，实际 %d", MaxStderrTailChars, len([]rune(got)))
	}

	// 空文本
	if got := StderrTail(""); got != "" {
		t.Fatalf("空应返回空：%q", got)
	}
}

// ---------- 退出码解释 ----------

// **退出 2 = 阻断，且算钩子成功**。
func TestInterpretCommandExitBlock(t *testing.T) {
	outcome := InterpretCommandExit(BlockExitCode, "", "危险命令", false, 100)

	if !outcome.Success {
		t.Fatal("阻断应算钩子成功")
	}
	output := outcome.Output.(map[string]any)
	if output["decision"] != "deny" {
		t.Fatalf("应是否决：%v", output)
	}
	if output["reason"] != "危险命令" {
		t.Fatalf("原因不对：%v", output)
	}
	if outcome.HasExitCode != true || outcome.ExitCode != BlockExitCode {
		t.Fatalf("退出码不对：%+v", outcome)
	}
}

// 阻断但没给 stderr 时用占位原因。
func TestInterpretCommandExitBlockNoStderr(t *testing.T) {
	outcome := InterpretCommandExit(BlockExitCode, "", "", false, 50)

	output := outcome.Output.(map[string]any)
	if output["reason"] != "blocked by hook command" {
		t.Fatalf("应用占位：%v", output)
	}
}

// 其他非 0 = 失败。
func TestInterpretCommandExitFailure(t *testing.T) {
	outcome := InterpretCommandExit(1, "", "出错", false, 100)

	if outcome.Success {
		t.Fatal("应失败")
	}
	if !strings.Contains(outcome.Error, "exited 1") {
		t.Fatalf("应含退出码：%q", outcome.Error)
	}
	if !strings.Contains(outcome.Error, "出错") {
		t.Fatalf("应含 stderr：%q", outcome.Error)
	}
}

// 退出 0 + JSON stdout。
func TestInterpretCommandExitSuccessJSON(t *testing.T) {
	outcome := InterpretCommandExit(0, `{"decision":"allow"}`, "", false, 100)

	if !outcome.Success {
		t.Fatal("应成功")
	}
	output := outcome.Output.(map[string]any)
	if output["decision"] != "allow" {
		t.Fatalf("输出不对：%v", output)
	}
}

// **非 JSON 的 stdout 不算错误**。
func TestInterpretCommandExitSuccessNonJSON(t *testing.T) {
	outcome := InterpretCommandExit(0, "人类可读日志", "", false, 100)

	if !outcome.Success {
		t.Fatal("应成功")
	}
	if outcome.Output != nil {
		t.Fatalf("输出应为空：%v", outcome.Output)
	}
}

// 空 stdout。
func TestInterpretCommandExitSuccessEmpty(t *testing.T) {
	outcome := InterpretCommandExit(0, "", "", false, 100)

	if !outcome.Success {
		t.Fatal("应成功")
	}
	if outcome.Output != nil {
		t.Fatalf("输出应为空：%v", outcome.Output)
	}
}

// 截断标记要透传。
func TestInterpretCommandExitTruncated(t *testing.T) {
	outcome := InterpretCommandExit(0, "", "", true, 100)

	if !outcome.Truncated {
		t.Fatal("应标记截断")
	}
}

// ---------- webhook ----------

func makeWebhookPolicy() HookRunnerPolicy {
	return HookRunnerPolicy{
		AllowWebhooks:    true,
		WebhookAllowlist: "hooks.example.com,api.test.org",
	}
}

func TestWebhookTargetErrorAllowed(t *testing.T) {
	policy := makeWebhookPolicy()

	reason := WebhookTargetError("https://hooks.example.com/notify", policy)

	if reason != "" {
		t.Fatalf("应允许：%q", reason)
	}
}

// **开关关闭 → 拒绝**。
func TestWebhookTargetErrorDisabled(t *testing.T) {
	policy := makeWebhookPolicy()
	policy.AllowWebhooks = false

	reason := WebhookTargetError("https://hooks.example.com/x", policy)

	if !strings.Contains(reason, "disabled") {
		t.Fatalf("应说明关闭：%q", reason)
	}
}

// **允许列表为空 → 拒绝**（fail-closed）。
func TestWebhookTargetErrorEmptyAllowlist(t *testing.T) {
	policy := HookRunnerPolicy{AllowWebhooks: true}

	reason := WebhookTargetError("https://hooks.example.com/x", policy)

	if !strings.Contains(reason, "allowlist is empty") {
		t.Fatalf("应说明：%q", reason)
	}
}

// 主机不在列表。
func TestWebhookTargetErrorNotAllowed(t *testing.T) {
	policy := makeWebhookPolicy()

	reason := WebhookTargetError("https://evil.com/x", policy)

	if !strings.Contains(reason, "not in hooks_webhook_allowlist") {
		t.Fatalf("应说明：%q", reason)
	}
	if !strings.Contains(reason, "evil.com") {
		t.Fatalf("应含主机名：%q", reason)
	}
}

// 无主机名。
func TestWebhookTargetErrorNoHost(t *testing.T) {
	policy := makeWebhookPolicy()

	reason := WebhookTargetError("not-a-url", policy)

	if !strings.Contains(reason, "invalid webhook url") {
		t.Fatalf("应说明：%q", reason)
	}
}

// 大小写不敏感。
func TestWebhookTargetErrorCase(t *testing.T) {
	policy := makeWebhookPolicy()

	reason := WebhookTargetError("https://HOOKS.Example.COM/x", policy)

	if reason != "" {
		t.Fatalf("应大小写不敏感：%q", reason)
	}
}

// ---------- webhook 载荷 ----------

// **只发四个字段**。
func TestWebhookPayload(t *testing.T) {
	context := map[string]any{
		"event":          HookEventPreToolUse,
		"tool_name":      "write_file",
		"ok":             true,
		"tool_arguments": map[string]any{"path": "a.txt"},
		"tool_result":    "敏感结果",
		"session_id":     "s1",
	}

	payload := WebhookPayload(context, "2026-01-01T00:00:00Z")

	if payload["event"] != HookEventPreToolUse {
		t.Fatalf("event 不对：%v", payload)
	}
	if payload["ts"] != "2026-01-01T00:00:00Z" {
		t.Fatalf("ts 不对：%v", payload)
	}
	if payload["tool_name"] != "write_file" {
		t.Fatalf("tool_name 不对：%v", payload)
	}
	if payload["ok"] != true {
		t.Fatalf("ok 不对：%v", payload)
	}

	// **不该带参数与结果**
	if _, exists := payload["tool_arguments"]; exists {
		t.Fatalf("不该发参数：%v", payload)
	}
	if _, exists := payload["tool_result"]; exists {
		t.Fatalf("不该发结果：%v", payload)
	}
	if _, exists := payload["session_id"]; exists {
		t.Fatalf("不该发会话：%v", payload)
	}
}

// 可选字段缺失时省略。
func TestWebhookPayloadMinimal(t *testing.T) {
	payload := WebhookPayload(map[string]any{}, "ts")

	if len(payload) != 2 {
		t.Fatalf("应只有 event 与 ts：%v", payload)
	}
}

// ---------- 结果字典 ----------

func TestHookOutcomeFullDict(t *testing.T) {
	outcome := HookOutcomeFull{
		Success:     true,
		Output:      map[string]any{"k": "v"},
		ExitCode:    0,
		HasExitCode: true,
		Truncated:   true,
	}

	dict := outcome.Dict()
	if dict["success"] != true {
		t.Fatalf("success 不对：%v", dict)
	}
	if dict["exit_code"] != 0 {
		t.Fatalf("exit_code 不对：%v", dict)
	}
	// **截断也要说明**
	if dict["truncated"] != true {
		t.Fatalf("truncated 不对：%v", dict)
	}

	// 没有退出码时不输出
	noExit := HookOutcomeFull{}
	if _, exists := noExit.Dict()["exit_code"]; exists {
		t.Fatal("不该有 exit_code")
	}
}

func TestDescribeHookRunnerOutcome(t *testing.T) {
	// 超时
	desc := DescribeHookRunnerOutcome(HookOutcomeFull{TimedOut: true})
	if !strings.Contains(desc, "timed out") {
		t.Fatalf("应说明超时：%q", desc)
	}

	// 失败
	desc = DescribeHookRunnerOutcome(HookOutcomeFull{Error: "出错了"})
	if !strings.Contains(desc, "failed") {
		t.Fatalf("应说明失败：%q", desc)
	}

	// 截断
	desc = DescribeHookRunnerOutcome(HookOutcomeFull{Success: true, Truncated: true})
	if !strings.Contains(desc, "truncated") {
		t.Fatalf("应说明截断：%q", desc)
	}

	// 正常
	desc = DescribeHookRunnerOutcome(HookOutcomeFull{Success: true})
	if !strings.Contains(desc, "succeeded") {
		t.Fatalf("应说明成功：%q", desc)
	}
}

// ---------- 端到端 ----------

// 命令钩子的完整链路：策略 → 解析 → 退出码解释。
func TestHookRunnerCommandEndToEnd(t *testing.T) {
	policy := makePolicy()

	// 1. 策略检查通过
	if reason := CommandPolicyError("git status", policy, true, noAbs, nil, identityNormalize); reason != "" {
		t.Fatalf("应允许：%q", reason)
	}

	// 2. 解析
	argv, reason := SplitHookCommand("git status --short", true)
	if reason != "" {
		t.Fatalf("解析失败：%q", reason)
	}
	if len(argv) != 3 {
		t.Fatalf("参数不对：%v", argv)
	}

	// 3. 解释退出码——阻断
	outcome := InterpretCommandExit(2, "", "检测到危险操作", false, 150)

	if !outcome.Success {
		t.Fatal("阻断应算成功")
	}
	output := outcome.Output.(map[string]any)
	if output["decision"] != "deny" {
		t.Fatalf("应是否决：%v", output)
	}
}

// webhook 的完整链路：策略 → 载荷。
func TestHookRunnerWebhookEndToEnd(t *testing.T) {
	policy := makeWebhookPolicy()

	// 1. 目标检查通过
	if reason := WebhookTargetError("https://hooks.example.com/notify", policy); reason != "" {
		t.Fatalf("应允许：%q", reason)
	}

	// 2. 构造载荷
	context := map[string]any{
		"event":     HookEventPostToolUse,
		"tool_name": "read_file",
		"ok":        true,
	}
	payload := WebhookPayload(context, "2026-01-01T12:00:00Z")

	// 3. 验证
	if payload["event"] != HookEventPostToolUse {
		t.Fatalf("event 不对：%v", payload)
	}
	if payload["tool_name"] != "read_file" {
		t.Fatalf("tool_name 不对：%v", payload)
	}
	if len(payload) != 4 {
		t.Fatalf("应是 4 个字段：%v", payload)
	}
}

// 两种钩子的 fail-closed 立场一致。
func TestHookRunnerFailClosed(t *testing.T) {
	// 命令：空允许列表拒绝
	commandPolicy := HookRunnerPolicy{AllowCommands: true}
	if reason := CommandPolicyError("anything", commandPolicy, true, noAbs, nil, identityNormalize); reason == "" {
		t.Fatal("命令空列表应拒绝")
	}

	// webhook：空允许列表拒绝
	webhookPolicy := HookRunnerPolicy{AllowWebhooks: true}
	if reason := WebhookTargetError("https://any.com/x", webhookPolicy); reason == "" {
		t.Fatal("webhook 空列表应拒绝")
	}
}
