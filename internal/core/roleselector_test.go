package core

import (
	"strings"
	"testing"
)

func TestAgentRoleConstants(t *testing.T) {
	// **八个角色**
	if len(AgentRoles) != 8 {
		t.Fatalf("应有 8 个角色：%d", len(AgentRoles))
	}
	for _, role := range AgentRoles {
		if !IsKnownAgentRole(role) {
			t.Errorf("%q 应是合法角色", role)
		}
	}
	if IsKnownAgentRole("manager") {
		t.Fatal("manager 不是合法角色")
	}

	// **四个工位**
	workstations := []string{WorkstationKnowledge, WorkstationSkill,
		WorkstationAgent, WorkstationDialogue}
	for _, workstation := range workstations {
		if workstation == "" {
			t.Error("工位不该为空")
		}
	}
}

// ---------- 上下文 ----------

// **缺省值**。
func TestNewAgentContext(t *testing.T) {
	context := NewAgentContext("agent-1", AgentRoleCoder, 7, "write code", 1000.0)

	if context.Status != "pending" {
		t.Fatalf("状态应缺省 pending：%q", context.Status)
	}
	// **updated_at 是 0**
	if context.UpdatedAt != 0 {
		t.Fatalf("updated_at 应是 0：%v", context.UpdatedAt)
	}
	if context.CreatedAt != 1000.0 {
		t.Fatalf("created_at 不对：%v", context.CreatedAt)
	}
	// **空集合不是 nil**
	if context.Memory == nil || context.SharedData == nil ||
		context.ExecutionLog == nil {
		t.Fatal("空集合不该是 nil")
	}
}

// **current_task 条件出现**。
func TestAgentContextDict(t *testing.T) {
	context := NewAgentContext("a", AgentRoleCoder, 1, "t", 1.0)

	dict := context.Dict()
	// **无 current_task 时 10 个字段**
	if len(dict) != 10 {
		t.Fatalf("应有 10 个字段：%d (%v)", len(dict), dict)
	}
	if _, exists := dict["current_task"]; exists {
		t.Fatal("不该有 current_task")
	}

	// **有值时 11 个**
	context.CurrentTask = "doing it"
	dict = context.Dict()
	if len(dict) != 11 {
		t.Fatalf("应有 11 个字段：%d", len(dict))
	}
	if dict["current_task"] != "doing it" {
		t.Fatalf("值不对：%v", dict["current_task"])
	}
}

// ---------- 角色推断 ----------

// **五组关键词**。
func TestInferAgentRoles(t *testing.T) {
	cases := map[string][]string{
		"分析这份数据":            {AgentRoleAnalyst},
		"analyze this":      {AgentRoleAnalyst},
		"生成一个报告":            {AgentRoleAnalyst, AgentRoleDocumenter}, // **同时命中两组**
		"写代码":               {AgentRoleCoder, AgentRoleReviewer},
		"implement feature": {AgentRoleCoder, AgentRoleReviewer},
		"研究这个问题":            {AgentRoleResearcher},
		"search the web":    {AgentRoleResearcher},
		"计划一下":              {AgentRolePlanner},
		"plan the work":     {AgentRolePlanner},
		"生成文档":              {AgentRoleDocumenter},
		"create a file":     {AgentRoleDocumenter},
	}
	for input, want := range cases {
		got := InferAgentRoles(input)
		if len(got) != len(want) {
			t.Errorf("%q 应有 %d 个角色，得到 %v", input, len(want), got)
			continue
		}
		for index := range want {
			if got[index] != want[index] {
				t.Errorf("%q 第 %d 个应是 %q：%v", input, index, want[index], got)
			}
		}
	}
}

// **「代码」一次触发两个角色**。
func TestInferAgentRolesCodeGivesTwo(t *testing.T) {
	roles := InferAgentRoles("帮我写代码")

	if len(roles) != 2 {
		t.Fatalf("应得 2 个：%v", roles)
	}
	if roles[0] != AgentRoleCoder {
		t.Fatalf("首个应是 coder：%v", roles)
	}
	if roles[1] != AgentRoleReviewer {
		t.Fatalf("次个应是 reviewer：%v", roles)
	}
}

// **无命中 → orchestrator**。
func TestInferAgentRolesFallback(t *testing.T) {
	for _, input := range []string{"", "xyz", "   ", "blah blah"} {
		roles := InferAgentRoles(input)
		if len(roles) != 1 || roles[0] != AgentRoleOrchestrator {
			t.Errorf("%q 应得 orchestrator：%v", input, roles)
		}
	}
}

// **大小写不敏感**。
func TestInferAgentRolesCaseInsensitive(t *testing.T) {
	for _, input := range []string{"ANALYZE", "Analyze", "aNaLyZe"} {
		roles := InferAgentRoles(input)
		if len(roles) != 1 || roles[0] != AgentRoleAnalyst {
			t.Errorf("%q 应是 analyst：%v", input, roles)
		}
	}
}

// **顺序按规则表，不按文本出现顺序**。
func TestInferAgentRolesOrder(t *testing.T) {
	// 文本里「代码」在前、「分析」在后
	roles := InferAgentRoles("写代码然后分析")

	// **但 analyst 的规则表在 coder 之前**
	if len(roles) != 3 {
		t.Fatalf("应得 3 个：%v", roles)
	}
	if roles[0] != AgentRoleAnalyst {
		t.Fatalf("analyst 应在最前：%v", roles)
	}
	if roles[1] != AgentRoleCoder || roles[2] != AgentRoleReviewer {
		t.Fatalf("coder/reviewer 应在后：%v", roles)
	}
}

// **多组同时命中**。
func TestInferAgentRolesMultiple(t *testing.T) {
	// 命中 analyst（分析）、coder+reviewer（代码）、researcher（研究）、
	// planner（计划）、documenter（生成）
	roles := InferAgentRoles("分析研究并计划写代码生成文档")

	// **应为 1+2+1+1+1 = 6 个**
	if len(roles) != 6 {
		t.Fatalf("应得 6 个：%v", roles)
	}
	// **按规则表顺序**
	want := []string{AgentRoleAnalyst, AgentRoleCoder, AgentRoleReviewer,
		AgentRoleResearcher, AgentRolePlanner, AgentRoleDocumenter}
	for index := range want {
		if roles[index] != want[index] {
			t.Fatalf("第 %d 个应是 %q：%v", index, want[index], roles)
		}
	}
}

// ---------- 协调计划 ----------

// **纯链式**。
func TestBuildCoordinationPlan(t *testing.T) {
	roles := []string{AgentRoleAnalyst, AgentRoleCoder, AgentRoleReviewer}

	plan := BuildCoordinationPlan(roles)

	// **顺序保持**
	if len(plan.ExecutionOrder) != 3 {
		t.Fatalf("应有 3 步：%d", len(plan.ExecutionOrder))
	}
	for index, role := range roles {
		if plan.ExecutionOrder[index] != role {
			t.Fatalf("第 %d 步不对：%q", index, plan.ExecutionOrder[index])
		}
	}

	// **首个无依赖**
	if len(plan.Dependencies[AgentRoleAnalyst]) != 0 {
		t.Fatalf("首个应无依赖：%v", plan.Dependencies[AgentRoleAnalyst])
	}
	// **后续依赖前一个**
	if len(plan.Dependencies[AgentRoleCoder]) != 1 ||
		plan.Dependencies[AgentRoleCoder][0] != AgentRoleAnalyst {
		t.Fatalf("coder 应依赖 analyst：%v", plan.Dependencies[AgentRoleCoder])
	}
	if len(plan.Dependencies[AgentRoleReviewer]) != 1 ||
		plan.Dependencies[AgentRoleReviewer][0] != AgentRoleCoder {
		t.Fatalf("reviewer 应依赖 coder：%v", plan.Dependencies[AgentRoleReviewer])
	}
}

// 空角色列表。
func TestBuildCoordinationPlanEmpty(t *testing.T) {
	plan := BuildCoordinationPlan(nil)

	if len(plan.ExecutionOrder) != 0 {
		t.Fatalf("应是空：%v", plan.ExecutionOrder)
	}
	if len(plan.Dependencies) != 0 {
		t.Fatalf("依赖应是空：%v", plan.Dependencies)
	}
}

// 单角色。
func TestBuildCoordinationPlanSingle(t *testing.T) {
	plan := BuildCoordinationPlan([]string{AgentRoleCoder})

	if len(plan.ExecutionOrder) != 1 {
		t.Fatalf("应有 1 步：%v", plan.ExecutionOrder)
	}
	// **唯一角色无依赖**
	if deps, exists := plan.Dependencies[AgentRoleCoder]; !exists || len(deps) != 0 {
		t.Fatalf("应无依赖：%v", plan.Dependencies)
	}
}

// Dict 形状。
func TestCoordinationPlanDict(t *testing.T) {
	plan := BuildCoordinationPlan([]string{AgentRoleAnalyst, AgentRoleCoder})
	dict := plan.Dict()

	if len(dict) != 2 {
		t.Fatalf("应有 2 个字段：%d", len(dict))
	}
	order, ok := dict["execution_order"].([]any)
	if !ok || len(order) != 2 {
		t.Fatalf("order 不对：%v", dict["execution_order"])
	}
	deps, ok := dict["dependencies"].(map[string]any)
	if !ok || len(deps) != 2 {
		t.Fatalf("dependencies 不对：%v", dict["dependencies"])
	}
}

// ---------- 技能合并 ----------

// helper：造一条能力。
func capability(id string, callCount int) MatchableCapability {
	return MatchableCapability{CapabilityID: id, Name: id, CallCount: callCount}
}

// **四步**。
func TestMergeMatchedCapabilities(t *testing.T) {
	preferred := []MatchableCapability{capability("pref-a", 10)}
	searched := []MatchableCapability{
		capability("found-a", 5),
		capability("found-b", 20),
	}

	got := MergeMatchedCapabilities(preferred, searched, nil, 10)

	// **全部保留，按调用次数降序**
	if len(got) != 3 {
		t.Fatalf("应有 3 条：%v", got)
	}
	// **found-b(20) > pref-a(10) > found-a(5)**
	if got[0].CapabilityID != "found-b" {
		t.Fatalf("首条应是 found-b：%v", got)
	}
	if got[1].CapabilityID != "pref-a" {
		t.Fatalf("次条应是 pref-a：%v", got)
	}
	if got[2].CapabilityID != "found-a" {
		t.Fatalf("末条应是 found-a：%v", got)
	}
}

// **偏好只保证被包含，不保证顺序**。
func TestMergeMatchedCapabilitiesPreferredNotFirst(t *testing.T) {
	// 偏好能力调用次数低
	preferred := []MatchableCapability{capability("pref", 1)}
	searched := []MatchableCapability{capability("hot", 100)}

	got := MergeMatchedCapabilities(preferred, searched, nil, 10)

	// **常用的搜索能力排到前面**
	if got[0].CapabilityID != "hot" {
		t.Fatalf("常用的应在前：%v", got)
	}
	// **偏好能力仍被包含**
	if got[1].CapabilityID != "pref" {
		t.Fatalf("偏好的应在后但被包含：%v", got)
	}
}

// **去重**。
func TestMergeMatchedCapabilitiesDedupe(t *testing.T) {
	preferred := []MatchableCapability{capability("same", 5)}
	searched := []MatchableCapability{
		capability("same", 10), // 同一个 ID，不同调用次数
		capability("other", 3),
	}

	got := MergeMatchedCapabilities(preferred, searched, nil, 10)

	// **只出现一次**
	count := 0
	for _, item := range got {
		if item.CapabilityID == "same" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("应只出现一次：%v", got)
	}
	// **保留偏好里的那个（CallCount=5，不是搜索的 10）**
	//
	// 排序后 same(5) 在 other(3) 之前，所以查下标 0。
	if got[0].CapabilityID != "same" || got[0].CallCount != 5 {
		t.Fatalf("应保留偏好的版本：%v", got)
	}
}

// **排除禁止**。
func TestMergeMatchedCapabilitiesForbidden(t *testing.T) {
	searched := []MatchableCapability{
		capability("banned", 100),
		capability("allowed", 1),
	}

	got := MergeMatchedCapabilities(nil, searched, []string{"banned"}, 10)

	if len(got) != 1 {
		t.Fatalf("应有 1 条：%v", got)
	}
	if got[0].CapabilityID != "allowed" {
		t.Fatalf("不对：%v", got)
	}
}

// **禁止不影响偏好**。
func TestMergeMatchedCapabilitiesForbiddenNotAppliedToPreferred(t *testing.T) {
	// 偏好里有、禁止里也有
	preferred := []MatchableCapability{capability("conflict", 5)}

	got := MergeMatchedCapabilities(preferred, nil, []string{"conflict"}, 10)

	// **偏好优先保留**
	if len(got) != 1 {
		t.Fatalf("偏好应保留：%v", got)
	}
}

// **截断**。
func TestMergeMatchedCapabilitiesTopK(t *testing.T) {
	searched := make([]MatchableCapability, 10)
	for index := range searched {
		searched[index] = capability("cap-"+string(rune('a'+index)), index)
	}

	got := MergeMatchedCapabilities(nil, searched, nil, 3)

	if len(got) != 3 {
		t.Fatalf("应截到 3：%d", len(got))
	}
	// **保留调用次数最高的三个**
	if got[0].CallCount != 9 {
		t.Fatalf("首条应是最高的：%v", got)
	}
}

// **topK <= 0 → 空**。
func TestMergeMatchedCapabilitiesZeroTopK(t *testing.T) {
	searched := []MatchableCapability{capability("a", 1)}

	for _, topK := range []int{0, -1, -100} {
		got := MergeMatchedCapabilities(nil, searched, nil, topK)
		if len(got) != 0 {
			t.Errorf("topK=%d 应得空：%v", topK, got)
		}
	}
}

// **同调用次数时按插入顺序**。
func TestMergeMatchedCapabilitiesTieBreak(t *testing.T) {
	preferred := []MatchableCapability{capability("pref", 5)}
	searched := []MatchableCapability{capability("found", 5)}

	got := MergeMatchedCapabilities(preferred, searched, nil, 10)

	// **偏好先插入 → 排在前面**
	if got[0].CapabilityID != "pref" {
		t.Fatalf("同分时偏好应在先：%v", got)
	}
}

// 空输入。
func TestMergeMatchedCapabilitiesEmpty(t *testing.T) {
	got := MergeMatchedCapabilities(nil, nil, nil, 10)

	if len(got) != 0 {
		t.Fatalf("应是空：%v", got)
	}
}

// ---------- 单角色匹配 ----------

// **三步**。
func TestMatchSkillsForRole(t *testing.T) {
	profile := RoleProfile{
		RoleID:                AgentRoleCoder,
		PreferredCapabilities: []string{"skill:write_file"},
		ForbiddenCapabilities: []string{"knowledge:kb_search"},
	}

	// **注入查询**
	lookup := func(id string) (MatchableCapability, bool) {
		if id == "skill:write_file" {
			return capability(id, 3), true
		}
		return MatchableCapability{}, false
	}

	searched := []MatchableCapability{
		capability("knowledge:kb_search", 100), // 被禁止
		capability("skill:read_file", 10),
	}

	got := MatchSkillsForRole(profile, searched, lookup, 5)

	// **禁止的被排除**
	for _, item := range got {
		if item.CapabilityID == "knowledge:kb_search" {
			t.Fatalf("禁止的应被排除：%v", got)
		}
	}
	// **偏好与搜索都在**
	if len(got) != 2 {
		t.Fatalf("应有 2 条：%v", got)
	}
}

// **查询失败的偏好被跳过**。
func TestMatchSkillsForRoleLookupFails(t *testing.T) {
	profile := RoleProfile{
		RoleID:                AgentRoleCoder,
		PreferredCapabilities: []string{"missing"},
	}

	lookup := func(id string) (MatchableCapability, bool) {
		return MatchableCapability{}, false
	}

	got := MatchSkillsForRole(profile, nil, lookup, 5)

	if len(got) != 0 {
		t.Fatalf("应是空：%v", got)
	}
}

// **只取第一个工位**。
func TestPreferredWorkstation(t *testing.T) {
	// 多个工位 → 第一个
	profile := RoleProfile{
		AllowedWorkstations: []string{WorkstationKnowledge, WorkstationSkill},
	}
	got, ok := PreferredWorkstation(profile)
	if !ok || got != WorkstationKnowledge {
		t.Fatalf("应取第一个：%q", got)
	}

	// **无工位 → 不限定**
	if _, ok := PreferredWorkstation(RoleProfile{}); ok {
		t.Fatal("无工位应不限定")
	}
}

// ---------- 推荐结果 ----------

func TestRoleRecommendationDict(t *testing.T) {
	result := RoleRecommendation{
		RecommendedRoles: []string{AgentRoleCoder},
		RoleSkillMapping: map[string][]RoleSkillEntry{
			AgentRoleCoder: {{CapabilityID: "x", Name: "X", UsageCount: 5}},
		},
		CoordinationPlan: BuildCoordinationPlan([]string{AgentRoleCoder}),
	}

	dict := result.Dict()

	if len(dict) != 3 {
		t.Fatalf("应有 3 个字段：%d", len(dict))
	}
	mapping, ok := dict["role_skill_mapping"].(map[string]any)
	if !ok {
		t.Fatalf("mapping 应是对象：%T", dict["role_skill_mapping"])
	}
	entries, ok := mapping[AgentRoleCoder].([]any)
	if !ok || len(entries) != 1 {
		t.Fatalf("条目不对：%v", mapping[AgentRoleCoder])
	}
	entry, ok := entries[0].(map[string]any)
	if !ok || entry["usage_count"] != 5 {
		t.Fatalf("条目字段不对：%v", entries[0])
	}
}

// ---------- 描述 ----------

func TestDescribeAgentRoles(t *testing.T) {
	if got := DescribeAgentRoles(nil); !strings.Contains(got, "none") {
		t.Fatalf("应说没有：%q", got)
	}
	got := DescribeAgentRoles([]string{AgentRoleCoder, AgentRoleReviewer})
	if !strings.Contains(got, "2") {
		t.Fatalf("应报数量：%q", got)
	}
}

func TestDescribeCoordinationPlan(t *testing.T) {
	plan := BuildCoordinationPlan([]string{AgentRoleAnalyst, AgentRoleCoder})
	desc := DescribeCoordinationPlan(plan)

	if !strings.Contains(desc, "2 step") {
		t.Fatalf("应报步数：%q", desc)
	}
	if !strings.Contains(desc, "chain") {
		t.Fatalf("应说链式：%q", desc)
	}
}

func TestDescribeMatchedCapabilities(t *testing.T) {
	if got := DescribeMatchedCapabilities(nil); !strings.Contains(got, "none") {
		t.Fatalf("应说没有：%q", got)
	}

	got := DescribeMatchedCapabilities([]MatchableCapability{
		capability("a", 1), capability("b", 2),
	})
	if !strings.Contains(got, "2") {
		t.Fatalf("应报数量：%q", got)
	}
	// **只列前三个**
	if strings.Contains(got, "c") && !strings.Contains(got, "a, b") {
		t.Fatalf("格式不对：%q", got)
	}
}

func TestDescribeRoleProfile(t *testing.T) {
	profile := RoleProfile{
		RoleID: AgentRoleCoder, Name: "编码者", Version: "1.0.0",
		PreferredCapabilities: []string{"a", "b"},
		ForbiddenCapabilities: []string{"c"},
	}
	desc := DescribeRoleProfile(profile)

	for _, expected := range []string{"coder", "编码者", "1.0.0", "2 preferred", "1 forbidden"} {
		if !strings.Contains(desc, expected) {
			t.Errorf("应含 %q：%q", expected, desc)
		}
	}
}

// ---------- 端到端 ----------

// 一次角色推荐的完整链。
func TestAgentRoleRecommendationEndToEnd(t *testing.T) {
	// 1. **从描述推断角色**
	roles := InferAgentRoles("分析并写代码")
	if len(roles) != 3 {
		t.Fatalf("应得 3 个角色：%v", roles)
	}
	if roles[0] != AgentRoleAnalyst {
		t.Fatalf("首个应是 analyst：%v", roles)
	}

	// 2. **构造协调计划**
	plan := BuildCoordinationPlan(roles)
	if len(plan.ExecutionOrder) != 3 {
		t.Fatalf("应有 3 步：%v", plan.ExecutionOrder)
	}

	// 3. **为一个角色匹配技能**
	profile := RoleProfile{
		RoleID:                AgentRoleCoder,
		PreferredCapabilities: []string{"skill:write_file"},
		ForbiddenCapabilities: []string{"knowledge:kb_search"},
		AllowedWorkstations:   []string{WorkstationSkill},
	}
	lookup := func(id string) (MatchableCapability, bool) {
		return capability(id, 2), true
	}
	searched := []MatchableCapability{
		capability("skill:read_file", 20),
		capability("knowledge:kb_search", 50),
	}

	matched := MatchSkillsForRole(profile, searched, lookup, 3)
	if len(matched) != 2 {
		t.Fatalf("应有 2 条：%v", matched)
	}
	// **常用的在前**
	if matched[0].CapabilityID != "skill:read_file" {
		t.Fatalf("常用的应在先：%v", matched)
	}

	// 4. **组装推荐结果**
	result := RoleRecommendation{
		RecommendedRoles: roles,
		RoleSkillMapping: map[string][]RoleSkillEntry{
			AgentRoleCoder: {
				{CapabilityID: matched[0].CapabilityID, Name: matched[0].Name,
					UsageCount: matched[0].CallCount},
			},
		},
		CoordinationPlan: plan,
	}

	// 5. **Dict 形状**
	dict := result.Dict()
	if len(dict) != 3 {
		t.Fatalf("应有 3 个字段：%d", len(dict))
	}

	// 6. **工位**
	if workstation, ok := PreferredWorkstation(profile); !ok ||
		workstation != WorkstationSkill {
		t.Fatalf("工位不对：%q", workstation)
	}
}

// 绝对禁止列表阻止能力泄露。
func TestAgentRoleForbiddenCapabilityDefense(t *testing.T) {
	// **coder 禁止 knowledge:kb_search**（源实现的缺省画像）
	profile := RoleProfile{
		RoleID:                AgentRoleCoder,
		ForbiddenCapabilities: []string{"knowledge:kb_search"},
	}

	lookup := func(id string) (MatchableCapability, bool) {
		return MatchableCapability{}, false
	}

	// 搜索返回了被禁止的能力
	searched := []MatchableCapability{
		capability("knowledge:kb_search", 999),
	}

	matched := MatchSkillsForRole(profile, searched, lookup, 10)

	// **被排除**
	for _, item := range matched {
		if item.CapabilityID == "knowledge:kb_search" {
			t.Fatal("禁止的能力不该出现")
		}
	}
	if len(matched) != 0 {
		t.Fatalf("应是空：%v", matched)
	}
}
