package isolation

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestLauncherConstants(t *testing.T) {
	// 与 _low_il_launcher.py:7 一致
	if ExitUsage != 2 {
		t.Fatalf("ExitUsage 应为 2，实际 %d", ExitUsage)
	}
	if ExitNotFound != 127 {
		t.Fatalf("ExitNotFound 应为 127，实际 %d", ExitNotFound)
	}
	if ExitCannotExecute != 126 {
		t.Fatalf("ExitCannotExecute 应为 126，实际 %d", ExitCannotExecute)
	}
	if LauncherSeparator != "--" {
		t.Fatalf("分隔符应为 --，实际 %q", LauncherSeparator)
	}
}

func TestSplitLauncherArgv(t *testing.T) {
	cases := []struct {
		name    string
		argv    []string
		wantOwn int
		wantCmd int
	}{
		{"有分隔符", []string{"--level=low_il", "--", "cmd", "/c", "echo"}, 1, 3},
		{"无分隔符", []string{"--level=low_il"}, 1, 0},
		{"分隔符在开头", []string{"--", "cmd"}, 0, 1},
		{"分隔符在末尾", []string{"--level=x", "--"}, 1, 0},
		{"空参数", []string{}, 0, 0},
		{"只有分隔符", []string{"--"}, 0, 0},
	}
	for _, c := range cases {
		own, cmd := SplitLauncherArgv(c.argv)
		if len(own) != c.wantOwn || len(cmd) != c.wantCmd {
			t.Errorf("%s: own=%d cmd=%d，期望 %d/%d", c.name, len(own), len(cmd), c.wantOwn, c.wantCmd)
		}
	}
}

// 命令本身带 `-` 开头的参数时，没有分隔符就无法区分。
func TestSplitLauncherArgvSeparatesFlags(t *testing.T) {
	own, cmd := SplitLauncherArgv([]string{"--level=low_il", "--", "python", "-c", "print(1)"})
	if len(own) != 1 || own[0] != "--level=low_il" {
		t.Fatalf("启动器参数不对：%v", own)
	}
	if len(cmd) != 3 || cmd[1] != "-c" {
		t.Fatalf("命令参数不对：%v", cmd)
	}
}

func TestParseLevelArg(t *testing.T) {
	cases := []struct {
		own  []string
		want string
	}{
		{[]string{"--level=low_il"}, "low_il"},
		{[]string{"--level=none", "--verbose"}, "none"},
		{[]string{"--verbose"}, ""},
		{[]string{}, ""},
		// 只认等号形式：`--level low_il` 会让 `-- cmd` 的解析产生歧义
		{[]string{"--level", "low_il"}, ""},
	}
	for _, c := range cases {
		if got := ParseLevelArg(c.own); got != c.want {
			t.Errorf("ParseLevelArg(%v) = %q，期望 %q", c.own, got, c.want)
		}
	}
}

func TestPlanLauncher(t *testing.T) {
	// 正常
	plan, code, err := PlanLauncher([]string{"--level=low_il", "--", "cmd", "/c", "echo"})
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if code != 0 {
		t.Fatalf("退出码应为 0，实际 %d", code)
	}
	if plan.Level != string(LevelLowIL) {
		t.Fatalf("层级不对：%q", plan.Level)
	}
	if len(plan.Command) != 3 {
		t.Fatalf("命令不对：%v", plan.Command)
	}

	// 缺少命令
	_, code, err = PlanLauncher([]string{"--level=low_il"})
	if err == nil {
		t.Fatal("缺少命令应报错")
	}
	if code != ExitUsage {
		t.Fatalf("退出码应为 %d，实际 %d", ExitUsage, code)
	}
	if !strings.Contains(err.Error(), "缺少") {
		t.Fatalf("错误应说明原因：%v", err)
	}

	// 非法层级
	_, code, err = PlanLauncher([]string{"--level=bogus", "--", "cmd"})
	if err == nil {
		t.Fatal("非法层级应报错")
	}
	if code != ExitUsage {
		t.Fatalf("退出码应为 %d，实际 %d", ExitUsage, code)
	}
}

// 未指定层级时用默认值。
func TestPlanLauncherDefaultLevel(t *testing.T) {
	plan, _, err := PlanLauncher([]string{"--", "cmd"})
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if plan.Level == "" {
		t.Fatal("应填入默认层级")
	}
}

func TestLaunchPlanExitCode(t *testing.T) {
	if got := LaunchPlanExitCode(nil); got != 0 {
		t.Fatalf("nil 应为 0，实际 %d", got)
	}

	// 找不到 → 127
	notFound := &PathError{Op: "find", Path: "nope"}
	if got := LaunchPlanExitCode(notFound); got != ExitNotFound {
		t.Fatalf("找不到应为 %d，实际 %d", ExitNotFound, got)
	}

	// 执行失败 → 126
	cannot := &PathError{Op: "execute", Err: errText("boom")}
	if got := LaunchPlanExitCode(cannot); got != ExitCannotExecute {
		t.Fatalf("执行失败应为 %d，实际 %d", ExitCannotExecute, got)
	}
}

func TestPathErrorMessage(t *testing.T) {
	find := &PathError{Op: "find", Path: "/usr/bin/nope"}
	if !strings.Contains(find.Error(), "无法找到") {
		t.Fatalf("应说明找不到：%v", find)
	}
	if !strings.Contains(find.Error(), "/usr/bin/nope") {
		t.Fatalf("应指明路径：%v", find)
	}

	execute := &PathError{Op: "execute", Err: errText("permission denied")}
	if !strings.Contains(execute.Error(), "执行失败") {
		t.Fatalf("应说明执行失败：%v", execute)
	}
}

// ---------- CLI 输出 ----------

func sampleReport() StatusReport {
	return StatusReport{
		Requested: "low_il",
		Effective: "low_il",
		Degraded:  false,
		Reasons:   nil,
		Capabilities: CapabilityReport{
			IsWindows: true,
		},
	}
}

func TestStatusJSON(t *testing.T) {
	text, err := StatusJSON(sampleReport())
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	// 应带缩进（给人看的）
	if !strings.Contains(text, "\n  ") {
		t.Fatalf("应有缩进：%q", text)
	}
	// 应是合法 JSON
	var parsed map[string]any
	if err := json.Unmarshal([]byte(text), &parsed); err != nil {
		t.Fatalf("不是合法 JSON：%v", err)
	}
	if parsed["requested"] != "low_il" {
		t.Fatalf("字段不对：%v", parsed)
	}
}

func TestStatusSummary(t *testing.T) {
	report := sampleReport()
	summary := StatusSummary(report)

	if !strings.Contains(summary, "请求档位: low_il") {
		t.Fatalf("应含请求档位：%q", summary)
	}
	if !strings.Contains(summary, "实际生效: low_il") {
		t.Fatalf("应含实际生效：%q", summary)
	}

	// 降级时显示原因
	report.Degraded = true
	report.Reasons = []string{"特权不可用", "桌面创建失败"}
	summary = StatusSummary(report)
	if !strings.Contains(summary, "已降级") {
		t.Fatalf("应含降级标记：%q", summary)
	}
	if !strings.Contains(summary, "特权不可用") {
		t.Fatalf("应含降级原因：%q", summary)
	}
}

// 非 Windows 要单独说明，否则用户会奇怪为什么档位都不可用。
func TestStatusSummaryNonWindows(t *testing.T) {
	report := sampleReport()
	report.Capabilities.IsWindows = false
	summary := StatusSummary(report)
	if !strings.Contains(summary, "POSIX") {
		t.Fatalf("应说明非 Windows 路径：%q", summary)
	}
}

func TestRevokeJSON(t *testing.T) {
	text, err := RevokeJSON(map[string]any{
		"profiles_deleted": 2,
		"grants_revoked":   5,
	})
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if !strings.Contains(text, "\n  ") {
		t.Fatalf("应有缩进：%q", text)
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(text), &parsed); err != nil {
		t.Fatalf("不是合法 JSON：%v", err)
	}
	if parsed["profiles_deleted"] != float64(2) {
		t.Fatalf("字段不对：%v", parsed)
	}
}

func TestRevokeSummary(t *testing.T) {
	// 说清「撤了什么」与「什么不用撤」
	if !strings.Contains(RevokeSummary, "已撤销") {
		t.Fatalf("应说明结果：%q", RevokeSummary)
	}
	if !strings.Contains(RevokeSummary, "进程级") {
		t.Fatalf("应说明哪些是进程级的：%q", RevokeSummary)
	}
}

// errText 是本文件内用的简单错误类型。
type errText string

func (e errText) Error() string { return string(e) }
