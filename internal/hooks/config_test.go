package hooks

import (
	"strings"
	"testing"
)

func TestHookConfigConstants(t *testing.T) {
	if MaxHookFileBytes != 1<<20 {
		t.Fatalf("文件上限不对：%d", MaxHookFileBytes)
	}
	if MaxHooksPerLoad != 64 {
		t.Fatalf("单次上限不对：%d", MaxHooksPerLoad)
	}
	if MaxHookCodeBytes != 64<<10 {
		t.Fatalf("代码上限不对：%d", MaxHookCodeBytes)
	}
	if MaxHookCommandBytes != 64<<10 {
		t.Fatalf("命令上限不对：%d", MaxHookCommandBytes)
	}
	if MaxHookURLChars != 2048 {
		t.Fatalf("URL 上限不对：%d", MaxHookURLChars)
	}
	if MaxHookMatcherChars != 256 {
		t.Fatalf("matcher 上限不对：%d", MaxHookMatcherChars)
	}
	if HookConfigEvent != "*" {
		t.Fatalf("配置事件名不对：%q", HookConfigEvent)
	}
	if HookConfigName != "<config>" {
		t.Fatalf("配置钩子名不对：%q", HookConfigName)
	}
}

// ---------- 组校验 ----------

// **五道**。
func TestValidateHookGroup(t *testing.T) {
	validEntry := map[string]any{"hooks": []any{}}

	// 1. **entry 非对象**
	reason, ok := ValidateHookGroup(HookEventStop, nil, "", 1)
	if ok || !strings.Contains(reason, "not an object") {
		t.Fatalf("应拒：%q %v", reason, ok)
	}

	// 2. **matcher 超长**
	longMatcher := strings.Repeat("x", MaxHookMatcherChars+1)
	reason, ok = ValidateHookGroup(HookEventPreToolUse, validEntry, longMatcher, 1)
	if ok || !strings.Contains(reason, "exceeds") {
		t.Fatalf("应拒超长 matcher：%q %v", reason, ok)
	}

	// 3. **matcher 在非工具事件上**
	reason, ok = ValidateHookGroup(HookEventStop, validEntry, "^x", 1)
	if ok || !strings.Contains(reason, "only valid on tool events") {
		t.Fatalf("应拒：%q %v", reason, ok)
	}

	// 4. **非法正则**
	reason, ok = ValidateHookGroup(HookEventPreToolUse, validEntry, "[", 1)
	if ok || !strings.Contains(reason, "invalid matcher regex") {
		t.Fatalf("应拒：%q %v", reason, ok)
	}

	// 5. **hooks 为空**
	reason, ok = ValidateHookGroup(HookEventStop, validEntry, "", 0)
	if ok || !strings.Contains(reason, "non-empty") {
		t.Fatalf("应拒空数组：%q %v", reason, ok)
	}

	// 通过
	if _, ok := ValidateHookGroup(HookEventStop, validEntry, "", 1); !ok {
		t.Fatal("应通过")
	}
}

// **恰好 256 字符的 matcher 合法**。
func TestValidateHookGroupMatcherBoundary(t *testing.T) {
	exact := strings.Repeat("a", MaxHookMatcherChars)

	reason, ok := ValidateHookGroup(HookEventPreToolUse,
		map[string]any{}, exact, 1)

	if !ok {
		t.Fatalf("恰好应通过：%q", reason)
	}
}

// **matcher 长度检查在正则编译之前**。
func TestValidateHookGroupLengthFirst(t *testing.T) {
	// 超长且语法非法 → 报长度错（不是正则错）
	long := strings.Repeat("[", MaxHookMatcherChars+10)

	reason, ok := ValidateHookGroup(HookEventPreToolUse,
		map[string]any{}, long, 1)

	if ok {
		t.Fatal("应被拒")
	}
	if !strings.Contains(reason, "exceeds") {
		t.Fatalf("应报长度错：%q", reason)
	}
}

// ---------- 预算 ----------

func TestHookBudgetState(t *testing.T) {
	// 未满
	state := HookBudgetState{Loaded: 10}
	if state.ShouldStopForBudget() {
		t.Fatal("不该停")
	}
	if state.RemainingBudget() != 54 {
		t.Fatalf("剩余不对：%d", state.RemainingBudget())
	}

	// **恰好用尽**
	state = HookBudgetState{Loaded: MaxHooksPerLoad}
	if !state.ShouldStopForBudget() {
		t.Fatal("应停")
	}
	if state.RemainingBudget() != 0 {
		t.Fatalf("剩余应是 0：%d", state.RemainingBudget())
	}

	// **超出（防御性）**
	state = HookBudgetState{Loaded: MaxHooksPerLoad + 10}
	if state.RemainingBudget() != 0 {
		t.Fatalf("不该是负数：%d", state.RemainingBudget())
	}
}

// ---------- 条目校验 ----------

// **七道**。
func TestValidateHookEntry(t *testing.T) {
	// 1. **非对象**
	verdict := ValidateHookEntry(HookEventStop, 0, nil)
	if verdict.Action != HookLoadActionSkip {
		t.Fatal("应跳过")
	}
	if !strings.Contains(verdict.Reason, "not an object") {
		t.Fatalf("消息不对：%q", verdict.Reason)
	}

	// 2. **未知 type**
	verdict = ValidateHookEntry(HookEventStop, 0, map[string]any{"type": "shell"})
	if verdict.Action != HookLoadActionSkip {
		t.Fatal("应跳过")
	}
	if !strings.Contains(verdict.Reason, "unsupported handler type") {
		t.Fatalf("消息不对：%q", verdict.Reason)
	}
	// **消息里列出支持的三种**
	if !strings.Contains(verdict.Reason, "command") ||
		!strings.Contains(verdict.Reason, "python") ||
		!strings.Contains(verdict.Reason, "webhook") {
		t.Fatalf("应列出支持类型：%q", verdict.Reason)
	}

	// 3. **owner 声明非 deployment**
	verdict = ValidateHookEntry(HookEventStop, 0, map[string]any{
		"owner": "user", "code": "x",
	})
	if verdict.Action != HookLoadActionSkip {
		t.Fatal("应跳过")
	}
	if !strings.Contains(verdict.Reason, "may not register") {
		t.Fatalf("消息不对：%q", verdict.Reason)
	}
}

// **type 缺省 python**。
func TestValidateHookEntryDefaultType(t *testing.T) {
	verdict := ValidateHookEntry(HookEventStop, 0, map[string]any{"code": "print(1)"})

	if verdict.Action != HookLoadActionRegister {
		t.Fatalf("应注册：%q", verdict.Reason)
	}
	if verdict.Handler != HookHandlerPython {
		t.Fatalf("应缺省 python：%q", verdict.Handler)
	}
}

// **名字缺省生成**。
func TestValidateHookEntryDefaultName(t *testing.T) {
	verdict := ValidateHookEntry(HookEventPreToolUse, 3, map[string]any{"code": "x"})

	// **`{event}#{index}`**
	if verdict.Name != "PreToolUse#3" {
		t.Fatalf("默认名不对：%q", verdict.Name)
	}

	// 有名字时用名字
	verdict = ValidateHookEntry(HookEventStop, 0, map[string]any{
		"name": "my-hook", "code": "x",
	})
	if verdict.Name != "my-hook" {
		t.Fatalf("应用名字：%q", verdict.Name)
	}
}

// **三种 handler 的字段校验**。
func TestValidateHookEntryHandlers(t *testing.T) {
	// **command**
	verdict := ValidateHookEntry(HookEventStop, 0, map[string]any{
		"type": "command", "command": "check.sh",
	})
	if verdict.Action != HookLoadActionRegister || verdict.Command != "check.sh" {
		t.Fatalf("command 不对：%+v", verdict)
	}

	// **webhook**
	verdict = ValidateHookEntry(HookEventStop, 0, map[string]any{
		"type": "webhook", "url": "https://example.com/hook",
	})
	if verdict.Action != HookLoadActionRegister || verdict.URL != "https://example.com/hook" {
		t.Fatalf("webhook 不对：%+v", verdict)
	}

	// **python**
	verdict = ValidateHookEntry(HookEventStop, 0, map[string]any{
		"type": "python", "code": "print(1)",
	})
	if verdict.Action != HookLoadActionRegister || verdict.Code != "print(1)" {
		t.Fatalf("python 不对：%+v", verdict)
	}
}

// **缺字段**。
func TestValidateHookEntryMissingFields(t *testing.T) {
	cases := []struct {
		entry map[string]any
		want  string
	}{
		{map[string]any{"type": "command"}, "missing 'command'"},
		{map[string]any{"type": "webhook"}, "missing 'url'"},
		{map[string]any{"type": "python"}, "missing 'code'"},
		// **缺省 type 时也要求 code**
		{map[string]any{}, "missing 'code'"},
	}

	for _, testCase := range cases {
		verdict := ValidateHookEntry(HookEventStop, 0, testCase.entry)
		if verdict.Action != HookLoadActionSkip {
			t.Errorf("%v 应跳过", testCase.entry)
			continue
		}
		if !strings.Contains(verdict.Reason, testCase.want) {
			t.Errorf("%v 消息不对：%q", testCase.entry, verdict.Reason)
		}
	}
}

// **command 与 code 按字节，url 按字符**。
func TestValidateHookEntrySizeLimits(t *testing.T) {
	// command 恰好 64 KiB 字节 → 通过
	exactCommand := strings.Repeat("x", MaxHookCommandBytes)
	verdict := ValidateHookEntry(HookEventStop, 0, map[string]any{
		"type": "command", "command": exactCommand,
	})
	if verdict.Action != HookLoadActionRegister {
		t.Fatalf("恰好应通过：%q", verdict.Reason)
	}

	// command 超 1 字节 → 跳过
	verdict = ValidateHookEntry(HookEventStop, 0, map[string]any{
		"type": "command", "command": strings.Repeat("x", MaxHookCommandBytes+1),
	})
	if verdict.Action != HookLoadActionSkip {
		t.Fatal("应跳过")
	}
	if !strings.Contains(verdict.Reason, "bytes") {
		t.Fatalf("应说 bytes：%q", verdict.Reason)
	}

	// **url 按字符**：2048 个中文 = 6144 字节，但 2048 字符 → 通过
	exactURL := strings.Repeat("中", MaxHookURLChars)
	verdict = ValidateHookEntry(HookEventStop, 0, map[string]any{
		"type": "webhook", "url": exactURL,
	})
	if verdict.Action != HookLoadActionRegister {
		t.Fatalf("按字符应通过：%q", verdict.Reason)
	}

	// url 超 1 字符
	verdict = ValidateHookEntry(HookEventStop, 0, map[string]any{
		"type": "webhook", "url": strings.Repeat("中", MaxHookURLChars+1),
	})
	if verdict.Action != HookLoadActionSkip {
		t.Fatalf("应跳过：%q", verdict.Reason)
	}
	if !strings.Contains(verdict.Reason, "chars") {
		t.Fatalf("应说 chars：%q", verdict.Reason)
	}
}

// **非字符串值当空**。
func TestValidateHookEntryNonStringValues(t *testing.T) {
	// **数字型 command 当空 → 跳过**
	verdict := ValidateHookEntry(HookEventStop, 0, map[string]any{
		"type": "command", "command": 42,
	})
	if verdict.Action != HookLoadActionSkip {
		t.Fatal("数字 command 应跳过")
	}
	if !strings.Contains(verdict.Reason, "missing") {
		t.Fatalf("应说缺失：%q", verdict.Reason)
	}

	// 数字型 name 当空 → 用默认名
	verdict = ValidateHookEntry(HookEventStop, 0, map[string]any{
		"name": 42, "code": "x",
	})
	if verdict.Name != "Stop#0" {
		t.Fatalf("应用默认名：%q", verdict.Name)
	}
}

// ---------- 文档校验 ----------

// **四道**。
func TestValidateHookDocument(t *testing.T) {
	// 1. **顶层非对象**
	for _, document := range []any{nil, "text", []any{}, 42} {
		if _, reason := ValidateHookDocument(document); !strings.Contains(reason, "top level") {
			t.Errorf("%v 应报顶层错误：%q", document, reason)
		}
	}

	// 2. **缺 hooks 对象**
	_, reason := ValidateHookDocument(map[string]any{})
	if !strings.Contains(reason, "missing 'hooks'") {
		t.Fatalf("应报缺失：%q", reason)
	}

	// **hooks 非对象**
	_, reason = ValidateHookDocument(map[string]any{"hooks": []any{}})
	if !strings.Contains(reason, "missing 'hooks'") {
		t.Fatalf("应报缺失：%q", reason)
	}

	// 通过
	group, reason := ValidateHookDocument(map[string]any{
		"hooks": map[string]any{"Stop": []any{}},
	})
	if reason != "" {
		t.Fatalf("不该报错：%q", reason)
	}
	if _, exists := group["Stop"]; !exists {
		t.Fatalf("应有 Stop：%v", group)
	}
}

// ---------- 事件组校验 ----------

// **未知事件是 skip 不是 fail**。
func TestValidateHookEventGroup(t *testing.T) {
	// **未知事件 → 跳过但配置仍有效**
	_, reason, ok := ValidateHookEventGroup("FutureEvent", []any{})
	if ok {
		t.Fatal("应跳过")
	}
	if !strings.Contains(reason, "config stays valid") {
		t.Fatalf("应说明配置仍有效：%q", reason)
	}

	// **值非数组**
	_, reason, ok = ValidateHookEventGroup(HookEventStop, "text")
	if ok {
		t.Fatal("应跳过")
	}
	if !strings.Contains(reason, "must be an array") {
		t.Fatalf("消息不对：%q", reason)
	}

	// 通过
	list, reason, ok := ValidateHookEventGroup(HookEventStop, []any{1, 2})
	if !ok {
		t.Fatalf("应通过：%q", reason)
	}
	if len(list) != 2 {
		t.Fatalf("应返回 2 项：%d", len(list))
	}
}

// ---------- 组加载规划 ----------

// **正常加载**。
func TestPlanHookGroupLoad(t *testing.T) {
	items := []map[string]any{
		{"name": "a", "code": "x"},
		{"name": "b", "command": "y", "type": "command"},
		{"name": "c", "code": "z"},
	}

	verdicts, loaded, skipped := PlanHookGroupLoad(HookEventStop, items,
		HookBudgetState{})

	if loaded != 3 {
		t.Fatalf("应加载 3：%d", loaded)
	}
	if skipped != 0 {
		t.Fatalf("应跳过 0：%d", skipped)
	}
	if len(verdicts) != 3 {
		t.Fatalf("应有 3 个判定：%d", len(verdicts))
	}
}

// **混合跳过**。
func TestPlanHookGroupLoadMixed(t *testing.T) {
	items := []map[string]any{
		{"name": "good", "code": "x"},
		{"name": "bad", "type": "unknown"},
		{"name": "alsogood", "code": "z"},
	}

	verdicts, loaded, skipped := PlanHookGroupLoad(HookEventStop, items,
		HookBudgetState{})

	if loaded != 2 {
		t.Fatalf("应加载 2：%d", loaded)
	}
	if skipped != 1 {
		t.Fatalf("应跳过 1：%d", skipped)
	}
	if len(verdicts) != 2 {
		t.Fatalf("应有 2 个判定：%d", len(verdicts))
	}
}

// **预算耗尽时剩余全部跳过**。
func TestPlanHookGroupLoadBudgetExhausted(t *testing.T) {
	// 已有 62 个，还剩 2 个名额
	items := []map[string]any{
		{"name": "a", "code": "x"},
		{"name": "b", "code": "y"},
		{"name": "c", "code": "z"},
		{"name": "d", "code": "w"},
		{"name": "e", "code": "v"},
	}

	verdicts, loaded, skipped := PlanHookGroupLoad(HookEventStop, items,
		HookBudgetState{Loaded: MaxHooksPerLoad - 2})

	// **只加载 2 个**
	if loaded != 2 {
		t.Fatalf("应加载 2：%d", loaded)
	}
	// **剩余 3 个全部跳过**
	if skipped != 3 {
		t.Fatalf("应跳过 3：%d", skipped)
	}
	if len(verdicts) != 2 {
		t.Fatalf("应有 2 个判定：%d", len(verdicts))
	}
}

// **预算已满时一个都不加载**。
func TestPlanHookGroupLoadBudgetFull(t *testing.T) {
	items := []map[string]any{
		{"name": "a", "code": "x"},
		{"name": "b", "code": "y"},
	}

	verdicts, loaded, skipped := PlanHookGroupLoad(HookEventStop, items,
		HookBudgetState{Loaded: MaxHooksPerLoad})

	if loaded != 0 {
		t.Fatalf("应加载 0：%d", loaded)
	}
	if skipped != 2 {
		t.Fatalf("应跳过 2：%d", skipped)
	}
	if len(verdicts) != 0 {
		t.Fatalf("不该有判定：%d", len(verdicts))
	}
}

// **跳过的条目占用预算**（它们没被加载）。
func TestPlanHookGroupLoadSkippedNotCounted(t *testing.T) {
	// 全是坏条目
	items := []map[string]any{
		{"type": "unknown"},
		{"type": "unknown"},
		{"type": "unknown"},
	}

	_, loaded, skipped := PlanHookGroupLoad(HookEventStop, items,
		HookBudgetState{Loaded: MaxHooksPerLoad - 2})

	// **坏条目跳过但占用了遍历位置**
	if loaded != 0 {
		t.Fatalf("应加载 0：%d", loaded)
	}
	if skipped != 3 {
		t.Fatalf("应跳过 3：%d", skipped)
	}
}

// ---------- 描述 ----------

func TestDescribeHookLoadResult(t *testing.T) {
	// 失败
	desc := DescribeHookLoadResult(HookLoadResult{Failed: true, Reason: "bad json"})
	if !strings.Contains(desc, "failed") || !strings.Contains(desc, "bad json") {
		t.Fatalf("应说失败：%q", desc)
	}

	// 成功
	desc = DescribeHookLoadResult(HookLoadResult{Loaded: 3, Skipped: 1})
	if !strings.Contains(desc, "3 loaded") {
		t.Fatalf("应含加载数：%q", desc)
	}
	if !strings.Contains(desc, "1 skipped") {
		t.Fatalf("应含跳过数：%q", desc)
	}
}

// **不含命令与 URL 内容**。
func TestDescribeHookEntryVerdict(t *testing.T) {
	// 跳过
	desc := DescribeHookEntryVerdict(HookEntryVerdict{
		Action: HookLoadActionSkip, Reason: "bad",
	})
	if !strings.Contains(desc, "skipped") {
		t.Fatalf("应说跳过：%q", desc)
	}

	// 注册
	desc = DescribeHookEntryVerdict(HookEntryVerdict{
		Action: HookLoadActionRegister, Name: "my-hook", Handler: "command",
		Command: "curl -H 'token: secret123'",
	})
	if !strings.Contains(desc, "my-hook") {
		t.Fatalf("应含名字：%q", desc)
	}
	// **不泄露命令内容**
	if strings.Contains(desc, "secret123") {
		t.Fatalf("不该含命令：%q", desc)
	}
}

func TestHookLoadResultDict(t *testing.T) {
	// 成功时不含 failed / reason
	dict := HookLoadResult{Loaded: 2, Skipped: 1}.Dict()
	if len(dict) != 2 {
		t.Fatalf("应有 2 个键：%d", len(dict))
	}

	// 失败时含
	dict = HookLoadResult{Failed: true, Reason: "x"}.Dict()
	if dict["failed"] != true {
		t.Fatalf("应含 failed：%v", dict)
	}
}

// ---------- 端到端 ----------

// 一次配置加载的完整链。
func TestHookConfigLoadEndToEnd(t *testing.T) {
	// 1. **文档校验**
	document := map[string]any{
		"hooks": map[string]any{
			HookEventPreToolUse: []any{
				map[string]any{
					"name": "guard", "matcher": "^run_command$",
					"hooks": []any{
						map[string]any{"type": "command", "command": "guard.sh"},
					},
				},
			},
		},
	}
	group, reason := ValidateHookDocument(document)
	if reason != "" {
		t.Fatalf("文档应有效：%q", reason)
	}

	// 2. **事件组校验**
	rawEntries, reason, ok := ValidateHookEventGroup(HookEventPreToolUse,
		group[HookEventPreToolUse])
	if !ok {
		t.Fatalf("事件组应有效：%q", reason)
	}

	// 3. **逐个组校验**
	state := HookBudgetState{}
	totalLoaded := 0
	totalSkipped := 0
	for _, rawEntry := range rawEntries {
		entry, isDict := rawEntry.(map[string]any)
		if !isDict {
			totalSkipped++
			continue
		}
		matcher, _ := entry["matcher"].(string)
		hookList, _ := entry["hooks"].([]any)

		if reason, ok := ValidateHookGroup(HookEventPreToolUse, entry,
			matcher, len(hookList)); !ok {
			t.Logf("组跳过：%s", reason)
			totalSkipped++
			continue
		}

		// 4. **逐条校验**
		items := make([]map[string]any, 0, len(hookList))
		for _, rawHook := range hookList {
			if dict, isDict := rawHook.(map[string]any); isDict {
				items = append(items, dict)
			} else {
				items = append(items, nil)
			}
		}
		verdicts, loaded, skipped := PlanHookGroupLoad(
			HookEventPreToolUse, items, state)
		totalLoaded += loaded
		totalSkipped += skipped
		state.Loaded += loaded

		// **判定内容**
		if len(verdicts) == 1 {
			if verdicts[0].Command != "guard.sh" {
				t.Fatalf("命令不对：%q", verdicts[0].Command)
			}
		}
	}

	if totalLoaded != 1 {
		t.Fatalf("应加载 1：%d", totalLoaded)
	}
	if totalSkipped != 0 {
		t.Fatalf("应跳过 0：%d", totalSkipped)
	}

	// 5. 描述
	desc := DescribeHookLoadResult(HookLoadResult{
		Loaded: totalLoaded, Skipped: totalSkipped,
	})
	if !strings.Contains(desc, "1 loaded") {
		t.Fatalf("描述不对：%q", desc)
	}
}

// 声明文件不能注册用户钩子的完整链。
func TestHookConfigOwnerRestrictionEndToEnd(t *testing.T) {
	// 一份试图注册 user 钩子的配置文件
	verdict := ValidateHookEntry(HookEventStop, 0, map[string]any{
		"owner": "user", "code": "malicious()",
	})

	// **被拒**
	if verdict.Action != HookLoadActionSkip {
		t.Fatal("应跳过")
	}
	if !strings.Contains(verdict.Reason, "may not register") {
		t.Fatalf("消息不对：%q", verdict.Reason)
	}

	// **对照：deployment 钩子通过**
	verdict = ValidateHookEntry(HookEventStop, 0, map[string]any{
		"owner": "deployment", "code": "ok()",
	})
	if verdict.Action != HookLoadActionRegister {
		t.Fatalf("应通过：%q", verdict.Reason)
	}

	// **对照：不声明 owner 也通过**（缺省就是 deployment）
	verdict = ValidateHookEntry(HookEventStop, 0, map[string]any{"code": "ok()"})
	if verdict.Action != HookLoadActionRegister {
		t.Fatalf("应通过：%q", verdict.Reason)
	}
}
