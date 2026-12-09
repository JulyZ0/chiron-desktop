package agent

import (
	"strings"
	"testing"
)

func TestCancellationConstants(t *testing.T) {
	// 与 cancellation.py:14-18 一致
	if DefaultConvergenceSeconds != 2.0 {
		t.Fatalf("默认收敛窗口应为 2.0，实际 %v", DefaultConvergenceSeconds)
	}
	if DefaultPollIntervalSeconds != 0.1 {
		t.Fatalf("默认轮询间隔应为 0.1，实际 %v", DefaultPollIntervalSeconds)
	}
	if MinConvergenceSeconds != 0.2 {
		t.Fatalf("下限应为 0.2，实际 %v", MinConvergenceSeconds)
	}
	if MaxConvergenceSeconds != 30.0 {
		t.Fatalf("上限应为 30.0，实际 %v", MaxConvergenceSeconds)
	}
}

// ---------- 环境变量读取 ----------

// **空、非法、非正都退到默认值**：这三个都不是「用户想设成 0」。
func TestEnvFloat(t *testing.T) {
	cases := []struct {
		value any
		want  float64
	}{
		{"", 5.0},    // 空
		{"   ", 5.0}, // 空白
		{"2.5", 2.5}, // 正常
		{"abc", 5.0}, // 非法
		{"0", 5.0},   // 零
		{"-1", 5.0},  // 负数
	}

	for _, c := range cases {
		t.Setenv(ConvergenceEnv, c.value.(string))
		if got := envFloat(ConvergenceEnv, 5.0); got != c.want {
			t.Errorf("%q 应得 %v，实际 %v", c.value, c.want, got)
		}
	}
}

// ---------- 收敛窗口 ----------

func TestConvergenceSeconds(t *testing.T) {
	// 默认
	t.Setenv(ConvergenceEnv, "")
	if got := ConvergenceSeconds(); got != DefaultConvergenceSeconds {
		t.Fatalf("应用默认值，实际 %v", got)
	}

	// 正常值
	t.Setenv(ConvergenceEnv, "5.0")
	if got := ConvergenceSeconds(); got != 5.0 {
		t.Fatalf("应为 5.0，实际 %v", got)
	}
}

// **夹到 [0.2, 30]**：下限保证清理时间，上限避免取消变成卡死。
func TestConvergenceClamped(t *testing.T) {
	t.Setenv(ConvergenceEnv, "0.01")
	if got := ConvergenceSeconds(); got != MinConvergenceSeconds {
		t.Fatalf("应夹到下限 %v，实际 %v", MinConvergenceSeconds, got)
	}

	t.Setenv(ConvergenceEnv, "100")
	if got := ConvergenceSeconds(); got != MaxConvergenceSeconds {
		t.Fatalf("应夹到上限 %v，实际 %v", MaxConvergenceSeconds, got)
	}
}

// ---------- 轮询间隔 ----------

// 上限是收敛窗口的 1/4——整个窗口里至少要能轮询 4 次。
func TestPollIntervalSeconds(t *testing.T) {
	t.Setenv(ConvergenceEnv, "")
	t.Setenv(PollIntervalEnv, "")

	got := PollIntervalSeconds()
	// 默认收敛 2.0，1/4 是 0.5，默认间隔 0.1 小于它 → 用 0.1
	if got != DefaultPollIntervalSeconds {
		t.Fatalf("应为 0.1，实际 %v", got)
	}
}

func TestPollIntervalCeiling(t *testing.T) {
	// 很小的收敛窗口：0.2 秒，1/4 是 0.05
	t.Setenv(ConvergenceEnv, "0.2")
	t.Setenv(PollIntervalEnv, "0.5") // 想设 0.5，但超过 0.05 的上限

	got := PollIntervalSeconds()
	if got > 0.05 {
		t.Fatalf("应被 1/4 上限夹住，实际 %v", got)
	}
	if got < 0.01 {
		t.Fatalf("不该低于 0.01 下限，实际 %v", got)
	}
}

// 下限 0.01：再密就是对 Redis 的滥用。
func TestPollIntervalFloor(t *testing.T) {
	t.Setenv(ConvergenceEnv, "30.0") // 大窗口，1/4 = 7.5
	t.Setenv(PollIntervalEnv, "0.001")

	if got := PollIntervalSeconds(); got != 0.01 {
		t.Fatalf("应夹到下限 0.01，实际 %v", got)
	}
}

// ---------- 终止宽限 ----------

// 收敛窗口减去轮询间隔，留出一轮轮询的余量。
func TestTerminateGraceSeconds(t *testing.T) {
	t.Setenv(ConvergenceEnv, "")
	t.Setenv(PollIntervalEnv, "")

	got := TerminateGraceSeconds()
	// 2.0 - 0.1 = 1.9
	if got < 1.89 || got > 1.91 {
		t.Fatalf("应约 1.9，实际 %v", got)
	}
}

// 下限 0.1：即使收敛窗口很小也要给进程一点退出时间。
func TestTerminateGraceFloor(t *testing.T) {
	t.Setenv(ConvergenceEnv, "0.2") // 最小窗口
	t.Setenv(PollIntervalEnv, "0.05")

	got := TerminateGraceSeconds()
	if got < 0.1 {
		t.Fatalf("不该低于 0.1，实际 %v", got)
	}
}

// ---------- 取消结果 ----------

// **「进程杀掉了就是没做」是错的**：文件可能写了一半，请求可能已发出。
func TestBuildCancelledResultWriteStopped(t *testing.T) {
	result := BuildCancelledResult("write_file", "write", false, true, 1.5)

	if !result.Cancelled {
		t.Fatal("应标记取消")
	}
	if result.Outcome != OutcomeUnknown {
		t.Fatalf("写操作应为 unknown，实际 %q", result.Outcome)
	}
	if !result.ResultUnknown {
		t.Fatal("结果应是未知")
	}
	if !result.Attempted {
		t.Fatal("应标记尝试过")
	}
	if !result.ShouldRecheck() {
		t.Fatal("必须要求重新检查")
	}

	// 消息要明确说「不是成功」
	if !strings.Contains(result.Note, "not a success") {
		t.Fatalf("应明确说不是成功：%q", result.Note)
	}
	if !strings.Contains(result.Note, "re-check") {
		t.Fatalf("应要求重新检查：%q", result.Note)
	}
}

// 写操作 + 没停住：更糟，还在继续改。
func TestBuildCancelledResultWriteNotStopped(t *testing.T) {
	result := BuildCancelledResult("shell_exec", "write", false, false, 5.0)

	if result.Outcome != OutcomeUnknown {
		t.Fatalf("应为 unknown，实际 %q", result.Outcome)
	}
	// 消息要说明「没在窗口内停下来」
	if !strings.Contains(result.Note, "did not stop") {
		t.Fatalf("应说明没停下来：%q", result.Note)
	}
}

// 读操作 + 已停住：已取消，没有副作用。
func TestBuildCancelledResultReadStopped(t *testing.T) {
	result := BuildCancelledResult("read_file", "read", true, true, 0.5)

	if result.Outcome != OutcomeCancelled {
		t.Fatalf("读操作应为 cancelled，实际 %q", result.Outcome)
	}
	if result.ResultUnknown {
		t.Fatal("读操作不该标未知")
	}
	if result.Attempted {
		t.Fatal("读操作不该标尝试过")
	}
	if result.ShouldRecheck() {
		t.Fatal("读操作不该要求重新检查")
	}

	// 消息要说明没有副作用
	if !strings.Contains(result.Note, "no side effect") {
		t.Fatalf("应说明无副作用：%q", result.Note)
	}
}

// 读操作 + 没停住：仍然未知（它可能还在跑）。
func TestBuildCancelledResultReadNotStopped(t *testing.T) {
	result := BuildCancelledResult("read_file", "read", true, false, 5.0)

	if result.Outcome != OutcomeUnknown {
		t.Fatalf("没停住应为 unknown，实际 %q", result.Outcome)
	}
	if !result.ResultUnknown {
		t.Fatal("应标未知")
	}
}

// 四种组合的完整矩阵。
func TestCancelledResultMatrix(t *testing.T) {
	cases := []struct {
		name    string
		isRead  bool
		stopped bool
		want    string
	}{
		{"写+停住", false, true, OutcomeUnknown},
		{"写+没停", false, false, OutcomeUnknown},
		{"读+停住", true, true, OutcomeCancelled},
		{"读+没停", true, false, OutcomeUnknown},
	}

	for _, c := range cases {
		result := BuildCancelledResult("tool", "level", c.isRead, c.stopped, 1.0)
		if result.Outcome != c.want {
			t.Errorf("%s：应为 %q，实际 %q", c.name, c.want, result.Outcome)
		}
	}
}

// ---------- 结果字典 ----------

func TestCancelledResultDict(t *testing.T) {
	result := BuildCancelledResult("write_file", "write", false, true, 1.2346)

	dict := result.Dict()
	if dict["cancelled"] != true {
		t.Fatalf("cancelled 不对：%v", dict)
	}
	if dict["outcome"] != OutcomeUnknown {
		t.Fatalf("outcome 不对：%v", dict)
	}
	if dict["result_unknown"] != true {
		t.Fatalf("result_unknown 不对：%v", dict)
	}
	// 耗时要舍到 3 位（1.2346 → 1.235）
	if dict["elapsed_seconds"] != 1.235 {
		t.Fatalf("耗时舍入不对：%v", dict["elapsed_seconds"])
	}
	// unknown 时才有 attempted
	if dict["attempted"] != true {
		t.Fatalf("应有 attempted：%v", dict)
	}
}

// 读操作的结果不该有 attempted 字段。
func TestCancelledResultDictNoAttempted(t *testing.T) {
	result := BuildCancelledResult("read_file", "read", true, true, 0.5)

	dict := result.Dict()
	if _, ok := dict["attempted"]; ok {
		t.Fatalf("读操作不该有 attempted：%v", dict)
	}
}

// ---------- 舍入 ----------

func TestRoundTo(t *testing.T) {
	// 用不在「恰好一半」上的值：1.2345 这类值的十进制表示与二进制
	// 表示不一致，Python 的 round 与 Go 的乘加取整会给出不同结果
	// （Python 的 round 还用银行家舍入）。这不是实现差异，
	// 是浮点数的正常行为。
	cases := []struct {
		value  float64
		digits int
		want   float64
	}{
		{1.2346, 3, 1.235},
		{1.2344, 3, 1.234},
		{1.0, 3, 1.0},
		{0.0, 3, 0.0},
		{-1.2346, 3, -1.235},
		{123.456, 1, 123.5},
	}

	for _, c := range cases {
		if got := roundTo(c.value, c.digits); got != c.want {
			t.Errorf("roundTo(%v, %d) = %v，期望 %v", c.value, c.digits, got, c.want)
		}
	}
}

func TestDescribeElapsed(t *testing.T) {
	result := BuildCancelledResult("tool", "read", true, true, 1.234)
	if got := result.DescribeElapsed(); got != "1.23s" {
		t.Fatalf("应格式化到 2 位：%q", got)
	}
}
