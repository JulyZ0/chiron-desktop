package subagent

import (
	"strings"
	"testing"
)

func TestSubagentTargetConstants(t *testing.T) {
	if SubagentTargetPrefixProfile != "profile" {
		t.Fatalf("profile 前缀不对：%q", SubagentTargetPrefixProfile)
	}
	if SubagentTargetPrefixSkill != "skill" {
		t.Fatalf("skill 前缀不对：%q", SubagentTargetPrefixSkill)
	}
	if SubagentTargetPrefixRemote != "remote" {
		t.Fatalf("remote 前缀不对：%q", SubagentTargetPrefixRemote)
	}
	if SubagentAllowedSpecsNone != "(none)" {
		t.Fatalf("占位不对：%q", SubagentAllowedSpecsNone)
	}
	// **只有三个白名单前缀**
	if len(SubagentBuiltinTargetPrefixes) != 3 {
		t.Fatalf("白名单应只有 3 个：%d", len(SubagentBuiltinTargetPrefixes))
	}
}

// ---------- spec 解析 ----------

// **只按第一个冒号切分**。
func TestParseSubagentTargetSpec(t *testing.T) {
	// 正常
	spec := ParseSubagentTargetSpec("profile:backend")
	if spec.Prefix != "profile" || spec.Ref != "backend" || !spec.HasColon {
		t.Fatalf("解析不对：%+v", spec)
	}
	if !spec.IsValid() {
		t.Fatal("应合法")
	}

	// **大写转小写**
	spec = ParseSubagentTargetSpec("PROFILE:backend")
	if spec.Prefix != "profile" {
		t.Fatalf("应小写：%q", spec.Prefix)
	}

	// **引用里含冒号**
	spec = ParseSubagentTargetSpec("profile:team:backend")
	if spec.Prefix != "profile" {
		t.Fatalf("前缀不对：%q", spec.Prefix)
	}
	if spec.Ref != "team:backend" {
		t.Fatalf("引用应含冒号：%q", spec.Ref)
	}

	// **空白**
	spec = ParseSubagentTargetSpec("  profile : backend  ")
	if spec.Prefix != "profile" || spec.Ref != "backend" {
		t.Fatalf("应去空白：%+v", spec)
	}

	// **空串**
	spec = ParseSubagentTargetSpec("")
	if spec.Prefix != "" || spec.Ref != "" || spec.HasColon {
		t.Fatalf("应是零值：%+v", spec)
	}
	spec = ParseSubagentTargetSpec("   ")
	if spec.Prefix != "" || spec.Ref != "" {
		t.Fatalf("应是零值：%+v", spec)
	}

	// **无冒号 → 前缀空、引用保留原文**
	spec = ParseSubagentTargetSpec("noseparator")
	if spec.Prefix != "" {
		t.Fatalf("前缀应是空：%q", spec.Prefix)
	}
	if spec.Ref != "noseparator" {
		t.Fatalf("应保留原文：%q", spec.Ref)
	}
	if spec.HasColon {
		t.Fatal("不该有冒号")
	}

	// **只有冒号 → 两边都空但有冒号**
	spec = ParseSubagentTargetSpec(":")
	if spec.Prefix != "" || spec.Ref != "" || !spec.HasColon {
		t.Fatalf("解析不对：%+v", spec)
	}
}

// ---------- 注册 ----------

// **两道拒绝，缺一不可**。
func TestSubagentTargetRegistryRegister(t *testing.T) {
	registry := NewSubagentTargetRegistry()

	// 合法
	if !registry.Register("profile", func(ref string) SubagentTarget {
		return SubagentProfileTarget{Ref: ref}
	}, true) {
		t.Fatal("应注册成功")
	}

	// **白名单外 → 拒绝**
	for _, prefix := range []string{"custom", "webhook", "", "  "} {
		if registry.Register(prefix, nil, true) {
			t.Errorf("%q 应被拒", prefix)
		}
	}

	// **builtin 为假 → 拒绝（即使前缀合法）**
	if registry.Register("skill", nil, false) {
		t.Fatal("非内置应被拒")
	}

	// **大小写与空白归一**
	if !registry.Register("  SKILL  ", func(ref string) SubagentTarget {
		return SubagentSkillTarget{SkillName: ref}
	}, true) {
		t.Fatal("应归一后注册")
	}
	if len(registry.Prefixes()) != 2 {
		t.Fatalf("应有 2 个前缀：%v", registry.Prefixes())
	}
}

// 重复注册会覆盖。
func TestSubagentTargetRegistryOverwrite(t *testing.T) {
	registry := NewSubagentTargetRegistry()

	registry.Register("profile", func(ref string) SubagentTarget {
		return SubagentProfileTarget{Ref: "first-" + ref}
	}, true)
	registry.Register("profile", func(ref string) SubagentTarget {
		return SubagentProfileTarget{Ref: "second-" + ref}
	}, true)

	resolution := registry.Resolve("profile:x")
	if !resolution.OK() {
		t.Fatalf("应解析成功：%q", resolution.Error)
	}
	if resolution.Target.TargetName() != "profile:second-x" {
		t.Fatalf("应用后注册的：%q", resolution.Target.TargetName())
	}
}

// **已排序**。
func TestSubagentTargetRegistryPrefixes(t *testing.T) {
	registry := NewSubagentTargetRegistry()
	for _, prefix := range []string{"skill", "profile", "remote"} {
		registry.Register(prefix, func(ref string) SubagentTarget {
			return SubagentProfileTarget{Ref: ref}
		}, true)
	}

	prefixes := registry.Prefixes()

	if len(prefixes) != 3 {
		t.Fatalf("应有 3 个：%v", prefixes)
	}
	// **字典序：profile < remote < skill**
	if prefixes[0] != "profile" || prefixes[1] != "remote" || prefixes[2] != "skill" {
		t.Fatalf("应排序：%v", prefixes)
	}
}

// **空表给 (none)**。
func TestSubagentTargetRegistryAllowedSpecs(t *testing.T) {
	registry := NewSubagentTargetRegistry()

	// 空
	if got := registry.AllowedSpecs(); got != SubagentAllowedSpecsNone {
		t.Fatalf("应是占位：%q", got)
	}

	// 有前缀
	registry.Register("profile", func(ref string) SubagentTarget {
		return SubagentProfileTarget{Ref: ref}
	}, true)
	registry.Register("skill", func(ref string) SubagentTarget {
		return SubagentSkillTarget{SkillName: ref}
	}, true)

	got := registry.AllowedSpecs()
	if got != "profile:<ref> | skill:<ref>" {
		t.Fatalf("格式不对：%q", got)
	}
}

// ---------- 解析 ----------

// **四道，顺序决定消息质量**。
func TestSubagentTargetRegistryResolve(t *testing.T) {
	registry := NewSubagentTargetRegistry()
	registry.Register("profile", func(ref string) SubagentTarget {
		return SubagentProfileTarget{Ref: ref}
	}, true)

	// 1. **无前缀 → invalid**
	resolution := registry.Resolve("noseparator")
	if resolution.OK() {
		t.Fatal("应失败")
	}
	if !strings.Contains(resolution.Error, "invalid target") {
		t.Fatalf("消息不对：%q", resolution.Error)
	}
	if !strings.Contains(resolution.Error, "expected '<prefix>:<ref>'") {
		t.Fatalf("应给格式：%q", resolution.Error)
	}

	// 2. **未知前缀**
	resolution = registry.Resolve("unknown:ref")
	if resolution.OK() {
		t.Fatal("应失败")
	}
	if !strings.Contains(resolution.Error, "unknown target prefix 'unknown'") {
		t.Fatalf("消息不对：%q", resolution.Error)
	}

	// 3. **缺引用**
	resolution = registry.Resolve("profile:")
	if resolution.OK() {
		t.Fatal("应失败")
	}
	if !strings.Contains(resolution.Error, "missing its reference") {
		t.Fatalf("消息不对：%q", resolution.Error)
	}
	if !strings.Contains(resolution.Error, "'profile:<ref>'") {
		t.Fatalf("应指路：%q", resolution.Error)
	}

	// 4. 成功
	resolution = registry.Resolve("profile:backend")
	if !resolution.OK() {
		t.Fatalf("应成功：%q", resolution.Error)
	}
	if resolution.Target.TargetName() != "profile:backend" {
		t.Fatalf("目标不对：%q", resolution.Target.TargetName())
	}
	if resolution.Prefix != "profile" || resolution.Ref != "backend" {
		t.Fatalf("解析字段不对：%+v", resolution)
	}
}

// **每种错误都附 allowed**。
func TestSubagentTargetRegistryResolveIncludesAllowed(t *testing.T) {
	registry := NewSubagentTargetRegistry()
	registry.Register("profile", func(ref string) SubagentTarget {
		return SubagentProfileTarget{Ref: ref}
	}, true)

	for _, spec := range []string{"noseparator", "unknown:ref"} {
		resolution := registry.Resolve(spec)
		if !strings.Contains(resolution.Error, "allowed:") {
			t.Errorf("%q 的错误应含 allowed：%q", spec, resolution.Error)
		}
		if !strings.Contains(resolution.Error, "profile:<ref>") {
			t.Errorf("%q 的错误应列出可用前缀：%q", spec, resolution.Error)
		}
	}
}

// **顺序：缺引用在未知前缀之后**。
func TestSubagentTargetRegistryResolveOrder(t *testing.T) {
	registry := NewSubagentTargetRegistry()
	registry.Register("profile", func(ref string) SubagentTarget {
		return SubagentProfileTarget{Ref: ref}
	}, true)

	// `unknown:` —— 前缀未知且引用空
	resolution := registry.Resolve("unknown:")

	// **应报未知前缀**（前缀拼错比忘了引用更可能）
	if !strings.Contains(resolution.Error, "unknown target prefix") {
		t.Fatalf("应先报未知前缀：%q", resolution.Error)
	}
	if strings.Contains(resolution.Error, "missing its reference") {
		t.Fatalf("不该报缺引用：%q", resolution.Error)
	}

	// 对照：`profile:` —— 前缀已知，引用空 → 报缺引用
	resolution = registry.Resolve("profile:")
	if !strings.Contains(resolution.Error, "missing its reference") {
		t.Fatalf("应报缺引用：%q", resolution.Error)
	}
}

// ---------- 内置目标 ----------

func TestSubagentProfileTarget(t *testing.T) {
	target := SubagentProfileTarget{Ref: "backend"}

	if target.TargetName() != "profile:backend" {
		t.Fatalf("名字不对：%q", target.TargetName())
	}
	if !strings.Contains(target.TargetDescription(), "Profile-defined") {
		t.Fatalf("说明不对：%q", target.TargetDescription())
	}
}

func TestSubagentSkillTarget(t *testing.T) {
	target := SubagentSkillTarget{SkillName: "deploy"}

	if target.TargetName() != "skill:deploy" {
		t.Fatalf("名字不对：%q", target.TargetName())
	}
	// **说明里应列出四种执行类型**
	desc := target.TargetDescription()
	for _, kind := range []string{"prompt", "python", "shell", "http"} {
		if !strings.Contains(desc, kind) {
			t.Errorf("说明应含 %q：%q", kind, desc)
		}
	}
}

// **已存在 input 则不覆盖**。
func TestBuildSkillTargetArgs(t *testing.T) {
	// 无 input → 补上
	args := BuildSkillTargetArgs(map[string]any{"other": 1}, "做这件事")
	if args["input"] != "做这件事" {
		t.Fatalf("应补上 input：%v", args)
	}
	if args["other"] != 1 {
		t.Fatalf("其他参数应保留：%v", args)
	}

	// **已有 input → 不覆盖**
	args = BuildSkillTargetArgs(map[string]any{"input": "调用方指定"}, "任务原文")
	if args["input"] != "调用方指定" {
		t.Fatalf("不该覆盖：%v", args["input"])
	}

	// nil args
	args = BuildSkillTargetArgs(nil, "任务")
	if args["input"] != "任务" {
		t.Fatalf("nil 也应补上：%v", args)
	}

	// **返回副本**
	original := map[string]any{"a": 1}
	BuildSkillTargetArgs(original, "t")
	if _, exists := original["input"]; exists {
		t.Fatal("不该改原映射")
	}
}

// ---------- payload 还原 ----------

// **run_id 的三处回退**。
func TestBuildSubagentResultFromPayloadRunID(t *testing.T) {
	newID := func() string { return "generated" }

	// result_ref 优先
	result := BuildSubagentResultFromPayload(map[string]any{
		"result_ref": "ref-1", "run_id": "local-1",
	}, newID)
	if result.RunID != "ref-1" {
		t.Fatalf("应优先 result_ref：%q", result.RunID)
	}

	// 退到 run_id
	result = BuildSubagentResultFromPayload(map[string]any{
		"run_id": "local-1",
	}, newID)
	if result.RunID != "local-1" {
		t.Fatalf("应用 run_id：%q", result.RunID)
	}

	// **都没有 → 新生成**
	result = BuildSubagentResultFromPayload(map[string]any{}, newID)
	if result.RunID != "generated" {
		t.Fatalf("应新生成：%q", result.RunID)
	}

	// 空串也算缺失
	result = BuildSubagentResultFromPayload(map[string]any{
		"result_ref": "", "run_id": "",
	}, newID)
	if result.RunID != "generated" {
		t.Fatalf("空串应视为缺失：%q", result.RunID)
	}
}

// **全字段还原 + 兜底**。
func TestBuildSubagentResultFromPayloadFields(t *testing.T) {
	result := BuildSubagentResultFromPayload(map[string]any{
		"result_ref": "r1",
		"status":     "completed",
		"output":     "做完了",
		"summary":    "摘要",
		"usage": map[string]any{
			"input_tokens":  100,
			"output_tokens": 200,
			"steps":         3,
		},
		"truncated": true,
		"error":     "",
		"profile":   "profile:backend",
	}, nil)

	if result.Output != "做完了" {
		t.Fatalf("output 不对：%q", result.Output)
	}
	if result.Summary != "摘要" {
		t.Fatalf("summary 不对：%q", result.Summary)
	}
	if result.InputTokens != 100 || result.OutputTokens != 200 || result.Steps != 3 {
		t.Fatalf("用量不对：%+v", result)
	}
	if !result.Truncated {
		t.Fatal("应标记截断")
	}
	if result.Profile != "profile:backend" {
		t.Fatalf("profile 不对：%q", result.Profile)
	}
}

// **缺字段全部兜底**。
func TestBuildSubagentResultFromPayloadDefaults(t *testing.T) {
	result := BuildSubagentResultFromPayload(map[string]any{}, nil)

	// **默认状态是 completed**
	if result.Status != SubagentDefaultRunStatus {
		t.Fatalf("默认状态不对：%q", result.Status)
	}
	if result.InputTokens != 0 || result.OutputTokens != 0 || result.Steps != 0 {
		t.Fatalf("用量应全 0：%+v", result)
	}
	if result.Truncated {
		t.Fatal("不该截断")
	}
	if result.Output != "" || result.Summary != "" || result.Error != "" {
		t.Fatalf("应是空：%+v", result)
	}
}

// **usage 类型错误 → 当空对象**。
func TestBuildSubagentResultFromPayloadBadUsage(t *testing.T) {
	for _, badUsage := range []any{
		"not a dict", 42, nil, []any{1, 2},
	} {
		result := BuildSubagentResultFromPayload(map[string]any{
			"usage": badUsage,
		}, nil)
		if result.InputTokens != 0 {
			t.Errorf("usage=%v 应得 0：%d", badUsage, result.InputTokens)
		}
	}
}

// **字段类型错误 → 兜底**。
func TestBuildSubagentResultFromPayloadBadTypes(t *testing.T) {
	result := BuildSubagentResultFromPayload(map[string]any{
		"status":    42,
		"output":    []string{"x"},
		"truncated": "true", // 字符串不是 bool
		"usage": map[string]any{
			"input_tokens": "abc",
		},
	}, nil)

	// 类型不对时用默认
	if result.Status != SubagentDefaultRunStatus {
		t.Fatalf("应用默认状态：%q", result.Status)
	}
	if result.Output != "" {
		t.Fatalf("应是空：%q", result.Output)
	}
	// **字符串 "true" 不是布尔真**
	if result.Truncated {
		t.Fatal("字符串不该当布尔")
	}
	if result.InputTokens != 0 {
		t.Fatalf("无效用量应是 0：%d", result.InputTokens)
	}
}

// 浮点用量会截断成整数。
func TestBuildSubagentResultFromPayloadFloatUsage(t *testing.T) {
	result := BuildSubagentResultFromPayload(map[string]any{
		"usage": map[string]any{"input_tokens": 100.7},
	}, nil)

	if result.InputTokens != 100 {
		t.Fatalf("应截断成 100：%d", result.InputTokens)
	}
}

// ---------- 输出包装 ----------

// **空输出不包装**。
func TestShouldWrapSubagentOutput(t *testing.T) {
	if ShouldWrapSubagentOutput("") {
		t.Fatal("空输出不该包装")
	}
	if !ShouldWrapSubagentOutput("有内容") {
		t.Fatal("有输出应包装")
	}
	if !ShouldWrapSubagentOutput("  ") {
		t.Fatal("空白也算有输出")
	}
}

// ---------- 描述 ----------

func TestDescribeSubagentTargetResolution(t *testing.T) {
	registry := NewSubagentTargetRegistry()
	registry.Register("profile", func(ref string) SubagentTarget {
		return SubagentProfileTarget{Ref: ref}
	}, true)

	// 成功
	desc := DescribeSubagentTargetResolution(registry.Resolve("profile:x"))
	if !strings.Contains(desc, "profile:x") {
		t.Fatalf("应含目标名：%q", desc)
	}

	// 失败
	desc = DescribeSubagentTargetResolution(registry.Resolve("bad"))
	if !strings.Contains(desc, "error") {
		t.Fatalf("应说错误：%q", desc)
	}
}

func TestDescribeSubagentTargetRegistry(t *testing.T) {
	if got := DescribeSubagentTargetRegistry(nil); !strings.Contains(got, "none") {
		t.Fatalf("应说无：%q", got)
	}

	registry := NewSubagentTargetRegistry()
	registry.Register("profile", func(ref string) SubagentTarget {
		return SubagentProfileTarget{Ref: ref}
	}, true)
	registry.Register("skill", func(ref string) SubagentTarget {
		return SubagentSkillTarget{SkillName: ref}
	}, true)

	desc := DescribeSubagentTargetRegistry(registry)
	if !strings.Contains(desc, "2 prefix") {
		t.Fatalf("应含数量：%q", desc)
	}
}

// ---------- 端到端 ----------

// 注册 → 解析 → 构造目标的完整链路。
func TestSubagentRegistryEndToEnd(t *testing.T) {
	registry := NewSubagentTargetRegistry()

	// 三个内置目标
	if !registry.Register("profile", func(ref string) SubagentTarget {
		return SubagentProfileTarget{Ref: ref}
	}, true) {
		t.Fatal("profile 应注册")
	}
	if !registry.Register("skill", func(ref string) SubagentTarget {
		return SubagentSkillTarget{SkillName: ref}
	}, true) {
		t.Fatal("skill 应注册")
	}
	// remote 的工厂在别处，这里用 profile 占位
	if !registry.Register("remote", func(ref string) SubagentTarget {
		return SubagentProfileTarget{Ref: ref}
	}, true) {
		t.Fatal("remote 应注册")
	}

	// **allowed_specs 顺序**
	if got := registry.AllowedSpecs(); got !=
		"profile:<ref> | remote:<ref> | skill:<ref>" {
		t.Fatalf("顺序不对：%q", got)
	}

	// 三种 spec 都能解析
	cases := map[string]string{
		"profile:backend": "profile:backend",
		"skill:deploy":    "skill:deploy",
		"remote:worker-1": "profile:worker-1", // 占位工厂造的是 profile 目标
	}
	for spec, wantName := range cases {
		resolution := registry.Resolve(spec)
		if !resolution.OK() {
			t.Errorf("%q 应成功：%q", spec, resolution.Error)
			continue
		}
		if resolution.Target.TargetName() != wantName {
			t.Errorf("%q 得到 %q，预期 %q", spec,
				resolution.Target.TargetName(), wantName)
		}
	}

	// **第三方注册被拒**
	if registry.Register("webhook", nil, true) {
		t.Fatal("白名单外应被拒")
	}
	if registry.Register("remote", nil, false) {
		t.Fatal("非内置应被拒")
	}
	// 被拒后仍是 3 个
	if len(registry.Prefixes()) != 3 {
		t.Fatalf("应仍是 3 个：%v", registry.Prefixes())
	}
}

// 远程 payload → 结果的完整链路。
func TestSubagentPayloadEndToEnd(t *testing.T) {
	// 模拟远程目标返回的 payload
	payload := map[string]any{
		"status":  "completed",
		"output":  "远程跑完了",
		"summary": "三处改动",
		"usage": map[string]any{
			"input_tokens":  float64(1500),
			"output_tokens": float64(800),
			"steps":         float64(7),
		},
		"truncated":  false,
		"profile":    "profile:remote-worker",
		"result_ref": "remote-run-abc",
	}

	result := BuildSubagentResultFromPayload(payload, nil)

	if result.RunID != "remote-run-abc" {
		t.Fatalf("应优先 result_ref：%q", result.RunID)
	}
	if result.Output != "远程跑完了" {
		t.Fatalf("output 不对：%q", result.Output)
	}
	if result.InputTokens != 1500 || result.OutputTokens != 800 || result.Steps != 7 {
		t.Fatalf("用量不对：%+v", result)
	}
	if result.Truncated {
		t.Fatal("不该截断")
	}

	// **有输出时要包装**
	if !ShouldWrapSubagentOutput(result.Output) {
		t.Fatal("应包装")
	}

	// 空输出的情况
	empty := BuildSubagentResultFromPayload(map[string]any{
		"status": "completed",
	}, nil)
	if ShouldWrapSubagentOutput(empty.Output) {
		t.Fatal("空输出不该包装")
	}
}
