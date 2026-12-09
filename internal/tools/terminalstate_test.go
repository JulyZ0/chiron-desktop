package tools

import (
	"strings"
	"testing"
)

func TestTerminalStateConstants(t *testing.T) {
	if TerminalDefaultTimeoutSeconds != 120 {
		t.Fatalf("默认超时不对：%d", TerminalDefaultTimeoutSeconds)
	}
	if TerminalPollIntervalSeconds != 0.05 {
		t.Fatalf("轮询间隔不对：%v", TerminalPollIntervalSeconds)
	}
	if TerminalScratchPrefix != "chiron_sh_" {
		t.Fatalf("前缀不对：%q", TerminalScratchPrefix)
	}
	// **两种 -1 用途不同但值相同**
	if TerminalBlockedExitCode != -1 || TerminalTimeoutExitCode != -1 {
		t.Fatalf("退出码不对：%d %d", TerminalBlockedExitCode, TerminalTimeoutExitCode)
	}
}

// ---------- 会话复用 ----------

// **两个条件都要满足**。
func TestShouldReuseTerminalProcess(t *testing.T) {
	// 存在且未退出 → 复用
	if !ShouldReuseTerminalProcess(true, false) {
		t.Fatal("应复用")
	}
	// **存在但已退出 → 不复用**
	if ShouldReuseTerminalProcess(true, true) {
		t.Fatal("已退出不该复用")
	}
	// 不存在
	if ShouldReuseTerminalProcess(false, false) {
		t.Fatal("不存在不该复用")
	}
	if ShouldReuseTerminalProcess(false, true) {
		t.Fatal("不存在不该复用")
	}
}

// **只挑已退出的**。
func TestPruneTerminalProcesses(t *testing.T) {
	entries := []TerminalProcessEntry{
		{Key: "a", Exited: false},
		{Key: "b", Exited: true},
		{Key: "c", Exited: false},
		{Key: "d", Exited: true},
	}

	dead := PruneTerminalProcesses(entries)

	if len(dead) != 2 {
		t.Fatalf("应挑出 2 个：%v", dead)
	}
	if dead[0] != "b" || dead[1] != "d" {
		t.Fatalf("挑错了：%v", dead)
	}

	// 空输入
	if got := PruneTerminalProcesses(nil); len(got) != 0 {
		t.Fatalf("应是空：%v", got)
	}
}

// **层级未知时退回旧判据**。
func TestNeedsTerminalWorkspaceScratch(t *testing.T) {
	// 层级已知，rank 达标
	if !NeedsTerminalWorkspaceScratch(true, 5, 3, false) {
		t.Fatal("rank 达标应需要")
	}
	// 层级已知，rank 不足
	if NeedsTerminalWorkspaceScratch(true, 1, 3, true) {
		t.Fatal("rank 不足不该需要")
	}
	// 恰好相等 → 需要
	if !NeedsTerminalWorkspaceScratch(true, 3, 3, false) {
		t.Fatal("恰好应需要")
	}

	// **层级未知 → 退回「有会话吗」**
	if !NeedsTerminalWorkspaceScratch(false, 0, 0, true) {
		t.Fatal("有会话应需要")
	}
	if NeedsTerminalWorkspaceScratch(false, 0, 0, false) {
		t.Fatal("无会话不该需要")
	}
}

// ---------- 结局分类 ----------

// **五种结局**。
func TestClassifyTerminalOutcome(t *testing.T) {
	// 1. **被拒**
	result := ClassifyTerminalOutcome(TerminalOutcomeInput{
		BlockedReason: "escape pattern blocked",
	})
	if result.Outcome != TerminalOutcomeBlocked {
		t.Fatalf("应是被拒：%q", result.Outcome)
	}
	if result.ExitCode != TerminalBlockedExitCode {
		t.Fatalf("退出码不对：%d", result.ExitCode)
	}
	// **被拒时会话仍然活着**
	if !result.Persistent {
		t.Fatal("被拒时不该丢会话")
	}
	if result.Reset {
		t.Fatal("被拒时不该 reset")
	}
	if !strings.Contains(result.Output, "[blocked:") {
		t.Fatalf("应含标记：%q", result.Output)
	}

	// 2. **写管道失败**
	result = ClassifyTerminalOutcome(TerminalOutcomeInput{WriteFailed: true})
	if result.Outcome != TerminalOutcomeShellExited {
		t.Fatalf("应是 shell 退出：%q", result.Outcome)
	}
	if result.Persistent {
		t.Fatal("不该 persistent")
	}
	if !result.Reset {
		t.Fatal("应 reset")
	}
	if !strings.Contains(result.Output, "shell exited — reset") {
		t.Fatalf("消息不对：%q", result.Output)
	}

	// 3. **shell 退出**
	result = ClassifyTerminalOutcome(TerminalOutcomeInput{
		Exited: true, ExitCode: 137,
	})
	if result.ExitCode != 137 {
		t.Fatalf("退出码不对：%d", result.ExitCode)
	}
	if !strings.Contains(result.Output, "code 137") {
		t.Fatalf("应含退出码：%q", result.Output)
	}
	if result.Persistent || !result.Reset {
		t.Fatal("应 reset 且不 persistent")
	}

	// 4. **超时**
	result = ClassifyTerminalOutcome(TerminalOutcomeInput{
		TimedOut: true, TimeoutSeconds: 120,
	})
	if result.Outcome != TerminalOutcomeTimedOut {
		t.Fatalf("应是超时：%q", result.Outcome)
	}
	if !strings.Contains(result.Output, "timed out after 120s") {
		t.Fatalf("消息不对：%q", result.Output)
	}
	if result.Persistent || !result.Reset {
		t.Fatal("超时应 reset")
	}

	// 5. **成功**
	result = ClassifyTerminalOutcome(TerminalOutcomeInput{
		Output: "ok", ExitCode: 0,
	})
	if result.Outcome != TerminalOutcomeOK {
		t.Fatalf("应是成功：%q", result.Outcome)
	}
	if !result.Persistent {
		t.Fatal("成功时应 persistent")
	}
	if result.Reset {
		t.Fatal("成功时不该 reset")
	}
}

// **超时要带上部分输出**。
func TestClassifyTerminalOutcomePartialOutput(t *testing.T) {
	result := ClassifyTerminalOutcome(TerminalOutcomeInput{
		TimedOut:       true,
		TimeoutSeconds: 30,
		Output:         "partial line 1\npartial line 2",
	})

	// **部分输出要在**
	if !strings.Contains(result.Output, "partial line 1") {
		t.Fatalf("应保留部分输出：%q", result.Output)
	}
	// **且与超时标记分开**
	if !strings.Contains(result.Output, "\n[timed out after 30s") {
		t.Fatalf("标记应另起一行：%q", result.Output)
	}
}

// **空部分输出不该留空行**。
func TestClassifyTerminalOutcomeNoPartial(t *testing.T) {
	result := ClassifyTerminalOutcome(TerminalOutcomeInput{
		TimedOut: true, TimeoutSeconds: 10,
	})

	// **开头不该是换行**
	if strings.HasPrefix(result.Output, "\n") {
		t.Fatalf("不该有前导换行：%q", result.Output)
	}
}

// **判定顺序：被拒 > 写失败 > 退出 > 超时 > 成功**。
func TestClassifyTerminalOutcomeOrder(t *testing.T) {
	// 多种条件同时成立时按顺序取第一个
	result := ClassifyTerminalOutcome(TerminalOutcomeInput{
		BlockedReason: "nope",
		WriteFailed:   true,
		Exited:        true,
		TimedOut:      true,
	})
	if result.Outcome != TerminalOutcomeBlocked {
		t.Fatalf("应优先被拒：%q", result.Outcome)
	}

	result = ClassifyTerminalOutcome(TerminalOutcomeInput{
		WriteFailed: true, Exited: true, TimedOut: true,
	})
	if result.Outcome != TerminalOutcomeShellExited {
		t.Fatalf("应优先写失败：%q", result.Outcome)
	}
}

// **AsDict 只写存在的键**。
func TestTerminalResultAsDict(t *testing.T) {
	// 成功：不该有 reset
	result := TerminalResult{Output: "ok", ExitCode: 0, Persistent: true}
	dict := result.AsDict()
	if _, exists := dict["reset"]; exists {
		t.Fatal("成功时不该有 reset 键")
	}
	if len(dict) != 3 {
		t.Fatalf("应有 3 个键：%d", len(dict))
	}

	// reset 时才有
	result = TerminalResult{Output: "x", ExitCode: -1, Reset: true}
	dict = result.AsDict()
	if dict["reset"] != true {
		t.Fatalf("应有 reset：%v", dict["reset"])
	}
	if len(dict) != 4 {
		t.Fatalf("应有 4 个键：%d", len(dict))
	}
}

// ---------- 超时判定 ----------

// **完成标志优先于超时**。
func TestShouldTimeOutTerminal(t *testing.T) {
	// 未完成、未退出、未超时 → 继续
	if ShouldTimeOutTerminal(false, false, 1.0, 120.0) {
		t.Fatal("不该超时")
	}

	// **恰好到点 → 超时**
	if !ShouldTimeOutTerminal(false, false, 120.0, 120.0) {
		t.Fatal("应超时")
	}

	// 超过 → 超时
	if !ShouldTimeOutTerminal(false, false, 121.0, 120.0) {
		t.Fatal("应超时")
	}

	// **有完成标志 → 不超时（即使已过点）**
	if ShouldTimeOutTerminal(true, false, 121.0, 120.0) {
		t.Fatal("完成不该超时")
	}
	// **shell 退出 → 不超时**
	if ShouldTimeOutTerminal(false, true, 121.0, 120.0) {
		t.Fatal("shell 退出不该判超时")
	}
}

// **累加而不是读时钟**。
//
// 注意：用容差比较而不是精确相等。`0.05` 累加十次得到的是
// `0.49999999999999994` —— 这是 IEEE 754 的精度限制，
// **源实现里同样存在**（Python 的 `elapsed += 0.05` 也得同一个值）。
//
// 这个误差不是缺陷：超时判定是 `elapsed >= timeout`，
// 而差一个最小浮点单位在毫秒级的超时里完全不可观察。
func TestNextTerminalElapsed(t *testing.T) {
	elapsed := 0.0
	for index := 0; index < 10; index++ {
		elapsed = NextTerminalElapsed(elapsed)
	}

	// **10 次 ≈ 0.5 秒**
	if diff := elapsed - 0.5; diff > 1e-9 || diff < -1e-9 {
		t.Fatalf("应约为 0.5：%v", elapsed)
	}

	// **20 次略大于 1.0**
	for index := 0; index < 10; index++ {
		elapsed = NextTerminalElapsed(elapsed)
	}
	if elapsed < 1.0 {
		t.Fatalf("二十次应不小于 1.0：%v", elapsed)
	}
}

// ---------- 临时文件 ----------

// **三个文件分工**。
func TestBuildTerminalScratchPaths(t *testing.T) {
	paths := BuildTerminalScratchPaths("/tmp/scratch", false)

	if paths.Out != "/tmp/scratch/out.txt" {
		t.Fatalf("out 不对：%q", paths.Out)
	}
	if paths.Code != "/tmp/scratch/code.txt" {
		t.Fatalf("code 不对：%q", paths.Code)
	}
	if paths.Done != "/tmp/scratch/done.txt" {
		t.Fatalf("done 不对：%q", paths.Done)
	}

	// **Windows 用反斜杠**
	windows := BuildTerminalScratchPaths(`C:\temp`, true)
	if !strings.Contains(windows.Out, `\`) {
		t.Fatalf("应用反斜杠：%q", windows.Out)
	}
	if !strings.HasSuffix(windows.Done, "done.txt") {
		t.Fatalf("结尾不对：%q", windows.Done)
	}
}

// **两个平台语法不同**。
func TestBuildTerminalShellLines(t *testing.T) {
	paths := TerminalScratchPaths{
		Out: "/t/out.txt", Code: "/t/code.txt", Done: "/t/done.txt",
	}

	// POSIX
	posix := BuildTerminalShellLines("echo hi", paths, false)
	if len(posix) != 3 {
		t.Fatalf("应 3 行：%v", posix)
	}
	// **重定向 2>&1**
	if !strings.Contains(posix[0], "2>&1") {
		t.Fatalf("应合并 stderr：%q", posix[0])
	}
	// **`echo $?`**
	if !strings.Contains(posix[1], "echo $?") {
		t.Fatalf("退出码行不对：%q", posix[1])
	}
	// **`touch`**
	if !strings.Contains(posix[2], "touch") {
		t.Fatalf("完成标志行不对：%q", posix[2])
	}

	// Windows
	windows := BuildTerminalShellLines("echo hi", paths, true)
	// **`echo %errorlevel%`**
	if !strings.Contains(windows[1], "echo %errorlevel%") {
		t.Fatalf("退出码行不对：%q", windows[1])
	}
	// **`type nul >`**
	if !strings.Contains(windows[2], "type nul >") {
		t.Fatalf("完成标志行不对：%q", windows[2])
	}
}

// **命令被引号包在重定向里**。
func TestBuildTerminalShellLinesQuoting(t *testing.T) {
	paths := TerminalScratchPaths{Out: "/t/out.txt", Code: "/t/c.txt", Done: "/t/d.txt"}

	lines := BuildTerminalShellLines(`grep "a b" file.txt`, paths, false)

	// **用户命令原样，只有重定向目标加引号**
	if !strings.HasPrefix(lines[0], `grep "a b" file.txt > "`) {
		t.Fatalf("命令应原样：%q", lines[0])
	}
}

// **Windows 的 `cd /d` 不能省**。
func TestBuildTerminalCDLine(t *testing.T) {
	// Windows
	windows := BuildTerminalCDLine(`D:\work`, true)
	if !strings.HasPrefix(windows, "cd /d ") {
		t.Fatalf("应有 /d：%q", windows)
	}
	if !strings.HasSuffix(windows, "\n") {
		t.Fatalf("应以换行结尾：%q", windows)
	}

	// POSIX
	posix := BuildTerminalCDLine("/work", false)
	if !strings.HasPrefix(posix, `cd "/work"`) {
		t.Fatalf("路径不对：%q", posix)
	}
	if strings.Contains(posix, "/d") {
		t.Fatalf("POSIX 不该有 /d：%q", posix)
	}
}

// ---------- 门控 ----------

// **空白也算空**。
func TestShouldRunPersistentShell(t *testing.T) {
	ok, _ := ShouldRunPersistentShell("ls -la")
	if !ok {
		t.Fatal("应通过")
	}

	for _, blank := range []string{"", "   ", "\n\t"} {
		ok, reason := ShouldRunPersistentShell(blank)
		if ok {
			t.Errorf("%q 不该通过", blank)
		}
		if !strings.Contains(reason, "command is required") {
			t.Errorf("%q 消息不对：%q", blank, reason)
		}
	}
}

// ---------- 描述 ----------

func TestDescribeTerminalResult(t *testing.T) {
	// persistent
	desc := DescribeTerminalResult(TerminalResult{
		Outcome: TerminalOutcomeOK, ExitCode: 0, Persistent: true, Output: "ok",
	})
	if !strings.Contains(desc, "persistent") {
		t.Fatalf("应说 persistent：%q", desc)
	}
	if !strings.Contains(desc, "exit=0") {
		t.Fatalf("应含退出码：%q", desc)
	}

	// reset
	desc = DescribeTerminalResult(TerminalResult{
		Outcome: TerminalOutcomeTimedOut, ExitCode: -1, Reset: true,
	})
	if !strings.Contains(desc, "reset") {
		t.Fatalf("应说 reset：%q", desc)
	}
}

func TestDescribeTerminalPrune(t *testing.T) {
	if got := DescribeTerminalPrune(nil); !strings.Contains(got, "nothing") {
		t.Fatalf("应说无事：%q", got)
	}

	desc := DescribeTerminalPrune([]string{"a", "b"})
	if !strings.Contains(desc, "2 process") {
		t.Fatalf("应含数量：%q", desc)
	}
	if !strings.Contains(desc, "a, b") {
		t.Fatalf("应列出键名：%q", desc)
	}
}

// ---------- 端到端 ----------

// 一次持久命令的完整判定链。
func TestTerminalStateEndToEnd(t *testing.T) {
	// 1. 门控
	if ok, _ := ShouldRunPersistentShell("npm test"); !ok {
		t.Fatal("应通过")
	}

	// 2. **复用判定**
	if !ShouldReuseTerminalProcess(true, false) {
		t.Fatal("应复用已有进程")
	}

	// 3. 构造行
	paths := BuildTerminalScratchPaths("/tmp/s", false)
	lines := BuildTerminalShellLines("npm test", paths, false)
	if len(lines) != 3 {
		t.Fatalf("应 3 行：%v", lines)
	}

	// 4. **超时循环**
	elapsed := 0.0
	timeout := 0.25
	iterations := 0
	for !ShouldTimeOutTerminal(false, false, elapsed, timeout) {
		elapsed = NextTerminalElapsed(elapsed)
		iterations++
		if iterations > 1000 {
			t.Fatal("不该死循环")
		}
	}
	// **0.05 × 5 = 0.25**
	if iterations != 5 {
		t.Fatalf("应 5 次：%d", iterations)
	}

	// 5. 结局
	result := ClassifyTerminalOutcome(TerminalOutcomeInput{
		TimedOut: true, TimeoutSeconds: 0, Output: "partial",
	})
	if result.Outcome != TerminalOutcomeTimedOut {
		t.Fatalf("应是超时：%q", result.Outcome)
	}
	if !result.Reset {
		t.Fatal("应 reset")
	}
}

// 命令被拒时不丢会话的完整链。
func TestTerminalBlockedEndToEnd(t *testing.T) {
	result := ClassifyTerminalOutcome(TerminalOutcomeInput{
		BlockedReason: "escape pattern blocked: \\brm\\s+-rf\\s+/",
	})

	// 1. **会话仍在**
	if !result.Persistent {
		t.Fatal("被拒不该丢会话")
	}
	if result.Reset {
		t.Fatal("被拒不该 reset")
	}

	// 2. 消息含原因
	if !strings.Contains(result.Output, "escape pattern blocked") {
		t.Fatalf("应含原因：%q", result.Output)
	}

	// 3. **载荷里没有 reset 键**
	dict := result.AsDict()
	if _, exists := dict["reset"]; exists {
		t.Fatal("不该有 reset 键")
	}
}

// 僵尸进程回收的完整链。
func TestTerminalPruneEndToEnd(t *testing.T) {
	entries := []TerminalProcessEntry{
		{Key: "session-1", Exited: true},
		{Key: "session-2", Exited: false},
		{Key: "session-3", Exited: true},
	}

	dead := PruneTerminalProcesses(entries)

	if len(dead) != 2 {
		t.Fatalf("应回收 2 个：%v", dead)
	}

	// **剩下的能继续用**
	remaining := []string{}
	for _, entry := range entries {
		alive := true
		for _, key := range dead {
			if entry.Key == key {
				alive = false
			}
		}
		if alive {
			remaining = append(remaining, entry.Key)
		}
	}
	if len(remaining) != 1 || remaining[0] != "session-2" {
		t.Fatalf("剩余不对：%v", remaining)
	}

	// 描述
	desc := DescribeTerminalPrune(dead)
	if !strings.Contains(desc, "2 process") {
		t.Fatalf("描述不对：%q", desc)
	}
}
