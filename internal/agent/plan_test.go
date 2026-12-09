package agent

import (
	"strings"
	"testing"
)

func TestPlanConstants(t *testing.T) {
	// 与 plan.py:5-6 一致
	if MaxPlanSteps != 50 {
		t.Fatalf("步骤上限应为 50，实际 %d", MaxPlanSteps)
	}
	for _, status := range []string{"pending", "in_progress", "completed"} {
		if !IsValidStepStatus(status) {
			t.Errorf("%q 应合法", status)
		}
	}
	if IsValidStepStatus("bogus") || IsValidStepStatus("") {
		t.Fatal("非法状态不该通过")
	}
}

// ---------- 归一化 ----------

func TestNormalizePlanBasic(t *testing.T) {
	raw := []any{
		map[string]any{"content": "第一步"},
		map[string]any{"content": "第二步", "status": "completed"},
	}

	plan, errors := NormalizePlan(raw, 1)
	if len(errors) != 0 {
		t.Fatalf("不该有错误：%v", errors)
	}
	if len(plan.Steps) != 2 {
		t.Fatalf("应有 2 步：%v", plan.Steps)
	}
	// ID 自动生成
	if plan.Steps[0].ID != "t1" || plan.Steps[1].ID != "t2" {
		t.Fatalf("ID 不对：%v", plan.Steps)
	}
	// 默认状态
	if plan.Steps[0].Status != StepPending {
		t.Fatalf("默认应是 pending：%q", plan.Steps[0].Status)
	}
	if plan.Revision != 1 {
		t.Fatalf("修订号不对：%d", plan.Revision)
	}
}

func TestNormalizePlanNil(t *testing.T) {
	plan, errors := NormalizePlan(nil, 5)
	if len(errors) != 0 {
		t.Fatalf("nil 不该报错：%v", errors)
	}
	if len(plan.Steps) != 0 {
		t.Fatalf("应是空计划：%v", plan.Steps)
	}
	if plan.Revision != 5 {
		t.Fatalf("修订号应保留：%d", plan.Revision)
	}
}

func TestNormalizePlanNotList(t *testing.T) {
	_, errors := NormalizePlan("not a list", 0)
	if len(errors) != 1 {
		t.Fatalf("应报 1 个错误：%v", errors)
	}
	if !strings.Contains(errors[0], "must be a list") {
		t.Fatalf("错误应说明：%q", errors[0])
	}
}

func TestNormalizePlanTooManySteps(t *testing.T) {
	raw := make([]any, MaxPlanSteps+1)
	for i := range raw {
		raw[i] = map[string]any{"content": "步骤"}
	}

	_, errors := NormalizePlan(raw, 0)
	found := false
	for _, err := range errors {
		if strings.Contains(err, "too many steps") {
			found = true
		}
	}
	if !found {
		t.Fatalf("应报步骤过多：%v", errors)
	}
}

func TestNormalizePlanMissingContent(t *testing.T) {
	raw := []any{
		map[string]any{"status": "pending"}, // 缺 content
		map[string]any{"content": ""},       // 空 content
		map[string]any{"content": "好的"},
	}

	plan, errors := NormalizePlan(raw, 0)
	if len(errors) != 2 {
		t.Fatalf("应报 2 个错误（两条缺 content），实际 %d：%v", len(errors), errors)
	}
	// 只有第三条保留
	if len(plan.Steps) != 1 {
		t.Fatalf("应只剩 1 步：%v", plan.Steps)
	}
	if plan.Steps[0].Content != "好的" {
		t.Fatalf("保留的不对：%q", plan.Steps[0].Content)
	}
}

// 非法状态要报错并归到 pending。
func TestNormalizePlanInvalidStatus(t *testing.T) {
	raw := []any{map[string]any{"content": "步骤", "status": "bogus"}}

	plan, errors := NormalizePlan(raw, 0)
	if len(errors) != 1 {
		t.Fatalf("应报错误：%v", errors)
	}
	if !strings.Contains(errors[0], "invalid status") {
		t.Fatalf("错误应说明：%q", errors[0])
	}
	if plan.Steps[0].Status != StepPending {
		t.Fatalf("应归到 pending：%q", plan.Steps[0].Status)
	}
}

// ---------- 文件字段 ----------

// 两个键名都认。
func TestNormalizePlanFileKeys(t *testing.T) {
	raw := []any{
		map[string]any{"content": "a", "files": []any{"f1.txt"}},
		map[string]any{"content": "b", "candidate_files": []any{"f2.txt"}},
	}

	plan, _ := NormalizePlan(raw, 0)
	if len(plan.Steps[0].CandidateFiles) != 1 {
		t.Fatalf("files 键应识别：%v", plan.Steps[0].CandidateFiles)
	}
	if len(plan.Steps[1].CandidateFiles) != 1 {
		t.Fatalf("candidate_files 键应识别：%v", plan.Steps[1].CandidateFiles)
	}
}

// **已验证的必须是候选的子集**。
func TestNormalizePlanStrayVerified(t *testing.T) {
	raw := []any{map[string]any{
		"content":  "步骤",
		"files":    []any{"a.txt"},
		"verified": []any{"a.txt", "b.txt"}, // b.txt 不在候选里
	}}

	_, errors := NormalizePlan(raw, 0)
	found := false
	for _, err := range errors {
		if strings.Contains(err, "verified files not among its candidates") {
			found = true
		}
	}
	if !found {
		t.Fatalf("应报游离的验证文件：%v", errors)
	}
}

// 去重保留首次出现：路径列表的顺序有意义。
func TestAsStrSlice(t *testing.T) {
	// nil
	if got := asStrSlice(nil); got != nil {
		t.Fatalf("nil 应返回 nil：%v", got)
	}
	// 单字符串
	if got := asStrSlice("a"); len(got) != 1 || got[0] != "a" {
		t.Fatalf("单字符串应包成一元：%v", got)
	}
	// 去重
	got := asStrSlice([]any{"a", "b", "a"})
	if len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("应去重保序：%v", got)
	}
	// 空白与 <nil> 跳过
	got = asStrSlice([]any{"  ", nil, "c"})
	if len(got) != 1 || got[0] != "c" {
		t.Fatalf("应跳过空值：%v", got)
	}
}

// ---------- 依赖 ----------

func TestNormalizePlanDependencies(t *testing.T) {
	raw := []any{
		map[string]any{"content": "a"},
		map[string]any{"content": "b", "depends_on": []any{"t1"}},
	}

	plan, errors := NormalizePlan(raw, 0)
	if len(errors) != 0 {
		t.Fatalf("不该有错误：%v", errors)
	}
	if len(plan.Steps[1].DependsOn) != 1 || plan.Steps[1].DependsOn[0] != "t1" {
		t.Fatalf("依赖不对：%v", plan.Steps[1].DependsOn)
	}
}

func TestNormalizePlanSelfDependency(t *testing.T) {
	raw := []any{map[string]any{"content": "a", "depends_on": []any{"t1"}}}

	_, errors := NormalizePlan(raw, 0)
	found := false
	for _, err := range errors {
		if strings.Contains(err, "depends on itself") {
			found = true
		}
	}
	if !found {
		t.Fatalf("应报自依赖：%v", errors)
	}
}

func TestNormalizePlanUnknownDependency(t *testing.T) {
	raw := []any{map[string]any{"content": "a", "depends_on": []any{"t99"}}}

	_, errors := NormalizePlan(raw, 0)
	found := false
	for _, err := range errors {
		if strings.Contains(err, "unknown step") {
			found = true
		}
	}
	if !found {
		t.Fatalf("应报未知依赖：%v", errors)
	}
}

// ---------- 循环检测 ----------

// 用三色标记：简单 visited 分不出「正在访问」与「访问完了」，
// 会把正常的菱形依赖误判成环。
func TestDependencyCycleErrors(t *testing.T) {
	// 无环
	noCycle := []PlanStep{
		{ID: "t1"},
		{ID: "t2", DependsOn: []string{"t1"}},
		{ID: "t3", DependsOn: []string{"t1", "t2"}},
	}
	if errors := DependencyCycleErrors(noCycle); len(errors) != 0 {
		t.Fatalf("不该报环：%v", errors)
	}

	// 两节点环
	cycle := []PlanStep{
		{ID: "t1", DependsOn: []string{"t2"}},
		{ID: "t2", DependsOn: []string{"t1"}},
	}
	errors := DependencyCycleErrors(cycle)
	if len(errors) == 0 {
		t.Fatal("应报环")
	}
	if !strings.Contains(errors[0], "dependency cycle") {
		t.Fatalf("错误应说明：%q", errors[0])
	}

	// 三节点环
	threeCycle := []PlanStep{
		{ID: "t1", DependsOn: []string{"t3"}},
		{ID: "t2", DependsOn: []string{"t1"}},
		{ID: "t3", DependsOn: []string{"t2"}},
	}
	if errors := DependencyCycleErrors(threeCycle); len(errors) == 0 {
		t.Fatal("三节点环应被检出")
	}
}

// 菱形依赖不是环。
func TestDependencyDiamond(t *testing.T) {
	diamond := []PlanStep{
		{ID: "t1"},
		{ID: "t2", DependsOn: []string{"t1"}},
		{ID: "t3", DependsOn: []string{"t1"}},
		{ID: "t4", DependsOn: []string{"t2", "t3"}},
	}
	if errors := DependencyCycleErrors(diamond); len(errors) != 0 {
		t.Fatalf("菱形不该报环：%v", errors)
	}
}

// 只报第一个环就够。
func TestDependencyCycleReportsFirst(t *testing.T) {
	twoCycles := []PlanStep{
		{ID: "t1", DependsOn: []string{"t2"}},
		{ID: "t2", DependsOn: []string{"t1"}},
		{ID: "t3", DependsOn: []string{"t4"}},
		{ID: "t4", DependsOn: []string{"t3"}},
	}
	errors := DependencyCycleErrors(twoCycles)
	if len(errors) != 1 {
		t.Fatalf("应只报 1 个环，实际 %d：%v", len(errors), errors)
	}
}

// ---------- 并发约束 ----------

// **每个 owner 最多一个步骤在 in_progress**：一个 agent 同时做两件事，
// 两件都做不好。
func TestConcurrencyOwnerLimit(t *testing.T) {
	violating := []PlanStep{
		{ID: "t1", Status: StepInProgress, Owner: "alice"},
		{ID: "t2", Status: StepInProgress, Owner: "alice"},
	}
	errors := concurrencyErrors(violating)
	if len(errors) == 0 {
		t.Fatal("应报 owner 冲突")
	}
	if !strings.Contains(errors[0], "alice") {
		t.Fatalf("应指出 owner：%q", errors[0])
	}

	// 不同 owner 各一个是可以的
	ok := []PlanStep{
		{ID: "t1", Status: StepInProgress, Owner: "alice"},
		{ID: "t2", Status: StepInProgress, Owner: "bob"},
	}
	if errors := concurrencyErrors(ok); len(errors) != 0 {
		t.Fatalf("不同 owner 不该冲突：%v", errors)
	}
}

// **全局最多一个无主 in_progress**：无主步骤通常是主 agent 自己在做。
func TestConcurrencyUnownedLimit(t *testing.T) {
	violating := []PlanStep{
		{ID: "t1", Status: StepInProgress},
		{ID: "t2", Status: StepInProgress},
	}
	errors := concurrencyErrors(violating)
	if len(errors) == 0 {
		t.Fatal("应报无主冲突")
	}
	if !strings.Contains(errors[0], "unowned") {
		t.Fatalf("应说明：%q", errors[0])
	}

	// 一个无主是可以的
	ok := []PlanStep{{ID: "t1", Status: StepInProgress}}
	if errors := concurrencyErrors(ok); len(errors) != 0 {
		t.Fatalf("单个无主不该冲突：%v", errors)
	}
}

// 已完成与待处理的步骤不算并发。
func TestConcurrencyIgnoresOtherStatuses(t *testing.T) {
	steps := []PlanStep{
		{ID: "t1", Status: StepCompleted, Owner: "alice"},
		{ID: "t2", Status: StepCompleted, Owner: "alice"},
		{ID: "t3", Status: StepPending, Owner: "alice"},
	}
	if errors := concurrencyErrors(steps); len(errors) != 0 {
		t.Fatalf("只该看 in_progress：%v", errors)
	}
}

// ---------- 校验 ----------

func TestValidatePlan(t *testing.T) {
	valid := Plan{Steps: []PlanStep{
		{ID: "t1", Content: "a", Status: StepPending},
		{ID: "t2", Content: "b", Status: StepInProgress, DependsOn: []string{"t1"}},
	}}
	if errors := ValidatePlan(valid); len(errors) != 0 {
		t.Fatalf("合法计划不该报错：%v", errors)
	}

	// 空内容
	invalid := Plan{Steps: []PlanStep{{ID: "t1", Content: "", Status: StepPending}}}
	if errors := ValidatePlan(invalid); len(errors) == 0 {
		t.Fatal("空内容应报错")
	}

	// 非法状态
	invalid = Plan{Steps: []PlanStep{{ID: "t1", Content: "a", Status: "bogus"}}}
	if errors := ValidatePlan(invalid); len(errors) == 0 {
		t.Fatal("非法状态应报错")
	}
}

func TestValidatePlanTooManySteps(t *testing.T) {
	steps := make([]PlanStep, MaxPlanSteps+1)
	for i := range steps {
		steps[i] = PlanStep{ID: "t", Content: "a", Status: StepPending}
	}

	errors := ValidatePlan(Plan{Steps: steps})
	found := false
	for _, err := range errors {
		if strings.Contains(err, "too many steps") {
			found = true
		}
	}
	if !found {
		t.Fatalf("应报步骤过多：%v", errors)
	}
}

// ---------- 渲染 ----------

func TestRenderPlan(t *testing.T) {
	plan := Plan{Steps: []PlanStep{
		{ID: "t1", Content: "第一步", Status: StepCompleted},
		{ID: "t2", Content: "第二步", Status: StepInProgress, Owner: "alice"},
		{ID: "t3", Content: "第三步", Status: StepPending, DependsOn: []string{"t1", "t2"}},
	}}

	rendered := RenderPlan(plan)
	lines := strings.Split(rendered, "\n")

	if len(lines) != 3 {
		t.Fatalf("应有 3 行，实际 %d：%q", len(lines), rendered)
	}
	// 三种状态标记
	if !strings.HasPrefix(lines[0], "[x]") {
		t.Fatalf("已完成应是 [x]：%q", lines[0])
	}
	if !strings.HasPrefix(lines[1], "[~]") {
		t.Fatalf("进行中应是 [~]：%q", lines[1])
	}
	if !strings.HasPrefix(lines[2], "[ ]") {
		t.Fatalf("待处理应是 [ ]：%q", lines[2])
	}
	// owner 后缀
	if !strings.Contains(lines[1], "@alice") {
		t.Fatalf("应含 owner：%q", lines[1])
	}
	// 依赖后缀
	if !strings.Contains(lines[2], "→t1,t2") {
		t.Fatalf("应含依赖：%q", lines[2])
	}
}

// 已验证优先于候选：两者都显示会让每行变长。
func TestRenderPlanVerifiedOverCandidates(t *testing.T) {
	plan := Plan{Steps: []PlanStep{{
		ID:             "t1",
		Content:        "步骤",
		Status:         StepPending,
		CandidateFiles: []string{"a.txt", "b.txt"},
		VerifiedFiles:  []string{"a.txt"},
	}}}

	rendered := RenderPlan(plan)
	if !strings.Contains(rendered, "✅ a.txt") {
		t.Fatalf("应显示已验证：%q", rendered)
	}
	if strings.Contains(rendered, "?") {
		t.Fatalf("不该同时显示候选：%q", rendered)
	}
}

func TestRenderPlanEmpty(t *testing.T) {
	if got := RenderPlan(Plan{}); got != "" {
		t.Fatalf("空计划应渲染成空串：%q", got)
	}
}

// ---------- 待办转换 ----------

func TestToTodos(t *testing.T) {
	plan := Plan{Steps: []PlanStep{
		{ID: "t1", Content: "a", Status: StepPending},
		{
			ID: "t2", Content: "b", Status: StepInProgress,
			CandidateFiles: []string{"f.txt"},
			Owner:          "alice",
			DependsOn:      []string{"t1"},
		},
	}}

	todos := ToTodos(plan)
	if len(todos) != 2 {
		t.Fatalf("应有 2 条：%v", todos)
	}

	// 第一条只有基础字段
	if _, ok := todos[0]["files"]; ok {
		t.Fatalf("空字段不该输出：%v", todos[0])
	}

	// 第二条有全部字段
	if todos[1]["owner"] != "alice" {
		t.Fatalf("owner 不对：%v", todos[1])
	}
	if len(todos[1]["files"].([]string)) != 1 {
		t.Fatalf("files 不对：%v", todos[1]["files"])
	}
}

// ---------- 就绪步骤 ----------

// 这是源实现没有的，但「哪些步骤的依赖都完成了」是执行时第一个要问的。
func TestReadySteps(t *testing.T) {
	plan := Plan{Steps: []PlanStep{
		{ID: "t1", Status: StepCompleted},
		{ID: "t2", Status: StepPending, DependsOn: []string{"t1"}}, // 就绪
		{ID: "t3", Status: StepPending, DependsOn: []string{"t2"}}, // 未就绪
		{ID: "t4", Status: StepPending},                            // 就绪（无依赖）
	}}

	ready := ReadySteps(plan)
	if len(ready) != 2 {
		t.Fatalf("应有 2 步就绪：%v", ready)
	}
	if ready[0].ID != "t2" || ready[1].ID != "t4" {
		t.Fatalf("就绪的不对：%v", ready)
	}
}

func TestOrderedSteps(t *testing.T) {
	plan := Plan{Steps: []PlanStep{
		{ID: "t1", Content: "a"},
		{ID: "t2", Content: "b"},
	}}

	ordered := OrderedSteps(plan)
	if len(ordered) != 2 {
		t.Fatalf("应有 2 步：%v", ordered)
	}
	// 是副本：改它不该影响原计划
	ordered[0].Content = "改了"
	if plan.Steps[0].Content != "a" {
		t.Fatal("不该修改原计划")
	}
}
