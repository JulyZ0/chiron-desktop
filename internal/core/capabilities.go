package core

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// 能力类型。对应 capabilities.py:21-26。
const (
	// CapabilityTypeTool 是可调用的工具。
	CapabilityTypeTool = "tool"
	// CapabilityTypeService 是服务。
	CapabilityTypeService = "service"
	// CapabilityTypeTemplate 是模板。
	CapabilityTypeTemplate = "template"
	// CapabilityTypeComposite 是复合能力（由子能力组成）。
	CapabilityTypeComposite = "composite"
)

// CapabilityTypes 是全部能力类型。
var CapabilityTypes = []string{
	CapabilityTypeTool, CapabilityTypeService,
	CapabilityTypeTemplate, CapabilityTypeComposite,
}

// Workstations 是全部工位类型。
var Workstations = []string{
	WorkstationDialogue, WorkstationAgent, WorkstationSkill,
	WorkstationKnowledge, WorkstationPlugin,
}

// IsKnownWorkstation 判断工位名是否合法。
func IsKnownWorkstation(workstation string) bool {
	for _, known := range Workstations {
		if workstation == known {
			return true
		}
	}
	return false
}

// IsKnownCapabilityType 判断能力类型是否合法。
func IsKnownCapabilityType(capabilityType string) bool {
	for _, known := range CapabilityTypes {
		if capabilityType == known {
			return true
		}
	}
	return false
}

// CapabilityParam 是一个能力的输入参数。
type CapabilityParam struct {
	Name        string
	Type        string
	Description string
	// **Required 缺省 true**（源实现的 `required: bool = True`）。
	Required bool
	Default  any
}

// CapabilityResult 是一个能力的输出结构。
type CapabilityResult struct {
	Fields []string
	Format string
}

// NewCapabilityResult 构造一个输出结构。
//
// **Format 缺省 `json`**。空格式会让下游不知道该按什么解析。
func NewCapabilityResult(fields []string, format string) CapabilityResult {
	if format == "" {
		format = "json"
	}
	return CapabilityResult{Fields: fields, Format: format}
}

// Capability 是一个能力的定义与统计。
type Capability struct {
	CapabilityID    string
	Name            string
	Description     string
	WorkstationType string
	CapabilityType  string

	InputSchema  []CapabilityParam
	OutputSchema *CapabilityResult

	Version string
	Tags    []string
	Author  string
	Status  string

	TenantID int64

	// AvgLatencyMS 是延迟估计。
	//
	// **它同时承担两个角色**：初始的估计值，以及 `RecordCall` 之后
	// 的滚动均值。源实现如此——`record_call` 会覆盖它。
	AvgLatencyMS int64

	// SubCapabilities 是复合能力的子能力 ID 列表。
	SubCapabilities []string

	CallCount       int64
	TotalDurationMS int64
	SuccessfulCalls int64
	FailedCalls     int64
}

// NewCapability 构造一个能力定义。
//
// 对应 `Capability` 的字段缺省值：版本 `1.0.0`、状态 `active`。
func NewCapability(capabilityID, name, description, workstation,
	capabilityType string) Capability {
	return Capability{
		CapabilityID:    capabilityID,
		Name:            name,
		Description:     description,
		WorkstationType: workstation,
		CapabilityType:  capabilityType,
		InputSchema:     []CapabilityParam{},
		Version:         "1.0.0",
		Tags:            []string{},
		Status:          "active",
		SubCapabilities: []string{},
	}
}

// AvgDurationMS 返回平均调用耗时。
//
// 对应 `avg_duration_ms`。**两支**：
//
//	`call_count == 0` → **回落 `AvgLatencyMS`**
//	否则             → `TotalDurationMS / call_count`
//
// 零调用时回落预置值而不是 0：一个从未被调用过的能力报「0 ms」
// 会被排序逻辑当成「最快的」，而实际上那只是没有数据。
//
// 整数除法（源实现的 `//`）。`max(call_count, 1)` 是冗余的除零
// 保险——上面已经判过零。
func (c Capability) AvgDurationMS() int64 {
	if c.CallCount == 0 {
		return c.AvgLatencyMS
	}
	divisor := c.CallCount
	if divisor < 1 {
		divisor = 1
	}
	return c.TotalDurationMS / divisor
}

// SuccessRate 返回成功率。
//
// 对应 `success_rate`。**两支**：
//
//	`call_count == 0` → **1.0**
//	否则             → `successful / call_count`
//
// 零调用时返回 **1.0** 而不是 0：没有失败记录的能力在统计上
// 算「无瑕疵」。这符合直觉但在排序上会误导——一个刚注册的
// 能力和一个千次全部成功的能力得到相同的成功率。
func (c Capability) SuccessRate() float64 {
	if c.CallCount == 0 {
		return 1.0
	}
	divisor := c.CallCount
	if divisor < 1 {
		divisor = 1
	}
	return float64(c.SuccessfulCalls) / float64(divisor)
}

// RecordCall 记录一次调用。
//
// 对应 `record_call`。**四件事**：
//
//	call_count += 1
//	total_duration_ms += duration
//	successful / failed += 1
//	**avg_latency_ms 重新计算**
//
// 最后一步让 `AvgLatencyMS` 从「预置估计」变成「滚动均值」。
// 这是那个字段双角色的来源。
func (c *Capability) RecordCall(durationMS int64, success bool) {
	if c == nil {
		return
	}
	c.CallCount++
	c.TotalDurationMS += durationMS
	if success {
		c.SuccessfulCalls++
	} else {
		c.FailedCalls++
	}
	divisor := c.CallCount
	if divisor < 1 {
		divisor = 1
	}
	c.AvgLatencyMS = c.TotalDurationMS / divisor
}

// Dict 转成对外字典。
func (c Capability) Dict() map[string]any {
	tags := make([]any, 0, len(c.Tags))
	for _, tag := range c.Tags {
		tags = append(tags, tag)
	}
	subs := make([]any, 0, len(c.SubCapabilities))
	for _, sub := range c.SubCapabilities {
		subs = append(subs, sub)
	}
	params := make([]any, 0, len(c.InputSchema))
	for _, param := range c.InputSchema {
		params = append(params, map[string]any{
			"name": param.Name, "type": param.Type,
			"description": param.Description,
			"required":    param.Required, "default": param.Default,
		})
	}

	out := map[string]any{
		"capability_id":     c.CapabilityID,
		"name":              c.Name,
		"description":       c.Description,
		"workstation_type":  c.WorkstationType,
		"capability_type":   c.CapabilityType,
		"input_schema":      params,
		"version":           c.Version,
		"tags":              tags,
		"author":            c.Author,
		"status":            c.Status,
		"tenant_id":         c.TenantID,
		"avg_latency_ms":    c.AvgLatencyMS,
		"sub_capabilities":  subs,
		"call_count":        c.CallCount,
		"total_duration_ms": c.TotalDurationMS,
		"successful_calls":  c.SuccessfulCalls,
		"failed_calls":      c.FailedCalls,
		"avg_duration_ms":   c.AvgDurationMS(),
		"success_rate":      c.SuccessRate(),
	}
	if c.OutputSchema != nil {
		fields := make([]any, 0, len(c.OutputSchema.Fields))
		for _, field := range c.OutputSchema.Fields {
			fields = append(fields, field)
		}
		out["output_schema"] = map[string]any{
			"fields": fields, "format": c.OutputSchema.Format,
		}
	}
	return out
}

// ---------- 标识 ----------

// CapabilityFullID 计算一个能力的完整 ID。
//
// 对应 `register` 与 `unregister` 里的：
//
//	`f"{tenant_id}:{capability_id}" if tenant_id else capability_id`
//
// **租户 0 不加前缀**：0 表示全局能力，它的 ID 就该是裸 ID。
func CapabilityFullID(capabilityID string, tenantID int64) string {
	if tenantID != 0 {
		return fmt.Sprintf("%d:%s", tenantID, capabilityID)
	}
	return capabilityID
}

// ---------- 分词 ----------

// capabilityTokenPattern 匹配英文数字词与连续中文片段。
//
// 对应 `r"[a-zA-Z0-9]+|[\u4e00-\u9fff]+"`。
//
// **中文是「连续片段」而不是分词**：`"分析数据"` 切出的是
// `["分析数据"]` 一整块，不是 `["分析", "数据"]`。所以中文只能
// 整串匹配——这是源实现的限制，不是我的实现选择。
var capabilityTokenPattern = regexp.MustCompile(`[a-zA-Z0-9]+|[\x{4e00}-\x{9fff}]+`)

// TokenizeCapabilityText 把一段文本切成检索词。
//
// 对应 `_tokenize`。**两步**：
//
//  1. 小写后正则提取
//  2. **丢弃长度 ≤ 1 的词**
//
// 第 2 步丢掉单字符：`"a"`、`"的"` 这样的词在任何文本里都出现，
// 保留它们会让打分失去区分度。代价是中文单字（如 `"写"`）也
// 无法被检索到。
func TokenizeCapabilityText(text string) []string {
	matches := capabilityTokenPattern.FindAllString(strings.ToLower(text), -1)
	out := make([]string, 0, len(matches))
	for _, word := range matches {
		if len([]rune(word)) > 1 {
			out = append(out, word)
		}
	}
	return out
}

// ---------- 打分 ----------

// 打分权重。对应 `search` 里的四个 `+=`。
const (
	// CapabilityScoreIDMatch 是 ID 整体命中的加分。
	//
	// **10**：整体子串命中是最强信号——用户直接说了能力 ID 的
	// 一部分。
	CapabilityScoreIDMatch = 10
	// CapabilityScoreTagMatch 是标签命中的加分。
	CapabilityScoreTagMatch = 5
	// CapabilityScoreDescriptionMatch 是描述命中的加分。
	CapabilityScoreDescriptionMatch = 3
	// CapabilityScoreNameMatch 是名称命中的加分。
	//
	// **7**：名称介于 ID 与标签之间——名称是给人看的，比标签更
	// 具体，但不如 ID 精确。
	CapabilityScoreNameMatch = 7
)

// ScoreCapability 给一个能力打分。
//
// 对应 `search` 里的四段 `+=`。**四档，累积**：
//
//	`query.lower() in cap_id.lower()` → +10（一次）
//	tag 在 query_words 里           → +5（每个命中 tag）
//	word 在 description 里          → +3（每个命中词）
//	word 在 name 里                 → +7（每个命中词）
//
// **第一档是整体子串判断，不是分词**：`"write_file"` 在
// `"skill:write_file"` 里 → +10。而后面三档都是按词匹配。
//
// 同一个词在 `query_words` 里出现两次会加两次分——源实现如此，
// 因为它是遍历 `query_words` 而不是去重后的词集。
func ScoreCapability(capability Capability, query string,
	queryWords []string) int {

	lowerQuery := strings.ToLower(query)
	wordSet := make(map[string]struct{}, len(queryWords))
	for _, word := range queryWords {
		wordSet[word] = struct{}{}
	}
	return scoreCapabilityWith(capability, lowerQuery, queryWords, wordSet)
}

// scoreCapabilityWith 是单条打分的批量形态：词集由调用方建一次。
//
// 分开的理由很实际：一次检索要对上千条能力打分，每条都建一次词集
// 就是上千次 map 分配（千条能力 1000 allocs/op 的主因）。单条打分
// 留 ScoreCapability 入口，批量检索走这里。
func scoreCapabilityWith(capability Capability, lowerQuery string,
	queryWords []string, wordSet map[string]struct{}) int {

	score := 0

	// **1. ID 整体命中**
	capabilityID := foldText(capability.CapabilityID)
	if capabilityID.contains(lowerQuery) {
		score += CapabilityScoreIDMatch
	}

	// **2. 标签命中**
	for _, tag := range capability.Tags {
		if _, exists := wordSet[tag]; exists {
			score += CapabilityScoreTagMatch
		}
	}

	// **3/4. 描述与名称命中**
	description := foldText(capability.Description)
	name := foldText(capability.Name)
	for _, word := range queryWords {
		if description.contains(word) {
			score += CapabilityScoreDescriptionMatch
		}
		if name.contains(word) {
			score += CapabilityScoreNameMatch
		}
	}
	return score
}

// isASCIIString 判断是否纯 ASCII。
func isASCIIString(text string) bool {
	for index := 0; index < len(text); index++ {
		if text[index] >= 0x80 {
			return false
		}
	}
	return true
}

// foldedText 是「按需小写」的文本，用来零分配地做大小写不敏感查找。
//
// 原来每条能力对三个字段各做一次 `strings.ToLower`：千条能力就是
// 三千次分配、300 KB/op。而这些字段绝大多数本来就是小写，
// 小写副本纯属白造——这里只在真的含大写时才复制。
type foldedText struct {
	original string
	// lower 是纯 ASCII 小写形态；ascii=false 时为空。
	lower string
	ascii bool
	// unicode 是含非 ASCII 时按 Unicode 语义小写的结果，惰性算一次。
	// 描述是中文时每个查询词都重新 ToLower 一遍会白白多分配。
	unicode string
	folded  bool
}

func foldText(text string) foldedText {
	if lower, ok := asciiLowerOrOriginal(text); ok {
		return foldedText{original: text, lower: lower, ascii: true}
	}
	return foldedText{original: text}
}

// contains 判断是否含 needle，等价于
// `strings.Contains(strings.ToLower(original), needle)`。
func (f *foldedText) contains(needle string) bool {
	if needle == "" {
		return true
	}
	// 两边都是 ASCII 时，ASCII 折叠与 Unicode 折叠等价；
	// 否则（中文查询词、含非 ASCII 的文本）退回 Unicode 语义。
	if f.ascii && isASCIIString(needle) {
		return strings.Contains(f.lower, needle)
	}
	if !f.folded {
		f.unicode = strings.ToLower(f.original)
		f.folded = true
	}
	return strings.Contains(f.unicode, needle)
}

// asciiLowerOrOriginal 返回纯 ASCII 文本的小写形态。
//
// 全小写时直接返回原串（零分配）——检索字段通常已经小写。
// 含非 ASCII 字节时返回 ok=false。
func asciiLowerOrOriginal(text string) (string, bool) {
	hasUpper := false
	for index := 0; index < len(text); index++ {
		ch := text[index]
		if ch >= 0x80 {
			return "", false
		}
		if ch >= 'A' && ch <= 'Z' {
			hasUpper = true
		}
	}
	if !hasUpper {
		return text, true
	}
	buffer := make([]byte, len(text))
	for index := 0; index < len(text); index++ {
		ch := text[index]
		if ch >= 'A' && ch <= 'Z' {
			ch += 'a' - 'A'
		}
		buffer[index] = ch
	}
	return string(buffer), true
}

// ---------- 检索 ----------

// CapabilitySearchRequest 是一次能力检索的请求。
type CapabilitySearchRequest struct {
	Query           string
	TenantID        int64
	WorkstationType string
	CapabilityType  string
	Limit           int
}

// SearchCapabilities 检索能力。
//
// 对应 `search`。**三步**：
//
//  1. **三处过滤**：租户、工位、能力类型
//  2. 打分，**分数 > 0 才入候选**
//  3. **按分数降序**，截取 limit
//
// 第 1 步的租户过滤是 `cap.tenant_id not in (0, tenant_id)`：
// **全局能力（0）对任何租户可见**，租户自己的能力只对本租户可见。
//
// 第 3 步的排序**不稳定**（源实现用 `sorted` 按键，Python 的
// `sorted` 是稳定的，所以同分保持插入顺序）。Go 版用 `SliceStable`
// 加 ID 次序键复刻。
func SearchCapabilities(capabilities []Capability,
	request CapabilitySearchRequest) []Capability {

	queryWords := TokenizeCapabilityText(request.Query)
	lowerQuery := strings.ToLower(request.Query)
	// 词集建一次：每条能力重建一份是上千次无谓分配。
	wordSet := make(map[string]struct{}, len(queryWords))
	for _, word := range queryWords {
		wordSet[word] = struct{}{}
	}

	type scored struct {
		// index 是原切片下标——**不复制 Capability 本体**。
		// 千条能力各约 300 字节，复制进候选表就是 300 KB/op，
		// 排序时还要搬着这些大结构体走。
		index int
		score int
	}
	candidates := make([]scored, 0, len(capabilities))

	for index, capability := range capabilities {
		// **1. 过滤**
		if request.TenantID != 0 &&
			capability.TenantID != 0 && capability.TenantID != request.TenantID {
			continue
		}
		if request.WorkstationType != "" &&
			capability.WorkstationType != request.WorkstationType {
			continue
		}
		if request.CapabilityType != "" &&
			capability.CapabilityType != request.CapabilityType {
			continue
		}

		// **2. 打分**
		score := scoreCapabilityWith(capability, lowerQuery, queryWords, wordSet)
		if score > 0 {
			candidates = append(candidates, scored{index: index, score: score})
		}
	}

	// **3. 按分数降序，同分按插入顺序**
	//
	// 用 SortFunc 而不是 SortStableFunc：index 唯一，(score, index) 构成
	// 全序，稳定性用不上；省掉稳定排序的临时缓冲。
	slices.SortFunc(candidates, func(left, right scored) int {
		if left.score != right.score {
			return right.score - left.score
		}
		return left.index - right.index
	})

	limit := request.Limit
	if limit <= 0 {
		return []Capability{}
	}

	out := make([]Capability, 0, min(len(candidates), limit))
	for _, candidate := range candidates {
		if len(out) >= limit {
			break
		}
		out = append(out, capabilities[candidate.index])
	}
	return out
}

// ListCapabilitiesByWorkstation 按工位列出能力。
//
// 对应 `list_by_workstation`。**三处过滤**：
//
//	工位必须匹配
//	**租户非零时，能力的租户必须在 {0, 租户}**（0 = 全局可见）
//	status 非空时必须匹配
//
// 不做排序：源实现返回的是 `dict.values()` 的遍历顺序，也就是
// 注册顺序。Go 版保持传入顺序。
func ListCapabilitiesByWorkstation(capabilities []Capability,
	workstation string, tenantID int64, status string) []Capability {

	out := make([]Capability, 0, len(capabilities))
	for _, capability := range capabilities {
		if capability.WorkstationType != workstation {
			continue
		}
		if tenantID != 0 && capability.TenantID != 0 && capability.TenantID != tenantID {
			continue
		}
		if status != "" && capability.Status != status {
			continue
		}
		out = append(out, capability)
	}
	return out
}

// ---------- 最佳匹配 ----------

// FindBestCapabilityMatch 找一条最佳匹配。
//
// 对应 `find_best_match`。**四步，一处反直觉**：
//
//  1. 用 5 条上限做检索
//  2. 无结果 → nil
//  3. **有 `availableWorkstations` 时，返回第一个工位匹配的**
//  4. 否则返回最高分的那条
//
// 第 3 步是反直觉的地方：**工位优先于分数**。一个分数 50 但工位
// 不在可用列表里的能力，会输给分数 5 但在列表里的。理由是这个
// 函数问的是「在可用工位里找个能用的」，而不是「找个最相关的」。
//
// 如果 5 条里没有一条工位匹配，仍然返回最高分的那条（而不是 nil）
// ——调用方拿到一个不完美但存在的选择，比拿到空要好。
func FindBestCapabilityMatch(capabilities []Capability, intent string,
	tenantID int64, availableWorkstations []string) *Capability {

	caps := SearchCapabilities(capabilities, CapabilitySearchRequest{
		Query:    intent,
		TenantID: tenantID,
		Limit:    5,
	})
	if len(caps) == 0 {
		return nil
	}

	// **工位优先**
	if len(availableWorkstations) > 0 {
		allowed := make(map[string]struct{}, len(availableWorkstations))
		for _, workstation := range availableWorkstations {
			allowed[workstation] = struct{}{}
		}
		for index := range caps {
			if _, exists := allowed[caps[index].WorkstationType]; exists {
				return &caps[index]
			}
		}
	}

	best := caps[0]
	return &best
}

// ---------- 依赖展开 ----------

// ResolveCapabilityDependencies 展开一个复合能力的依赖。
//
// 对应 `resolve_dependencies`。**四步**：
//
//  1. 非复合能力 → 返回自身（或空）
//  2. **BFS**：队列 + visited 去重
//  3. 子能力也递归展开（把它的 `SubCapabilities` 入队）
//  4. 返回按发现顺序的列表
//
// 用 BFS 而不是 DFS：结果按**层级**排列——先直接子能力，再孙
// 能力。执行时那正是该有的顺序。
//
// `visited` 是必要的：复合能力可以互相引用形成环，没有它就死循环。
//
// `lookup` 是查询注入点：源实现是 `registry.get_by_id`。
func ResolveCapabilityDependencies(capabilityID string, tenantID int64,
	lookup func(id string, tenantID int64) (Capability, bool)) []Capability {

	root, found := lookup(capabilityID, tenantID)
	if !found {
		return []Capability{}
	}
	if root.CapabilityType != CapabilityTypeComposite {
		return []Capability{root}
	}

	resolved := make([]Capability, 0, 4)
	queue := make([]string, 0, len(root.SubCapabilities))
	queue = append(queue, root.SubCapabilities...)
	visited := make(map[string]struct{}, len(root.SubCapabilities))

	for len(queue) > 0 {
		subID := queue[0]
		queue = queue[1:]

		if _, seen := visited[subID]; seen {
			continue
		}
		visited[subID] = struct{}{}

		sub, exists := lookup(subID, tenantID)
		if !exists {
			continue
		}
		resolved = append(resolved, sub)
		if len(sub.SubCapabilities) > 0 {
			queue = append(queue, sub.SubCapabilities...)
		}
	}
	return resolved
}

// ---------- 描述 ----------

// DescribeCapability 返回能力的一行描述。
func DescribeCapability(capability Capability) string {
	return fmt.Sprintf("capability: %s (%s/%s) v%s, %d call(s), %.0f%% success",
		capability.CapabilityID, capability.WorkstationType,
		capability.CapabilityType, capability.Version,
		capability.CallCount, capability.SuccessRate()*100)
}

// DescribeCapabilitySearch 返回检索结果的一行描述。
func DescribeCapabilitySearch(results []Capability) string {
	if len(results) == 0 {
		return "capability search: no match"
	}
	ids := make([]string, 0, 3)
	for index, capability := range results {
		if index >= 3 {
			break
		}
		ids = append(ids, capability.CapabilityID)
	}
	return fmt.Sprintf("capability search: %d result(s) (top: %s)",
		len(results), strings.Join(ids, ", "))
}

// DescribeCapabilityDependencies 返回依赖展开的一行描述。
func DescribeCapabilityDependencies(dependencies []Capability) string {
	return fmt.Sprintf("capability dependencies: %d resolved", len(dependencies))
}
