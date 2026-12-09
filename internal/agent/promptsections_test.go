package agent

import (
	"strings"
	"testing"
)

func TestSectionNames(t *testing.T) {
	// 15 个段名，值与源实现一致
	cases := map[string]string{
		SectionStablePrefix:     "stable_prefix",
		SectionPersona:          "persona",
		SectionHarnessSuffix:    "harness_suffix",
		SectionTenantSuffix:     "tenant_suffix",
		SectionControlsSuffix:   "controls_suffix",
		SectionPlanningSuffix:   "planning_suffix",
		SectionNarrationSuffix:  "narration_suffix",
		SectionDataPlanePolicy:  "data_plane_policy",
		SectionGoalContext:      "goal_context",
		SectionMemory:           "memory",
		SectionKnowledge:        "knowledge",
		SectionHookContext:      "hook_context",
		SectionReport:           "report",
		SectionShadowWorkspace:  "shadow_workspace",
		SectionToolChangeNotice: "tool_change_notice",
	}
	for constant, want := range cases {
		if constant != want {
			t.Errorf("常量值不对：%q vs %q", constant, want)
		}
	}
}

// **8 个内联 + 7 个独立 = 15**。
func TestSectionOrderSizes(t *testing.T) {
	if len(InlineOrder) != 8 {
		t.Fatalf("内联应有 8 个：%d", len(InlineOrder))
	}
	if len(StandaloneOrder) != 7 {
		t.Fatalf("独立应有 7 个：%d", len(StandaloneOrder))
	}
	if got := len(AllSectionNames()); got != 15 {
		t.Fatalf("总共应有 15 个：%d", got)
	}
}

// **`stable_prefix` 必须在最前**（缓存锚点）。
func TestInlineOrderStartsWithStablePrefix(t *testing.T) {
	if InlineOrder[0] != SectionStablePrefix {
		t.Fatalf("第一个应是 stable_prefix：%q", InlineOrder[0])
	}
}

// 完整顺序。
func TestInlineOrderExact(t *testing.T) {
	want := []string{
		"stable_prefix", "persona", "harness_suffix", "tenant_suffix",
		"controls_suffix", "planning_suffix", "narration_suffix",
		"data_plane_policy",
	}
	if len(InlineOrder) != len(want) {
		t.Fatalf("长度不对：%d", len(InlineOrder))
	}
	for i, name := range want {
		if InlineOrder[i] != name {
			t.Fatalf("第 %d 位应是 %q：%q", i, name, InlineOrder[i])
		}
	}
}

func TestStandaloneOrderExact(t *testing.T) {
	want := []string{
		"shadow_workspace", "goal_context", "memory", "knowledge",
		"hook_context", "report", "tool_change_notice",
	}
	if len(StandaloneOrder) != len(want) {
		t.Fatalf("长度不对：%d", len(StandaloneOrder))
	}
	for i, name := range want {
		if StandaloneOrder[i] != name {
			t.Fatalf("第 %d 位应是 %q：%q", i, name, StandaloneOrder[i])
		}
	}
}

// 顺序表必须自洽。
func TestValidateSectionOrders(t *testing.T) {
	problems := ValidateSectionOrders()

	if len(problems) != 0 {
		t.Fatalf("不该有问题：%v", problems)
	}
}

// ---------- 拼装 ----------

// **按顺序拼、空段跳过**。
func TestRenderInline(t *testing.T) {
	sections := PromptSections{
		Inline: map[string]string{
			SectionStablePrefix:   "前缀",
			SectionPersona:        "人格",
			SectionPlanningSuffix: "规划",
		},
	}

	rendered := sections.RenderInline()

	if rendered != "前缀\n\n人格\n\n规划" {
		t.Fatalf("拼装不对：%q", rendered)
	}
	// **顺序：stable_prefix 在 persona 前**
	if strings.Index(rendered, "前缀") > strings.Index(rendered, "人格") {
		t.Fatalf("顺序不对：%q", rendered)
	}
}

// **空段不产生多余分隔符**。
func TestRenderInlineSkipsEmpty(t *testing.T) {
	sections := PromptSections{
		Inline: map[string]string{
			SectionStablePrefix:  "A",
			SectionPersona:       "",
			SectionHarnessSuffix: "",
			SectionTenantSuffix:  "B",
		},
	}

	rendered := sections.RenderInline()

	// 只有 A 与 B，中间恰好一个分隔符
	if rendered != "A\n\nB" {
		t.Fatalf("不该有多余分隔：%q", rendered)
	}
	// **不该出现四个换行**
	if strings.Contains(rendered, "\n\n\n\n") {
		t.Fatalf("出现了双倍分隔：%q", rendered)
	}
}

// 全空 → 空串。
func TestRenderInlineAllEmpty(t *testing.T) {
	sections := PromptSections{Inline: map[string]string{}}

	if got := sections.RenderInline(); got != "" {
		t.Fatalf("应是空：%q", got)
	}

	// 零值结构体也安全
	if got := (PromptSections{}).RenderInline(); got != "" {
		t.Fatalf("应是空：%q", got)
	}
}

// **独立段不进内联**。
func TestRenderInlineExcludesStandalone(t *testing.T) {
	sections := PromptSections{
		Inline: map[string]string{
			SectionStablePrefix: "内联",
		},
		Standalone: map[string]string{
			SectionGoalContext: "独立",
			SectionMemory:      "记忆",
		},
	}

	rendered := sections.RenderInline()

	if strings.Contains(rendered, "独立") {
		t.Fatalf("不该含独立段：%q", rendered)
	}
	if strings.Contains(rendered, "记忆") {
		t.Fatalf("不该含独立段：%q", rendered)
	}
}

func TestStandaloneTexts(t *testing.T) {
	sections := PromptSections{
		Standalone: map[string]string{
			SectionGoalContext: "目标",
			SectionMemory:      "",
			SectionKnowledge:   "知识",
		},
	}

	texts := sections.StandaloneTexts()

	if len(texts) != 2 {
		t.Fatalf("应有 2 段：%v", texts)
	}
	// **按 STANDALONE_ORDER 排序**
	if texts[0] != "目标" {
		t.Fatalf("第一段应是目标：%v", texts)
	}
	if texts[1] != "知识" {
		t.Fatalf("第二段应是知识：%v", texts)
	}
}

// **独立段的顺序与内联不同**。
func TestStandaloneOrderDiffersFromInline(t *testing.T) {
	sections := PromptSections{
		Standalone: map[string]string{
			SectionToolChangeNotice: "通知",
			SectionShadowWorkspace:  "影子",
			SectionGoalContext:      "目标",
		},
	}

	texts := sections.StandaloneTexts()

	// shadow_workspace → goal_context → tool_change_notice
	if len(texts) != 3 || texts[0] != "影子" || texts[1] != "目标" || texts[2] != "通知" {
		t.Fatalf("顺序不对：%v", texts)
	}
}

func TestRenderStandalone(t *testing.T) {
	sections := PromptSections{
		Standalone: map[string]string{
			SectionGoalContext: "目标",
			SectionMemory:      "记忆",
		},
	}

	rendered := sections.RenderStandalone()

	if rendered != "目标\n\n记忆" {
		t.Fatalf("拼装不对：%q", rendered)
	}
}

// ---------- merged ----------

// **缺失的段给空串而不是省略键**。
func TestPromptSectionsMerged(t *testing.T) {
	sections := PromptSections{
		Inline: map[string]string{
			SectionStablePrefix: "前缀",
		},
		Standalone: map[string]string{
			SectionGoalContext: "目标",
		},
	}

	merged := sections.Merged()

	// **15 个键都在**
	if len(merged) != 15 {
		t.Fatalf("应有 15 个键：%d", len(merged))
	}
	if merged[SectionStablePrefix] != "前缀" {
		t.Fatalf("有内容的段不对：%v", merged[SectionStablePrefix])
	}
	// **缺失的段是空串，不是不存在**
	if value, exists := merged[SectionPersona]; !exists {
		t.Fatal("键应存在")
	} else if value != "" {
		t.Fatalf("应是空串：%q", value)
	}
	// 独立段也在
	if merged[SectionGoalContext] != "目标" {
		t.Fatalf("独立段不对：%v", merged[SectionGoalContext])
	}
}

// **merged 保留空段，renderInline 跳过**（两者刻意不同）。
func TestMergedVersusRenderInline(t *testing.T) {
	sections := PromptSections{
		Inline: map[string]string{SectionStablePrefix: "A"},
	}

	merged := sections.Merged()
	rendered := sections.RenderInline()

	// merged 有 15 个键（含 7 个空的内联段）
	if len(merged) != 15 {
		t.Fatalf("merged 应有 15 个：%d", len(merged))
	}
	// renderInline 只有 A
	if rendered != "A" {
		t.Fatalf("渲染不对：%q", rendered)
	}
}

// ---------- diff ----------

// **新增 / 修改 / 删除三路**。
func TestDiffSections(t *testing.T) {
	previous := map[string]string{
		"same":    "值",
		"changed": "旧",
		"removed": "要删的",
	}
	current := map[string]string{
		"same":    "值",
		"changed": "新",
		"added":   "新增的",
	}

	patch := DiffSections(previous, current)

	// **unchanged 不在 patch 里**
	if _, exists := patch["same"]; exists {
		t.Fatal("未变的段不该在 patch 里")
	}
	// 修改
	if patch["changed"] == nil || *patch["changed"] != "新" {
		t.Fatalf("修改不对：%v", patch["changed"])
	}
	// **删除记成 nil**
	if value, exists := patch["removed"]; !exists || value != nil {
		t.Fatalf("删除应是 nil：%v", value)
	}
	// 新增
	if patch["added"] == nil || *patch["added"] != "新增的" {
		t.Fatalf("新增不对：%v", patch["added"])
	}
	if len(patch) != 3 {
		t.Fatalf("应有 3 项：%v", patch)
	}
}

// **空值记为删除而不是设为空串**。
func TestDiffSectionsEmptyIsRemoval(t *testing.T) {
	previous := map[string]string{"a": "内容"}
	current := map[string]string{"a": ""}

	patch := DiffSections(previous, current)

	value, exists := patch["a"]
	if !exists {
		t.Fatal("应记为变更")
	}
	// **必须是 nil，不是指向空串的指针**
	if value != nil {
		t.Fatalf("应是 nil（删除）：%q", *value)
	}
}

// 缺失键与空串等价。
func TestDiffSectionsMissingEqualsEmpty(t *testing.T) {
	// previous 没有 a，current 里 a 是空串 → 无变化
	patch := DiffSections(map[string]string{}, map[string]string{"a": ""})
	if len(patch) != 0 {
		t.Fatalf("应是空 patch：%v", patch)
	}

	// previous 里 a 是空串，current 没有 a → 无变化
	patch = DiffSections(map[string]string{"a": ""}, map[string]string{})
	if len(patch) != 0 {
		t.Fatalf("应是空 patch：%v", patch)
	}
}

// 相同集合 → 空 patch。
func TestDiffSectionsIdentical(t *testing.T) {
	sections := map[string]string{"a": "1", "b": "2"}

	patch := DiffSections(sections, sections)

	if !patch.IsEmpty() {
		t.Fatalf("应是空：%v", patch)
	}
}

// 两次都空 → 空 patch。
func TestDiffSectionsBothEmpty(t *testing.T) {
	patch := DiffSections(nil, nil)

	if !patch.IsEmpty() {
		t.Fatalf("应是空：%v", patch)
	}
}

// patch 的分类访问器。
func TestSectionPatchAccessors(t *testing.T) {
	a := "新值"
	patch := SectionPatch{
		"changed": &a,
		"removed": nil,
		"added":   &a,
	}

	removed := patch.Removed()
	if len(removed) != 1 || removed[0] != "removed" {
		t.Fatalf("删除列表不对：%v", removed)
	}

	changed := patch.Changed()
	if len(changed) != 2 {
		t.Fatalf("变更列表不对：%v", changed)
	}
	// **排序**
	if changed[0] != "added" || changed[1] != "changed" {
		t.Fatalf("应排序：%v", changed)
	}
}

// ---------- 描述 ----------

func TestDescribeSections(t *testing.T) {
	// 全空
	got := DescribeSections(PromptSections{})
	if !strings.Contains(got, "0/8") {
		t.Fatalf("应说明内联数：%q", got)
	}
	if !strings.Contains(got, "0/7") {
		t.Fatalf("应说明独立数：%q", got)
	}

	// 部分
	sections := PromptSections{
		Inline: map[string]string{
			SectionStablePrefix: "a",
			SectionPersona:      "b",
		},
		Standalone: map[string]string{
			SectionMemory: "c",
		},
	}
	got = DescribeSections(sections)
	if !strings.Contains(got, "2/8") {
		t.Fatalf("内联数不对：%q", got)
	}
	if !strings.Contains(got, "1/7") {
		t.Fatalf("独立数不对：%q", got)
	}
}

// ---------- 端到端 ----------

// 缓存的真实场景：只有 goal_context 变化时，
// 内联部分必须完全不变。
func TestCacheStabilityEndToEnd(t *testing.T) {
	stableInline := map[string]string{
		SectionStablePrefix:  "系统约定",
		SectionPersona:       "你是助手",
		SectionHarnessSuffix: "宿主补充",
	}

	// 第一轮
	first := PromptSections{
		Inline:     copyMap(stableInline),
		Standalone: map[string]string{SectionGoalContext: "第 1 轮"},
	}
	// 第二轮：只有独立段变了
	second := PromptSections{
		Inline:     copyMap(stableInline),
		Standalone: map[string]string{SectionGoalContext: "第 2 轮"},
	}

	// **内联渲染必须一致**（这就是缓存能命中的条件）
	if first.RenderInline() != second.RenderInline() {
		t.Fatalf("内联不该变：%q vs %q", first.RenderInline(), second.RenderInline())
	}

	// **独立段必须不同**
	if first.RenderStandalone() == second.RenderStandalone() {
		t.Fatal("独立段应该不同")
	}

	// **patch 里只有 goal_context**
	patch := DiffSections(first.Merged(), second.Merged())
	if len(patch) != 1 {
		t.Fatalf("只该有 1 项变更：%v", patch)
	}
	if patch[SectionGoalContext] == nil {
		t.Fatal("goal_context 应是设置而非删除")
	}
}

// copyMap 复制字符串映射。
func copyMap(source map[string]string) map[string]string {
	out := make(map[string]string, len(source))
	for key, value := range source {
		out[key] = value
	}
	return out
}

// 完整的段集合拼装链路。
func TestPromptSectionsEndToEnd(t *testing.T) {
	sections := NewPromptSections()

	// 内联段
	sections.Inline[SectionStablePrefix] = "## 稳定前缀"
	sections.Inline[SectionPersona] = "## 人格"
	sections.Inline[SectionPlanningSuffix] = "## 规划规则"

	// 独立段
	sections.Standalone[SectionShadowWorkspace] = "## 影子工作区"
	sections.Standalone[SectionGoalContext] = "## 自动续跑"
	sections.Standalone[SectionHookContext] = "## 钩子上下文"

	// 1. 内联渲染
	inline := sections.RenderInline()
	if !strings.HasPrefix(inline, "## 稳定前缀") {
		t.Fatalf("应以稳定前缀开头：%q", inline)
	}
	// **独立段不该出现在内联里**
	for _, absent := range []string{"影子工作区", "自动续跑", "钩子上下文"} {
		if strings.Contains(inline, absent) {
			t.Fatalf("内联里不该有 %q：%q", absent, inline)
		}
	}

	// 2. 独立段渲染
	standalone := sections.StandaloneTexts()
	if len(standalone) != 3 {
		t.Fatalf("应有 3 段：%v", standalone)
	}
	// **顺序：影子 → 目标 → 钩子**
	if standalone[0] != "## 影子工作区" || standalone[1] != "## 自动续跑" ||
		standalone[2] != "## 钩子上下文" {
		t.Fatalf("顺序不对：%v", standalone)
	}

	// 3. 合并视图
	merged := sections.Merged()
	if len(merged) != 15 {
		t.Fatalf("merged 应有 15 个：%d", len(merged))
	}
	// 空段在内
	if merged[SectionReport] != "" {
		t.Fatalf("未设置的段应是空：%q", merged[SectionReport])
	}

	// 4. 描述
	desc := DescribeSections(*sections)
	if !strings.Contains(desc, "3/8") {
		t.Fatalf("内联数不对：%q", desc)
	}
	if !strings.Contains(desc, "3/7") {
		t.Fatalf("独立数不对：%q", desc)
	}
}

// 段被移除时的完整链路。
func TestSectionRemovalEndToEnd(t *testing.T) {
	previous := map[string]string{
		SectionStablePrefix: "前缀",
		SectionMemory:       "旧记忆",
	}
	current := map[string]string{
		SectionStablePrefix: "前缀",
		// memory 被移除了
	}

	patch := DiffSections(previous, current)

	if !patch.IsEmpty() {
		// 应该有一项：memory → nil
	}
	if len(patch) != 1 {
		t.Fatalf("应有 1 项：%v", patch)
	}
	if value := patch[SectionMemory]; value != nil {
		t.Fatalf("应是删除：%v", value)
	}

	removed := patch.Removed()
	if len(removed) != 1 || removed[0] != SectionMemory {
		t.Fatalf("移除列表不对：%v", removed)
	}

	// **渲染层面两者等价**（空段被跳过）
	beforeSections := PromptSections{
		Inline:     map[string]string{SectionStablePrefix: "前缀"},
		Standalone: map[string]string{SectionMemory: "旧记忆"},
	}
	afterSections := PromptSections{
		Inline:     map[string]string{SectionStablePrefix: "前缀"},
		Standalone: map[string]string{},
	}
	if beforeSections.RenderInline() != afterSections.RenderInline() {
		t.Fatal("内联不该受独立段影响")
	}
	if afterSections.RenderStandalone() != "" {
		t.Fatalf("移除后应是空：%q", afterSections.RenderStandalone())
	}
}
