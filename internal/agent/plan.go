package agent

import (
	"fmt"
	"sort"
	"strings"
)

// 计划的常量。对应 plan.py:5-6。
const (
	// MaxPlanSteps 是一份计划的步骤数上限。
	//
	// 50 步：超过这个数量的"计划"通常不是计划，是把任务清单抄了一遍。
	MaxPlanSteps = 50
)

// 计划步骤的状态。对应 VALID_STATUSES。
const (
	// StepPending 表示待处理。
	StepPending = "pending"
	// StepInProgress 表示正在做。
	StepInProgress = "in_progress"
	// StepCompleted 表示已完成。
	StepCompleted = "completed"
)

// ValidStepStatuses 是全部合法状态。
var ValidStepStatuses = []string{StepPending, StepInProgress, StepCompleted}

// IsValidStepStatus 判断状态是否合法。
func IsValidStepStatus(status string) bool {
	for _, known := range ValidStepStatuses {
		if status == known {
			return true
		}
	}
	return false
}

// PlanStep 是计划里的一步。对应 PlanStep。
type PlanStep struct {
	ID             string
	Content        string
	Status         string
	CandidateFiles []string
	VerifiedFiles  []string
	Owner          string
	DependsOn      []string
}

// Plan 是一份计划。对应 Plan。
type Plan struct {
	Steps []PlanStep
	// Revision 是修订号，每次修改递增。
	//
	// 用来判断「这份计划是不是已经过时」——并发的两个 agent
	// 各自拿到 revision，写回时能发现冲突。
	Revision int
}

// asStrSlice 把各种输入形态统一成去重的字符串切片。
//
// 对应 _as_str_tuple。三处处理：
//   - nil → 空
//   - 单字符串 → 单元素切片
//   - 非 list/tuple → 空（不报错，静默忽略）
//
// 去重保留首次出现：文件路径列表的顺序有意义（通常是优先级）。
func asStrSlice(value any) []string {
	if value == nil {
		return nil
	}

	var items []any
	switch typed := value.(type) {
	case string:
		items = []any{typed}
	case []any:
		items = typed
	case []string:
		items = make([]any, len(typed))
		for i, item := range typed {
			items[i] = item
		}
	default:
		return nil
	}

	out := make([]string, 0, len(items))
	seen := make(map[string]struct{}, len(items))
	for _, item := range items {
		text := strings.TrimSpace(fmt.Sprint(item))
		if text == "" || text == "<nil>" {
			continue
		}
		if _, exists := seen[text]; exists {
			continue
		}
		seen[text] = struct{}{}
		out = append(out, text)
	}
	return out
}

// NormalizePlan 归一化并校验一份原始计划。
//
// 对应 normalize。返回归一化后的计划与错误列表。
//
// **即使有错误也返回尽力构造的计划**：让前端能看到「哪些步解析成功了」
// 比直接返回空更有用。
func NormalizePlan(raw any, revision int) (Plan, []string) {
	var errors []string

	if raw == nil {
		return Plan{Revision: revision}, errors
	}

	items, ok := raw.([]any)
	if !ok {
		return Plan{Revision: revision}, []string{"plan must be a list of steps"}
	}
	if len(items) > MaxPlanSteps {
		errors = append(errors, fmt.Sprintf("too many steps (%d > %d)", len(items), MaxPlanSteps))
	}

	steps := make([]PlanStep, 0, len(items))
	rawDepends := make([][]string, 0, len(items))

	for index, item := range items {
		object, ok := item.(map[string]any)
		if !ok {
			errors = append(errors, fmt.Sprintf("step[%d] must be an object", index))
			continue
		}

		content := strings.TrimSpace(fmt.Sprint(object["content"]))
		if content == "" || content == "<nil>" {
			errors = append(errors, fmt.Sprintf("step[%d] is missing 'content'", index))
			continue
		}

		status := strings.TrimSpace(fmt.Sprint(object["status"]))
		if status == "" || status == "<nil>" {
			status = StepPending
		}
		if !IsValidStepStatus(status) {
			errors = append(errors, fmt.Sprintf(
				"step[%d] has invalid status %q (allowed: %v)", index, status, ValidStepStatuses))
			status = StepPending
		}

		// files 与 candidate_files 两个键都认
		candidates := asStrSlice(firstNonNil(object["files"], object["candidate_files"]))
		verified := asStrSlice(firstNonNil(object["verified"], object["verified_files"]))

		// 已验证的必须是候选的子集
		if stray := strayFiles(verified, candidates); len(stray) > 0 {
			errors = append(errors, fmt.Sprintf(
				"step[%d] lists verified files not among its candidates: %v", index, stray))
		}

		owner := strings.TrimSpace(fmt.Sprint(object["owner"]))
		if owner == "<nil>" {
			owner = ""
		}

		steps = append(steps, PlanStep{
			ID:             fmt.Sprintf("t%d", index+1),
			Content:        content,
			Status:         status,
			CandidateFiles: candidates,
			VerifiedFiles:  verified,
			Owner:          owner,
		})
		rawDepends = append(rawDepends, asStrSlice(firstNonNil(object["depends_on"], object["depends"])))
	}

	// 第二遍：解析依赖（此时才知道全部合法 ID）
	knownIDs := make(map[string]struct{}, len(steps))
	for _, step := range steps {
		knownIDs[step.ID] = struct{}{}
	}

	for i := range steps {
		cleaned := make([]string, 0, len(rawDepends[i]))
		for _, dep := range rawDepends[i] {
			if dep == steps[i].ID {
				errors = append(errors, fmt.Sprintf("step %s depends on itself", steps[i].ID))
				continue
			}
			if _, known := knownIDs[dep]; !known {
				errors = append(errors, fmt.Sprintf(
					"step %s depends on unknown step %q", steps[i].ID, dep))
				continue
			}
			cleaned = append(cleaned, dep)
		}
		steps[i].DependsOn = cleaned
	}

	errors = append(errors, DependencyCycleErrors(steps)...)
	errors = append(errors, concurrencyErrors(steps)...)

	return Plan{Steps: steps, Revision: revision}, errors
}

func firstNonNil(values ...any) any {
	for _, value := range values {
		if value != nil {
			return value
		}
	}
	return nil
}

// strayFiles 返回在 verified 里但不在 candidates 里的文件。
func strayFiles(verified, candidates []string) []string {
	if len(verified) == 0 {
		return nil
	}
	allowed := make(map[string]struct{}, len(candidates))
	for _, file := range candidates {
		allowed[file] = struct{}{}
	}

	var stray []string
	for _, file := range verified {
		if _, ok := allowed[file]; !ok {
			stray = append(stray, file)
		}
	}
	return stray
}

// concurrencyErrors 检查并发约束。
//
// 两条约束：
//   - 每个 owner 最多一个步骤在 in_progress
//   - 全局最多一个**无主**步骤在 in_progress
//
// 第一条的理由：一个 agent 同时做两件事，两件都做不好。
// 第二条的理由：无主步骤通常是主 agent 自己在做，它也只能一次做一件。
func concurrencyErrors(steps []PlanStep) []string {
	var errors []string

	byOwner := map[string]int{}
	unowned := 0
	for _, step := range steps {
		if step.Status != StepInProgress {
			continue
		}
		if step.Owner == "" {
			unowned++
			continue
		}
		byOwner[step.Owner]++
	}

	// 按 owner 排序，让错误顺序稳定
	owners := make([]string, 0, len(byOwner))
	for owner := range byOwner {
		owners = append(owners, owner)
	}
	sort.Strings(owners)

	for _, owner := range owners {
		if count := byOwner[owner]; count > 1 {
			errors = append(errors, fmt.Sprintf(
				"owner %q has %d steps in_progress (at most one per owner)", owner, count))
		}
	}

	if unowned > 1 {
		errors = append(errors, fmt.Sprintf(
			"at most one unowned step may be in_progress, found %d", unowned))
	}
	return errors
}

// DependencyCycleErrors 检测依赖环。
//
// 对应 _dependency_cycle_errors。用 DFS 三色标记：
//   - 0 = 未访问
//   - 1 = 访问中（在当前递归栈上）
//   - 2 = 已完成
//
// 遇到「访问中」的节点说明回到了当前路径上，那就是环。
// 用三色而不是简单的 visited：简单 visited 分不出「正在访问」
// 与「访问完了」，会把正常的菱形依赖误判成环。
func DependencyCycleErrors(steps []PlanStep) []string {
	graph := make(map[string][]string, len(steps))
	for _, step := range steps {
		graph[step.ID] = step.DependsOn
	}

	color := make(map[string]int, len(graph))
	for id := range graph {
		color[id] = 0
	}

	var errors []string
	var stack []string

	var visit func(node string) bool
	visit = func(node string) bool {
		color[node] = 1
		stack = append(stack, node)

		for _, dep := range graph[node] {
			switch color[dep] {
			case 1:
				// 回到了当前路径上 —— 找到环
				at := indexOf(stack, dep)
				if at < 0 {
					at = 0
				}
				cycle := append(append([]string{}, stack[at:]...), dep)
				errors = append(errors, "dependency cycle: "+strings.Join(cycle, " -> "))
				return true
			case 0:
				if visit(dep) {
					return true
				}
			}
		}

		stack = stack[:len(stack)-1]
		color[node] = 2
		return false
	}

	// 按ID排序保证结果确定
	ids := make([]string, 0, len(graph))
	for id := range graph {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	for _, id := range ids {
		if color[id] == 0 && visit(id) {
			break // 找到一个环就够了
		}
	}
	return errors
}

func indexOf(values []string, target string) int {
	for i, value := range values {
		if value == target {
			return i
		}
	}
	return -1
}

// ValidatePlan 校验一份已构造的计划。
//
// 对应 validate。与 NormalizePlan 的检查项相同，但针对结构体输入。
func ValidatePlan(plan Plan) []string {
	var errors []string

	if len(plan.Steps) > MaxPlanSteps {
		errors = append(errors, fmt.Sprintf(
			"too many steps (%d > %d)", len(plan.Steps), MaxPlanSteps))
	}

	knownIDs := make(map[string]struct{}, len(plan.Steps))
	for _, step := range plan.Steps {
		knownIDs[step.ID] = struct{}{}
	}

	for _, step := range plan.Steps {
		if strings.TrimSpace(step.Content) == "" {
			errors = append(errors, fmt.Sprintf("step %s has empty content", step.ID))
		}
		if !IsValidStepStatus(step.Status) {
			errors = append(errors, fmt.Sprintf(
				"step %s has invalid status %q", step.ID, step.Status))
		}
		if stray := strayFiles(step.VerifiedFiles, step.CandidateFiles); len(stray) > 0 {
			errors = append(errors, fmt.Sprintf(
				"step %s verifies files it never listed: %v", step.ID, stray))
		}
		for _, dep := range step.DependsOn {
			if dep == step.ID {
				errors = append(errors, fmt.Sprintf("step %s depends on itself", step.ID))
				continue
			}
			if _, known := knownIDs[dep]; !known {
				errors = append(errors, fmt.Sprintf(
					"step %s depends on unknown step %q", step.ID, dep))
			}
		}
	}

	errors = append(errors, DependencyCycleErrors(plan.Steps)...)
	errors = append(errors, concurrencyErrors(plan.Steps)...)
	return errors
}

// RenderPlan 把计划渲染成可读文本。
//
// 对应 render。三种状态标记 + 三种后缀：
//   - `✅` 已验证的文件
//   - `?` 候选但未验证的文件
//   - `@owner` 负责人
//   - `→` 依赖
//
// 已验证优先于候选：一个文件要么已验证要么是候选，
// 两者都显示只会让每行变长。
func RenderPlan(plan Plan) string {
	marks := map[string]string{
		StepPending:    "[ ]",
		StepInProgress: "[~]",
		StepCompleted:  "[x]",
	}

	lines := make([]string, 0, len(plan.Steps))
	for _, step := range plan.Steps {
		var suffix strings.Builder

		if len(step.VerifiedFiles) > 0 {
			suffix.WriteString(" ✅ " + strings.Join(step.VerifiedFiles, ","))
		} else if len(step.CandidateFiles) > 0 {
			suffix.WriteString(" ?" + strings.Join(step.CandidateFiles, ","))
		}
		if step.Owner != "" {
			suffix.WriteString(" @" + step.Owner)
		}
		if len(step.DependsOn) > 0 {
			suffix.WriteString(" →" + strings.Join(step.DependsOn, ","))
		}

		mark := marks[step.Status]
		if mark == "" {
			mark = "[ ]"
		}
		lines = append(lines, mark+" "+step.Content+suffix.String())
	}
	return strings.Join(lines, "\n")
}

// ToTodos 把计划转成待办列表格式。
//
// 对应 to_todos。空字段不输出——前端对「字段存在但为空数组」
// 与「字段不存在」的处理通常不同。
func ToTodos(plan Plan) []map[string]any {
	out := make([]map[string]any, 0, len(plan.Steps))

	for _, step := range plan.Steps {
		item := map[string]any{
			"id":      step.ID,
			"content": step.Content,
			"status":  step.Status,
		}
		if len(step.CandidateFiles) > 0 {
			item["files"] = step.CandidateFiles
		}
		if len(step.VerifiedFiles) > 0 {
			item["verified"] = step.VerifiedFiles
		}
		if step.Owner != "" {
			item["owner"] = step.Owner
		}
		if len(step.DependsOn) > 0 {
			item["depends_on"] = step.DependsOn
		}
		out = append(out, item)
	}
	return out
}

// OrderedSteps 返回步骤列表。
//
// 对应 ordered。**不做拓扑排序**：源实现就是原样返回。
// 保留声明顺序是因为计划的可读性来自书写顺序，
// 拓扑序虽然能更早开始执行，但读起来会跳来跳去。
func OrderedSteps(plan Plan) []PlanStep {
	out := make([]PlanStep, len(plan.Steps))
	copy(out, plan.Steps)
	return out
}

// ReadySteps 返回当前可以开始的步骤。
//
// 这是源实现没有的（它只做校验不做调度），但对调用方显然有用：
// 「哪些步骤的依赖都完成了」是执行计划时第一个要问的问题。
func ReadySteps(plan Plan) []PlanStep {
	completed := make(map[string]struct{}, len(plan.Steps))
	for _, step := range plan.Steps {
		if step.Status == StepCompleted {
			completed[step.ID] = struct{}{}
		}
	}

	out := make([]PlanStep, 0, len(plan.Steps))
	for _, step := range plan.Steps {
		if step.Status != StepPending {
			continue
		}
		allDone := true
		for _, dep := range step.DependsOn {
			if _, ok := completed[dep]; !ok {
				allDone = false
				break
			}
		}
		if allDone {
			out = append(out, step)
		}
	}
	return out
}
