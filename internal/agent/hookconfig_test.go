package agent

import (
	"strings"
	"testing"
)

func TestHookConfigConstants(t *testing.T) {
	if HookConfigMaxFileBytes != 1<<20 {
		t.Fatalf("文件上限应为 1MB，实际 %d", HookConfigMaxFileBytes)
	}
	if HookMaxPerLoad != 64 {
		t.Fatalf("单次上限应为 64，实际 %d", HookMaxPerLoad)
	}
	if HookConfigMaxCodeBytes != 64<<10 {
		t.Fatalf("代码上限应为 64KB，实际 %d", HookConfigMaxCodeBytes)
	}
	if HookConfigMaxCommandBytes != 64<<10 {
		t.Fatalf("命令上限应为 64KB，实际 %d", HookConfigMaxCommandBytes)
	}
	if HookConfigMaxURLChars != 2048 {
		t.Fatalf("URL 上限应为 2048，实际 %d", HookConfigMaxURLChars)
	}
	if HookConfigMaxMatcherChars != 256 {
		t.Fatalf("matcher 上限应为 256，实际 %d", HookConfigMaxMatcherChars)
	}
	if HookConfigEvent != "*" || HookConfigHook != "<config>" {
		t.Fatal("配置审计的伪名不对")
	}
}

// ---------- 分组注册 ----------

// collectSkip 收集跳过原因。
type collectSkip struct {
	reasons []string
}

func (c *collectSkip) skip(reason string) {
	c.reasons = append(c.reasons, reason)
}

func alwaysRegister(hook Hook) bool { return true }
func neverRegister(hook Hook) bool  { return false }

func TestRegisterGroup(t *testing.T) {
	skips := &collectSkip{}

	entry := map[string]any{
		"hooks": []any{
			map[string]any{"name": "h1", "code": "print(1)"},
			map[string]any{"name": "h2", "code": "print(2)"},
		},
	}

	loaded, skipped := RegisterGroup(HookEventPreToolUse, entry, HookMaxPerLoad,
		alwaysRegister, skips.skip)

	if loaded != 2 {
		t.Fatalf("应载入 2 个：%d", loaded)
	}
	if skipped != 0 {
		t.Fatalf("不该跳过：%d", skipped)
	}
}

// 条目不是对象。
func TestRegisterGroupNotObject(t *testing.T) {
	skips := &collectSkip{}

	loaded, skipped := RegisterGroup(HookEventStop, "string", HookMaxPerLoad,
		alwaysRegister, skips.skip)

	if loaded != 0 || skipped != 1 {
		t.Fatalf("应是 0/1：%d/%d", loaded, skipped)
	}
	if !strings.Contains(skips.reasons[0], "not an object") {
		t.Fatalf("应说明：%q", skips.reasons[0])
	}
}

// matcher 超长。
func TestRegisterGroupMatcherTooLong(t *testing.T) {
	skips := &collectSkip{}

	entry := map[string]any{
		"matcher": strings.Repeat("x", HookConfigMaxMatcherChars+10),
		"hooks":   []any{map[string]any{"code": "x"}},
	}

	loaded, skipped := RegisterGroup(HookEventPreToolUse, entry, HookMaxPerLoad,
		alwaysRegister, skips.skip)

	if loaded != 0 || skipped != 1 {
		t.Fatalf("应是 0/1：%d/%d", loaded, skipped)
	}
	if !strings.Contains(skips.reasons[0], "matcher exceeds") {
		t.Fatalf("应说明：%q", skips.reasons[0])
	}
}

// **matcher 只能用在工具事件**。
func TestRegisterGroupMatcherWrongEvent(t *testing.T) {
	skips := &collectSkip{}

	entry := map[string]any{
		"matcher": "write_file",
		"hooks":   []any{map[string]any{"code": "x"}},
	}

	loaded, _ := RegisterGroup(HookEventStop, entry, HookMaxPerLoad,
		alwaysRegister, skips.skip)

	if loaded != 0 {
		t.Fatal("应跳过")
	}
	if !strings.Contains(skips.reasons[0], "only valid on tool events") {
		t.Fatalf("应说明：%q", skips.reasons[0])
	}
}

// 非法 matcher 正则。
func TestRegisterGroupInvalidMatcher(t *testing.T) {
	skips := &collectSkip{}

	entry := map[string]any{
		"matcher": "[invalid",
		"hooks":   []any{map[string]any{"code": "x"}},
	}

	loaded, _ := RegisterGroup(HookEventPreToolUse, entry, HookMaxPerLoad,
		alwaysRegister, skips.skip)

	if loaded != 0 {
		t.Fatal("应跳过")
	}
	if !strings.Contains(skips.reasons[0], "invalid matcher regex") {
		t.Fatalf("应说明：%q", skips.reasons[0])
	}
}

// hooks 数组缺失或为空。
func TestRegisterGroupMissingHooks(t *testing.T) {
	for _, entry := range []map[string]any{
		{},
		{"hooks": []any{}},
		{"hooks": "not a list"},
	} {
		skips := &collectSkip{}
		loaded, skipped := RegisterGroup(HookEventStop, entry, HookMaxPerLoad,
			alwaysRegister, skips.skip)

		if loaded != 0 || skipped != 1 {
			t.Errorf("%v 应是 0/1：%d/%d", entry, loaded, skipped)
		}
	}
}

// **声明文件不能注册非部署级钩子**。
func TestRegisterGroupDeclaredOwner(t *testing.T) {
	skips := &collectSkip{}

	entry := map[string]any{
		"hooks": []any{
			map[string]any{"name": "h", "code": "x", "owner": "user"},
		},
	}

	loaded, skipped := RegisterGroup(HookEventStop, entry, HookMaxPerLoad,
		alwaysRegister, skips.skip)

	if loaded != 0 || skipped != 1 {
		t.Fatalf("应跳过：%d/%d", loaded, skipped)
	}
	if !strings.Contains(skips.reasons[0], "may not register") {
		t.Fatalf("应说明权限边界：%q", skips.reasons[0])
	}

	// deployment 是允许的
	skips = &collectSkip{}
	entry = map[string]any{
		"hooks": []any{
			map[string]any{"name": "h", "code": "x", "owner": "deployment"},
		},
	}
	loaded, _ = RegisterGroup(HookEventStop, entry, HookMaxPerLoad,
		alwaysRegister, skips.skip)
	if loaded != 1 {
		t.Fatal("deployment 应允许")
	}
}

// 不支持的处理器类型。
func TestRegisterGroupUnsupportedType(t *testing.T) {
	skips := &collectSkip{}

	entry := map[string]any{
		"hooks": []any{
			map[string]any{"name": "h", "type": "bogus", "code": "x"},
		},
	}

	loaded, skipped := RegisterGroup(HookEventStop, entry, HookMaxPerLoad,
		alwaysRegister, skips.skip)

	if loaded != 0 || skipped != 1 {
		t.Fatalf("应跳过：%d/%d", loaded, skipped)
	}
	if !strings.Contains(skips.reasons[0], "unsupported handler type") {
		t.Fatalf("应说明：%q", skips.reasons[0])
	}
}

// 名字缺失时用 `event#index`。
func TestRegisterGroupDefaultName(t *testing.T) {
	var captured Hook
	register := func(hook Hook) bool {
		captured = hook
		return true
	}

	entry := map[string]any{
		"hooks": []any{
			map[string]any{"code": "x"},
		},
	}

	RegisterGroup(HookEventStop, entry, HookMaxPerLoad, register, func(string) {})

	if !strings.Contains(captured.Name, HookEventStop+"#0") {
		t.Fatalf("默认名不对：%q", captured.Name)
	}
}

// 各类型的必填字段。
func TestRegisterGroupRequiredFields(t *testing.T) {
	cases := []struct {
		kind    string
		item    map[string]any
		keyword string
	}{
		{"command", map[string]any{"type": "command"}, "missing 'command'"},
		{"webhook", map[string]any{"type": "webhook"}, "missing 'url'"},
		{"python", map[string]any{"type": "python"}, "missing 'code'"},
	}

	for _, c := range cases {
		skips := &collectSkip{}
		entry := map[string]any{"hooks": []any{c.item}}

		loaded, skipped := RegisterGroup(HookEventStop, entry, HookMaxPerLoad,
			alwaysRegister, skips.skip)

		if loaded != 0 || skipped != 1 {
			t.Errorf("%s 应跳过：%d/%d", c.kind, loaded, skipped)
		}
		if !strings.Contains(skips.reasons[0], c.keyword) {
			t.Errorf("%s 应说明 %q：%q", c.kind, c.keyword, skips.reasons[0])
		}
	}
}

// **预算耗尽时把剩余全部算作跳过**。
func TestRegisterGroupBudget(t *testing.T) {
	skips := &collectSkip{}

	items := make([]any, 5)
	for i := range items {
		items[i] = map[string]any{"code": "x"}
	}
	entry := map[string]any{"hooks": items}

	// 预算只够 2 个
	loaded, skipped := RegisterGroup(HookEventStop, entry, 2, alwaysRegister, skips.skip)

	if loaded != 2 {
		t.Fatalf("应载入 2 个：%d", loaded)
	}
	// **其余 3 个算跳过**
	if skipped != 3 {
		t.Fatalf("应跳过 3 个：%d", skipped)
	}
}

// 注册失败的条目算跳过。
func TestRegisterGroupRegisterFails(t *testing.T) {
	entry := map[string]any{
		"hooks": []any{map[string]any{"code": "x"}},
	}

	loaded, skipped := RegisterGroup(HookEventStop, entry, HookMaxPerLoad,
		neverRegister, func(string) {})

	if loaded != 0 || skipped != 1 {
		t.Fatalf("应是 0/1：%d/%d", loaded, skipped)
	}
}

// ---------- 整体加载 ----------

// makeConfig 构造一份配置 JSON。
//
// **注意结构**：`hooks.<Event>` 是「分组数组」，
// 每个分组形如 `{"matcher": "...", "hooks": [ 钩子项... ]}`。
// 这里把传入的钩子项自动包成一个分组。
func makeConfig(eventItems map[string][]any) []byte {
	hooks := map[string]any{}
	for event, items := range eventItems {
		hooks[event] = []any{
			map[string]any{"hooks": items},
		}
	}
	document := map[string]any{"hooks": hooks}
	encoded, _ := marshalCanonical(document)
	return []byte(encoded)
}

// makeConfigRaw 直接传入分组（用于测试 matcher 等）。
func makeConfigRaw(hooks map[string]any) []byte {
	document := map[string]any{"hooks": hooks}
	encoded, _ := marshalCanonical(document)
	return []byte(encoded)
}

func TestLoadHooksConfig(t *testing.T) {
	var registered []Hook
	register := func(hook Hook) bool {
		registered = append(registered, hook)
		return true
	}

	raw := makeConfig(map[string][]any{
		HookEventPreToolUse: {
			map[string]any{"name": "h1", "code": "print(1)"},
		},
		HookEventStop: {
			map[string]any{"name": "h2", "code": "print(2)"},
		},
	})

	result := LoadHooksConfig(raw, register, func(string) {}, nil)

	if result.Failed {
		t.Fatalf("不该失败：%q", result.Reason)
	}
	if result.Loaded != 2 {
		t.Fatalf("应载入 2 个：%d", result.Loaded)
	}
	if len(registered) != 2 {
		t.Fatalf("应注册 2 个：%d", len(registered))
	}
}

// **未知事件只跳过，配置仍有效**。
func TestLoadHooksConfigUnknownEvent(t *testing.T) {
	skips := &collectSkip{}

	raw := makeConfig(map[string][]any{
		"UnknownEvent": {map[string]any{"code": "x"}},
		HookEventStop:  {map[string]any{"code": "y"}},
	})

	result := LoadHooksConfig(raw, alwaysRegister, skips.skip, nil)

	// **整体不失败**
	if result.Failed {
		t.Fatalf("不该失败：%q", result.Reason)
	}
	// 载入 1 个（Stop），跳过 1 个（UnknownEvent）
	if result.Loaded != 1 {
		t.Fatalf("应载入 1 个：%d", result.Loaded)
	}
	if result.Skipped != 1 {
		t.Fatalf("应跳过 1 个：%d", result.Skipped)
	}
	if !strings.Contains(skips.reasons[0], "config stays valid") {
		t.Fatalf("应说明配置仍有效：%q", skips.reasons[0])
	}
}

// 事件值不是数组。
func TestLoadHooksConfigNotArray(t *testing.T) {
	skips := &collectSkip{}

	raw := makeConfigRaw(map[string]any{HookEventStop: "not an array"})

	result := LoadHooksConfig(raw, alwaysRegister, skips.skip, nil)

	if result.Failed {
		t.Fatalf("不该失败：%q", result.Reason)
	}
	if result.Skipped != 1 {
		t.Fatalf("应跳过 1 个：%d", result.Skipped)
	}
	if !strings.Contains(skips.reasons[0], "must be an array") {
		t.Fatalf("应说明：%q", skips.reasons[0])
	}
}

// 五道整体失败。
func TestLoadHooksConfigFailures(t *testing.T) {
	cases := []struct {
		name string
		raw  []byte
	}{
		{"不是 JSON", []byte("not json")},
		{"顶层是数组", []byte(`[1,2,3]`)},
		{"缺 hooks", []byte(`{"other":1}`)},
		{"hooks 不是对象", []byte(`{"hooks":"string"}`)},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			result := LoadHooksConfig(c.raw, alwaysRegister, func(string) {}, nil)

			if !result.Failed {
				t.Fatalf("%s 应失败", c.name)
			}
			if result.Reason == "" {
				t.Fatalf("%s 应给出原因", c.name)
			}
		})
	}
}

// 超过 1MB。
func TestLoadHooksConfigTooLarge(t *testing.T) {
	large := make([]byte, HookConfigMaxFileBytes+1)

	result := LoadHooksConfig(large, alwaysRegister, func(string) {}, nil)

	if !result.Failed {
		t.Fatal("应失败")
	}
	if !strings.Contains(result.Reason, "exceeds") {
		t.Fatalf("应说明超限：%q", result.Reason)
	}
}

// 审计回调。
func TestLoadHooksConfigAudit(t *testing.T) {
	var audited []string
	audit := func(outcome, reason string) {
		audited = append(audited, outcome)
	}

	// 成功
	raw := makeConfig(map[string][]any{
		HookEventStop: {map[string]any{"code": "x"}},
	})
	LoadHooksConfig(raw, alwaysRegister, func(string) {}, audit)

	if len(audited) != 1 || audited[0] != "config_loaded" {
		t.Fatalf("应记录成功：%v", audited)
	}

	// 失败
	audited = nil
	LoadHooksConfig([]byte("bad"), alwaysRegister, func(string) {}, audit)

	if len(audited) != 1 || audited[0] != "config_failed" {
		t.Fatalf("应记录失败：%v", audited)
	}
}

// **预算全局共享**：跨事件累计。
func TestLoadHooksConfigGlobalBudget(t *testing.T) {
	makeGroups := func(count int) []any {
		groups := make([]any, count)
		for i := range groups {
			groups[i] = map[string]any{
				"hooks": []any{map[string]any{"code": "x"}},
			}
		}
		return groups
	}

	// 两个事件各 40 个钩子，总预算 64
	raw := makeConfigRaw(map[string]any{
		HookEventPreToolUse: makeGroups(40),
		HookEventStop:       makeGroups(40),
	})

	result := LoadHooksConfig(raw, alwaysRegister, func(string) {}, nil)

	// **总共不该超过 64**
	if result.Loaded > HookMaxPerLoad {
		t.Fatalf("不该超过预算：%d", result.Loaded)
	}
	if result.Loaded+result.Skipped != 80 {
		t.Fatalf("总数应是 80：%d", result.Loaded+result.Skipped)
	}
}

func TestHookLoadResultDict(t *testing.T) {
	result := HookLoadResult{Loaded: 2, Skipped: 1}
	dict := result.Dict()

	if dict["loaded"] != 2 {
		t.Fatalf("loaded 不对：%v", dict)
	}
	if dict["failed"] != false {
		t.Fatalf("failed 不对：%v", dict)
	}

	// 失败时应有原因
	failed := HookLoadResult{Failed: true, Reason: "出错了"}
	if failed.Dict()["reason"] != "出错了" {
		t.Fatal("应有 reason")
	}
}

func TestDescribeHookLoad(t *testing.T) {
	// 成功
	desc := DescribeHookLoad(HookLoadResult{Loaded: 3, Skipped: 1})
	if !strings.Contains(desc, "3 loaded") {
		t.Fatalf("应说明载入数：%q", desc)
	}

	// 失败
	desc = DescribeHookLoad(HookLoadResult{Failed: true, Reason: "坏了"})
	if !strings.Contains(desc, "failed") {
		t.Fatalf("应说明失败：%q", desc)
	}
}

// ---------- 端到端 ----------

// 一份完整配置的加载链路。
func TestHookConfigEndToEnd(t *testing.T) {
	var registered []Hook
	register := func(hook Hook) bool {
		registered = append(registered, hook)
		return true
	}

	skips := &collectSkip{}
	var audited []string
	audit := func(outcome, reason string) { audited = append(audited, outcome) }

	raw := makeConfigRaw(map[string]any{
		// 一个带 matcher 的工具钩子
		HookEventPreToolUse: []any{
			map[string]any{
				"matcher": "write_file",
				"hooks": []any{
					map[string]any{"name": "block-writes", "code": "print(1)"},
				},
			},
		},
		// 一个命令钩子
		HookEventStop: []any{
			map[string]any{
				"hooks": []any{
					map[string]any{"name": "notify", "type": "command", "command": "git status"},
				},
			},
		},
		// 一个未知事件（应跳过）
		"BadEvent": []any{map[string]any{"code": "x"}},
	})

	result := LoadHooksConfig(raw, register, skips.skip, audit)

	// 1. 整体成功
	if result.Failed {
		t.Fatalf("不该失败：%q", result.Reason)
	}

	// 2. 载入 2 个
	if result.Loaded != 2 {
		t.Fatalf("应载入 2 个：%d", result.Loaded)
	}

	// 3. 跳过 1 个（未知事件）
	if result.Skipped != 1 {
		t.Fatalf("应跳过 1 个：%d", result.Skipped)
	}

	// 4. 带 matcher 的钩子应有编译后的正则
	var withMatcher *Hook
	for i := range registered {
		if registered[i].Matcher != "" {
			withMatcher = &registered[i]
		}
	}
	if withMatcher == nil {
		t.Fatal("应有带 matcher 的钩子")
	}
	if withMatcher.MatcherRe == nil {
		t.Fatal("应编译 matcher")
	}
	// **fullmatch 语义**
	if !withMatcher.MatchesSubject("write_file") {
		t.Fatal("应匹配")
	}

	// 5. 命令钩子有命令
	var commandHook *Hook
	for i := range registered {
		if registered[i].Handler == HookHandlerCommand {
			commandHook = &registered[i]
		}
	}
	if commandHook == nil {
		t.Fatal("应有命令钩子")
	}
	if commandHook.Command != "git status" {
		t.Fatalf("命令不对：%q", commandHook.Command)
	}

	// 6. 审计记录了成功
	if len(audited) != 1 || audited[0] != "config_loaded" {
		t.Fatalf("审计不对：%v", audited)
	}
}
