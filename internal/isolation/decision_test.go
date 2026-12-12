package isolation

import (
	"os"
	"runtime"
	"strings"
	"testing"
)

func TestLevelRankOrder(t *testing.T) {
	want := []Level{LevelNone, LevelJob, LevelLowIL, LevelContainer}
	for i, level := range want {
		if got := level.Rank(); got != i {
			t.Errorf("%s.Rank() = %d，期望 %d", level, got, i)
		}
	}
	if Level("bogus").Rank() != -1 {
		t.Fatal("未知级别的 Rank 应为 -1")
	}
}

func TestParseLevel(t *testing.T) {
	cases := []struct {
		in      string
		want    Level
		wantErr bool
	}{
		{"", DefaultLevel, false},
		{"  ", DefaultLevel, false},
		{"none", LevelNone, false},
		{"JOB", LevelJob, false},
		{"  Low_IL  ", LevelLowIL, false},
		{"container", LevelContainer, false},
		// 已废弃的旧值映射到 low_il：直接报错会让老配置文件全部失效。
		{"restricted", LevelLowIL, false},
		{"appcontainer", LevelLowIL, false},
		{"bogus", "", true},
	}
	for _, c := range cases {
		got, err := ParseLevel(c.in)
		if c.wantErr {
			if err == nil {
				t.Errorf("ParseLevel(%q) 应报错", c.in)
			}
			continue
		}
		if err != nil {
			t.Errorf("ParseLevel(%q) 意外报错：%v", c.in, err)
			continue
		}
		if got != c.want {
			t.Errorf("ParseLevel(%q) = %s，期望 %s", c.in, got, c.want)
		}
	}
}

func TestParseLevelErrorListsAllowed(t *testing.T) {
	_, err := ParseLevel("nope")
	if err == nil {
		t.Fatal("应报错")
	}
	// 错误信息要把可选值列出来，否则用户只能翻文档。
	for _, name := range []string{"none", "job", "low_il", "container"} {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("错误信息缺少可选值 %q：%v", name, err)
		}
	}
}

func TestConfiguredLevelEnvPriority(t *testing.T) {
	ResetLevelForTest()
	t.Setenv(LevelEnv, "job")
	level, err := ConfiguredLevel()
	if err != nil {
		t.Fatalf("读取配置失败：%v", err)
	}
	if level != LevelJob {
		t.Fatalf("环境变量应优先生效，实际 %s", level)
	}

	// 运行时覆盖优先于环境变量。
	SetRuntimeLevel(LevelLowIL, false)
	t.Cleanup(ResetLevelForTest)
	level, err = ConfiguredLevel()
	if err != nil {
		t.Fatalf("读取配置失败：%v", err)
	}
	if level != LevelLowIL {
		t.Fatalf("运行时覆盖应优先于环境变量，实际 %s", level)
	}
}

func TestConfiguredLevelDefault(t *testing.T) {
	ResetLevelForTest()
	t.Cleanup(ResetLevelForTest)
	_ = os.Unsetenv(LevelEnv)
	level, err := ConfiguredLevel()
	if err != nil {
		t.Fatalf("读取配置失败：%v", err)
	}
	if level != DefaultLevel {
		t.Fatalf("无配置时应为默认级别 %s，实际 %s", DefaultLevel, level)
	}
}

// 环境变量写错必须报错，不能静默退回默认——配置写错却悄悄降级是最难查的事故。
func TestConfiguredLevelRejectsInvalidEnv(t *testing.T) {
	ResetLevelForTest()
	t.Cleanup(ResetLevelForTest)
	t.Setenv(LevelEnv, "bogus")
	if _, err := ConfiguredLevel(); err == nil {
		t.Fatal("非法环境变量必须报错")
	}
}

func TestSetAndClearRuntimeLevel(t *testing.T) {
	ResetLevelForTest()
	t.Cleanup(ResetLevelForTest)

	prev, had := SetRuntimeLevel(LevelJob, false)
	if had {
		t.Fatalf("首次设置不应有前值，实际 %s", prev)
	}
	if level, ok := RuntimeOverride(); !ok || level != LevelJob {
		t.Fatalf("覆盖值应为 job，实际 %s (ok=%v)", level, ok)
	}

	prev, had = SetRuntimeLevel(LevelLowIL, false)
	if !had || prev != LevelJob {
		t.Fatalf("应为前值 job，实际 %s (had=%v)", prev, had)
	}

	prev, had = ClearRuntimeLevel()
	if !had || prev != LevelLowIL {
		t.Fatalf("清掉时应返回 low_il，实际 %s (had=%v)", prev, had)
	}
	if _, ok := RuntimeOverride(); ok {
		t.Fatal("清掉后不应再有覆盖")
	}
}

// 确认标记只在真的低于底线时有意义。
func TestRuntimeAcknowledgedOnlyWhenBelowFloor(t *testing.T) {
	ResetLevelForTest()
	t.Cleanup(ResetLevelForTest)

	SetRuntimeLevel(LevelNone, true)
	if !RuntimeAcknowledged() {
		t.Fatal("低于底线且显式确认时应记录确认")
	}

	ResetLevelForTest()
	SetRuntimeLevel(LevelLowIL, true)
	if RuntimeAcknowledged() {
		t.Fatal("不低于底线时确认标记没有意义，应被清掉")
	}
}

func TestDowngradeAllowed(t *testing.T) {
	t.Setenv(AllowDowngradeEnv, "")
	if DowngradeAllowed() {
		t.Fatal("默认不允许降级")
	}
	for _, on := range []string{"1", "true", "YES", "on"} {
		t.Setenv(AllowDowngradeEnv, on)
		if !DowngradeAllowed() {
			t.Fatalf("%q 应允许降级", on)
		}
	}
	for _, off := range []string{"0", "false", "NO", "off"} {
		t.Setenv(AllowDowngradeEnv, off)
		if DowngradeAllowed() {
			t.Fatalf("%q 应禁止降级", off)
		}
	}
}

func TestResolveLevelDefaults(t *testing.T) {
	ResetLevelForTest()
	ResetProbes()
	t.Cleanup(ResetLevelForTest)

	decision := ResolveLevel()
	if decision.Requested != DefaultLevel {
		t.Fatalf("请求级别应为默认 %s，实际 %s", DefaultLevel, decision.Requested)
	}
	t.Logf("resolve: %s", decision.Describe())

	if runtime.GOOS != "windows" {
		if decision.Effective != LevelNone {
			t.Fatalf("非 Windows 上应降到 none，实际 %s", decision.Effective)
		}
		if len(decision.Reasons) == 0 {
			t.Fatal("降级必须给原因")
		}
	}
}

// 低于安全底线的请求在「非用户显式选择」时必须被提到 FLOOR。
func TestResolveLevelRaisesBelowFloor(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("级别决策的这部分只在 Windows 上有意义")
	}
	ResetLevelForTest()
	ResetProbes()
	t.Cleanup(ResetLevelForTest)

	decision := ResolveLevel(LevelNone)
	if decision.Effective.Rank() < FloorLevel.Rank() {
		t.Fatalf("非用户选择时不应真的降到 %s 以下，实际 %s", FloorLevel, decision.Effective)
	}
	if len(decision.Reasons) == 0 {
		t.Fatal("提到底线必须说明原因")
	}
}

// 用户显式选择低于底线时保留选择，但标记 user_selected。
func TestResolveLevelHonorsExplicitUserChoice(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("级别决策的这部分只在 Windows 上有意义")
	}
	ResetLevelForTest()
	ResetProbes()
	t.Cleanup(ResetLevelForTest)

	SetRuntimeLevel(LevelNone, true)
	decision := ResolveLevel(LevelNone)
	if !decision.UserSelected {
		t.Fatalf("显式选择应标记 UserSelected：%s", decision.Describe())
	}
	if decision.Effective != LevelNone {
		t.Fatalf("用户显式选择 none 时应保留，实际 %s", decision.Effective)
	}
}

// 未确认的低于底线覆盖必须被提到 FLOOR。
func TestResolveLevelRaisesUnacknowledgedOverride(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("只在 Windows 上有意义")
	}
	ResetLevelForTest()
	ResetProbes()
	t.Cleanup(ResetLevelForTest)

	SetRuntimeLevel(LevelNone, false) // 未确认
	decision := ResolveLevel(LevelNone)
	if decision.UserSelected {
		t.Fatal("未确认时不应标记为用户选择")
	}
	if decision.Effective.Rank() < FloorLevel.Rank() {
		t.Fatalf("未确认的覆盖应被提到 %s，实际 %s", FloorLevel, decision.Effective)
	}
}

func TestResolveLevelContainerKeepsWhenAvailable(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("只在 Windows 上有意义")
	}
	ResetLevelForTest()
	ResetProbes()
	t.Cleanup(func() {
		ResetLevelForTest()
		ResetProbes()
	})

	ok := true
	probeMu.Lock()
	containerProbeOK = &ok
	probeMu.Unlock()

	decision := ResolveLevel(LevelContainer)
	if decision.Effective != LevelContainer {
		t.Fatalf("AppContainer 可用时应保留 container，实际 %s：%s", decision.Effective, decision.Describe())
	}
	if decision.Degraded() {
		t.Fatalf("不应判定为降级：%s", decision.Describe())
	}
}

func TestResolveLevelContainerFallsBack(t *testing.T) {
	ResetLevelForTest()
	ResetProbes()
	t.Cleanup(func() {
		ResetLevelForTest()
		ResetProbes()
	})

	if runtime.GOOS != "windows" {
		decision := ResolveLevel(LevelContainer)
		if decision.Effective != LevelNone {
			t.Fatalf("非 Windows 上 container 应降到 none，实际 %s", decision.Effective)
		}
		if !decision.Degraded() || len(decision.Reasons) == 0 {
			t.Fatalf("降级必须带原因：%s", decision.Describe())
		}
		return
	}

	unavailable := false
	probeMu.Lock()
	containerProbeOK = &unavailable
	lowILProbeOK = &unavailable
	jobProbeOK = &unavailable
	probeMu.Unlock()

	decision := ResolveLevel(LevelContainer)
	if decision.Effective != LevelNone {
		t.Fatalf("AppContainer/Job 都不可用时应降到 none，实际 %s", decision.Effective)
	}
	if !decision.Degraded() {
		t.Fatal("应判定为降级")
	}
	if len(decision.Reasons) == 0 {
		t.Fatal("降级必须给原因")
	}
	if !decision.BelowFloor {
		t.Fatal("降到 none 应标记低于底线")
	}
}

// 探针失败必须降级而不是假装成功。
func TestResolveLevelDegradesWhenProbeFails(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("只在 Windows 上有意义")
	}
	ResetLevelForTest()
	ResetProbes()
	t.Cleanup(func() {
		ResetLevelForTest()
		ResetProbes()
	})

	// 强制 job 探针失败。
	probeMu.Lock()
	failed := false
	jobProbeOK = &failed
	probeMu.Unlock()

	decision := ResolveLevel(LevelLowIL)
	if decision.Effective != LevelNone {
		t.Fatalf("Job 探针失败时应降到 none，实际 %s", decision.Effective)
	}
	if len(decision.Reasons) == 0 {
		t.Fatal("降级必须给原因")
	}
}

func TestDecisionDescribe(t *testing.T) {
	ok := IsolationDecision{Requested: LevelLowIL, Effective: LevelLowIL}
	if got := ok.Describe(); got != "isolation=low_il" {
		t.Fatalf("未降级的描述应简洁，实际 %q", got)
	}
	degraded := IsolationDecision{
		Requested: LevelContainer,
		Effective: LevelNone,
		Reasons:   []string{"未实现"},
	}
	if got := degraded.Describe(); !strings.Contains(got, "降级") {
		t.Fatalf("降级的描述应含「降级」，实际 %q", got)
	}
	if !degraded.Degraded() {
		t.Fatal("应判定为降级")
	}
}
