package subagent

import (
	"strings"
	"testing"
)

func TestConstants(t *testing.T) {
	// 与 line_ledger.py:20-33 一致
	if DefaultLineMaxTokens != 2_000_000 {
		t.Fatalf("默认上限应为 200 万，实际 %d", DefaultLineMaxTokens)
	}
	if CapUnlimited != -1 {
		t.Fatalf("不限制应为 -1，实际 %d", CapUnlimited)
	}
	if ProjectionLookaheadSeconds != 120 {
		t.Fatalf("外推窗口应为 120 秒，实际 %d", ProjectionLookaheadSeconds)
	}
	if ProjectionMinSampleSeconds != 30 {
		t.Fatalf("最小采样应为 30 秒，实际 %d", ProjectionMinSampleSeconds)
	}

	// TTL
	if UsedTTLSeconds != 60 || ReserveTTLSeconds != 3600 || SweepCooldownSeconds != 30 {
		t.Fatalf("TTL 不对：%d %d %d", UsedTTLSeconds, ReserveTTLSeconds, SweepCooldownSeconds)
	}
}

func TestEnvInt(t *testing.T) {
	t.Setenv("TEST_LEDGER_INT", "1234")
	if got := EnvInt("TEST_LEDGER_INT", 0); got != 1234 {
		t.Fatalf("应读到 1234，实际 %d", got)
	}

	// 不存在用默认值
	if got := EnvInt("TEST_LEDGER_MISSING", 99); got != 99 {
		t.Fatalf("应返回默认值，实际 %d", got)
	}

	// 非法值静默退到默认值：配置项写错不该让服务起不来
	t.Setenv("TEST_LEDGER_BAD", "not-a-number")
	if got := EnvInt("TEST_LEDGER_BAD", 42); got != 42 {
		t.Fatalf("非法值应用默认值，实际 %d", got)
	}

	// 空白也当未设置
	t.Setenv("TEST_LEDGER_BLANK", "   ")
	if got := EnvInt("TEST_LEDGER_BLANK", 7); got != 7 {
		t.Fatalf("空白应用默认值，实际 %d", got)
	}
}

func TestModeSelection(t *testing.T) {
	// 合法值
	t.Setenv("SUBAGENT_LINE_PROJECTION", "enforce")
	if got := ProjectionMode(); got != "enforce" {
		t.Fatalf("应为 enforce，实际 %q", got)
	}

	// 大小写与空白
	t.Setenv("SUBAGENT_LINE_PROJECTION", "  OFF  ")
	if got := ProjectionMode(); got != "off" {
		t.Fatalf("应归一化，实际 %q", got)
	}

	// 非法值退到默认
	t.Setenv("SUBAGENT_LINE_PROJECTION", "bogus")
	if got := ProjectionMode(); got != DefaultProjectionMode {
		t.Fatalf("非法值应用默认，实际 %q", got)
	}

	// 未设置
	t.Setenv("SUBAGENT_LINE_PROJECTION", "")
	if got := ProjectionMode(); got != DefaultProjectionMode {
		t.Fatalf("未设置应用默认，实际 %q", got)
	}
}

func TestSessionLineMode(t *testing.T) {
	t.Setenv("SESSION_LINE_GATE", "enforce")
	if got := SessionLineMode(); got != "enforce" {
		t.Fatalf("应为 enforce，实际 %q", got)
	}
	t.Setenv("SESSION_LINE_GATE", "bogus")
	if got := SessionLineMode(); got != DefaultSessionLineMode {
		t.Fatalf("非法值应用默认，实际 %q", got)
	}
}

func TestUsableRoot(t *testing.T) {
	valid := []string{"abc", "a-b_c.d", "ABC123", strings.Repeat("x", 64)}
	for _, root := range valid {
		if !UsableRoot(root) {
			t.Errorf("%q 应可用", root)
		}
	}

	invalid := []string{
		"",
		strings.Repeat("x", 65), // 超长
		"has space",
		"has/slash",
		"has:colon",
		"有中文",
	}
	for _, root := range invalid {
		if UsableRoot(root) {
			t.Errorf("%q 不该可用", root)
		}
	}
}

func TestHolderOf(t *testing.T) {
	// 三段式
	if got := HolderOf("member\t100\tholder-1"); got != "holder-1" {
		t.Fatalf("应取出持有者，实际 %q", got)
	}
	// 两段式：没有持有者
	if got := HolderOf("member\t100"); got != "" {
		t.Fatalf("两段式应返回空，实际 %q", got)
	}
	// 一段
	if got := HolderOf("member"); got != "" {
		t.Fatalf("单段应返回空，实际 %q", got)
	}
	// 空
	if got := HolderOf(""); got != "" {
		t.Fatalf("空串应返回空，实际 %q", got)
	}
}

func TestHandleFor(t *testing.T) {
	// 有合法持有者
	got := HandleFor("member", 100, "holder-1")
	if got != "member\t100\tholder-1" {
		t.Fatalf("三段式不对：%q", got)
	}

	// 持有者非法（含空格）时退到两段式
	got = HandleFor("member", 100, "bad holder")
	if got != "member\t100" {
		t.Fatalf("非法持有者应退到两段式：%q", got)
	}

	// 空持有者
	got = HandleFor("member", 100, "")
	if got != "member\t100" {
		t.Fatalf("空持有者应为两段式：%q", got)
	}
}

// ---------- 投影算法 ----------

func TestProjectedTokensBasics(t *testing.T) {
	// 零消耗
	if got := ProjectedTokens(0, 100, 0); got != 0 {
		t.Fatalf("零消耗应返回 0，实际 %d", got)
	}

	// 负数消耗按 0 处理
	if got := ProjectedTokens(-100, 100, 0); got != 0 {
		t.Fatalf("负消耗应返回 0，实际 %d", got)
	}
}

// 外推公式：spent + spent / sample * 120
func TestProjectedTokensFormula(t *testing.T) {
	// sample=30（最小值），spent=1000
	// projected = 1000 + 1000/30*120 = 1000 + 4000 = 5000
	if got := ProjectedTokens(1000, 30, 0); got != 5000 {
		t.Fatalf("应外推到 5000，实际 %d", got)
	}

	// sample=60，spent=1000
	// projected = 1000 + 1000/60*120 = 1000 + 2000 = 3000
	if got := ProjectedTokens(1000, 60, 0); got != 3000 {
		t.Fatalf("应外推到 3000，实际 %d", got)
	}
}

// 采样窗口太小时按 30 秒算，避免外推值爆炸。
func TestProjectedTokensMinSample(t *testing.T) {
	// 只跑了 1 秒花了 1000 token。如果按 1 秒外推，120 秒就是 120 000。
	// 用 30 秒下限之后是 5000。
	if got := ProjectedTokens(1000, 1, 0); got != 5000 {
		t.Fatalf("应按 30 秒下限外推得 5000，实际 %d", got)
	}

	// 零耗时也按 30 秒
	if got := ProjectedTokens(1000, 0, 0); got != 5000 {
		t.Fatalf("零耗时应按下限外推，实际 %d", got)
	}
}

func TestProjectedTokensCap(t *testing.T) {
	// 不设上限
	unlimited := ProjectedTokens(1_000_000, 30, 0)
	if unlimited <= 1_000_000 {
		t.Fatalf("不设上限时应大于已消耗：%d", unlimited)
	}

	// 上限低于外推值
	capped := ProjectedTokens(1_000_000, 30, 2_000_000)
	if capped != 2_000_000 {
		t.Fatalf("应被上限夹到 200 万，实际 %d", capped)
	}

	// 上限高于已消耗但低于外推值
	capped = ProjectedTokens(1000, 30, 3000)
	if capped != 3000 {
		t.Fatalf("应被夹到 3000，实际 %d", capped)
	}
}

// 上限低于已消耗时不能把结果压到比已消耗还小。
func TestProjectedTokensNeverBelowSpent(t *testing.T) {
	// spent=10000，cap=100（不合理配置）
	got := ProjectedTokens(10000, 30, 100)
	if got < 10000 {
		t.Fatalf("不该低于已消耗量，实际 %d", got)
	}
}

// ---------- LineState ----------

func TestLineStateCharged(t *testing.T) {
	state := LineState{Settled: 100, Reserved: 50}

	if got := state.Charged(10); got != 160 {
		t.Fatalf("应为 160，实际 %d", got)
	}
	// 负的 own 按 0 处理
	if got := state.Charged(-100); got != 150 {
		t.Fatalf("负值应按 0 处理，实际 %d", got)
	}
}

func TestLineStateViolation(t *testing.T) {
	// 没有违规
	state := LineState{Cap: 1000, Settled: 100}
	if got := state.Violation(100); got != "" {
		t.Fatalf("不该违规：%q", got)
	}

	// 达到上限
	if got := state.Violation(900); got != ViolationTokens {
		t.Fatalf("应报 token 超限：%q", got)
	}
	// 超过上限
	if got := state.Violation(2000); got != ViolationTokens {
		t.Fatalf("应报 token 超限：%q", got)
	}

	// cap=0 表示不限制
	unlimited := LineState{Cap: 0, Settled: 999_999}
	if got := unlimited.Violation(999_999); got != "" {
		t.Fatalf("cap=0 不该违规：%q", got)
	}
	// cap=-1 也不限制
	unlimited.Cap = CapUnlimited
	if got := unlimited.Violation(999_999); got != "" {
		t.Fatalf("cap=-1 不该违规：%q", got)
	}
}

// 暂停优先于超限：已暂停的行即使用量没到上限也不该继续。
func TestLineStateViolationPausedFirst(t *testing.T) {
	state := LineState{Cap: 1_000_000, Settled: 0, Paused: true}
	if got := state.Violation(0); got != ViolationPaused {
		t.Fatalf("应报暂停而不是超限：%q", got)
	}
}

func TestLineStateDescribe(t *testing.T) {
	state := LineState{Root: "line-1", Settled: 100, Reserved: 50, Cap: 1000}
	text := state.Describe()

	for _, want := range []string{"root=line-1", "settled=100", "reserved=50", "cap=1000", "paused=0"} {
		if !strings.Contains(text, want) {
			t.Errorf("描述应含 %q：%q", want, text)
		}
	}

	// cap=0 显示 unlimited：运维看到 cap=0 会以为是 bug
	unlimited := LineState{Root: "x", Cap: 0}
	if !strings.Contains(unlimited.Describe(), "unlimited") {
		t.Fatalf("应显示 unlimited：%q", unlimited.Describe())
	}

	// 暂停原因
	paused := LineState{Root: "x", Cap: 100, Paused: true, PauseReason: PauseReasonBudget}
	text = paused.Describe()
	if !strings.Contains(text, "paused=1") {
		t.Fatalf("应显示暂停：%q", text)
	}
	if !strings.Contains(text, PauseReasonBudget) {
		t.Fatalf("应含暂停原因：%q", text)
	}
}

func TestRKey(t *testing.T) {
	if got := RKey("chiron:", "line"); got != "chiron:line" {
		t.Fatalf("前缀拼接不对：%q", got)
	}
	if got := RKey("", "line"); got != "line" {
		t.Fatalf("空前缀：%q", got)
	}
}
