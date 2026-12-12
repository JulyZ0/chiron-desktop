package core

import (
	"strings"
	"testing"
)

func TestCapabilityConstants(t *testing.T) {
	// **四种能力类型**
	if len(CapabilityTypes) != 4 {
		t.Fatalf("应有 4 种类型：%d", len(CapabilityTypes))
	}
	for _, capabilityType := range CapabilityTypes {
		if !IsKnownCapabilityType(capabilityType) {
			t.Errorf("%q 应合法", capabilityType)
		}
	}
	if IsKnownCapabilityType("workflow") {
		t.Fatal("workflow 不是合法类型")
	}

	// **五个工位**
	if len(Workstations) != 5 {
		t.Fatalf("应有 5 个工位：%d", len(Workstations))
	}
	for _, workstation := range Workstations {
		if !IsKnownWorkstation(workstation) {
			t.Errorf("%q 应合法", workstation)
		}
	}
	if IsKnownWorkstation("browser") {
		t.Fatal("browser 不是合法工位")
	}

	// **打分权重**
	if CapabilityScoreIDMatch != 10 {
		t.Fatalf("ID 权重不对：%d", CapabilityScoreIDMatch)
	}
	if CapabilityScoreNameMatch != 7 {
		t.Fatalf("名称权重不对：%d", CapabilityScoreNameMatch)
	}
	if CapabilityScoreTagMatch != 5 {
		t.Fatalf("标签权重不对：%d", CapabilityScoreTagMatch)
	}
	if CapabilityScoreDescriptionMatch != 3 {
		t.Fatalf("描述权重不对：%d", CapabilityScoreDescriptionMatch)
	}
	// **ID > 名称 > 标签 > 描述**
	if CapabilityScoreIDMatch <= CapabilityScoreNameMatch ||
		CapabilityScoreNameMatch <= CapabilityScoreTagMatch ||
		CapabilityScoreTagMatch <= CapabilityScoreDescriptionMatch {
		t.Fatal("权重应递减")
	}
}

// ---------- 构造 ----------

// **缺省值**。
func TestNewCapability(t *testing.T) {
	capability := NewCapability("skill:read_file", "Read File",
		"Reads a file", WorkstationSkill, CapabilityTypeTool)

	if capability.Version != "1.0.0" {
		t.Fatalf("版本应缺省：%q", capability.Version)
	}
	if capability.Status != "active" {
		t.Fatalf("状态应缺省 active：%q", capability.Status)
	}
	// **空集合不是 nil**
	if capability.InputSchema == nil || capability.Tags == nil ||
		capability.SubCapabilities == nil {
		t.Fatal("空集合不该是 nil")
	}
	// **统计全 0**
	if capability.CallCount != 0 || capability.SuccessfulCalls != 0 {
		t.Fatal("统计应从 0 开始")
	}
}

// **Format 缺省 json**。
func TestNewCapabilityResult(t *testing.T) {
	result := NewCapabilityResult([]string{"a"}, "")

	if result.Format != "json" {
		t.Fatalf("格式应缺省 json：%q", result.Format)
	}

	// 显式格式保留
	result = NewCapabilityResult([]string{"a"}, "yaml")
	if result.Format != "yaml" {
		t.Fatalf("应保留：%q", result.Format)
	}
}

// ---------- 统计 ----------

// **零调用时回落预置值**。
func TestCapabilityAvgDuration(t *testing.T) {
	capability := Capability{AvgLatencyMS: 100}

	// **无调用 → 回落预置**
	if got := capability.AvgDurationMS(); got != 100 {
		t.Fatalf("应回落预置：%d", got)
	}

	// 有调用 → 算均值
	capability.CallCount = 4
	capability.TotalDurationMS = 400
	if got := capability.AvgDurationMS(); got != 100 {
		t.Fatalf("应是 100：%d", got)
	}

	// **整数除法截断**
	capability.CallCount = 3
	capability.TotalDurationMS = 10
	if got := capability.AvgDurationMS(); got != 3 {
		t.Fatalf("应截断成 3：%d", got)
	}
}

// **零调用时成功率是 1.0**。
func TestCapabilitySuccessRate(t *testing.T) {
	capability := Capability{}

	// **无调用 → 1.0**
	if got := capability.SuccessRate(); got != 1.0 {
		t.Fatalf("无调用应是 1.0：%v", got)
	}

	// 有调用
	capability.CallCount = 4
	capability.SuccessfulCalls = 3
	if got := capability.SuccessRate(); got != 0.75 {
		t.Fatalf("应是 0.75：%v", got)
	}

	// 全失败
	capability.SuccessfulCalls = 0
	if got := capability.SuccessRate(); got != 0.0 {
		t.Fatalf("应是 0：%v", got)
	}
}

// **record_call 更新滚动均值**。
func TestCapabilityRecordCall(t *testing.T) {
	capability := NewCapability("x", "X", "d", WorkstationSkill, CapabilityTypeTool)
	capability.AvgLatencyMS = 500 // 预置估计

	// 一次成功调用
	capability.RecordCall(100, true)

	if capability.CallCount != 1 {
		t.Fatalf("调用数不对：%d", capability.CallCount)
	}
	if capability.TotalDurationMS != 100 {
		t.Fatalf("总耗时不对：%d", capability.TotalDurationMS)
	}
	if capability.SuccessfulCalls != 1 {
		t.Fatalf("成功数不对：%d", capability.SuccessfulCalls)
	}
	// **预置值被滚动均值覆盖**
	if capability.AvgLatencyMS != 100 {
		t.Fatalf("应被覆盖成 100：%d", capability.AvgLatencyMS)
	}

	// 再一次失败调用
	capability.RecordCall(200, false)
	if capability.CallCount != 2 {
		t.Fatalf("调用数不对：%d", capability.CallCount)
	}
	if capability.FailedCalls != 1 {
		t.Fatalf("失败数不对：%d", capability.FailedCalls)
	}
	// **(100+200)/2 = 150**
	if capability.AvgLatencyMS != 150 {
		t.Fatalf("滚动均值不对：%d", capability.AvgLatencyMS)
	}
}

// nil 安全。
func TestCapabilityRecordCallNil(t *testing.T) {
	var capability *Capability
	capability.RecordCall(100, true) // 不该 panic
}

// Dict 形状。
func TestCapabilityDict(t *testing.T) {
	capability := NewCapability("x", "X", "d", WorkstationSkill, CapabilityTypeTool)
	capability.Tags = []string{"a"}
	capability.InputSchema = []CapabilityParam{
		{Name: "p", Type: "string", Description: "d", Required: true},
	}
	capability.OutputSchema = &CapabilityResult{Fields: []string{"f"}, Format: "json"}

	dict := capability.Dict()

	// **20 个字段（有 output_schema）**
	if len(dict) != 20 {
		t.Fatalf("应有 20 个字段：%d (%v)", len(dict), dict)
	}
	// **两个派生字段**
	if dict["avg_duration_ms"] == nil {
		t.Fatal("应有 avg_duration_ms")
	}
	if dict["success_rate"] != 1.0 {
		t.Fatalf("成功率应是 1.0：%v", dict["success_rate"])
	}

	// **无 output_schema 时 19 个**
	capability.OutputSchema = nil
	if dict := capability.Dict(); len(dict) != 19 {
		t.Fatalf("应有 19 个字段：%d", len(dict))
	}
}

// ---------- 标识 ----------

// **租户 0 不加前缀**。
func TestCapabilityFullID(t *testing.T) {
	// 全局
	if got := CapabilityFullID("x", 0); got != "x" {
		t.Fatalf("全局应是裸 ID：%q", got)
	}

	// 租户
	if got := CapabilityFullID("x", 7); got != "7:x" {
		t.Fatalf("应加前缀：%q", got)
	}

	// 负租户（异常值也加前缀）
	if got := CapabilityFullID("x", -1); got != "-1:x" {
		t.Fatalf("应加前缀：%q", got)
	}
}

// ---------- 分词 ----------

// **两步**。
func TestTokenizeCapabilityText(t *testing.T) {
	// 英文
	got := TokenizeCapabilityText("Read File")
	if len(got) != 2 || got[0] != "read" || got[1] != "file" {
		t.Fatalf("分词不对：%v", got)
	}

	// **小写化**
	got = TokenizeCapabilityText("HELLO World")
	if got[0] != "hello" || got[1] != "world" {
		t.Fatalf("应小写：%v", got)
	}

	// 数字
	got = TokenizeCapabilityText("test123 42")
	if len(got) != 2 {
		t.Fatalf("应含数字：%v", got)
	}
}

// **中文是连续片段，不是分词**。
func TestTokenizeCapabilityTextCJK(t *testing.T) {
	got := TokenizeCapabilityText("分析数据")

	// **一整块**
	if len(got) != 1 {
		t.Fatalf("中文应是连续片段：%v", got)
	}
	if got[0] != "分析数据" {
		t.Fatalf("内容不对：%q", got[0])
	}
}

// **单字符被丢弃**。
func TestTokenizeCapabilityTextSingleChar(t *testing.T) {
	// **单字母词被丢**
	got := TokenizeCapabilityText("a b c")
	if len(got) != 0 {
		t.Fatalf("单字符应丢弃：%v", got)
	}

	// **中文单字被丢**
	got = TokenizeCapabilityText("写")
	if len(got) != 0 {
		t.Fatalf("中文单字应丢弃：%v", got)
	}

	// 混合
	got = TokenizeCapabilityText("a read 写 数据")
	if len(got) != 2 {
		t.Fatalf("应只剩两个：%v", got)
	}
}

// 空文本。
func TestTokenizeCapabilityTextEmpty(t *testing.T) {
	if got := TokenizeCapabilityText(""); len(got) != 0 {
		t.Fatalf("应是空：%v", got)
	}
}

// ---------- 打分 ----------

// helper：造一个能力。
func makeCapability(id, name, description, workstation, capabilityType string,
	tags ...string) Capability {
	capability := NewCapability(id, name, description, workstation, capabilityType)
	capability.Tags = tags
	return capability
}

// **四档累积**。
func TestScoreCapability(t *testing.T) {
	capability := makeCapability("skill:write_file", "Write File",
		"Writes content to a file", WorkstationSkill, CapabilityTypeTool,
		"file", "write")

	// **ID 整体命中**
	words := TokenizeCapabilityText("write_file")
	score := ScoreCapability(capability, "write_file", words)
	if score < CapabilityScoreIDMatch {
		t.Fatalf("应至少加 10：%d", score)
	}

	// **只命中描述**
	words = TokenizeCapabilityText("content")
	score = ScoreCapability(capability, "content", words)
	if score != CapabilityScoreDescriptionMatch {
		t.Fatalf("应只加 3：%d", score)
	}

	// **只命中名称**
	words = TokenizeCapabilityText("write")
	score = ScoreCapability(capability, "write", words)
	// **名称 +7，标签 +5，描述可能 +3**
	if score < CapabilityScoreNameMatch {
		t.Fatalf("应至少加 7：%d", score)
	}

	// **只命中标签**
	capability2 := makeCapability("x", "X", "nothing here", WorkstationSkill,
		CapabilityTypeTool, "special")
	words = TokenizeCapabilityText("special")
	score = ScoreCapability(capability2, "special", words)
	if score != CapabilityScoreTagMatch {
		t.Fatalf("应只加 5：%d", score)
	}
}

// **无命中得 0**。
func TestScoreCapabilityNoMatch(t *testing.T) {
	capability := makeCapability("x", "X", "nothing", WorkstationSkill,
		CapabilityTypeTool)

	words := TokenizeCapabilityText("zzz")
	score := ScoreCapability(capability, "zzz", words)

	if score != 0 {
		t.Fatalf("应是 0：%d", score)
	}
}

// ---------- 检索 ----------

// helper：造一组能力。
func makeCapabilitySet() []Capability {
	return []Capability{
		makeCapability("skill:read_file", "Read File", "Reads files",
			WorkstationSkill, CapabilityTypeTool, "file"),
		makeCapability("skill:write_file", "Write File", "Writes files",
			WorkstationSkill, CapabilityTypeTool, "file"),
		makeCapability("knowledge:kb_search", "KB Search", "Searches knowledge",
			WorkstationKnowledge, CapabilityTypeService, "search"),
		makeCapability("agent:orchestrator", "Orchestrator", "Coordinates",
			WorkstationAgent, CapabilityTypeComposite),
	}
}

// **三步**。
func TestSearchCapabilities(t *testing.T) {
	capabilities := makeCapabilitySet()

	results := SearchCapabilities(capabilities, CapabilitySearchRequest{
		Query: "file",
		Limit: 10,
	})

	// **只返回命中的**
	if len(results) != 2 {
		t.Fatalf("应有 2 条：%v", results)
	}
	// **都是 file 相关**
	for _, result := range results {
		if !strings.Contains(result.CapabilityID, "file") &&
			!strings.Contains(result.Description, "file") &&
			!strings.Contains(result.Name, "File") {
			t.Errorf("不该命中：%q", result.CapabilityID)
		}
	}
}

// **工位过滤**。
func TestSearchCapabilitiesWorkstationFilter(t *testing.T) {
	capabilities := makeCapabilitySet()

	results := SearchCapabilities(capabilities, CapabilitySearchRequest{
		Query:           "file",
		WorkstationType: WorkstationSkill,
		Limit:           10,
	})

	if len(results) != 2 {
		t.Fatalf("应有 2 条：%v", results)
	}
	for _, result := range results {
		if result.WorkstationType != WorkstationSkill {
			t.Fatalf("工位不对：%q", result.WorkstationType)
		}
	}
}

// **能力类型过滤**。
func TestSearchCapabilitiesTypeFilter(t *testing.T) {
	capabilities := makeCapabilitySet()

	results := SearchCapabilities(capabilities, CapabilitySearchRequest{
		Query:          "search",
		CapabilityType: CapabilityTypeService,
		Limit:          10,
	})

	if len(results) != 1 {
		t.Fatalf("应有 1 条：%v", results)
	}
}

// **租户过滤：全局可见**。
func TestSearchCapabilitiesTenantFilter(t *testing.T) {
	global := makeCapability("global-cap", "Global", "shared",
		WorkstationSkill, CapabilityTypeTool, "shared")
	tenant7 := makeCapability("tenant7-cap", "T7", "shared",
		WorkstationSkill, CapabilityTypeTool, "shared")
	tenant7.TenantID = 7
	tenant8 := makeCapability("tenant8-cap", "T8", "shared",
		WorkstationSkill, CapabilityTypeTool, "shared")
	tenant8.TenantID = 8

	capabilities := []Capability{global, tenant7, tenant8}

	// **租户 7 能看到全局 + 自己的**
	results := SearchCapabilities(capabilities, CapabilitySearchRequest{
		Query: "shared", TenantID: 7, Limit: 10,
	})
	if len(results) != 2 {
		t.Fatalf("应看到 2 条：%v", results)
	}
	for _, result := range results {
		if result.TenantID == 8 {
			t.Fatal("不该看到别租户的")
		}
	}

	// **租户 0 能看到全部**
	results = SearchCapabilities(capabilities, CapabilitySearchRequest{
		Query: "shared", TenantID: 0, Limit: 10,
	})
	if len(results) != 3 {
		t.Fatalf("应看到 3 条：%v", results)
	}
}

// **按分数降序**。
func TestSearchCapabilitiesOrder(t *testing.T) {
	// **ID 完全命中 vs 只在描述里出现**
	strong := makeCapability("exact_match", "X", "nothing",
		WorkstationSkill, CapabilityTypeTool)
	weak := makeCapability("other", "Y", "contains exact_match text",
		WorkstationSkill, CapabilityTypeTool)

	results := SearchCapabilities([]Capability{weak, strong},
		CapabilitySearchRequest{Query: "exact_match", Limit: 10})

	// **强命中的排前**
	if len(results) != 2 {
		t.Fatalf("应有 2 条：%v", results)
	}
	if results[0].CapabilityID != "exact_match" {
		t.Fatalf("强命中应在先：%v", results)
	}
}

// **limit 截断**。
func TestSearchCapabilitiesLimit(t *testing.T) {
	capabilities := makeCapabilitySet()

	// limit 2
	results := SearchCapabilities(capabilities, CapabilitySearchRequest{
		Query: "file", Limit: 2,
	})
	if len(results) != 2 {
		t.Fatalf("应截到 2：%d", len(results))
	}

	// **limit 0 → 空**
	results = SearchCapabilities(capabilities, CapabilitySearchRequest{
		Query: "file", Limit: 0,
	})
	if len(results) != 0 {
		t.Fatalf("limit=0 应是空：%v", results)
	}
}

// 无命中。
func TestSearchCapabilitiesNoMatch(t *testing.T) {
	results := SearchCapabilities(makeCapabilitySet(), CapabilitySearchRequest{
		Query: "zzzznothing", Limit: 10,
	})

	if len(results) != 0 {
		t.Fatalf("应是空：%v", results)
	}
}

// ---------- 工位列表 ----------

// **三处过滤**。
func TestListCapabilitiesByWorkstation(t *testing.T) {
	capabilities := makeCapabilitySet()

	results := ListCapabilitiesByWorkstation(capabilities, WorkstationSkill, 0, "")

	if len(results) != 2 {
		t.Fatalf("应有 2 条：%v", results)
	}
	for _, result := range results {
		if result.WorkstationType != WorkstationSkill {
			t.Fatal("工位不对")
		}
	}
}

// **status 过滤**。
func TestListCapabilitiesByWorkstationStatus(t *testing.T) {
	active := makeCapability("a", "A", "d", WorkstationSkill, CapabilityTypeTool)
	inactive := makeCapability("b", "B", "d", WorkstationSkill, CapabilityTypeTool)
	inactive.Status = "inactive"

	capabilities := []Capability{active, inactive}

	// 只要 active
	results := ListCapabilitiesByWorkstation(capabilities, WorkstationSkill, 0, "active")
	if len(results) != 1 || results[0].CapabilityID != "a" {
		t.Fatalf("应只有 a：%v", results)
	}

	// 空 status → 全部
	results = ListCapabilitiesByWorkstation(capabilities, WorkstationSkill, 0, "")
	if len(results) != 2 {
		t.Fatalf("应是 2 条：%v", results)
	}
}

// ---------- 最佳匹配 ----------

// **四步，工位优先于分数**。
func TestFindBestCapabilityMatch(t *testing.T) {
	// **高分但工位不在可用列表**
	highScore := makeCapability("knowledge:file_search", "File Search",
		"file file file", WorkstationKnowledge, CapabilityTypeService)
	highScore.Tags = []string{"file"}

	// **低分但工位可用**
	lowScore := makeCapability("skill:file_tool", "File Tool",
		"tool", WorkstationSkill, CapabilityTypeTool)
	lowScore.Tags = []string{"file"}

	capabilities := []Capability{highScore, lowScore}

	// **限定 skill 工位 → 返回低分的那个**
	best := FindBestCapabilityMatch(capabilities, "file", 0,
		[]string{WorkstationSkill})
	if best == nil {
		t.Fatal("不该是 nil")
	}
	if best.CapabilityID != "skill:file_tool" {
		t.Fatalf("应工位优先：%q", best.CapabilityID)
	}

	// **不限定工位 → 返回最高分**
	best = FindBestCapabilityMatch(capabilities, "file", 0, nil)
	if best == nil {
		t.Fatal("不该是 nil")
	}
	if best.CapabilityID != "knowledge:file_search" {
		t.Fatalf("应返回最高分：%q", best.CapabilityID)
	}
}

// **无命中 → nil**。
func TestFindBestCapabilityMatchNone(t *testing.T) {
	best := FindBestCapabilityMatch(makeCapabilitySet(), "zzzznothing", 0, nil)

	if best != nil {
		t.Fatalf("应是 nil：%+v", best)
	}
}

// **5 条内无工位匹配 → 仍返回最高分**。
func TestFindBestCapabilityMatchFallback(t *testing.T) {
	capability := makeCapability("x", "X", "needle", WorkstationKnowledge,
		CapabilityTypeTool)

	best := FindBestCapabilityMatch([]Capability{capability}, "needle", 0,
		[]string{WorkstationPlugin})

	// **不完美但存在**
	if best == nil {
		t.Fatal("应返回最高分而不是 nil")
	}
	if best.CapabilityID != "x" {
		t.Fatalf("不对：%q", best.CapabilityID)
	}
}

// ---------- 依赖展开 ----------

// **非复合 → 自身**。
func TestResolveCapabilityDependenciesNonComposite(t *testing.T) {
	tool := makeCapability("x", "X", "d", WorkstationSkill, CapabilityTypeTool)

	lookup := func(id string, tenantID int64) (Capability, bool) {
		if id == "x" {
			return tool, true
		}
		return Capability{}, false
	}

	deps := ResolveCapabilityDependencies("x", 0, lookup)

	if len(deps) != 1 {
		t.Fatalf("应返回自身：%v", deps)
	}
	if deps[0].CapabilityID != "x" {
		t.Fatalf("不对：%q", deps[0].CapabilityID)
	}
}

// **BFS 展开**。
func TestResolveCapabilityDependenciesComposite(t *testing.T) {
	root := makeCapability("root", "Root", "d", WorkstationAgent,
		CapabilityTypeComposite)
	root.SubCapabilities = []string{"a", "b"}

	childA := makeCapability("a", "A", "d", WorkstationSkill, CapabilityTypeTool)
	childB := makeCapability("b", "B", "d", WorkstationSkill, CapabilityTypeTool)
	childB.SubCapabilities = []string{"c"}

	grandchild := makeCapability("c", "C", "d", WorkstationSkill,
		CapabilityTypeTool)

	registry := map[string]Capability{
		"root": root, "a": childA, "b": childB, "c": grandchild,
	}
	lookup := func(id string, tenantID int64) (Capability, bool) {
		capability, found := registry[id]
		return capability, found
	}

	deps := ResolveCapabilityDependencies("root", 0, lookup)

	// **三个子能力**
	if len(deps) != 3 {
		t.Fatalf("应有 3 条：%v", deps)
	}
	// **BFS 顺序：a, b, c**
	want := []string{"a", "b", "c"}
	for index, expected := range want {
		if deps[index].CapabilityID != expected {
			t.Fatalf("第 %d 个应是 %q：%v", index, expected, deps)
		}
	}
}

// **环不死循环，但根会作为自己的依赖出现**。
//
// 源实现的 `visited` 初始为空（**不含根**）：
//
//	resolved = []; queue = list(cap.sub_capabilities); visited = set()
//
// 于是 `a.sub_capabilities = ["root"]` 会把 root 也展开出来。
// 这是源实现的真实特征——调用方拿到的依赖列表里
// **会包含根能力本身**。Go 版保持并记录。
func TestResolveCapabilityDependenciesCycle(t *testing.T) {
	root := makeCapability("root", "R", "d", WorkstationAgent,
		CapabilityTypeComposite)
	root.SubCapabilities = []string{"a"}

	// **a 引用 root 形成环**
	childA := makeCapability("a", "A", "d", WorkstationAgent,
		CapabilityTypeComposite)
	childA.SubCapabilities = []string{"root"}

	registry := map[string]Capability{"root": root, "a": childA}
	lookup := func(id string, tenantID int64) (Capability, bool) {
		capability, found := registry[id]
		return capability, found
	}

	deps := ResolveCapabilityDependencies("root", 0, lookup)

	// **不无限循环，但根也在结果里**
	if len(deps) != 2 {
		t.Fatalf("应有 2 条（a 与 root）：%v", deps)
	}
	if deps[0].CapabilityID != "a" {
		t.Fatalf("首个应是 a：%q", deps[0].CapabilityID)
	}
	// **根作为自己的依赖出现**
	if deps[1].CapabilityID != "root" {
		t.Fatalf("次个应是 root（源实现的特征）：%q", deps[1].CapabilityID)
	}
}

// **根不存在 → 空**。
func TestResolveCapabilityDependenciesMissingRoot(t *testing.T) {
	lookup := func(id string, tenantID int64) (Capability, bool) {
		return Capability{}, false
	}

	deps := ResolveCapabilityDependencies("missing", 0, lookup)

	if len(deps) != 0 {
		t.Fatalf("应是空：%v", deps)
	}
}

// **子能力缺失被跳过**。
func TestResolveCapabilityDependenciesMissingChild(t *testing.T) {
	root := makeCapability("root", "R", "d", WorkstationAgent,
		CapabilityTypeComposite)
	root.SubCapabilities = []string{"exists", "missing"}

	child := makeCapability("exists", "E", "d", WorkstationSkill,
		CapabilityTypeTool)

	registry := map[string]Capability{"root": root, "exists": child}
	lookup := func(id string, tenantID int64) (Capability, bool) {
		capability, found := registry[id]
		return capability, found
	}

	deps := ResolveCapabilityDependencies("root", 0, lookup)

	if len(deps) != 1 {
		t.Fatalf("应只返回存在的：%v", deps)
	}
}

// ---------- 描述 ----------

func TestDescribeCapability(t *testing.T) {
	capability := makeCapability("x", "X", "d", WorkstationSkill, CapabilityTypeTool)
	capability.CallCount = 10
	capability.SuccessfulCalls = 9

	desc := DescribeCapability(capability)

	for _, expected := range []string{"x", "skill", "tool", "10 call"} {
		if !strings.Contains(desc, expected) {
			t.Errorf("应含 %q：%q", expected, desc)
		}
	}
}

func TestDescribeCapabilitySearch(t *testing.T) {
	if got := DescribeCapabilitySearch(nil); !strings.Contains(got, "no match") {
		t.Fatalf("应说无匹配：%q", got)
	}

	got := DescribeCapabilitySearch(makeCapabilitySet()[:2])
	if !strings.Contains(got, "2 result") {
		t.Fatalf("应报数量：%q", got)
	}
}

func TestDescribeCapabilityDependencies(t *testing.T) {
	got := DescribeCapabilityDependencies(makeCapabilitySet()[:2])

	if !strings.Contains(got, "2 resolved") {
		t.Fatalf("应报数量：%q", got)
	}
}

// ---------- 端到端 ----------

// 一次能力检索的完整链。
func TestCapabilitySearchEndToEnd(t *testing.T) {
	// 1. **注册一组能力**
	capabilities := makeCapabilitySet()

	// 2. **检索**
	results := SearchCapabilities(capabilities, CapabilitySearchRequest{
		Query:           "file",
		WorkstationType: WorkstationSkill,
		Limit:           5,
	})
	if len(results) != 2 {
		t.Fatalf("应命中 2 条：%v", results)
	}

	// 3. **取一个记录调用**
	target := results[0]
	target.RecordCall(50, true)
	target.RecordCall(150, true)

	// 4. **统计正确**
	if target.CallCount != 2 {
		t.Fatalf("调用数不对：%d", target.CallCount)
	}
	if target.AvgDurationMS() != 100 {
		t.Fatalf("均值不对：%d", target.AvgDurationMS())
	}
	if target.SuccessRate() != 1.0 {
		t.Fatalf("成功率不对：%v", target.SuccessRate())
	}

	// 5. 描述
	if !strings.Contains(DescribeCapability(target), "2 call") {
		t.Fatal("描述不对")
	}
}

// 一次复合能力的完整链。
func TestCapabilityCompositeEndToEnd(t *testing.T) {
	// 1. **构造三层复合**
	pipeline := makeCapability("pipeline", "Pipeline", "runs steps",
		WorkstationAgent, CapabilityTypeComposite)
	pipeline.SubCapabilities = []string{"step1"}

	step1 := makeCapability("step1", "Step 1", "first", WorkstationAgent,
		CapabilityTypeComposite)
	step1.SubCapabilities = []string{"leaf"}

	leaf := makeCapability("leaf", "Leaf", "does work", WorkstationSkill,
		CapabilityTypeTool)

	registry := map[string]Capability{
		"pipeline": pipeline, "step1": step1, "leaf": leaf,
	}
	lookup := func(id string, tenantID int64) (Capability, bool) {
		capability, found := registry[id]
		return capability, found
	}

	// 2. **展开**
	deps := ResolveCapabilityDependencies("pipeline", 0, lookup)
	if len(deps) != 2 {
		t.Fatalf("应有 2 条：%v", deps)
	}
	// **BFS：step1 先，leaf 后**
	if deps[0].CapabilityID != "step1" {
		t.Fatalf("首个应是 step1：%v", deps)
	}
	if deps[1].CapabilityID != "leaf" {
		t.Fatalf("次个应是 leaf：%v", deps)
	}

	// 3. 描述
	if !strings.Contains(DescribeCapabilityDependencies(deps), "2 resolved") {
		t.Fatal("描述不对")
	}
}

// 租户隔离的完整链。
func TestCapabilityTenantIsolationEndToEnd(t *testing.T) {
	// **三个能力：全局、租户 7、租户 8**
	global := makeCapability("shared", "Shared", "common feature",
		WorkstationSkill, CapabilityTypeTool, "common")
	tenant7 := makeCapability("shared", "Shared T7", "common feature",
		WorkstationSkill, CapabilityTypeTool, "common")
	tenant7.TenantID = 7
	tenant8 := makeCapability("shared", "Shared T8", "common feature",
		WorkstationSkill, CapabilityTypeTool, "common")
	tenant8.TenantID = 8

	// **FullID 区分**
	if CapabilityFullID("shared", 7) == CapabilityFullID("shared", 8) {
		t.Fatal("FullID 应区分租户")
	}
	if CapabilityFullID("shared", 0) != "shared" {
		t.Fatal("全局应是裸 ID")
	}

	// **租户 7 检索只看到全局与自己**
	results := SearchCapabilities([]Capability{global, tenant7, tenant8},
		CapabilitySearchRequest{Query: "common", TenantID: 7, Limit: 10})

	if len(results) != 2 {
		t.Fatalf("应看到 2 条：%v", results)
	}
	for _, result := range results {
		if result.TenantID == 8 {
			t.Fatal("不该看到租户 8 的")
		}
	}
}
