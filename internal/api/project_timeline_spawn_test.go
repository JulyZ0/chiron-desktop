package api

import (
	"context"
	"fmt"
	"runtime"
	"strings"
	"testing"

	"github.com/JulyZ0/chiron-desktop/internal/execwin"
)

// fakeGitRun 把 gitRun 换成计数假实现，返回「每次调用的完整参数行」。
//
// 子进程计数器就是这里：每个元素代表一次真实 git spawn —— 桌面壳是 GUI
// 子系统进程，非 0 就意味着用户屏幕上闪一次终端窗口。
func fakeGitRun(t *testing.T, answer func(args []string) (string, error)) *[]string {
	t.Helper()
	orig := gitRun
	t.Cleanup(func() { gitRun = orig })
	calls := make([]string, 0, 8)
	gitRun = func(_ context.Context, _ string, args ...string) (string, error) {
		calls = append(calls, strings.Join(args, " "))
		return answer(args)
	}
	return &calls
}

// gitLogOutput 造 n 行 `git log --format=%H%x00%h%x00%an%x00%aI%x00%s` 的输出。
func gitLogOutput(n int) string {
	var b strings.Builder
	for i := 0; i < n; i++ {
		fmt.Fprintf(&b, "%040x\x00p%07d\x00Ann\x002020-01-01T00:00:00Z\x00subject %d\n", i, i, i)
	}
	return b.String()
}

// hasArg 判断参数行里有某段子串。
func hasArg(line, want string) bool { return strings.Contains(line, want) }

// TestGitCmdHidesConsoleWindow 断言「构造 spawn 参数」这一步就把窗口藏掉：
//
//   - Windows：SysProcAttr.HideWindow=true 且带 CREATE_NO_WINDOW；
//   - 任何平台：不带 CREATE_NEW_CONSOLE，命令行里也没有 cmd /c、start、wt.exe
//     这类会自己开控制台的包装。
func TestGitCmdHidesConsoleWindow(t *testing.T) {
	args := append(staticGitFlags(), "log", "-n1", "--format="+gitLogFormat)
	cmd := gitCmd(context.Background(), t.TempDir(), gitEnv(), args...)

	if !execwin.Hidden(cmd) {
		t.Fatal("git 子进程没有隐藏窗口标志：桌面壳不是控制台进程，会弹窗")
	}
	if runtime.GOOS == "windows" {
		if cmd.SysProcAttr == nil {
			t.Fatal("SysProcAttr 为空")
		}
		if !cmd.SysProcAttr.HideWindow {
			t.Fatal("SysProcAttr.HideWindow 应当为 true")
		}
		const (
			createNoWindow   = 0x08000000
			createNewConsole = 0x00000010
		)
		if cmd.SysProcAttr.CreationFlags&createNoWindow == 0 {
			t.Fatalf("CreationFlags 缺少 CREATE_NO_WINDOW：%#x", cmd.SysProcAttr.CreationFlags)
		}
		if cmd.SysProcAttr.CreationFlags&createNewConsole != 0 {
			t.Fatalf("不该带 CREATE_NEW_CONSOLE：%#x", cmd.SysProcAttr.CreationFlags)
		}
	}
	// stdout/stderr 由调用方用 cappedBuffer 收走，绝不继承控制台。
	if cmd.Stdout != nil || cmd.Stderr != nil {
		t.Fatalf("gitCmd 不该预置 Stdout/Stderr：%v / %v", cmd.Stdout, cmd.Stderr)
	}
	// 命令行本身不能是可见控制台包装。
	joined := strings.Join(cmd.Args, " ")
	for _, banned := range []string{"cmd /c", "cmd.exe", "powershell", "wt.exe", "start ", "conhost"} {
		if hasArg(joined, banned) {
			t.Fatalf("git 命令行里出现可见控制台包装 %q：%s", banned, joined)
		}
	}
}

// TestCollectProjectCommitsUsesOneGitCall 是「批量 -> 一次命令」的核心断言：
// 时间线只跑一次 git，且那次就是 `git log`。
func TestCollectProjectCommitsUsesOneGitCall(t *testing.T) {
	calls := fakeGitRun(t, func(args []string) (string, error) {
		if !hasArg(strings.Join(args, " "), "log") {
			t.Fatalf("时间线不该跑 git log 以外的命令：%v", args)
		}
		return gitLogOutput(100), nil
	})

	log, err := collectProjectCommits(context.Background(), t.TempDir(), maxTimelineCommits)
	if err != nil {
		t.Fatalf("collectProjectCommits: %v", err)
	}
	if len(*calls) != 1 {
		t.Fatalf("时间线应当只 spawn 一次 git，实际 %d 次：%v", len(*calls), *calls)
	}
	if !log.Repo {
		t.Fatal("Repo 应当为 true")
	}
	if log.GitMissing {
		t.Fatal("GitMissing 不该为 true")
	}
	if len(log.Commits) != 100 {
		t.Fatalf("提交数不对：%d", len(log.Commits))
	}
	if log.Commits[0].Short != "p0000000" || log.Commits[0].Author != "Ann" {
		t.Fatalf("提交解析不对：%+v", log.Commits[0])
	}
	if got := (*calls)[0]; !hasArg(got, "-n100") {
		t.Fatalf("没有把 limit 带进 git log：%s", got)
	}
}

// TestTimelineSpawnCountIgnoresEntryCount 断言 spawn 次数与条目数无关：
// 1 条提交和 100 条提交都只跑一次 git（旧实现是固定 5～6 次）。
func TestTimelineSpawnCountIgnoresEntryCount(t *testing.T) {
	for _, n := range []int{0, 1, 100} {
		calls := fakeGitRun(t, func([]string) (string, error) { return gitLogOutput(n), nil })
		if _, err := collectProjectCommits(context.Background(), t.TempDir(), maxTimelineCommits); err != nil {
			t.Fatalf("collectProjectCommits(%d): %v", n, err)
		}
		if len(*calls) != 1 {
			t.Fatalf("%d 条提交时 spawn 了 %d 次 git，应当恒为 1", n, len(*calls))
		}
	}
}

// TestTimelineCollectorIsCheaperThanHistoryCollector 守住「时间线不退回重路径」：
// 同一个仓库状态下，时间线 1 次 git，history/changes 用的 collectProjectLog 至少 5 次。
func TestTimelineCollectorIsCheaperThanHistoryCollector(t *testing.T) {
	answer := func(args []string) (string, error) {
		line := strings.Join(args, " ")
		switch {
		case hasArg(line, "config --local --list"):
			return "", nil
		case hasArg(line, "is-inside-work-tree"):
			return "true\n", nil
		case hasArg(line, "abbrev-ref --symbolic-full-name"):
			return "origin/main\n", nil
		case hasArg(line, "abbrev-ref HEAD"):
			return "main\n", nil
		case hasArg(line, "rev-list"):
			return "0\t0\n", nil
		default:
			return gitLogOutput(3), nil
		}
	}

	timelineCalls := fakeGitRun(t, answer)
	timelineLog, err := collectProjectCommits(context.Background(), t.TempDir(), maxTimelineCommits)
	if err != nil || len(timelineLog.Commits) != 3 {
		t.Fatalf("时间线结果不对：%v / %d", err, len(timelineLog.Commits))
	}
	timelineCount := len(*timelineCalls)

	historyCalls := fakeGitRun(t, answer)
	historyLog, err := collectProjectLog(context.Background(), t.TempDir(), maxTimelineCommits)
	if err != nil || len(historyLog.Commits) != 3 {
		t.Fatalf("collectProjectLog 结果不对：%v / %d", err, len(historyLog.Commits))
	}
	historyCount := len(*historyCalls)

	if timelineCount != 1 {
		t.Fatalf("时间线应当只 spawn 1 次，实际 %d：%v", timelineCount, *timelineCalls)
	}
	if historyCount < 5 {
		t.Fatalf("collectProjectLog 预期仍是多趟 git（用于对照），实际 %d", historyCount)
	}
	t.Logf("时间线 %d 次 git spawn，history 路径 %d 次（%d 次 → 1 次）",
		timelineCount, historyCount, historyCount)
}

// TestCollectProjectCommitsNotARepo 断言「不是仓库」时 repo=false，且不算错误。
func TestCollectProjectCommitsNotARepo(t *testing.T) {
	fakeGitRun(t, func([]string) (string, error) {
		return "", fmt.Errorf("%w: fatal: not a git repository (or any of the parent directories): .git", errGitFailed)
	})
	log, err := collectProjectCommits(context.Background(), t.TempDir(), maxTimelineCommits)
	if err != nil {
		t.Fatalf("不该把「不是仓库」当失败：%v", err)
	}
	if log.Repo || log.GitMissing {
		t.Fatalf("repo/git_missing 不对：%+v", log)
	}
}

// TestCollectProjectCommitsGitMissing 断言 git 不存在时置 git_missing。
func TestCollectProjectCommitsGitMissing(t *testing.T) {
	fakeGitRun(t, func([]string) (string, error) { return "", errGitMissing })
	log, err := collectProjectCommits(context.Background(), t.TempDir(), maxTimelineCommits)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !log.GitMissing || log.Repo {
		t.Fatalf("git_missing 没置上：%+v", log)
	}
}

// TestCollectProjectCommitsEmptyRepoStaysRepo 守住空仓库的行为：
// `git log` 在空仓库会 fatal，但它确实是仓库，不能报成「不是仓库」。
func TestCollectProjectCommitsEmptyRepoStaysRepo(t *testing.T) {
	fakeGitRun(t, func([]string) (string, error) {
		return "", fmt.Errorf("%w: fatal: your current branch 'main' does not have any commits yet", errGitFailed)
	})
	log, err := collectProjectCommits(context.Background(), t.TempDir(), maxTimelineCommits)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !log.Repo {
		t.Fatal("空仓库仍然是仓库，repo 应当为 true")
	}
	if len(log.Commits) != 0 {
		t.Fatalf("空仓库不该有提交：%d", len(log.Commits))
	}
}
