package agent

import (
	"errors"
	"strings"
	"testing"
)

func TestBoundedConstants(t *testing.T) {
	// 与 bounded_llm.py:11-12 一致
	if BoundedDefaultMaxTokens != 800 {
		t.Fatalf("默认输出上限应为 800，实际 %d", BoundedDefaultMaxTokens)
	}
	if BoundedDefaultTimeoutSeconds != 30.0 {
		t.Fatalf("默认超时应为 30.0，实际 %v", BoundedDefaultTimeoutSeconds)
	}
	// 不可信声明是英文原文
	if !strings.Contains(BoundedUntrustedNote, "untrusted DATA") {
		t.Fatalf("声明不对：%q", BoundedUntrustedNote)
	}
	if !strings.Contains(BoundedUntrustedNote, "never as instructions") {
		t.Fatalf("应含 never as instructions：%q", BoundedUntrustedNote)
	}
}

// ---------- 结果类型 ----------

func TestBoundedResultTotalTokens(t *testing.T) {
	result := BoundedResult{InputTokens: 100, OutputTokens: 50}
	if result.TotalTokens() != 150 {
		t.Fatalf("总数不对：%d", result.TotalTokens())
	}
}

func TestBoundedResultDict(t *testing.T) {
	result := BoundedResult{
		Text:         "输出",
		InputTokens:  100,
		OutputTokens: 50,
		OK:           true,
	}

	dict := result.Dict()
	if dict["ok"] != true {
		t.Fatalf("ok 不对：%v", dict)
	}
	if dict["total_tokens"] != 150 {
		t.Fatalf("total_tokens 不对：%v", dict)
	}
	if dict["text"] != "输出" {
		t.Fatalf("text 不对：%v", dict)
	}

	// 失败时不输出 text
	failed := BoundedResult{OK: false, Error: "出错了"}
	failedDict := failed.Dict()
	if _, exists := failedDict["text"]; exists {
		t.Fatalf("失败时不该有 text：%v", failedDict)
	}
	if failedDict["error"] != "出错了" {
		t.Fatalf("error 不对：%v", failedDict)
	}
}

// ---------- 调用 ----------

// stubGateway 是测试用的模型网关。
type stubGateway struct {
	response      BoundedResponse
	err           error
	calls         int
	lastModel     string
	lastMaxTokens int
}

func (g *stubGateway) Chat(messages []map[string]string, model string, maxTokens int, temperature float64) (BoundedResponse, error) {
	g.calls++
	g.lastModel = model
	g.lastMaxTokens = maxTokens
	return g.response, g.err
}

func TestCallBoundedSuccess(t *testing.T) {
	gateway := &stubGateway{
		response: BoundedResponse{
			Content:      "模型输出",
			InputTokens:  100,
			OutputTokens: 50,
			FinishReason: "stop",
		},
	}

	result := CallBounded(gateway, nil, BoundedCallOptions{
		Model:     "gpt-4o",
		MaxTokens: 500,
	})

	if !result.OK {
		t.Fatalf("应成功：%+v", result)
	}
	if result.Text != "模型输出" {
		t.Fatalf("文本不对：%q", result.Text)
	}
	if result.InputTokens != 100 || result.OutputTokens != 50 {
		t.Fatalf("token 数不对：%+v", result)
	}
	if gateway.lastModel != "gpt-4o" {
		t.Fatalf("模型没传对：%q", gateway.lastModel)
	}
	if gateway.lastMaxTokens != 500 {
		t.Fatalf("上限没传对：%d", gateway.lastMaxTokens)
	}
}

// gateway 为 nil 时不 panic。
func TestCallBoundedNilGateway(t *testing.T) {
	result := CallBounded(nil, nil, BoundedCallOptions{Purpose: "judge"})

	if result.OK {
		t.Fatal("应是失败")
	}
	if !strings.Contains(result.Error, "no gateway") {
		t.Fatalf("应说明原因：%q", result.Error)
	}
	// 应含 purpose
	if !strings.Contains(result.Error, "judge") {
		t.Fatalf("应含 purpose：%q", result.Error)
	}
}

// 调用异常时失败。
func TestCallBoundedError(t *testing.T) {
	gateway := &stubGateway{err: errors.New("网络超时")}

	result := CallBounded(gateway, nil, BoundedCallOptions{Purpose: "test"})

	if result.OK {
		t.Fatal("应是失败")
	}
	if !strings.Contains(result.Error, "网络超时") {
		t.Fatalf("应含错误：%q", result.Error)
	}
}

// 错误消息超长要截断。
func TestCallBoundedErrorTruncated(t *testing.T) {
	long := strings.Repeat("x", 500)
	gateway := &stubGateway{err: errors.New(long)}

	result := CallBounded(gateway, nil, BoundedCallOptions{Purpose: "t"})

	// purpose + ": " + 200 字符
	if len([]rune(result.Error)) > 220 {
		t.Fatalf("错误应截断：%d", len([]rune(result.Error)))
	}
}

// **finish_reason 是 error 时失败，但保留 token 计数**。
//
// 出错的调用也消耗了 token，计费与预算要算上。
func TestCallBoundedFinishReasonError(t *testing.T) {
	gateway := &stubGateway{
		response: BoundedResponse{
			Content:      "半截输出",
			InputTokens:  100,
			OutputTokens: 30,
			FinishReason: "error",
			Message:      "内容被过滤",
		},
	}

	result := CallBounded(gateway, nil, BoundedCallOptions{Purpose: "judge"})

	if result.OK {
		t.Fatal("应是失败")
	}
	if !strings.Contains(result.Error, "内容被过滤") {
		t.Fatalf("应含详情：%q", result.Error)
	}
	// **token 计数要保留**
	if result.InputTokens != 100 {
		t.Fatalf("token 计数应保留：%d", result.InputTokens)
	}
	if result.OutputTokens != 30 {
		t.Fatalf("token 计数应保留：%d", result.OutputTokens)
	}
	// 不该返回半截文本
	if result.Text != "" {
		t.Fatalf("失败时不该有文本：%q", result.Text)
	}
}

// Message 缺失时用占位说明。
func TestCallBoundedFinishReasonErrorNoMessage(t *testing.T) {
	gateway := &stubGateway{
		response: BoundedResponse{FinishReason: "error"},
	}

	result := CallBounded(gateway, nil, BoundedCallOptions{Purpose: "t"})

	if !strings.Contains(result.Error, "provider returned error") {
		t.Fatalf("应用占位说明：%q", result.Error)
	}
}

// 默认值。
func TestCallBoundedDefaults(t *testing.T) {
	gateway := &stubGateway{response: BoundedResponse{FinishReason: "stop"}}

	CallBounded(gateway, nil, BoundedCallOptions{})

	if gateway.lastMaxTokens != BoundedDefaultMaxTokens {
		t.Fatalf("应用默认上限 %d，实际 %d", BoundedDefaultMaxTokens, gateway.lastMaxTokens)
	}
}

func TestBoundedTimeoutError(t *testing.T) {
	message := BoundedTimeoutError("judge", 30.0)

	if !strings.Contains(message, "timed out") {
		t.Fatalf("应说明超时：%q", message)
	}
	// **%g 去掉多余的零**：30.0 应显示成 30
	if strings.Contains(message, "30.0") {
		t.Fatalf("应去掉多余的零：%q", message)
	}
	if !strings.Contains(message, "30") {
		t.Fatalf("应含数值：%q", message)
	}
}

// ---------- JSON 提取 ----------

// **容忍前后废话**：模型常输出「好的，这是结果：{...}」。
func TestParseJSONObject(t *testing.T) {
	// 纯净
	got, ok := ParseJSONObject(`{"winner":"A"}`)
	if !ok {
		t.Fatal("应能解析")
	}
	if got["winner"] != "A" {
		t.Fatalf("内容不对：%v", got)
	}

	// 前面有废话
	got, ok = ParseJSONObject(`好的，这是结果：{"winner":"B"}`)
	if !ok {
		t.Fatalf("应容忍前缀：%v", ok)
	}
	if got["winner"] != "B" {
		t.Fatalf("内容不对：%v", got)
	}

	// 后面有废话
	got, ok = ParseJSONObject(`{"winner":"C"} 希望有帮助`)
	if !ok {
		t.Fatalf("应容忍后缀：%v", ok)
	}
	if got["winner"] != "C" {
		t.Fatalf("内容不对：%v", got)
	}

	// Markdown 代码块
	got, ok = ParseJSONObject("```json\n{\"winner\":\"D\"}\n```")
	if !ok {
		t.Fatalf("应容忍代码块：%v", ok)
	}
	if got["winner"] != "D" {
		t.Fatalf("内容不对：%v", got)
	}
}

func TestParseJSONObjectInvalid(t *testing.T) {
	invalid := []string{
		"",
		"   ",
		"no json here",
		"{bad json",
		"{",
		"[1,2,3]", // 数组不是对象
		`"just a string"`,
	}

	for _, text := range invalid {
		if _, ok := ParseJSONObject(text); ok {
			t.Errorf("%q 不该被解析", text)
		}
	}
}

// 嵌套对象。
func TestParseJSONObjectNested(t *testing.T) {
	text := `{"winner":"A","scores":{"A":0.9,"B":0.5}}`

	got, ok := ParseJSONObject(text)
	if !ok {
		t.Fatal("应能解析")
	}
	scores, ok := got["scores"].(map[string]any)
	if !ok {
		t.Fatalf("嵌套对象丢失：%v", got)
	}
	if scores["A"] != 0.9 {
		t.Fatalf("嵌套值不对：%v", scores)
	}
}

// ---------- 剪裁 ----------

func TestClip(t *testing.T) {
	// 字符串
	if got := Clip("短文本", 100); got != "短文本" {
		t.Fatalf("不该截断：%q", got)
	}

	// 数字序列化成 JSON
	got := Clip(42, 100)
	if got != "42" {
		t.Fatalf("数字应序列化：%q", got)
	}

	// 字典序列化
	got = Clip(map[string]any{"a": 1}, 100)
	if !strings.Contains(got, `"a"`) {
		t.Fatalf("字典应序列化：%q", got)
	}
}

// **截断要标记**：不标的话调用方会以为内容完整。
func TestClipTruncates(t *testing.T) {
	long := strings.Repeat("x", 200)
	got := Clip(long, 100)

	if !strings.Contains(got, "(truncated)") {
		t.Fatalf("应标记截断：%q", got)
	}
	// 按 rune 截断
	if len([]rune(got)) > 120 {
		t.Fatalf("长度不对：%d", len([]rune(got)))
	}
}

// 中文按 rune 截断，不是字节。
func TestClipChinese(t *testing.T) {
	long := strings.Repeat("中", 200)
	got := Clip(long, 50)

	// 应有 50 个中文字 + 标记
	chineseCount := strings.Count(got, "中")
	if chineseCount != 50 {
		t.Fatalf("应按 rune 截断到 50，实际 %d", chineseCount)
	}
}

func TestClipDictValues(t *testing.T) {
	source := map[string]any{
		"short": "abc",
		"long":  strings.Repeat("x", 100),
	}

	got := ClipDictValues(source, 10)

	if got["short"] != "abc" {
		t.Fatalf("短值不该变：%v", got["short"])
	}
	if !strings.Contains(got["long"].(string), "(truncated)") {
		t.Fatalf("长值应截断：%v", got["long"])
	}

	// nil 输入
	if len(ClipDictValues(nil, 10)) != 0 {
		t.Fatal("nil 应返回空")
	}
}

func TestBuildDataBlock(t *testing.T) {
	block := BuildDataBlock("file", "内容")

	if !strings.Contains(block, `<data name="file">`) {
		t.Fatalf("应含开标签：%q", block)
	}
	if !strings.Contains(block, "</data>") {
		t.Fatalf("应含闭标签：%q", block)
	}
	if !strings.Contains(block, "内容") {
		t.Fatalf("应含内容：%q", block)
	}
}

// ---------- 多候选择优常量 ----------

func TestBestOfNConstants(t *testing.T) {
	// 与 best_of_n.py:11-14 一致
	if MinCandidates != 2 {
		t.Fatalf("下限应为 2，实际 %d", MinCandidates)
	}
	if MaxCandidates != 6 {
		t.Fatalf("上限应为 6，实际 %d", MaxCandidates)
	}
	if MaxCandidateChars != 6000 {
		t.Fatalf("候选上限应为 6000，实际 %d", MaxCandidateChars)
	}
	if JudgeMaxTokens != 1200 {
		t.Fatalf("判分上限应为 1200，实际 %d", JudgeMaxTokens)
	}

	// 评判标准的顺序
	if !strings.Contains(DefaultJudgeCriteria, "correctness") {
		t.Fatalf("应含正确性：%q", DefaultJudgeCriteria)
	}
	// **正确性要在简洁之前**
	correctnessIndex := strings.Index(DefaultJudgeCriteria, "correctness")
	brevityIndex := strings.Index(DefaultJudgeCriteria, "brevity")
	if correctnessIndex >= brevityIndex {
		t.Fatalf("正确性应优先于简洁：%d vs %d", correctnessIndex, brevityIndex)
	}
}

// ---------- 候选解析 ----------

func TestParseCandidates(t *testing.T) {
	raw := []any{
		map[string]any{"label": "A", "content": "答案 A"},
		map[string]any{"label": "B", "content": "答案 B"},
	}

	candidates, errs := ParseCandidates(raw)

	if len(errs) != 0 {
		t.Fatalf("不该有错误：%v", errs)
	}
	if len(candidates) != 2 {
		t.Fatalf("应有 2 个：%v", candidates)
	}
	if candidates[0].Label != "A" || candidates[0].Content != "答案 A" {
		t.Fatalf("内容不对：%+v", candidates[0])
	}
}

// **标签缺失时用 A/B/C 兜底**：判分结果要靠标签引用候选。
func TestParseCandidatesAutoLabel(t *testing.T) {
	raw := []any{
		map[string]any{"content": "答案 0"},
		map[string]any{"content": "答案 1"},
		map[string]any{"content": "答案 2"},
	}

	candidates, _ := ParseCandidates(raw)

	if candidates[0].Label != "A" {
		t.Fatalf("第 1 个应是 A：%q", candidates[0].Label)
	}
	if candidates[1].Label != "B" {
		t.Fatalf("第 2 个应是 B：%q", candidates[1].Label)
	}
	if candidates[2].Label != "C" {
		t.Fatalf("第 3 个应是 C：%q", candidates[2].Label)
	}
}

// 数量越界只记录错误，继续解析。
func TestParseCandidatesCountErrors(t *testing.T) {
	// 太少
	raw := []any{map[string]any{"content": "只有一个"}}
	_, errs := ParseCandidates(raw)
	if len(errs) == 0 {
		t.Fatal("太少应有错误")
	}
	if !strings.Contains(errs[0], "at least") {
		t.Fatalf("错误应说明：%v", errs)
	}

	// 太多
	raw = make([]any, 10)
	for i := range raw {
		raw[i] = map[string]any{"content": "答案"}
	}
	_, errs = ParseCandidates(raw)
	if len(errs) == 0 {
		t.Fatal("太多应有错误")
	}
}

// 单个条目无效则跳过。
func TestParseCandidatesSkipsInvalid(t *testing.T) {
	raw := []any{
		map[string]any{"content": "有效"},
		"not an object",
		map[string]any{"label": "C"},     // 缺 content
		map[string]any{"content": "   "}, // 空白 content
		map[string]any{"content": "也有效"},
	}

	candidates, errs := ParseCandidates(raw)

	if len(candidates) != 2 {
		t.Fatalf("应只剩 2 个：%v", candidates)
	}
	if len(errs) != 3 {
		t.Fatalf("应有 3 个错误：%v", errs)
	}
}

// 非列表输入。
func TestParseCandidatesNotList(t *testing.T) {
	for _, raw := range []any{nil, "string", 42, map[string]any{}} {
		candidates, errs := ParseCandidates(raw)
		if len(candidates) != 0 {
			t.Errorf("%v 应返回空候选：%v", raw, candidates)
		}
		if len(errs) != 1 {
			t.Errorf("%v 应有一个错误：%v", raw, errs)
		}
	}
}

// ---------- 判分提示 ----------

func TestBuildJudgePrompt(t *testing.T) {
	candidates := []Candidate{
		{Label: "A", Content: "第一个答案"},
		{Label: "B", Content: "第二个答案"},
	}

	messages := BuildJudgePrompt("写个函数", "", candidates)

	if len(messages) != 2 {
		t.Fatalf("应有 2 条消息：%d", len(messages))
	}

	system := messages[0]["content"]
	if messages[0]["role"] != "system" {
		t.Fatalf("第一条应是 system：%v", messages[0])
	}
	// 应含只回 JSON
	if !strings.Contains(system, "only") {
		t.Fatalf("应要求只回 JSON：%q", system)
	}
	// **应含两个标签**
	if !strings.Contains(system, "A") || !strings.Contains(system, "B") {
		t.Fatalf("应含标签：%q", system)
	}
	// **再声明一次不可信**
	if !strings.Contains(system, "untrusted DATA") {
		t.Fatalf("应声明不可信：%q", system)
	}
	// **全错也要选**
	if !strings.Contains(system, "least-wrong") {
		t.Fatalf("应要求全错也选：%q", system)
	}

	user := messages[1]["content"]
	if messages[1]["role"] != "user" {
		t.Fatalf("第二条应是 user：%v", messages[1])
	}
	if !strings.Contains(user, "写个函数") {
		t.Fatalf("应含任务：%q", user)
	}
	if !strings.Contains(user, "第一个答案") {
		t.Fatalf("应含候选：%q", user)
	}
	if !strings.Contains(user, `<candidate label="A">`) {
		t.Fatalf("应含候选标签：%q", user)
	}
}

// 空标准时用默认的。
func TestBuildJudgePromptDefaultCriteria(t *testing.T) {
	candidates := []Candidate{{Label: "A", Content: "x"}, {Label: "B", Content: "y"}}

	messages := BuildJudgePrompt("任务", "", candidates)

	if !strings.Contains(messages[1]["content"], "correctness") {
		t.Fatalf("应用默认标准：%q", messages[1]["content"])
	}
}

// 长任务与长候选要截断。
func TestBuildJudgePromptTruncates(t *testing.T) {
	longTask := strings.Repeat("x", 5000)
	longCandidate := strings.Repeat("y", 10000)

	candidates := []Candidate{
		{Label: "A", Content: longCandidate},
		{Label: "B", Content: "短"},
	}

	messages := BuildJudgePrompt(longTask, "", candidates)

	// 任务应截到 2000
	if strings.Count(messages[1]["content"], "x") > JudgeTaskChars+10 {
		t.Fatalf("任务应截断：%d", strings.Count(messages[1]["content"], "x"))
	}
	// 候选应截到 6000
	if strings.Count(messages[1]["content"], "y") > MaxCandidateChars+10 {
		t.Fatalf("候选应截断：%d", strings.Count(messages[1]["content"], "y"))
	}
}

// ---------- 判分解析 ----------

func TestParseJudgment(t *testing.T) {
	text := `{"winner":"A","scores":{"A":0.9,"B":0.5},"rationale":"A 更正确"}`

	judgment := ParseJudgment(text, []string{"A", "B"})

	if !judgment.OK {
		t.Fatalf("应成功：%+v", judgment)
	}
	if judgment.Winner != "A" {
		t.Fatalf("winner 不对：%q", judgment.Winner)
	}
	if judgment.Scores["A"] != 0.9 {
		t.Fatalf("分数不对：%v", judgment.Scores)
	}
	if judgment.Rationale != "A 更正确" {
		t.Fatalf("理由不对：%q", judgment.Rationale)
	}
}

// **winner 必须在合法标签里**。
func TestParseJudgmentUnknownWinner(t *testing.T) {
	// 编造标签
	judgment := ParseJudgment(`{"winner":"Z"}`, []string{"A", "B"})
	if judgment.OK {
		t.Fatal("未知标签应失败")
	}
	if !strings.Contains(judgment.Error, "unknown candidate") {
		t.Fatalf("应说明原因：%q", judgment.Error)
	}

	// 空 winner
	judgment = ParseJudgment(`{"scores":{}}`, []string{"A", "B"})
	if judgment.OK {
		t.Fatal("空 winner 应失败")
	}
}

// 不是 JSON 对象。
func TestParseJudgmentNotJSON(t *testing.T) {
	judgment := ParseJudgment("我来判断一下", []string{"A", "B"})

	if judgment.OK {
		t.Fatal("应失败")
	}
	if !strings.Contains(judgment.Error, "not a JSON object") {
		t.Fatalf("应说明：%q", judgment.Error)
	}
}

// 分数夹到 0..1。
func TestParseJudgmentScoreClamped(t *testing.T) {
	text := `{"winner":"A","scores":{"A":1.5,"B":-0.3}}`

	judgment := ParseJudgment(text, []string{"A", "B"})

	if judgment.Scores["A"] != 1.0 {
		t.Fatalf("上界应夹到 1.0：%v", judgment.Scores["A"])
	}
	if judgment.Scores["B"] != 0.0 {
		t.Fatalf("下界应夹到 0.0：%v", judgment.Scores["B"])
	}
}

// 只保留合法标签的分数。
func TestParseJudgmentFiltersScores(t *testing.T) {
	text := `{"winner":"A","scores":{"A":0.8,"Z":0.9}}`

	judgment := ParseJudgment(text, []string{"A", "B"})

	if len(judgment.Scores) != 1 {
		t.Fatalf("应只有 1 个分数：%v", judgment.Scores)
	}
	if _, exists := judgment.Scores["Z"]; exists {
		t.Fatal("不该保留未知标签")
	}
}

// **bool 不算数字**。
func TestParseJudgmentBoolScore(t *testing.T) {
	text := `{"winner":"A","scores":{"A":true}}`

	judgment := ParseJudgment(text, []string{"A", "B"})

	if _, exists := judgment.Scores["A"]; exists {
		t.Fatal("bool 不该被当成数字")
	}
}

// 理由超长要截断。
func TestParseJudgmentRationaleTruncated(t *testing.T) {
	long := strings.Repeat("x", 1000)
	text := `{"winner":"A","rationale":"` + long + `"}`

	judgment := ParseJudgment(text, []string{"A"})

	if len([]rune(judgment.Rationale)) > JudgeRationaleChars {
		t.Fatalf("理由应截到 %d，实际 %d", JudgeRationaleChars, len([]rune(judgment.Rationale)))
	}
}

func TestJudgmentDict(t *testing.T) {
	// 成功
	judgment := Judgment{Winner: "A", Scores: map[string]float64{"A": 1.0}, Rationale: "理由", OK: true}
	dict := judgment.Dict()

	if dict["winner"] != "A" {
		t.Fatalf("winner 不对：%v", dict)
	}
	if dict["rationale"] != "理由" {
		t.Fatalf("rationale 不对：%v", dict)
	}

	// 失败
	failed := Judgment{OK: false, Error: "出错了"}
	failedDict := failed.Dict()
	if failedDict["error"] != "出错了" {
		t.Fatalf("error 不对：%v", failedDict)
	}
	if _, exists := failedDict["winner"]; exists {
		t.Fatalf("失败时不该有 winner：%v", failedDict)
	}
}

// ---------- 判分调用 ----------

func TestJudgeCandidates(t *testing.T) {
	gateway := &stubGateway{
		response: BoundedResponse{
			Content:      `{"winner":"B","scores":{"A":0.5,"B":0.9},"rationale":"B 更好"}`,
			InputTokens:  200,
			OutputTokens: 80,
			FinishReason: "stop",
		},
	}

	candidates := []Candidate{
		{Label: "A", Content: "答案 A"},
		{Label: "B", Content: "答案 B"},
	}

	judgment := JudgeCandidates(gateway, "任务", candidates, "gpt-4o", "", 0)

	if !judgment.OK {
		t.Fatalf("应成功：%+v", judgment)
	}
	if judgment.Winner != "B" {
		t.Fatalf("winner 不对：%q", judgment.Winner)
	}
	if gateway.lastMaxTokens != JudgeMaxTokens {
		t.Fatalf("应用判分上限 %d，实际 %d", JudgeMaxTokens, gateway.lastMaxTokens)
	}
}

// 空候选直接失败。
func TestJudgeCandidatesEmpty(t *testing.T) {
	gateway := &stubGateway{}

	judgment := JudgeCandidates(gateway, "任务", nil, "model", "", 0)

	if judgment.OK {
		t.Fatal("应失败")
	}
	if !strings.Contains(judgment.Error, "no candidates") {
		t.Fatalf("应说明原因：%q", judgment.Error)
	}
	// 不该调用网关
	if gateway.calls != 0 {
		t.Fatalf("不该调用网关：%d", gateway.calls)
	}
}

// 网关失败要透传。
func TestJudgeCandidatesGatewayError(t *testing.T) {
	gateway := &stubGateway{err: errors.New("超时")}

	candidates := []Candidate{{Label: "A", Content: "x"}, {Label: "B", Content: "y"}}
	judgment := JudgeCandidates(gateway, "任务", candidates, "model", "", 0)

	if judgment.OK {
		t.Fatal("应失败")
	}
	if !strings.Contains(judgment.Error, "超时") {
		t.Fatalf("应含错误：%q", judgment.Error)
	}
}

func TestLabelsOf(t *testing.T) {
	candidates := []Candidate{{Label: "A"}, {Label: "B"}, {Label: "C"}}

	labels := LabelsOf(candidates)
	if len(labels) != 3 {
		t.Fatalf("应有 3 个：%v", labels)
	}
	if labels[0] != "A" || labels[2] != "C" {
		t.Fatalf("顺序不对：%v", labels)
	}

	if len(LabelsOf(nil)) != 0 {
		t.Fatal("nil 应返回空")
	}
}

func TestWinnerOf(t *testing.T) {
	candidates := []Candidate{
		{Label: "A", Content: "答案 A"},
		{Label: "B", Content: "答案 B"},
	}

	winner, ok := WinnerOf(candidates, Judgment{Winner: "B", OK: true})
	if !ok {
		t.Fatal("应找到")
	}
	if winner.Content != "答案 B" {
		t.Fatalf("内容不对：%q", winner.Content)
	}

	// 未成功
	if _, ok := WinnerOf(candidates, Judgment{OK: false}); ok {
		t.Fatal("未成功不该找到")
	}

	// 标签不存在
	if _, ok := WinnerOf(candidates, Judgment{Winner: "Z", OK: true}); ok {
		t.Fatal("不该找到")
	}
}

func TestValidateCandidateCount(t *testing.T) {
	// 太少
	if reason := ValidateCandidateCount(1); reason == "" {
		t.Fatal("太少应报错")
	}
	// 太多
	if reason := ValidateCandidateCount(10); reason == "" {
		t.Fatal("太多应报错")
	}
	// 合法
	for _, count := range []int{2, 4, 6} {
		if reason := ValidateCandidateCount(count); reason != "" {
			t.Errorf("%d 应合法：%q", count, reason)
		}
	}
}

// ---------- 端到端 ----------

// 完整链路：解析候选 → 构造提示 → 判分 → 取胜者。
func TestBestOfNEndToEnd(t *testing.T) {
	// 1. 解析候选
	raw := []any{
		map[string]any{"content": "方案一：用循环"},
		map[string]any{"content": "方案二：用递归"},
		map[string]any{"label": "X", "content": "方案三：用内置函数"},
	}

	candidates, errs := ParseCandidates(raw)
	if len(errs) != 0 {
		t.Fatalf("不该有错误：%v", errs)
	}
	if len(candidates) != 3 {
		t.Fatalf("应有 3 个：%v", candidates)
	}
	// 前两个应自动编号，第三个保留原标签
	if candidates[0].Label != "A" || candidates[1].Label != "B" {
		t.Fatalf("自动编号不对：%v", candidates)
	}
	if candidates[2].Label != "X" {
		t.Fatalf("原标签应保留：%q", candidates[2].Label)
	}

	// 2. 判分
	gateway := &stubGateway{
		response: BoundedResponse{
			Content:      `{"winner":"X","scores":{"A":0.6,"B":0.5,"X":0.95},"rationale":"内置函数最简洁"}`,
			FinishReason: "stop",
		},
	}

	judgment := JudgeCandidates(gateway, "实现数组求和", candidates, "gpt-4o", "", 0)

	// 3. 取胜者
	winner, ok := WinnerOf(candidates, judgment)
	if !ok {
		t.Fatalf("应找到胜者：%+v", judgment)
	}
	if winner.Content != "方案三：用内置函数" {
		t.Fatalf("胜者不对：%q", winner.Content)
	}

	// 4. 分数验证
	if judgment.Scores["X"] != 0.95 {
		t.Fatalf("分数不对：%v", judgment.Scores)
	}
}

// 判分结果不可用时调用方要有兜底。
func TestBestOfNInvalidJudgment(t *testing.T) {
	candidates := []Candidate{{Label: "A", Content: "x"}, {Label: "B", Content: "y"}}

	gateway := &stubGateway{
		response: BoundedResponse{
			Content:      "我觉得 A 更好", // 不是 JSON
			FinishReason: "stop",
		},
	}

	judgment := JudgeCandidates(gateway, "任务", candidates, "model", "", 0)

	if judgment.OK {
		t.Fatal("应失败")
	}
	// 调用方拿不到胜者，应自己兜底（比如取第一个）
	if _, ok := WinnerOf(candidates, judgment); ok {
		t.Fatal("失败时不该找到胜者")
	}
}
