package agent

import (
	"strings"
	"testing"
)

// ---------- 规划指引 ----------

// **一条相关工具都没有时返回空串**。
func TestRenderPlanningGuidanceEmpty(t *testing.T) {
	got := RenderPlanningGuidance(PlanningGuidanceFlags{})

	if got != "" {
		t.Fatalf("应返回空：%q", got)
	}
}

// 有 todo 时的规则组合。
func TestRenderPlanningGuidanceTodoOnly(t *testing.T) {
	got := RenderPlanningGuidance(PlanningGuidanceFlags{HasTodo: true})

	if got == "" {
		t.Fatal("应有内容")
	}
	if !strings.Contains(got, PlanningGuidanceHeader) {
		t.Fatalf("应含标题：%q", got)
	}
	if !strings.Contains(got, PlanningPlanRule) {
		t.Fatalf("应含 plan 规则：%q", got)
	}
	// **有 todo 才有 finish 规则**
	if !strings.Contains(got, PlanningFinishRule) {
		t.Fatalf("应含 finish 规则：%q", got)
	}
	// **concise 总是有**
	if !strings.Contains(got, PlanningConciseNote) {
		t.Fatalf("应含 concise 说明：%q", got)
	}
	// 不该有委派或后台规则
	if strings.Contains(got, PlanningDelegateRule) {
		t.Fatalf("不该有委派规则：%q", got)
	}
}

// **finish 规则只在有 todo 时出现**。
func TestRenderPlanningGuidanceFinishRequiresTodo(t *testing.T) {
	// 有 subagent 但没 todo
	got := RenderPlanningGuidance(PlanningGuidanceFlags{HasSubagent: true})

	if got == "" {
		t.Fatal("应有内容")
	}
	// **不该有 finish 规则**
	if strings.Contains(got, PlanningFinishRule) {
		t.Fatalf("无 todo 不该有 finish：%q", got)
	}
	// 但应有 concise
	if !strings.Contains(got, PlanningConciseNote) {
		t.Fatalf("应有 concise：%q", got)
	}
}

// 三条规则按顺序组装。
func TestRenderPlanningGuidanceOrder(t *testing.T) {
	got := RenderPlanningGuidance(PlanningGuidanceFlags{
		HasTodo: true, HasSubagent: true, HasBackground: true,
	})

	planIndex := strings.Index(got, PlanningPlanRule)
	delegateIndex := strings.Index(got, PlanningDelegateRule)
	backgroundIndex := strings.Index(got, PlanningBackgroundRule)
	finishIndex := strings.Index(got, PlanningFinishRule)
	conciseIndex := strings.Index(got, PlanningConciseNote)

	if planIndex < 0 || delegateIndex < 0 || backgroundIndex < 0 ||
		finishIndex < 0 || conciseIndex < 0 {
		t.Fatal("五条规则都应存在")
	}

	// 顺序：plan → delegate → background → finish → concise
	if !(planIndex < delegateIndex &&
		delegateIndex < backgroundIndex &&
		backgroundIndex < finishIndex &&
		finishIndex < conciseIndex) {
		t.Fatalf("顺序不对：%d/%d/%d/%d/%d",
			planIndex, delegateIndex, backgroundIndex, finishIndex, conciseIndex)
	}
}

// **标题与规则块之间是单换行，规则之间是双换行**。
func TestRenderPlanningGuidanceJoin(t *testing.T) {
	got := RenderPlanningGuidance(PlanningGuidanceFlags{HasTodo: true})

	// 标题后是单换行
	headerEnd := strings.Index(got, PlanningGuidanceHeader) + len(PlanningGuidanceHeader)
	if !strings.HasPrefix(got[headerEnd:], "\n- **Plan") {
		t.Fatalf("标题后应是单换行：%q", got[headerEnd:headerEnd+20])
	}

	// 规则之间是双换行
	if !strings.Contains(got, "\n\n- **A turn is not finished") {
		t.Fatalf("规则之间应是双换行：%q", got)
	}
}

// plan 规则的两条触发条件。
func TestPlanningPlanRule(t *testing.T) {
	if !strings.Contains(PlanningPlanRule, "more than about three steps") {
		t.Fatalf("应含步数条件：%q", PlanningPlanRule)
	}
	if !strings.Contains(PlanningPlanRule, "touches more than one file") {
		t.Fatalf("应含文件条件：%q", PlanningPlanRule)
	}
	// 不该每轮重新规划
	if !strings.Contains(PlanningPlanRule, "Do not re-plan on every message") {
		t.Fatalf("应禁止重新规划：%q", PlanningPlanRule)
	}
	// 不该攒到最后一次更新
	if !strings.Contains(PlanningPlanRule, "batch several completions") {
		t.Fatalf("应禁止批量更新：%q", PlanningPlanRule)
	}
}

// 委派规则的两个方向。
func TestPlanningDelegateRule(t *testing.T) {
	// 该委派的
	if !strings.Contains(PlanningDelegateRule, "independent and self-contained") {
		t.Fatalf("应说明该委派什么：%q", PlanningDelegateRule)
	}
	// **不该委派的三种**
	if !strings.Contains(PlanningDelegateRule, "critical path") {
		t.Fatalf("应排除关键路径：%q", PlanningDelegateRule)
	}
	if !strings.Contains(PlanningDelegateRule, "context you already hold") {
		t.Fatalf("应排除已有上下文：%q", PlanningDelegateRule)
	}
	if !strings.Contains(PlanningDelegateRule, "single tool call") {
		t.Fatalf("应排除单次调用：%q", PlanningDelegateRule)
	}
}

// 后台规则要排除交互式命令。
func TestPlanningBackgroundRule(t *testing.T) {
	if !strings.Contains(PlanningBackgroundRule, "run_in_background") {
		t.Fatalf("应点名工具：%q", PlanningBackgroundRule)
	}
	// **交互式命令不该后台化**
	if !strings.Contains(PlanningBackgroundRule, "Do not background interactive commands") {
		t.Fatalf("应排除交互式：%q", PlanningBackgroundRule)
	}
	if !strings.Contains(PlanningBackgroundRule, "they will hang") {
		t.Fatalf("应说明后果：%q", PlanningBackgroundRule)
	}
}

// **简短只约束措辞**。
func TestPlanningConciseNote(t *testing.T) {
	if !strings.Contains(PlanningConciseNote, "constrain") {
		t.Fatalf("应说明约束范围：%q", PlanningConciseNote)
	}
	if !strings.Contains(PlanningConciseNote, "wording only") {
		t.Fatalf("应限定为措辞：%q", PlanningConciseNote)
	}
	if !strings.Contains(PlanningConciseNote, "never mean skipping a step") {
		t.Fatalf("应禁止跳过步骤：%q", PlanningConciseNote)
	}
	// 应含中文触发词
	if !strings.Contains(PlanningConciseNote, "简短回答") {
		t.Fatalf("应含中文触发：%q", PlanningConciseNote)
	}
}

// ---------- 视觉能力缓存 ----------

func TestModelCapabilityConstants(t *testing.T) {
	if ModelCapabilityTTLSeconds != 300 {
		t.Fatalf("TTL 应为 300，实际 %d", ModelCapabilityTTLSeconds)
	}
	// 17 个提示片段
	if len(VisionHints) != 17 {
		t.Fatalf("应有 17 个提示：%d", len(VisionHints))
	}
}

// **默认乐观：假设支持**。
func TestSupportsVisionDefault(t *testing.T) {
	cache := NewVisionCapabilityCache()

	if !cache.SupportsVision("some-model") {
		t.Fatal("默认应假设支持")
	}
	// 应记进缓存
	if cache.Size() != 1 {
		t.Fatalf("应记录：%d", cache.Size())
	}
}

// 空模型名返回 false。
func TestSupportsVisionEmptyModel(t *testing.T) {
	cache := NewVisionCapabilityCache()

	if cache.SupportsVision("") {
		t.Fatal("空模型名应返回 false")
	}
	// 不该记录
	if cache.Size() != 0 {
		t.Fatalf("不该记录：%d", cache.Size())
	}
}

// **拒绝后记下来**。
func TestRecordVisionRefusal(t *testing.T) {
	cache := NewVisionCapabilityCache()

	// 首次拒绝算「首次发现」
	if !cache.RecordRefusal("model-a") {
		t.Fatal("首次应报告")
	}

	// 之后不再报告
	if cache.RecordRefusal("model-a") {
		t.Fatal("重复拒绝不该报告")
	}

	// 现在返回 false
	if cache.SupportsVision("model-a") {
		t.Fatal("拒绝后应返回 false")
	}
}

// **先记住支持、再被拒绝 → 首次发现**。
func TestRecordVisionRefusalAfterRemember(t *testing.T) {
	cache := NewVisionCapabilityCache()

	cache.Remember("model-a", true)

	if !cache.RecordRefusal("model-a") {
		t.Fatal("从 true 变 false 应报告")
	}
}

// 空模型名不记录。
func TestRecordVisionRefusalEmptyModel(t *testing.T) {
	cache := NewVisionCapabilityCache()

	if cache.RecordRefusal("") {
		t.Fatal("空模型名不该报告")
	}
	if cache.Size() != 0 {
		t.Fatalf("不该记录：%d", cache.Size())
	}
}

// **过期条目视为未命中**。
func TestVisionCacheExpiry(t *testing.T) {
	cache := NewVisionCapabilityCache()
	current := 1000.0
	cache.SetClock(func() float64 { return current })

	cache.Remember("model-a", false)

	// 未过期
	if supported, hit := cache.Cached("model-a"); !hit || supported {
		t.Fatalf("应命中且为 false：%v/%v", supported, hit)
	}

	// **过期**
	current = 1000 + ModelCapabilityTTLSeconds
	if _, hit := cache.Cached("model-a"); hit {
		t.Fatal("过期应未命中")
	}

	// 过期后再查 SupportsVision 回到默认 true
	if !cache.SupportsVision("model-a") {
		t.Fatal("过期应回默认")
	}
}

// 恰好 TTL 时算过期。
func TestVisionCacheExactTTL(t *testing.T) {
	cache := NewVisionCapabilityCache()
	current := 1000.0
	cache.SetClock(func() float64 { return current })

	cache.Remember("m", true)
	current = 1000 + ModelCapabilityTTLSeconds - 0.001
	if _, hit := cache.Cached("m"); !hit {
		t.Fatal("TTL 内应命中")
	}
	current = 1000 + ModelCapabilityTTLSeconds
	if _, hit := cache.Cached("m"); hit {
		t.Fatal("恰好 TTL 应过期")
	}
}

func TestVisionCacheClear(t *testing.T) {
	cache := NewVisionCapabilityCache()
	cache.Remember("a", true)
	cache.Remember("b", false)

	cache.Clear()

	if cache.Size() != 0 {
		t.Fatalf("应清空：%d", cache.Size())
	}
}

func TestRememberEmptyModel(t *testing.T) {
	cache := NewVisionCapabilityCache()

	cache.Remember("", true)

	if cache.Size() != 0 {
		t.Fatalf("空模型名不该记录：%d", cache.Size())
	}
}

// 并发安全。
func TestVisionCacheConcurrency(t *testing.T) {
	cache := NewVisionCapabilityCache()
	done := make(chan struct{}, 40)

	for i := 0; i < 40; i++ {
		go func(n int) {
			defer func() { done <- struct{}{} }()
			model := "m" + strings.Repeat("x", n%4)
			cache.SupportsVision(model)
			cache.RecordRefusal(model)
			cache.Cached(model)
		}(i)
	}
	for i := 0; i < 40; i++ {
		<-done
	}

	if cache.Size() == 0 {
		t.Fatal("应有记录")
	}
}

// ---------- 提示改写 ----------

func TestPromptRefineConstants(t *testing.T) {
	if PromptRefineMaxTokens != 1200 {
		t.Fatalf("token 上限应为 1200，实际 %d", PromptRefineMaxTokens)
	}
	if PromptRefineMaxInputChars != 4000 {
		t.Fatalf("输入上限应为 4000，实际 %d", PromptRefineMaxInputChars)
	}
	if PromptRefinePurpose != "prompt-refine" {
		t.Fatalf("用途不对：%q", PromptRefinePurpose)
	}
}

// 系统提示的五条规则。
func TestPromptRefineSystemPrompt(t *testing.T) {
	// 1. 保持意图与语言，不翻译
	if !strings.Contains(PromptRefineSystemPrompt, "Never translate") {
		t.Fatalf("应禁止翻译：%q", PromptRefineSystemPrompt)
	}
	// 2. 不添加没提到的
	if !strings.Contains(PromptRefineSystemPrompt, "Never add requirements") {
		t.Fatalf("应禁止添加需求：%q", PromptRefineSystemPrompt)
	}
	// **3. 只改写，不回答不执行**
	if !strings.Contains(PromptRefineSystemPrompt, "Do NOT answer or execute") {
		t.Fatalf("应禁止执行：%q", PromptRefineSystemPrompt)
	}
	// 4. 标识符逐字保留
	if !strings.Contains(PromptRefineSystemPrompt, "verbatim") {
		t.Fatalf("应要求逐字保留：%q", PromptRefineSystemPrompt)
	}
	// 5. 只输出改写结果
	if !strings.Contains(PromptRefineSystemPrompt, "no preface or explanation") {
		t.Fatalf("应禁止前言：%q", PromptRefineSystemPrompt)
	}
}

// **上限随原文长度放宽**。
func TestClampRefinedOutput(t *testing.T) {
	// 短原文：上限 4000
	short := strings.Repeat("x", 5000)
	got := ClampRefinedOutput(short, "短原文")

	if len([]rune(got)) != PromptRefineMaxInputChars {
		t.Fatalf("应截到 4000：%d", len([]rune(got)))
	}

	// **长原文：上限放大到 4 倍**
	long := strings.Repeat("a", 2000)
	limit := 2000 * 4
	huge := strings.Repeat("b", limit+100)
	got = ClampRefinedOutput(huge, long)

	if len([]rune(got)) != limit {
		t.Fatalf("应截到 %d：%d", limit, len([]rune(got)))
	}

	// 不超限时原样
	if got := ClampRefinedOutput("short", "x"); got != "short" {
		t.Fatalf("不该改：%q", got)
	}
}

// 按字符截不是按字节。
func TestClampRefinedOutputChinese(t *testing.T) {
	chinese := strings.Repeat("中", PromptRefineMaxInputChars+100)

	got := ClampRefinedOutput(chinese, "x")

	if len([]rune(got)) != PromptRefineMaxInputChars {
		t.Fatalf("应按字符截：%d", len([]rune(got)))
	}
	if strings.ContainsRune(got, '\uFFFD') {
		t.Fatal("不该有替换字符")
	}
}

func TestBuildPromptRefineMessages(t *testing.T) {
	messages := BuildPromptRefineMessages("帮我看看这个 bug")

	if len(messages) != 2 {
		t.Fatalf("应有 2 条：%d", len(messages))
	}
	if messages[0]["role"] != "system" {
		t.Fatalf("第一条应是 system：%v", messages[0])
	}
	if messages[1]["role"] != "user" {
		t.Fatalf("第二条应是 user：%v", messages[1])
	}
	if messages[1]["content"] != "帮我看看这个 bug" {
		t.Fatalf("用户内容不对：%v", messages[1])
	}
}

// 超长输入要被截。
func TestBuildPromptRefineMessagesClips(t *testing.T) {
	long := strings.Repeat("x", PromptRefineMaxInputChars+500)

	messages := BuildPromptRefineMessages(long)

	if len([]rune(messages[1]["content"])) >= len([]rune(long)) {
		t.Fatal("应被截断")
	}
}

// **三道检查**。
func TestFinalizePromptRefine(t *testing.T) {
	// 1. 调用失败 → 透传
	result := FinalizePromptRefine(BoundedResult{OK: false, Error: "超时"}, "原文")
	if result.OK {
		t.Fatal("应失败")
	}
	if !strings.Contains(result.Error, "超时") {
		t.Fatalf("应透传错误：%q", result.Error)
	}

	// 2. 输出为空 → 报错
	result = FinalizePromptRefine(BoundedResult{OK: true, Text: "   "}, "原文")
	if result.OK {
		t.Fatal("空输出应失败")
	}
	if result.Error != PromptRefineEmptyOutput {
		t.Fatalf("错误不对：%q", result.Error)
	}

	// 3. 正常 → 成功并去空白
	result = FinalizePromptRefine(BoundedResult{OK: true, Text: "  改写后的  "}, "原文")
	if !result.OK {
		t.Fatalf("应成功：%q", result.Error)
	}
	if result.Refined != "改写后的" {
		t.Fatalf("应去空白：%q", result.Refined)
	}
}

func TestPromptRefineResult(t *testing.T) {
	result := PromptRefineResult{Refined: "x", OK: true}

	// **input_tokens 恒为 0**
	if result.InputTokens() != 0 {
		t.Fatalf("应恒为 0：%d", result.InputTokens())
	}

	dict := result.Dict()
	if dict["ok"] != true {
		t.Fatalf("ok 不对：%v", dict)
	}
	// 无错误时不输出
	if _, exists := dict["error"]; exists {
		t.Fatalf("不该有 error：%v", dict)
	}

	// 有错误时输出
	failed := PromptRefineResult{OK: false, Error: "出错了"}
	if failed.Dict()["error"] != "出错了" {
		t.Fatal("应有 error")
	}
}

func TestDescribePromptRefine(t *testing.T) {
	desc := DescribePromptRefine(PromptRefineResult{Refined: "abc", OK: true})
	if !strings.Contains(desc, "3 chars") {
		t.Fatalf("应含长度：%q", desc)
	}

	desc = DescribePromptRefine(PromptRefineResult{OK: false, Error: "坏了"})
	if !strings.Contains(desc, "failed") {
		t.Fatalf("应说明失败：%q", desc)
	}
}

// ---------- 端到端 ----------

// 规划指引的四种标志组合。
func TestPlanningGuidanceMatrix(t *testing.T) {
	cases := []struct {
		name     string
		flags    PlanningGuidanceFlags
		wantPlan bool
		wantDel  bool
		wantBg   bool
		wantFin  bool
	}{
		{"全无", PlanningGuidanceFlags{}, false, false, false, false},
		{"只有 todo", PlanningGuidanceFlags{HasTodo: true}, true, false, false, true},
		{"只有 subagent", PlanningGuidanceFlags{HasSubagent: true}, false, true, false, false},
		{"只有 background", PlanningGuidanceFlags{HasBackground: true}, false, false, true, false},
		{"全有", PlanningGuidanceFlags{HasTodo: true, HasSubagent: true, HasBackground: true},
			true, true, true, true},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := RenderPlanningGuidance(c.flags)

			if !c.wantPlan && !c.wantDel && !c.wantBg {
				if got != "" {
					t.Fatalf("应返回空：%q", got)
				}
				return
			}
			if got == "" {
				t.Fatal("应有内容")
			}
			if strings.Contains(got, PlanningPlanRule) != c.wantPlan {
				t.Errorf("plan 规则不符")
			}
			if strings.Contains(got, PlanningDelegateRule) != c.wantDel {
				t.Errorf("delegate 规则不符")
			}
			if strings.Contains(got, PlanningBackgroundRule) != c.wantBg {
				t.Errorf("background 规则不符")
			}
			if strings.Contains(got, PlanningFinishRule) != c.wantFin {
				t.Errorf("finish 规则不符")
			}
			// **concise 总是有**
			if !strings.Contains(got, PlanningConciseNote) {
				t.Errorf("concise 应总是有")
			}
		})
	}
}

// 视觉能力的完整链路：默认 → 拒绝 → 记忆 → 过期。
func TestVisionCapabilityEndToEnd(t *testing.T) {
	cache := NewVisionCapabilityCache()
	current := 1000.0
	cache.SetClock(func() float64 { return current })

	// 1. 首次查询：乐观假设支持
	if !cache.SupportsVision("gpt-4o-mini") {
		t.Fatal("应假设支持")
	}

	// 2. 实际调用被拒绝
	if !cache.RecordRefusal("gpt-4o-mini") {
		t.Fatal("应报告首次发现")
	}

	// 3. 现在返回不支持
	if cache.SupportsVision("gpt-4o-mini") {
		t.Fatal("应返回不支持")
	}

	// 4. 重复拒绝不刷日志
	if cache.RecordRefusal("gpt-4o-mini") {
		t.Fatal("不该重复报告")
	}

	// 5. 过期后回到乐观假设
	current = 1000 + ModelCapabilityTTLSeconds
	if !cache.SupportsVision("gpt-4o-mini") {
		t.Fatal("过期应回默认支持")
	}
}

// 提示改写的完整链路。
func TestPromptRefineEndToEnd(t *testing.T) {
	// 1. 构造消息
	raw := "帮我把那个 bug 修一下"
	messages := BuildPromptRefineMessages(raw)

	// 2. 系统提示应禁止直接执行
	if !strings.Contains(messages[0]["content"], "Do NOT answer or execute") {
		t.Fatal("应禁止执行")
	}

	// 3. 模型返回改写
	result := FinalizePromptRefine(BoundedResult{
		OK:   true,
		Text: "修复 src/main.go 中 parseConfig 的空指针问题，返回可复现的测试用例",
	}, raw)

	if !result.OK {
		t.Fatalf("应成功：%q", result.Error)
	}

	// 4. 改写结果应保留原文语言（这里是中文）
	if !strings.Contains(result.Refined, "修复") {
		t.Fatalf("应保持语言：%q", result.Refined)
	}

	// 5. 长度合理
	if len([]rune(result.Refined)) > PromptRefineMaxInputChars {
		t.Fatalf("不该超长：%d", len([]rune(result.Refined)))
	}
}
