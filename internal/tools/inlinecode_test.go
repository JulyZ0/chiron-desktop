package tools

import (
	"errors"
	"strings"
	"testing"
)

func TestInlineCodeConstants(t *testing.T) {
	if DefaultShellTimeoutSeconds != 120 {
		t.Fatalf("默认超时应为 120，实际 %d", DefaultShellTimeoutSeconds)
	}

	// 三个来源
	if InlineSourceStdin != "stdin" || InlineSourceModule != "module" || InlineSourceArg != "arg" {
		t.Fatal("来源常量不对")
	}
}

// **只有 stdin 与 module 无法检视**。
func TestUninspectableSources(t *testing.T) {
	if len(UninspectableSources) != 2 {
		t.Fatalf("应有 2 个：%v", UninspectableSources)
	}

	if !IsUninspectableSource(InlineSourceStdin) {
		t.Fatal("stdin 应无法检视")
	}
	if !IsUninspectableSource(InlineSourceModule) {
		t.Fatal("module 应无法检视")
	}
	// **arg 可以检视**
	if IsUninspectableSource(InlineSourceArg) {
		t.Fatal("arg 应可检视")
	}
	if IsUninspectableSource("unknown") {
		t.Fatal("未知来源不该算")
	}
}

func TestDefaultShellDialect(t *testing.T) {
	if got := DefaultShellDialect(true); got != "cmd" {
		t.Fatalf("Windows 应是 cmd：%q", got)
	}
	if got := DefaultShellDialect(false); got != "posix" {
		t.Fatalf("非 Windows 应是 posix：%q", got)
	}
}

// ---------- 判定结构 ----------

func TestInlineCodeFinding(t *testing.T) {
	finding := InlineCodeFinding{
		Argv:    []string{"python", "-c", "print(1)"},
		Verdict: InlineCodeVerdict{ProgramSource: InlineSourceArg},
	}

	if finding.Kind() != InlineSourceArg {
		t.Fatalf("kind 不对：%q", finding.Kind())
	}
	if finding.Rendered() != "python -c print(1)" {
		t.Fatalf("rendered 不对：%q", finding.Rendered())
	}
}

// ---------- 派生属性 ----------

// **解析失败也算携带**（fail-closed）。
func TestInlineCodeAnalysisCarries(t *testing.T) {
	// 无命中
	analysis := InlineCodeAnalysis{}
	if analysis.Carries() {
		t.Fatal("不该携带")
	}

	// 有命中
	analysis.Findings = []InlineCodeFinding{{Verdict: InlineCodeVerdict{TreatAsInline: true}}}
	if !analysis.Carries() {
		t.Fatal("应携带")
	}

	// **解析失败也要携带**
	failed := InlineCodeAnalysis{Error: "parse error"}
	if !failed.Carries() {
		t.Fatal("解析失败应算携带")
	}

	// **uninspectable 不参与 Carries**
	uninspected := InlineCodeAnalysis{
		Uninspectable: []InlineCodeFinding{{Verdict: InlineCodeVerdict{ProgramSource: InlineSourceStdin}}},
	}
	if uninspected.Carries() {
		t.Fatal("uninspectable 不该让 Carries 为真")
	}
}

// **「不确定」与「确认携带」是两个独立信号**。
func TestInlineCodeAnalysisUncertain(t *testing.T) {
	// 无 error 且所有 carries 非 nil → 确定
	determined := InlineCodeAnalysis{
		Findings: []InlineCodeFinding{{Verdict: InlineCodeVerdict{Carries: boolPtr(true)}}},
	}
	if determined.Uncertain() {
		t.Fatal("不该不确定")
	}

	// error → 不确定
	if !(&InlineCodeAnalysis{Error: "x"}).Uncertain() {
		t.Fatal("error 应不确定")
	}

	// **某条 carries 是 nil → 不确定**
	indeterminate := InlineCodeAnalysis{
		Findings: []InlineCodeFinding{{Verdict: InlineCodeVerdict{Carries: nil}}},
	}
	if !indeterminate.Uncertain() {
		t.Fatal("nil carries 应不确定")
	}

	// **uninspectable 不影响 Uncertain**
	analysis := InlineCodeAnalysis{
		Uninspectable: []InlineCodeFinding{{Verdict: InlineCodeVerdict{}}},
	}
	if analysis.Uncertain() {
		t.Fatal("uninspectable 不该让它不确定")
	}
}

// **保持首次出现顺序**。
func TestInlineCodeAnalysisInterpreters(t *testing.T) {
	analysis := InlineCodeAnalysis{
		Findings: []InlineCodeFinding{
			{Verdict: InlineCodeVerdict{Interpreter: "python"}},
			{Verdict: InlineCodeVerdict{Interpreter: "node"}},
			{Verdict: InlineCodeVerdict{Interpreter: "python"}}, // 重复
			{Verdict: InlineCodeVerdict{Interpreter: ""}},       // 空
		},
	}

	names := analysis.Interpreters()

	if len(names) != 2 {
		t.Fatalf("应去重到 2 个：%v", names)
	}
	if names[0] != "python" || names[1] != "node" {
		t.Fatalf("顺序不对：%v", names)
	}
}

func TestInlineCodeAnalysisCodes(t *testing.T) {
	analysis := InlineCodeAnalysis{
		Findings: []InlineCodeFinding{
			{Verdict: InlineCodeVerdict{Code: "print(1)"}},
			{Verdict: InlineCodeVerdict{Code: ""}},
			{Verdict: InlineCodeVerdict{Code: "console.log(2)"}},
		},
	}

	codes := analysis.Codes()

	if len(codes) != 2 {
		t.Fatalf("应跳过空正文：%v", codes)
	}
	if codes[0] != "print(1)" || codes[1] != "console.log(2)" {
		t.Fatalf("顺序不对：%v", codes)
	}
}

// ---------- 理由 ----------

func TestInlineCodeAnalysisReason(t *testing.T) {
	// 无命中 → 空
	if got := (&InlineCodeAnalysis{}).Reason(); got != "" {
		t.Fatalf("应是空：%q", got)
	}

	// 解析失败
	got := (&InlineCodeAnalysis{Error: "unexpected EOF"}).Reason()
	if !strings.Contains(got, "无法静态判断") {
		t.Fatalf("应说明无法判断：%q", got)
	}
	if !strings.Contains(got, "unexpected EOF") {
		t.Fatalf("应含原始错误：%q", got)
	}

	// 有命中
	analysis := InlineCodeAnalysis{
		Findings: []InlineCodeFinding{
			{Verdict: InlineCodeVerdict{Interpreter: "python", Flag: "-c", Carries: boolPtr(true)}},
			{Verdict: InlineCodeVerdict{Interpreter: "node", Flag: "-e", Carries: boolPtr(true)}},
		},
	}
	got = analysis.Reason()
	if !strings.Contains(got, "python -c") {
		t.Fatalf("应含第一条：%q", got)
	}
	if !strings.Contains(got, "node -e") {
		t.Fatalf("应含第二条：%q", got)
	}
	if !strings.Contains(got, "、") {
		t.Fatalf("应用顿号连接：%q", got)
	}
	// **应说明为什么这是问题**
	if !strings.Contains(got, "绕过") {
		t.Fatalf("应说明绕过：%q", got)
	}
	if !strings.Contains(got, "run_code") {
		t.Fatalf("应点名静态检查：%q", got)
	}
}

// 缺 flag 时用占位。
func TestInlineCodeAnalysisReasonNoFlag(t *testing.T) {
	analysis := InlineCodeAnalysis{
		Findings: []InlineCodeFinding{
			{Verdict: InlineCodeVerdict{Interpreter: "perl", Carries: boolPtr(true)}},
		},
	}

	got := analysis.Reason()

	if !strings.Contains(got, "未知开关") {
		t.Fatalf("应用占位：%q", got)
	}
}

// carries 为 nil 时用 evidence。
func TestInlineCodeAnalysisReasonEvidence(t *testing.T) {
	analysis := InlineCodeAnalysis{
		Findings: []InlineCodeFinding{
			{Verdict: InlineCodeVerdict{Carries: nil, Evidence: "模块内容未读取"}},
		},
	}

	got := analysis.Reason()

	if !strings.Contains(got, "模块内容未读取") {
		t.Fatalf("应用 evidence：%q", got)
	}
}

// ---------- 分析组合 ----------

// 默认测试解析器：按空格切分。
func spaceParser(command, dialect string) ([][]string, error) {
	// 真正检测未闭合引号
	if strings.Count(command, "'")%2 != 0 || strings.Count(command, "\"")%2 != 0 {
		return nil, errors.New("No closing quotation")
	}
	fields := strings.Fields(command)
	if len(fields) == 0 {
		return nil, nil
	}
	return [][]string{fields}, nil
}

// 判定：含 -c 或 -e 就是内联。
func flagVerdict(argv []string) InlineCodeVerdict {
	for _, arg := range argv {
		if arg == "-c" || arg == "-e" {
			return InlineCodeVerdict{
				TreatAsInline: true,
				ProgramSource: InlineSourceArg,
				Carries:       boolPtr(true),
				Interpreter:   argv[0],
				Flag:          arg,
				Code:          argv[len(argv)-1],
			}
		}
	}
	return InlineCodeVerdict{ProgramSource: InlineSourceArg, Carries: boolPtr(false)}
}

func TestAnalyseInlineCode(t *testing.T) {
	// 有内联
	analysis := AnalyseInlineCode("python -c print", "", spaceParser, flagVerdict)

	if analysis.Dialect == "" {
		t.Fatal("应填方言")
	}
	if len(analysis.Findings) != 1 {
		t.Fatalf("应有 1 条：%d", len(analysis.Findings))
	}
	if !analysis.Carries() {
		t.Fatal("应携带")
	}
	if analysis.Findings[0].Verdict.Interpreter != "python" {
		t.Fatalf("解释器不对：%q", analysis.Findings[0].Verdict.Interpreter)
	}

	// 无内联
	analysis = AnalyseInlineCode("ls -la", "", spaceParser, flagVerdict)
	if analysis.Carries() {
		t.Fatal("不该携带")
	}
	if len(analysis.Findings) != 0 {
		t.Fatalf("不该有命中：%v", analysis.Findings)
	}
}

// 显式方言覆盖默认。
func TestAnalyseInlineCodeDialect(t *testing.T) {
	analysis := AnalyseInlineCode("ls", "cmd", spaceParser, flagVerdict)

	if analysis.Dialect != "cmd" {
		t.Fatalf("应用显式方言：%q", analysis.Dialect)
	}
}

// 空命令。
func TestAnalyseInlineCodeEmpty(t *testing.T) {
	analysis := AnalyseInlineCode("   ", "posix", spaceParser, flagVerdict)

	if analysis.Carries() {
		t.Fatal("空命令不该携带")
	}
	if analysis.Error != "" {
		t.Fatalf("不该有错误：%q", analysis.Error)
	}
}

// **解析失败 → error 且 Carries 为真**。
func TestAnalyseInlineCodeParseError(t *testing.T) {
	analysis := AnalyseInlineCode(`echo "unclosed`, "posix", spaceParser, flagVerdict)

	if analysis.Error == "" {
		t.Fatal("应有错误")
	}
	if !strings.Contains(analysis.Error, "invalid command syntax") {
		t.Fatalf("应说明语法错：%q", analysis.Error)
	}
	if !analysis.Carries() {
		t.Fatal("解析失败应算携带")
	}
	if !analysis.Uncertain() {
		t.Fatal("解析失败应不确定")
	}
}

// **uninspectable 单独归类**。
func TestAnalyseInlineCodeUninspectable(t *testing.T) {
	// 判定为 stdin 来源
	verdict := func(argv []string) InlineCodeVerdict {
		return InlineCodeVerdict{
			TreatAsInline: false,
			ProgramSource: InlineSourceStdin,
		}
	}

	analysis := AnalyseInlineCode("python < script.py", "posix", spaceParser, verdict)

	if len(analysis.Uninspectable) != 1 {
		t.Fatalf("应归入 uninspectable：%d", len(analysis.Uninspectable))
	}
	if len(analysis.Findings) != 0 {
		t.Fatal("不该进 findings")
	}
	// **不参与 Carries**
	if analysis.Carries() {
		t.Fatal("uninspectable 不该让 Carries 为真")
	}
}

// **确认携带优先于 uninspectable**（elif 语义）。
func TestAnalyseInlineCodePrecedence(t *testing.T) {
	// 同时「确认携带」且「来源是 stdin」
	verdict := func(argv []string) InlineCodeVerdict {
		return InlineCodeVerdict{
			TreatAsInline: true,
			ProgramSource: InlineSourceStdin,
		}
	}

	analysis := AnalyseInlineCode("python -", "posix", spaceParser, verdict)

	if len(analysis.Findings) != 1 {
		t.Fatalf("应进 findings：%d", len(analysis.Findings))
	}
	// **不该同时出现在 uninspectable**
	if len(analysis.Uninspectable) != 0 {
		t.Fatalf("不该重复归类：%d", len(analysis.Uninspectable))
	}
}

// nil 解析器要报错而不是 panic。
func TestAnalyseInlineCodeNilParser(t *testing.T) {
	analysis := AnalyseInlineCode("ls", "posix", nil, flagVerdict)

	if analysis.Error == "" {
		t.Fatal("应有错误")
	}
	if !analysis.Carries() {
		t.Fatal("应 fail-closed")
	}
}

// nil 判定函数不 panic。
func TestAnalyseInlineCodeNilVerdict(t *testing.T) {
	analysis := AnalyseInlineCode("ls", "posix", spaceParser, nil)

	if analysis.Carries() {
		t.Fatal("不该携带")
	}
}

// 多命令（管道/分号）逐条判定。
func TestAnalyseInlineCodeMultipleCommands(t *testing.T) {
	multiParser := func(command, dialect string) ([][]string, error) {
		return [][]string{
			{"python", "-c", "print(1)"},
			{"ls", "-la"},
			{"node", "-e", "console.log(2)"},
		}, nil
	}

	analysis := AnalyseInlineCode("python -c ... ; ls ; node -e ...", "posix",
		multiParser, flagVerdict)

	if len(analysis.Findings) != 2 {
		t.Fatalf("应有 2 条命中：%d", len(analysis.Findings))
	}
	// 中间那条不命中
	if analysis.Findings[0].Argv[0] != "python" || analysis.Findings[1].Argv[0] != "node" {
		t.Fatalf("顺序不对：%v", analysis.Findings)
	}
}

// ---------- 便捷函数 ----------

func TestCommandCarriesInlineCode(t *testing.T) {
	if !CommandCarriesInlineCode("python -c print", "posix", spaceParser, flagVerdict) {
		t.Fatal("应判为携带")
	}
	if CommandCarriesInlineCode("ls -la", "posix", spaceParser, flagVerdict) {
		t.Fatal("不该判为携带")
	}
	// 解析失败也算
	if !CommandCarriesInlineCode(`echo "unclosed`, "posix", spaceParser, flagVerdict) {
		t.Fatal("解析失败应算携带")
	}
}

func TestInlineCodeBodies(t *testing.T) {
	bodies := InlineCodeBodies("python -c print(1)", "posix", spaceParser, flagVerdict)

	if len(bodies) != 1 {
		t.Fatalf("应有 1 条正文：%v", bodies)
	}
	if bodies[0] != "print(1)" {
		t.Fatalf("正文不对：%q", bodies[0])
	}
}

func TestDescribeInlineCodeAnalysis(t *testing.T) {
	// 无
	desc := DescribeInlineCodeAnalysis(InlineCodeAnalysis{})
	if !strings.Contains(desc, "none") {
		t.Fatalf("应说明无：%q", desc)
	}

	// 错误
	desc = DescribeInlineCodeAnalysis(InlineCodeAnalysis{Error: "bad"})
	if !strings.Contains(desc, "unanalysable") {
		t.Fatalf("应说明无法分析：%q", desc)
	}

	// uninspectable
	desc = DescribeInlineCodeAnalysis(InlineCodeAnalysis{
		Uninspectable: []InlineCodeFinding{{}, {}},
	})
	if !strings.Contains(desc, "2 uninspectable") {
		t.Fatalf("应说明数量：%q", desc)
	}

	// 命中
	desc = DescribeInlineCodeAnalysis(InlineCodeAnalysis{
		Findings: []InlineCodeFinding{
			{Verdict: InlineCodeVerdict{Interpreter: "python"}},
		},
	})
	if !strings.Contains(desc, "python") {
		t.Fatalf("应含解释器：%q", desc)
	}
}

// ---------- 端到端 ----------

// 三种命令的完整判定链路。
func TestInlineCodeEndToEnd(t *testing.T) {
	cases := []struct {
		name         string
		command      string
		wantCarries  bool
		wantFindings int
	}{
		{"纯内联", "python -c print(1)", true, 1},
		{"无内联", "ls -la /tmp", false, 0},
		{"组合", "python -c print(1) && node -e x", true, 1},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			analysis := AnalyseInlineCode(c.command, "posix", spaceParser, flagVerdict)

			if analysis.Carries() != c.wantCarries {
				t.Fatalf("carries 不对：%v", analysis.Carries())
			}
			if len(analysis.Findings) != c.wantFindings {
				t.Fatalf("findings 不对：%d", len(analysis.Findings))
			}
			// 有命中时应能给出理由
			if c.wantCarries && c.wantFindings > 0 {
				if analysis.Reason() == "" {
					t.Fatal("应给出理由")
				}
			}
		})
	}
}

// fail-closed 的完整链路：解析失败必须拦住。
func TestInlineCodeFailClosedEndToEnd(t *testing.T) {
	// 畸形命令
	analysis := AnalyseInlineCode(`python -c 'print(1)`, "posix", spaceParser, flagVerdict)

	// 1. 解析失败
	if analysis.Error == "" {
		t.Fatal("应解析失败")
	}

	// 2. **仍然判定为携带**
	if !analysis.Carries() {
		t.Fatal("应 fail-closed")
	}

	// 3. 不确定
	if !analysis.Uncertain() {
		t.Fatal("应不确定")
	}

	// 4. 理由说明无法判断
	reason := analysis.Reason()
	if !strings.Contains(reason, "无法静态判断") {
		t.Fatalf("应说明：%q", reason)
	}
}
