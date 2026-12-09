package core

import (
	"strings"
	"testing"
)

func TestTaskRouterConstants(t *testing.T) {
	// **四个优先级**
	if len(TaskPriorities) != 4 {
		t.Fatalf("应有 4 个优先级：%d", len(TaskPriorities))
	}
	// **只有两个状态**
	if TaskStatusCompleted == TaskStatusFailed {
		t.Fatal("两个状态应不同")
	}
	if TaskStatusCompleted != "completed" || TaskStatusFailed != "failed" {
		t.Fatal("状态名不对")
	}

	// **四个动作**
	actions := []string{TaskActionAnalyze, TaskActionGenerateCode,
		TaskActionSearch, TaskActionGeneral}
	for _, action := range actions {
		if action == "" {
			t.Error("动作不该为空")
		}
	}
}

// ---------- 结构 ----------

// **Status 缺省 pending**。
func TestNewSubTask(t *testing.T) {
	task := NewSubTask("t1", "do it", "skill:x")

	if task.Status != "pending" {
		t.Fatalf("状态应缺省 pending：%q", task.Status)
	}
	// **空集合不是 nil**
	if task.Parameters == nil || task.Dependencies == nil || task.Tags == nil {
		t.Fatal("空集合不该是 nil")
	}
}

// **Status 缺省 completed**。
func TestNewExecutedTask(t *testing.T) {
	// **与 SubTask 不同**
	task := NewExecutedTask("task-1", "t1", "skill:x", nil)

	if task.Status != TaskStatusCompleted {
		t.Fatalf("状态应缺省 completed：%q", task.Status)
	}
	// **nil params 变空表**
	if task.InputParams == nil {
		t.Fatal("应是空表不是 nil")
	}
}

// ---------- 用量累计 ----------

// **五步**。
func TestUsageAccumulatorAdd(t *testing.T) {
	accumulator := NewUsageAccumulator("")

	accumulator.Add("gpt-4o", "openai", 100, 50, 10)

	if accumulator.Calls != 1 {
		t.Fatalf("调用数不对：%d", accumulator.Calls)
	}
	slot, exists := accumulator.ByModel["gpt-4o"]
	if !exists {
		t.Fatal("应有该模型")
	}
	if slot.InputTokens != 100 || slot.OutputTokens != 50 || slot.CachedTokens != 10 {
		t.Fatalf("token 不对：%+v", slot)
	}
	if slot.Provider != "openai" {
		t.Fatalf("provider 不对：%q", slot.Provider)
	}
}

// **回退模型**。
func TestUsageAccumulatorFallbackModel(t *testing.T) {
	accumulator := NewUsageAccumulator("fallback-model")

	// **空模型名用回退**
	accumulator.Add("", "p", 10, 0, 0)

	if _, exists := accumulator.ByModel["fallback-model"]; !exists {
		t.Fatalf("应用回退模型：%v", accumulator.ByModel)
	}
}

// **都没有 → unknown**。
func TestUsageAccumulatorUnknownModel(t *testing.T) {
	accumulator := NewUsageAccumulator("")

	accumulator.Add("", "", 10, 0, 0)

	if _, exists := accumulator.ByModel["unknown"]; !exists {
		t.Fatalf("应用 unknown：%v", accumulator.ByModel)
	}
}

// **负数 token 被夹到 0**。
func TestUsageAccumulatorClampNegative(t *testing.T) {
	accumulator := NewUsageAccumulator("")

	accumulator.Add("m", "", -100, -50, -10)

	slot := accumulator.ByModel["m"]
	if slot.InputTokens != 0 || slot.OutputTokens != 0 || slot.CachedTokens != 0 {
		t.Fatalf("负数应夹到 0：%+v", slot)
	}
}

// **provider 只在首次设置**。
func TestUsageAccumulatorProviderFirstWins(t *testing.T) {
	accumulator := NewUsageAccumulator("")

	accumulator.Add("m", "first-provider", 10, 0, 0)
	accumulator.Add("m", "second-provider", 10, 0, 0)

	slot := accumulator.ByModel["m"]
	if slot.Provider != "first-provider" {
		t.Fatalf("应保留首次：%q", slot.Provider)
	}
}

// **空 provider 不覆盖**。
func TestUsageAccumulatorProviderEmpty(t *testing.T) {
	accumulator := NewUsageAccumulator("")

	accumulator.Add("m", "", 10, 0, 0)
	accumulator.Add("m", "later", 10, 0, 0)

	// **后续的非空 provider 会填上**
	if accumulator.ByModel["m"].Provider != "later" {
		t.Fatalf("应被填上：%q", accumulator.ByModel["m"].Provider)
	}
}

// **累加**。
func TestUsageAccumulatorAccumulate(t *testing.T) {
	accumulator := NewUsageAccumulator("")

	accumulator.Add("m", "", 10, 5, 1)
	accumulator.Add("m", "", 20, 10, 2)

	slot := accumulator.ByModel["m"]
	if slot.InputTokens != 30 {
		t.Fatalf("应累加：%d", slot.InputTokens)
	}
	if accumulator.Calls != 2 {
		t.Fatalf("调用数不对：%d", accumulator.Calls)
	}
}

// nil 安全。
func TestUsageAccumulatorAddNil(t *testing.T) {
	var accumulator *UsageAccumulator
	accumulator.Add("m", "", 1, 1, 1) // 不该 panic
}

// ---------- 用量块 ----------

// **六字段**。
func TestUsageAccumulatorToBlock(t *testing.T) {
	accumulator := NewUsageAccumulator("")
	accumulator.Add("gpt-4o", "openai", 100, 50, 10)

	block := accumulator.ToBlock()

	if block == nil {
		t.Fatal("不该是 nil")
	}
	if len(block) != 6 {
		t.Fatalf("应有 6 个字段：%d (%v)", len(block), block)
	}
	if block["model"] != "gpt-4o" {
		t.Fatalf("model 不对：%v", block["model"])
	}
	if block["provider"] != "openai" {
		t.Fatalf("provider 不对：%v", block["provider"])
	}
	if block["calls"] != int64(1) {
		t.Fatalf("calls 不对：%v", block["calls"])
	}
}

// **无调用 → nil**。
func TestUsageAccumulatorToBlockEmpty(t *testing.T) {
	accumulator := NewUsageAccumulator("")

	if block := accumulator.ToBlock(); block != nil {
		t.Fatalf("应是 nil：%v", block)
	}
}

// nil 安全。
func TestUsageAccumulatorToBlockNil(t *testing.T) {
	var accumulator *UsageAccumulator

	if block := accumulator.ToBlock(); block != nil {
		t.Fatalf("应是 nil：%v", block)
	}
}

// **主模型是 token 总量最大的**。
func TestUsageAccumulatorPrimaryModel(t *testing.T) {
	accumulator := NewUsageAccumulator("")

	// small: 10 tokens
	accumulator.Add("small", "p1", 10, 0, 0)
	// big: 1000 tokens
	accumulator.Add("big", "p2", 1000, 0, 0)

	block := accumulator.ToBlock()

	if block["model"] != "big" {
		t.Fatalf("主模型应是 big：%v", block["model"])
	}
	if block["provider"] != "p2" {
		t.Fatalf("provider 应来自主模型：%v", block["provider"])
	}
	// **总量是全部之和**
	if block["input_tokens"] != int64(1010) {
		t.Fatalf("总量不对：%v", block["input_tokens"])
	}
}

// **cached 也计入总量比较**。
func TestUsageAccumulatorPrimaryCountsCached(t *testing.T) {
	accumulator := NewUsageAccumulator("")

	// a: input 100, cached 0 = 100
	accumulator.Add("a", "", 100, 0, 0)
	// b: input 0, cached 200 = 200
	accumulator.Add("b", "", 0, 0, 200)

	block := accumulator.ToBlock()

	// **b 的总量更大**
	if block["model"] != "b" {
		t.Fatalf("应把 cached 计入：%v", block["model"])
	}
}

// **同分时稳定**。
func TestUsageAccumulatorTieStable(t *testing.T) {
	build := func() *UsageAccumulator {
		accumulator := NewUsageAccumulator("")
		accumulator.Add("aaa", "", 100, 0, 0)
		accumulator.Add("bbb", "", 100, 0, 0)
		return &accumulator
	}

	var first any
	for iteration := 0; iteration < 20; iteration++ {
		block := build().ToBlock()
		if first == nil {
			first = block["model"]
			continue
		}
		if block["model"] != first {
			t.Fatalf("同分结果应稳定：%v vs %v", first, block["model"])
		}
	}
}

// ---------- 拓扑排序 ----------

// helper：造一个子任务。
func makeSubTask(id string, dependencies ...string) SubTask {
	task := NewSubTask(id, "d", "cap")
	task.Dependencies = dependencies
	return task
}

// **Kahn 算法**。
func TestTopologicalSortSubtasks(t *testing.T) {
	tasks := []SubTask{
		makeSubTask("c", "b"),
		makeSubTask("a"),
		makeSubTask("b", "a"),
	}

	sorted := TopologicalSortSubtasks(tasks)

	if len(sorted) != 3 {
		t.Fatalf("应有 3 条：%v", sorted)
	}
	// **a 必须最先**
	if sorted[0].SubtaskID != "a" {
		t.Fatalf("首个应是 a：%v", sorted)
	}
	// **c 必须最后**
	if sorted[2].SubtaskID != "c" {
		t.Fatalf("末个应是 c：%v", sorted)
	}
}

// **无依赖时保持传入顺序**。
func TestTopologicalSortSubtasksNoDeps(t *testing.T) {
	tasks := []SubTask{
		makeSubTask("x"), makeSubTask("y"), makeSubTask("z"),
	}

	sorted := TopologicalSortSubtasks(tasks)

	want := []string{"x", "y", "z"}
	for index, expected := range want {
		if sorted[index].SubtaskID != expected {
			t.Fatalf("第 %d 个应是 %q：%v", index, expected, sorted)
		}
	}
}

// **指向不存在的依赖被忽略**。
func TestTopologicalSortSubtasksMissingDep(t *testing.T) {
	tasks := []SubTask{
		makeSubTask("a", "nonexistent"),
		makeSubTask("b"),
	}

	sorted := TopologicalSortSubtasks(tasks)

	// **两条都在**
	if len(sorted) != 2 {
		t.Fatalf("应有 2 条：%v", sorted)
	}
}

// **环时任务被静默丢弃**。
func TestTopologicalSortSubtasksCycle(t *testing.T) {
	tasks := []SubTask{
		makeSubTask("a", "b"),
		makeSubTask("b", "a"),
		makeSubTask("c"), // 独立的
	}

	sorted := TopologicalSortSubtasks(tasks)

	// **只有 c 幸存**
	if len(sorted) != 1 {
		t.Fatalf("环里的应被丢弃，只剩 c：%v", sorted)
	}
	if sorted[0].SubtaskID != "c" {
		t.Fatalf("应是 c：%q", sorted[0].SubtaskID)
	}
}

// 空输入。
func TestTopologicalSortSubtasksEmpty(t *testing.T) {
	if sorted := TopologicalSortSubtasks(nil); len(sorted) != 0 {
		t.Fatalf("应是空：%v", sorted)
	}
}

// ---------- 分层 ----------

// **按依赖分层**。
func TestGroupSubtasksByDependencies(t *testing.T) {
	tasks := []SubTask{
		makeSubTask("c", "b"),
		makeSubTask("a"),
		makeSubTask("b", "a"),
	}

	groups := GroupSubtasksByDependencies(tasks)

	// **三层**
	if len(groups) != 3 {
		t.Fatalf("应有 3 层：%d", len(groups))
	}
	// **第 0 层：a**
	if len(groups[0]) != 1 || groups[0][0].SubtaskID != "a" {
		t.Fatalf("第 0 层不对：%v", groups[0])
	}
	// **第 1 层：b**
	if len(groups[1]) != 1 || groups[1][0].SubtaskID != "b" {
		t.Fatalf("第 1 层不对：%v", groups[1])
	}
	// **第 2 层：c**
	if len(groups[2]) != 1 || groups[2][0].SubtaskID != "c" {
		t.Fatalf("第 2 层不对：%v", groups[2])
	}
}

// **同层可以并行**。
func TestGroupSubtasksByDependenciesParallel(t *testing.T) {
	tasks := []SubTask{
		makeSubTask("root"),
		makeSubTask("x", "root"),
		makeSubTask("y", "root"),
	}

	groups := GroupSubtasksByDependencies(tasks)

	// **两层**
	if len(groups) != 2 {
		t.Fatalf("应有 2 层：%d", len(groups))
	}
	// **第 1 层有两条**
	if len(groups[1]) != 2 {
		t.Fatalf("第 1 层应有 2 条：%v", groups[1])
	}
}

// **环时兜底：全放一层**。
func TestGroupSubtasksByDependenciesCycle(t *testing.T) {
	tasks := []SubTask{
		makeSubTask("a", "b"),
		makeSubTask("b", "a"),
	}

	groups := GroupSubtasksByDependencies(tasks)

	// **一层，两条都在**（不丢任务）
	if len(groups) != 1 {
		t.Fatalf("应只有 1 层：%d", len(groups))
	}
	if len(groups[0]) != 2 {
		t.Fatalf("应包含两条：%v", groups[0])
	}
}

// **与拓扑排序的行为差异**。
func TestGroupVsSortCycleDifference(t *testing.T) {
	tasks := []SubTask{
		makeSubTask("a", "b"),
		makeSubTask("b", "a"),
	}

	sorted := TopologicalSortSubtasks(tasks)
	groups := GroupSubtasksByDependencies(tasks)

	// **排序丢弃，分层保留**
	if len(sorted) != 0 {
		t.Fatalf("排序应丢弃：%v", sorted)
	}
	if len(groups) != 1 || len(groups[0]) != 2 {
		t.Fatalf("分层应保留：%v", groups)
	}
}

// 空输入。
func TestGroupSubtasksByDependenciesEmpty(t *testing.T) {
	groups := GroupSubtasksByDependencies(nil)

	if len(groups) != 0 {
		t.Fatalf("应是空：%v", groups)
	}
}

// ---------- 关键词 ----------

// **阈值是 2**。
func TestExtractTaskKeywords(t *testing.T) {
	// **2 字符被丢，3 字符保留**
	got := ExtractTaskKeywords("go api java")

	if len(got) != 2 {
		t.Fatalf("应只剩 api 与 java：%v", got)
	}
	if got[0] != "api" || got[1] != "java" {
		t.Fatalf("内容不对：%v", got)
	}
}

// **小写化**。
func TestExtractTaskKeywordsLower(t *testing.T) {
	got := ExtractTaskKeywords("HELLO World")

	if got[0] != "hello" || got[1] != "world" {
		t.Fatalf("应小写：%v", got)
	}
}

// **阈值与 capabilities 不同**。
func TestExtractTaskKeywordsThresholdDifference(t *testing.T) {
	// **同一个词在两个函数里结果不同**
	text := "go"

	taskKeywords := ExtractTaskKeywords(text)
	capabilityTokens := TokenizeCapabilityText(text)

	// **TaskRouter 丢（len <= 2），capabilities 也丢（len <= 1 → "go" 长度 2 保留？）**
	// 等等：capabilities 的阈值是 > 1，所以 "go"（2 字符）**保留**
	if len(taskKeywords) != 0 {
		t.Fatalf("TaskRouter 应丢弃 2 字符：%v", taskKeywords)
	}
	if len(capabilityTokens) != 1 {
		t.Fatalf("capabilities 应保留 2 字符：%v", capabilityTokens)
	}
}

// 空文本。
func TestExtractTaskKeywordsEmpty(t *testing.T) {
	if got := ExtractTaskKeywords(""); len(got) != 0 {
		t.Fatalf("应是空：%v", got)
	}
}

// ---------- 实体提取 ----------

// **八类**。
func TestExtractTaskEntities(t *testing.T) {
	text := strings.Join([]string{
		"访问 https://example.com/path",
		"发邮件给 user@example.com",
		"电话 13812345678",
		"文件 /usr/local/bin",
		"日期 2024-01-15",
		"金额 ¥100",
		"IP 192.168.1.1",
		"调用 os.path.join()",
	}, " ")

	entities := ExtractTaskEntities(text)

	wantKeys := []string{
		"urls", "emails", "phones", "file_paths",
		"dates", "amounts", "ip_addresses", "code_refs",
	}
	for _, key := range wantKeys {
		if _, exists := entities[key]; !exists {
			t.Errorf("应提取出 %q：%v", key, entities)
		}
	}
}

// **只返回有命中的类别**。
func TestExtractTaskEntitiesConditional(t *testing.T) {
	entities := ExtractTaskEntities("just plain text")

	if len(entities) != 0 {
		t.Fatalf("应是空：%v", entities)
	}
}

// **URL**。
func TestExtractTaskEntitiesURL(t *testing.T) {
	entities := ExtractTaskEntities("see https://example.com/a?b=1 and http://x.org")

	urls := entities["urls"]
	if len(urls) != 2 {
		t.Fatalf("应有 2 个 URL：%v", urls)
	}
}

// **手机号必须是 1[3-9] 开头 11 位**。
func TestExtractTaskEntitiesPhone(t *testing.T) {
	// **合法**
	for _, phone := range []string{"13812345678", "19912345678", "15012345678"} {
		entities := ExtractTaskEntities("call " + phone)
		if len(entities["phones"]) != 1 {
			t.Errorf("%q 应被识别：%v", phone, entities)
		}
	}

	// **不合法**
	for _, phone := range []string{"12812345678", "1381234567", "138123456789"} {
		entities := ExtractTaskEntities("call " + phone)
		if len(entities["phones"]) != 0 {
			t.Errorf("%q 不该被识别：%v", phone, entities)
		}
	}
}

// **路径两组正则**。
func TestExtractTaskEntitiesPaths(t *testing.T) {
	// Unix 已知前缀
	entities := ExtractTaskEntities("file /home/user/doc.txt")
	if len(entities["file_paths"]) != 1 {
		t.Fatalf("Unix 路径不对：%v", entities)
	}

	// **~/ 也算**
	entities = ExtractTaskEntities("file ~/notes.md")
	if len(entities["file_paths"]) != 1 {
		t.Fatalf("~/ 应识别：%v", entities)
	}

	// Windows 盘符
	entities = ExtractTaskEntities(`file C:\Users\doc.txt`)
	if len(entities["file_paths"]) != 1 {
		t.Fatalf("Windows 路径不对：%v", entities)
	}

	// **两组拼接，Unix 先**
	entities = ExtractTaskEntities(`a /home/x and C:\y`)
	paths := entities["file_paths"]
	if len(paths) != 2 {
		t.Fatalf("应有 2 个：%v", paths)
	}
	if !strings.HasPrefix(paths[0], "/home") {
		t.Fatalf("Unix 应在先：%v", paths)
	}
}

// **未知前缀的绝对路径不识别**。
func TestExtractTaskEntitiesPathPrefix(t *testing.T) {
	// `/custom/path` 不在已知前缀里
	entities := ExtractTaskEntities("file /custom/path")

	if len(entities["file_paths"]) != 0 {
		t.Fatalf("未知前缀不该识别：%v", entities)
	}
}

// **日期两种格式**。
func TestExtractTaskEntitiesDate(t *testing.T) {
	// ISO
	entities := ExtractTaskEntities("on 2024-01-15")
	if len(entities["dates"]) != 1 {
		t.Fatalf("ISO 日期不对：%v", entities)
	}

	// 斜杠
	entities = ExtractTaskEntities("on 2024/1/5")
	if len(entities["dates"]) != 1 {
		t.Fatalf("斜杠日期不对：%v", entities)
	}

	// 中文
	entities = ExtractTaskEntities("在2024年1月15日")
	if len(entities["dates"]) != 1 {
		t.Fatalf("中文日期不对：%v", entities)
	}
}

// **金额两种形式**。
func TestExtractTaskEntitiesAmount(t *testing.T) {
	// 货币符号
	entities := ExtractTaskEntities("价格 ¥100")
	if len(entities["amounts"]) != 1 {
		t.Fatalf("¥ 不对：%v", entities)
	}

	// 后缀单位
	entities = ExtractTaskEntities("价格 100元")
	if len(entities["amounts"]) != 1 {
		t.Fatalf("元 不对：%v", entities)
	}

	// **带小数**
	entities = ExtractTaskEntities("$99.99")
	if len(entities["amounts"]) != 1 {
		t.Fatalf("小数不对：%v", entities)
	}
	// **结果被 strip**
	if strings.Contains(entities["amounts"][0], " ") {
		t.Fatalf("应 strip：%q", entities["amounts"][0])
	}
}

// **IP 每段 0-255**。
func TestExtractTaskEntitiesIP(t *testing.T) {
	// 合法
	for _, ip := range []string{"192.168.1.1", "10.0.0.255", "255.255.255.255"} {
		entities := ExtractTaskEntities("ip " + ip)
		if len(entities["ip_addresses"]) != 1 {
			t.Errorf("%q 应识别：%v", ip, entities)
		}
	}

	// **不合法**
	for _, ip := range []string{"256.1.1.1", "1.1.1"} {
		entities := ExtractTaskEntities("ip " + ip)
		if len(entities["ip_addresses"]) != 0 {
			t.Errorf("%q 不该识别：%v", ip, entities)
		}
	}

	// **五段会被截出前四段**
	//
	// `\b` 不能阻止后面紧跟 `.`：`"1.1.1.1.1"` 的前四段
	// 匹配成功，第五段前的 `.` 不是词字符，所以边界成立。
	// 源实现如此——一个带版本号的 IP 会丢掉版本号。
	entities := ExtractTaskEntities("ip 1.1.1.1.1")
	if len(entities["ip_addresses"]) != 1 {
		t.Fatalf("应截出前四段：%v", entities)
	}
	if entities["ip_addresses"][0] != "1.1.1.1" {
		t.Fatalf("截出的应是 1.1.1.1：%q", entities["ip_addresses"][0])
	}
}

// **代码引用必须带点和括号**。
func TestExtractTaskEntitiesCodeRef(t *testing.T) {
	// 合法
	entities := ExtractTaskEntities("call os.path.join(a, b)")
	if len(entities["code_refs"]) != 1 {
		t.Fatalf("应识别：%v", entities)
	}

	// **无点不识别**
	entities = ExtractTaskEntities("call join(a)")
	if len(entities["code_refs"]) != 0 {
		t.Fatalf("无点不该识别：%v", entities)
	}

	// **无括号不识别**
	entities = ExtractTaskEntities("os.path.join")
	if len(entities["code_refs"]) != 0 {
		t.Fatalf("无括号不该识别：%v", entities)
	}
}

// ---------- 动作推断 ----------

// **四支，顺序固定**。
func TestInferTaskAction(t *testing.T) {
	cases := map[string]string{
		"分析这份数据":         TaskActionAnalyze,
		"analyze this":   TaskActionAnalyze,
		"生成代码":           TaskActionGenerateCode,
		"generate code":  TaskActionGenerateCode,
		"写代码":            TaskActionGenerateCode,
		"搜索网页":           TaskActionSearch,
		"search the web": TaskActionSearch,
		"something":      TaskActionGeneral,
		"":               TaskActionGeneral,
	}
	for input, want := range cases {
		if got := InferTaskAction(input); got != want {
			t.Errorf("%q 应是 %q：%q", input, want, got)
		}
	}
}

// **分析优先于搜索**。
func TestInferTaskActionOrder(t *testing.T) {
	// 同时含分析与搜索
	got := InferTaskAction("分析并搜索")

	if got != TaskActionAnalyze {
		t.Fatalf("分析应优先：%q", got)
	}
}

// **大小写不敏感**。
func TestInferTaskActionCase(t *testing.T) {
	for _, input := range []string{"ANALYZE", "Analyze", "aNaLyZe"} {
		if got := InferTaskAction(input); got != TaskActionAnalyze {
			t.Errorf("%q 应是 analyze：%q", input, got)
		}
	}
}

// ---------- 描述 ----------

func TestDescribeUsageAccumulator(t *testing.T) {
	accumulator := NewUsageAccumulator("")
	accumulator.Add("m1", "", 1, 1, 1)
	accumulator.Add("m2", "", 1, 1, 1)

	desc := DescribeUsageAccumulator(accumulator)

	if !strings.Contains(desc, "2 call") || !strings.Contains(desc, "2 model") {
		t.Fatalf("描述不对：%q", desc)
	}
}

func TestDescribeSubTaskGroups(t *testing.T) {
	groups := [][]SubTask{{makeSubTask("a")}, {makeSubTask("b"), makeSubTask("c")}}

	desc := DescribeSubTaskGroups(groups)

	if !strings.Contains(desc, "2 layer") {
		t.Fatalf("应报层数：%q", desc)
	}
	if !strings.Contains(desc, "1 / 2") {
		t.Fatalf("应报各层大小：%q", desc)
	}
}

// **不含实体值**。
func TestExtractTaskEntitySummary(t *testing.T) {
	// 空
	if got := ExtractTaskEntitySummary(nil); !strings.Contains(got, "none") {
		t.Fatalf("应说没有：%q", got)
	}

	entities := map[string][]string{
		"urls":   {"https://secret.example.com"},
		"emails": {"secret@example.com"},
	}
	desc := ExtractTaskEntitySummary(entities)

	// **报计数**
	if !strings.Contains(desc, "urls=1") || !strings.Contains(desc, "emails=1") {
		t.Fatalf("应报计数：%q", desc)
	}
	// **不含值**
	if strings.Contains(desc, "secret") {
		t.Fatalf("不该含值：%q", desc)
	}
}

// ---------- 取整 ----------

func TestRoundTokenCount(t *testing.T) {
	// 四舍五入
	if got := RoundTokenCount(0.5); got != 1 {
		t.Fatalf("0.5 应是 1：%d", got)
	}
	if got := RoundTokenCount(0.4); got != 0 {
		t.Fatalf("0.4 应是 0：%d", got)
	}
	if got := RoundTokenCount(99.6); got != 100 {
		t.Fatalf("99.6 应是 100：%d", got)
	}

	// **负数夹到 0**
	if got := RoundTokenCount(-5.5); got != 0 {
		t.Fatalf("负数应是 0：%d", got)
	}

	// 整数不变
	if got := RoundTokenCount(42); got != 42 {
		t.Fatalf("应不变：%d", got)
	}
}

// ---------- 端到端 ----------

// 一次任务路由的纯逻辑链。
func TestTaskRouterEndToEnd(t *testing.T) {
	// 1. **推断动作**
	action := InferTaskAction("生成一个配置文件的代码")
	if action != TaskActionGenerateCode {
		t.Fatalf("动作不对：%q", action)
	}

	// 2. **提取关键词**
	keywords := ExtractTaskKeywords("generate config file code")
	if len(keywords) != 4 {
		t.Fatalf("关键词不对：%v", keywords)
	}

	// 3. **提取实体**
	entities := ExtractTaskEntities("write to /home/user/config.json")
	if len(entities["file_paths"]) != 1 {
		t.Fatalf("实体不对：%v", entities)
	}

	// 4. **构造子任务**
	tasks := []SubTask{
		makeSubTask("write", "read"),
		makeSubTask("read"),
	}

	// 5. **分层**
	groups := GroupSubtasksByDependencies(tasks)
	if len(groups) != 2 {
		t.Fatalf("应有两层：%v", groups)
	}

	// 6. **排序**
	sorted := TopologicalSortSubtasks(tasks)
	if sorted[0].SubtaskID != "read" {
		t.Fatalf("read 应在前：%v", sorted)
	}

	// 7. **用量**
	accumulator := NewUsageAccumulator("default")
	accumulator.Add("gpt-4o", "openai", 100, 50, 20)
	block := accumulator.ToBlock()
	if block == nil || block["calls"] != int64(1) {
		t.Fatalf("用量不对：%v", block)
	}
}

// 一个完整的并行分层链。
func TestTaskRouterParallelLayersEndToEnd(t *testing.T) {
	// **菱形依赖**：root → (a, b) → merge
	tasks := []SubTask{
		makeSubTask("merge", "a", "b"),
		makeSubTask("a", "root"),
		makeSubTask("root"),
		makeSubTask("b", "root"),
	}

	groups := GroupSubtasksByDependencies(tasks)

	// **三层**
	if len(groups) != 3 {
		t.Fatalf("应有三层：%d", len(groups))
	}
	// **第 0 层：root**
	if len(groups[0]) != 1 || groups[0][0].SubtaskID != "root" {
		t.Fatalf("第 0 层不对：%v", groups[0])
	}
	// **第 1 层：a 与 b（可并行）**
	if len(groups[1]) != 2 {
		t.Fatalf("第 1 层应是 2 条：%v", groups[1])
	}
	// **第 2 层：merge**
	if len(groups[2]) != 1 || groups[2][0].SubtaskID != "merge" {
		t.Fatalf("第 2 层不对：%v", groups[2])
	}

	// **描述**
	if !strings.Contains(DescribeSubTaskGroups(groups), "1 / 2 / 1") {
		t.Fatalf("描述不对：%q", DescribeSubTaskGroups(groups))
	}
}
