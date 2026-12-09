package core

import (
	"fmt"
	"math"
	"regexp"
	"sort"
	"strings"
)

// 任务优先级。对应 task_router.py:16-21。
const (
	// TaskPriorityLow 是低优先级。
	TaskPriorityLow = "low"
	// TaskPriorityNormal 是普通优先级。
	TaskPriorityNormal = "normal"
	// TaskPriorityHigh 是高优先级。
	TaskPriorityHigh = "high"
	// TaskPriorityCritical 是关键优先级。
	TaskPriorityCritical = "critical"
)

// TaskPriorities 是全部优先级。
var TaskPriorities = []string{
	TaskPriorityLow, TaskPriorityNormal, TaskPriorityHigh, TaskPriorityCritical,
}

// 任务状态。对应 task_router.py:24-28。
//
// **只有两个**：`completed` 与 `failed`。没有 `pending` 或 `running`——
// `ExecutedTask` 是**已执行**的记录，不是队列项。
const (
	// TaskStatusCompleted 表示成功完成。
	TaskStatusCompleted = "completed"
	// TaskStatusFailed 表示失败。
	TaskStatusFailed = "failed"
)

// SubTask 是一个待执行的子任务。
type SubTask struct {
	SubtaskID       string
	Description     string
	CapabilityID    string
	Parameters      map[string]any
	Dependencies    []string
	Tags            []string
	WorkstationType string
	Status          string
}

// NewSubTask 构造一个子任务。
//
// **Status 缺省 `pending`**（与 `ExecutedTask` 的 `completed` 不同：
// 前者是待执行，后者是已执行）。
func NewSubTask(subtaskID, description, capabilityID string) SubTask {
	return SubTask{
		SubtaskID:    subtaskID,
		Description:  description,
		CapabilityID: capabilityID,
		Parameters:   map[string]any{},
		Dependencies: []string{},
		Tags:         []string{},
		Status:       "pending",
	}
}

// ExecutedTask 是一个已执行的子任务记录。
type ExecutedTask struct {
	TaskID       string
	SubtaskID    string
	CapabilityID string
	InputParams  map[string]any
	Output       any
	Error        string
	DurationMS   int64
	Status       string
}

// NewExecutedTask 构造一条执行记录。
//
// **Status 缺省 `completed`**——一条构造出来的记录默认是成功的。
func NewExecutedTask(taskID, subtaskID, capabilityID string,
	inputParams map[string]any) ExecutedTask {
	if inputParams == nil {
		inputParams = map[string]any{}
	}
	return ExecutedTask{
		TaskID:       taskID,
		SubtaskID:    subtaskID,
		CapabilityID: capabilityID,
		InputParams:  inputParams,
		Status:       TaskStatusCompleted,
	}
}

// ---------- 用量累计 ----------

// UsageSlot 是一个模型的用量累计。
type UsageSlot struct {
	InputTokens  int64
	OutputTokens int64
	CachedTokens int64
	// Provider 只在首次设置。
	Provider string
}

// Total 返回三个 token 之和。
func (s UsageSlot) Total() int64 {
	return s.InputTokens + s.OutputTokens + s.CachedTokens
}

// UsageAccumulator 累计一次路由的 token 用量。
type UsageAccumulator struct {
	Calls         int64
	ByModel       map[string]UsageSlot
	FallbackModel string
}

// NewUsageAccumulator 构造一个用量累计器。
func NewUsageAccumulator(fallbackModel string) UsageAccumulator {
	return UsageAccumulator{
		ByModel:       make(map[string]UsageSlot, 2),
		FallbackModel: fallbackModel,
	}
}

// Add 累计一次调用。
//
// 对应 `add`。**五步，三处细节**：
//
//  1. `calls += 1`
//  2. 模型名：**显式 model → 回退模型 → "unknown"**
//  3. **三个 token 都夹到 ≥ 0**（`max(0, ...)`）
//  4. **provider 只在首次设置**——同一模型的多次调用用第一次的
//  5. 空模型名归一成 `"unknown"`
//
// 第 3 步的夹取防的是上游传负数：一个 `-5` 的 input token 会让
// 总量偏小，而下游按总量计费。
//
// 第 4 步的「首次」是刻意的：一个模型可能被不同 provider 提供，
// 但一次路由内的 provider 应当稳定。记第一次的能反映真正的来源。
func (a *UsageAccumulator) Add(model, provider string,
	inputTokens, outputTokens, cachedTokens int64) {

	if a == nil {
		return
	}
	if a.ByModel == nil {
		a.ByModel = make(map[string]UsageSlot, 2)
	}

	a.Calls++

	name := strings.TrimSpace(model)
	if name == "" {
		name = strings.TrimSpace(a.FallbackModel)
	}
	if name == "" {
		name = "unknown"
	}

	slot := a.ByModel[name]
	slot.InputTokens += clampTokenCount(inputTokens)
	slot.OutputTokens += clampTokenCount(outputTokens)
	slot.CachedTokens += clampTokenCount(cachedTokens)
	// **provider 只在首次设置**
	if provider != "" && slot.Provider == "" {
		slot.Provider = provider
	}
	a.ByModel[name] = slot
}

// clampTokenCount 把 token 数夹到 ≥ 0。
func clampTokenCount(value int64) int64 {
	if value < 0 {
		return 0
	}
	return value
}

// ToBlock 生成一个用量块。
//
// 对应 `to_block`。**五步**：
//
//  1. **无调用或无模型记录 → nil**
//  2. **找 token 总量最大的模型**
//  3. 三个 token 分别对所有模型求和
//  4. 返回六字段
//  5. `provider` 来自**那个最大模型**的 slot
//
// 第 2 步的「最大」按 `input + output + cached` 判断。同分时
// **源实现的 `max()` 返回第一个遇到的最大值**——Python 的 dict
// 保持插入顺序，所以是「最先达到该总量的模型」。
//
// Go 的 map 无序，所以实现里显式排序保证稳定。
//
// 第 5 步：`provider` 是那个最大模型的 provider，不是所有模型
// provider 的合并——一个用量块描述的是主模型。
func (a *UsageAccumulator) ToBlock() map[string]any {
	if a == nil || a.Calls <= 0 || len(a.ByModel) == 0 {
		return nil
	}

	// **找总量最大的模型（稳定：同分取字典序最小，保证可复现）**
	names := make([]string, 0, len(a.ByModel))
	for name := range a.ByModel {
		names = append(names, name)
	}
	sort.Strings(names)

	primary := names[0]
	maxTotal := a.ByModel[primary].Total()
	for _, name := range names[1:] {
		if total := a.ByModel[name].Total(); total > maxTotal {
			maxTotal = total
			primary = name
		}
	}

	// **三个 total 对所有模型求和**
	var totalIn, totalOut, totalCached int64
	for _, slot := range a.ByModel {
		totalIn += slot.InputTokens
		totalOut += slot.OutputTokens
		totalCached += slot.CachedTokens
	}

	return map[string]any{
		"model":         primary,
		"provider":      a.ByModel[primary].Provider,
		"input_tokens":  totalIn,
		"output_tokens": totalOut,
		"cached_tokens": totalCached,
		"calls":         a.Calls,
	}
}

// ---------- 拓扑排序 ----------

// TopologicalSortSubtasks 按依赖关系排序子任务。
//
// 对应 `_topological_sort`。**Kahn 算法，两处细节**：
//
//  1. **只统计指向已存在任务的依赖**（`if dep in task_map`）——一个
//     指向不存在任务的依赖被忽略，不算入度
//  2. **不检测环**——有环时剩余节点被静默丢弃
//
// 第 2 点是源实现的缺陷：一个循环依赖会让部分任务从结果里消失，
// 而调用方看到的是一个不含错误信息的短列表。
//
// `GroupSubtasksByDependencies` 对此有兜底（把剩余全放一层），
// 两个函数行为**不一致**。Go 版保持。
func TopologicalSortSubtasks(tasks []SubTask) []SubTask {
	taskMap := make(map[string]SubTask, len(tasks))
	inDegree := make(map[string]int, len(tasks))
	adjacency := make(map[string][]string, len(tasks))

	for _, task := range tasks {
		taskMap[task.SubtaskID] = task
		inDegree[task.SubtaskID] = 0
		adjacency[task.SubtaskID] = []string{}
	}

	for _, task := range tasks {
		for _, dependency := range task.Dependencies {
			// **只算存在的依赖**
			if _, exists := taskMap[dependency]; !exists {
				continue
			}
			adjacency[dependency] = append(adjacency[dependency], task.SubtaskID)
			inDegree[task.SubtaskID]++
		}
	}

	// **入度为 0 的入队**（保持传入顺序，让结果可复现）
	queue := make([]string, 0, len(tasks))
	for _, task := range tasks {
		if inDegree[task.SubtaskID] == 0 {
			queue = append(queue, task.SubtaskID)
		}
	}

	sorted := make([]SubTask, 0, len(tasks))
	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]
		sorted = append(sorted, taskMap[current])

		for _, neighbor := range adjacency[current] {
			inDegree[neighbor]--
			if inDegree[neighbor] == 0 {
				queue = append(queue, neighbor)
			}
		}
	}
	return sorted
}

// GroupSubtasksByDependencies 按依赖分层。
//
// 对应 `_group_by_dependencies`。**四步**：
//
//  1. 反复扫描：把「所有依赖都已解决」的放进当前层
//  2. **无候选时把剩余全部放进一层**（环的兜底）
//  3. 加入层后标记已解决
//  4. 直到全部解决
//
// 第 2 步是与 `TopologicalSortSubtasks` 的关键区别：这里**不会
// 丢任务**。一个有环的图会得到「最后一层包含环里的所有任务」，
// 而排序会得到「环里的任务全部消失」。
//
// 层内顺序保持传入顺序（源实现遍历 `tasks` 列表）。
func GroupSubtasksByDependencies(tasks []SubTask) [][]SubTask {
	grouped := make([][]SubTask, 0, 4)
	resolved := make(map[string]struct{}, len(tasks))

	for len(resolved) < len(tasks) {
		layer := make([]SubTask, 0, len(tasks))
		for _, task := range tasks {
			if _, done := resolved[task.SubtaskID]; done {
				continue
			}
			if allDependenciesResolved(task.Dependencies, resolved) {
				layer = append(layer, task)
			}
		}

		// **环的兜底：无候选时把剩余全放一层**
		if len(layer) == 0 {
			for _, task := range tasks {
				if _, done := resolved[task.SubtaskID]; !done {
					layer = append(layer, task)
				}
			}
		}

		grouped = append(grouped, layer)
		for _, task := range layer {
			resolved[task.SubtaskID] = struct{}{}
		}
	}
	return grouped
}

// allDependenciesResolved 判断依赖是否全部已解决。
func allDependenciesResolved(dependencies []string,
	resolved map[string]struct{}) bool {

	for _, dependency := range dependencies {
		if _, done := resolved[dependency]; !done {
			return false
		}
	}
	return true
}

// ---------- 关键词 ----------

// taskKeywordPattern 匹配英文数字词。
var taskKeywordPattern = regexp.MustCompile(`[a-zA-Z0-9]+`)

// ExtractTaskKeywords 从文本里提取关键词。
//
// 对应 `_extract_keywords`。**两步**：
//
//  1. 小写后提取英文数字词
//  2. **丢弃长度 ≤ 2 的词**
//
// **阈值是 2，不是 1**——与 `capabilities.py` 的 `TokenizeCapabilityText`
// 用 1 不同。同一个 `core/` 包里两个不同的阈值是源实现的历史遗留。
// 这意味着 `"go"`（2 字符）会被丢弃，而 `"api"`（3 字符）保留。
func ExtractTaskKeywords(text string) []string {
	matches := taskKeywordPattern.FindAllString(strings.ToLower(text), -1)
	out := make([]string, 0, len(matches))
	for _, word := range matches {
		if len(word) > 2 {
			out = append(out, word)
		}
	}
	return out
}

// ---------- 实体提取 ----------

// 实体提取用的正则。
var (
	// taskURLPattern 匹配 http/https URL。
	taskURLPattern = regexp.MustCompile(`https?://[^\s<>"')\]]+`)
	// taskEmailPattern 匹配邮箱。
	taskEmailPattern = regexp.MustCompile(
		`[a-zA-Z0-9._%+\-]+@[a-zA-Z0-9.\-]+\.[a-zA-Z]{2,}`)
	// taskPhonePattern 匹配中国大陆手机号。
	//
	// `\b1[3-9]\d{9}\b` —— 1 开头、第二位 3-9、共 11 位。
	taskPhonePattern = regexp.MustCompile(`\b1[3-9]\d{9}\b`)
	// taskUnixPathPattern 匹配常见 Unix 绝对路径。
	//
	// **只匹配已知前缀**（`~/`、`/usr/`、`/home/` 等），不是所有
	// 以 `/` 开头的串——否则 `and/or` 里的斜杠会被当成路径。
	taskUnixPathPattern = regexp.MustCompile(
		`(?:~/|/(?:usr|home|opt|var|etc|tmp)/)[^\s<>"')\]]+`)
	// taskWindowsPathPattern 匹配 Windows 盘符路径。
	taskWindowsPathPattern = regexp.MustCompile(`[A-Za-z]:\\[^\s<>"')\]]+`)
	// taskDatePattern 匹配 ISO 与中文日期。
	taskDatePattern = regexp.MustCompile(
		`\d{4}[-/]\d{1,2}[-/]\d{1,2}|\d{4}年\d{1,2}月\d{1,2}日`)
	// taskAmountPattern 匹配货币金额。
	taskAmountPattern = regexp.MustCompile(
		`[¥$]\s*[\d,]+(?:\.\d+)?|\d+(?:\.\d+)?\s*(?:元|万元|USD|CNY)`)
	// taskIPPattern 匹配 IPv4 地址（每段 0-255）。
	taskIPPattern = regexp.MustCompile(
		`\b(?:(?:25[0-5]|2[0-4]\d|1?\d?\d)\.){3}(?:25[0-5]|2[0-4]\d|1?\d?\d)\b`)
	// taskCodeRefPattern 匹配函数调用形式的代码引用。
	//
	// `a.b.c(...)` —— 至少一个点，后跟括号。
	taskCodeRefPattern = regexp.MustCompile(
		`\b[A-Za-z_][A-Za-z0-9_]*(?:\.[A-Za-z_][A-Za-z0-9_]*)+\([^)]*\)`)
)

// ExtractTaskEntities 从文本里提取结构化实体。
//
// 对应 `_extract_entities`。**八类，条件出现**：
//
//	urls          http/https URL
//	emails        邮箱
//	phones        **中国大陆手机号**（`1[3-9]\d{9}`）
//	file_paths    Unix（已知前缀）**+** Windows（盘符）
//	dates         ISO（`2024-01-15`）与中文（`2024年1月15日`）
//	amounts       货币（`¥100`、`100元`、`100 CNY`）
//	ip_addresses  IPv4（每段 0-255）
//	code_refs     函数调用（`a.b.c(...)`）
//
// 只返回**有命中的类别**——一个没有 URL 的文本不会得到空的
// `urls` 键。这让调用方可以只判键存在。
//
// `file_paths` 是 Unix 与 Windows 两组正则的**拼接**（Unix 先）。
// 顺带一提：Windows 正则里的 `[A-Za-z]:\\` 在 Linux 上也匹配
// `C:\x` 这样的字面量——那是刻意的，跨平台的文本都要能识别。
func ExtractTaskEntities(text string) map[string][]string {
	entities := make(map[string][]string, 8)

	if urls := taskURLPattern.FindAllString(text, -1); len(urls) > 0 {
		entities["urls"] = urls
	}
	if emails := taskEmailPattern.FindAllString(text, -1); len(emails) > 0 {
		entities["emails"] = emails
	}
	if phones := taskPhonePattern.FindAllString(text, -1); len(phones) > 0 {
		entities["phones"] = phones
	}

	unixPaths := taskUnixPathPattern.FindAllString(text, -1)
	windowsPaths := taskWindowsPathPattern.FindAllString(text, -1)
	if len(unixPaths) > 0 || len(windowsPaths) > 0 {
		paths := make([]string, 0, len(unixPaths)+len(windowsPaths))
		paths = append(paths, unixPaths...)
		paths = append(paths, windowsPaths...)
		entities["file_paths"] = paths
	}

	if dates := taskDatePattern.FindAllString(text, -1); len(dates) > 0 {
		entities["dates"] = dates
	}

	if amounts := taskAmountPattern.FindAllString(text, -1); len(amounts) > 0 {
		trimmed := make([]string, 0, len(amounts))
		for _, amount := range amounts {
			trimmed = append(trimmed, strings.TrimSpace(amount))
		}
		entities["amounts"] = trimmed
	}

	if ips := taskIPPattern.FindAllString(text, -1); len(ips) > 0 {
		entities["ip_addresses"] = ips
	}

	if refs := taskCodeRefPattern.FindAllString(text, -1); len(refs) > 0 {
		entities["code_refs"] = refs
	}

	return entities
}

// ---------- 动作推断 ----------

// 任务动作。
const (
	// TaskActionAnalyze 表示分析。
	TaskActionAnalyze = "analyze"
	// TaskActionGenerateCode 表示生成代码。
	TaskActionGenerateCode = "generate_code"
	// TaskActionSearch 表示搜索。
	TaskActionSearch = "search"
	// TaskActionGeneral 表示未分类。
	TaskActionGeneral = "general"
)

// InferTaskAction 从文本推断动作。
//
// 对应 `_infer_action`。**四支，顺序固定**：
//
//	分析 / analyze                     → analyze
//	生成 / generate / **写代码**        → generate_code
//	搜索 / search                      → search
//	其他                                → general
//
// 顺序固定意味着「分析并搜索」得到 `analyze`——分析优先。这个优先级
// 反映的是「先理解再动手」的思路。
//
// 注意 `"写代码"` 只在 generate_code 分支里，不单独判断——它是
// `generate` 的一个中文近义补充。
func InferTaskAction(text string) string {
	lowered := strings.ToLower(text)

	if strings.Contains(lowered, "分析") || strings.Contains(lowered, "analyze") {
		return TaskActionAnalyze
	}
	if strings.Contains(lowered, "生成") || strings.Contains(lowered, "generate") ||
		strings.Contains(lowered, "写代码") {
		return TaskActionGenerateCode
	}
	if strings.Contains(lowered, "搜索") || strings.Contains(lowered, "search") {
		return TaskActionSearch
	}
	return TaskActionGeneral
}

// ---------- 描述 ----------

// DescribeUsageAccumulator 返回用量累计的一行描述。
//
// **不含 token 具体数值**：只报调用数与模型数。
func DescribeUsageAccumulator(accumulator UsageAccumulator) string {
	return fmt.Sprintf("usage: %d call(s) across %d model(s)",
		accumulator.Calls, len(accumulator.ByModel))
}

// DescribeSubTaskGroups 返回分层结果的一行描述。
func DescribeSubTaskGroups(groups [][]SubTask) string {
	sizes := make([]string, 0, len(groups))
	for _, group := range groups {
		sizes = append(sizes, fmt.Sprint(len(group)))
	}
	return fmt.Sprintf("subtask layers: %d layer(s) [%s]",
		len(groups), strings.Join(sizes, " / "))
}

// DescribeTaskEntities 返回实体提取的一行描述。
//
// **只报类别与计数**，不含具体值——那些可能是邮箱、手机号、
// 金额与内部路径。
func ExtractTaskEntitySummary(entities map[string][]string) string {
	if len(entities) == 0 {
		return "task entities: none"
	}
	keys := make([]string, 0, len(entities))
	for key := range entities {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		parts = append(parts, fmt.Sprintf("%s=%d", key, len(entities[key])))
	}
	return "task entities: " + strings.Join(parts, ", ")
}

// RoundTokenCount 把一个浮点 token 数取整。
//
// 用于处理 provider 返回浮点用量的情形：`math.Round` 后夹到 ≥ 0，
// 再转 int64。浮点转整数用截断会让 0.9 变 0，而向上取整会让 0.1
// 变 1— 四舍五入是唯一合理的选择。
func RoundTokenCount(value float64) int64 {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return 0
	}
	rounded := math.Round(value)
	if rounded < 0 {
		return 0
	}
	// **防溢出**
	if rounded > math.MaxInt64 {
		return math.MaxInt64
	}
	return int64(rounded)
}
