package subagent

import (
	"math"
	"strings"
	"testing"
)

func TestSuspendConstants(t *testing.T) {
	if DefaultSuspendWaitSeconds != 900.0 {
		t.Fatalf("默认等待不对：%v", DefaultSuspendWaitSeconds)
	}
	if MinSuspendWaitSeconds != 60.0 {
		t.Fatalf("下界不对：%v", MinSuspendWaitSeconds)
	}
	if MaxSuspendWaitSeconds != 3600.0 {
		t.Fatalf("上界不对：%v", MaxSuspendWaitSeconds)
	}
	if MaxSuspendRounds != 3 {
		t.Fatalf("轮次不对：%d", MaxSuspendRounds)
	}
	if DefaultPollSeconds != 1.0 {
		t.Fatalf("轮询默认不对：%v", DefaultPollSeconds)
	}
	if MinPollSeconds != 0.01 {
		t.Fatalf("轮询下界不对：%v", MinPollSeconds)
	}
	if MaxPollSeconds != 5.0 {
		t.Fatalf("轮询上界不对：%v", MaxPollSeconds)
	}
	// 五个终态
	if len(SuspendTerminalStatuses) != 5 {
		t.Fatalf("应有 5 个终态：%v", SuspendTerminalStatuses)
	}
}

// ---------- 等待时长规整 ----------

// **只夹上界，不夹下界**。
func TestClarifySuspendWaitSeconds(t *testing.T) {
	// 正常
	if got := ClarifySuspendWaitSeconds(120.0); got != 120.0 {
		t.Fatalf("不该改：%v", got)
	}

	// **小于 60 也保留**（下界在其他地方加）
	if got := ClarifySuspendWaitSeconds(10.0); got != 10.0 {
		t.Fatalf("下界不该在这里夹：%v", got)
	}

	// **上界**
	if got := ClarifySuspendWaitSeconds(9999.0); got != MaxSuspendWaitSeconds {
		t.Fatalf("应夹到 3600：%v", got)
	}
	if got := ClarifySuspendWaitSeconds(MaxSuspendWaitSeconds); got != MaxSuspendWaitSeconds {
		t.Fatalf("恰好不该改：%v", got)
	}

	// **<= 0 → 默认**
	for _, bad := range []any{0.0, -1.0, -0.5, 0, -100} {
		if got := ClarifySuspendWaitSeconds(bad); got != DefaultSuspendWaitSeconds {
			t.Errorf("%v 应得默认：%v", bad, got)
		}
	}

	// **NaN → 默认**
	if got := ClarifySuspendWaitSeconds(math.NaN()); got != DefaultSuspendWaitSeconds {
		t.Fatalf("NaN 应得默认：%v", got)
	}

	// 解析失败 → 默认
	for _, bad := range []any{"", "  ", "abc", nil, true} {
		if got := ClarifySuspendWaitSeconds(bad); got != DefaultSuspendWaitSeconds {
			t.Errorf("%v 应得默认：%v", bad, got)
		}
	}

	// 字符串数字
	if got := ClarifySuspendWaitSeconds("300"); got != 300 {
		t.Fatalf("应解析字符串：%v", got)
	}
}

// **两段式：先夹上界再抬下界**。
func TestResolveSuspendWaitSeconds(t *testing.T) {
	// env 优先
	if got := ResolveSuspendWaitSeconds("120", "999"); got != 120 {
		t.Fatalf("env 应优先：%v", got)
	}

	// env 空 → 用 settings
	if got := ResolveSuspendWaitSeconds("", "120"); got != 120 {
		t.Fatalf("应用 settings：%v", got)
	}

	// **都空 → 默认 900**
	if got := ResolveSuspendWaitSeconds("", ""); got != DefaultSuspendWaitSeconds {
		t.Fatalf("应用默认：%v", got)
	}

	// **低于 60 → 抬到 60**
	if got := ResolveSuspendWaitSeconds("10", ""); got != MinSuspendWaitSeconds {
		t.Fatalf("应抬到 60：%v", got)
	}
	if got := ResolveSuspendWaitSeconds("1", ""); got != MinSuspendWaitSeconds {
		t.Fatalf("应抬到 60：%v", got)
	}

	// **恰好 60 保留**
	if got := ResolveSuspendWaitSeconds("60", ""); got != 60 {
		t.Fatalf("恰好不该改：%v", got)
	}

	// **负数回到默认 900，而不是抬到 60**
	//
	// 顺序反过来的话，`-1` 会被抬到 60——用户填负数的意图是
	// 「用默认」而不是「用最短」。
	if got := ResolveSuspendWaitSeconds("-1", ""); got != DefaultSuspendWaitSeconds {
		t.Fatalf("负数应回默认：%v", got)
	}
	if got := ResolveSuspendWaitSeconds("-999", ""); got != DefaultSuspendWaitSeconds {
		t.Fatalf("负数应回默认：%v", got)
	}

	// 上界
	if got := ResolveSuspendWaitSeconds("99999", ""); got != MaxSuspendWaitSeconds {
		t.Fatalf("应夹到 3600：%v", got)
	}
}

// ---------- 轮询间隔 ----------

// **三重钳制**。
func TestClarifySuspendPollSeconds(t *testing.T) {
	// 正常
	if got := ClarifySuspendPollSeconds(2.0); got != 2.0 {
		t.Fatalf("不该改：%v", got)
	}

	// **0 → 默认 1.0**
	if got := ClarifySuspendPollSeconds(0.0); got != DefaultPollSeconds {
		t.Fatalf("0 应得默认：%v", got)
	}
	// nil / 解析失败 → 默认
	if got := ClarifySuspendPollSeconds(nil); got != DefaultPollSeconds {
		t.Fatalf("nil 应得默认：%v", got)
	}
	if got := ClarifySuspendPollSeconds("abc"); got != DefaultPollSeconds {
		t.Fatalf("无效应得默认：%v", got)
	}

	// **下界 0.01**
	if got := ClarifySuspendPollSeconds(0.001); got != MinPollSeconds {
		t.Fatalf("应抬到 0.01：%v", got)
	}
	if got := ClarifySuspendPollSeconds(-5.0); got != MinPollSeconds {
		t.Fatalf("负数应抬到 0.01：%v", got)
	}

	// **上界 5.0**
	if got := ClarifySuspendPollSeconds(100.0); got != MaxPollSeconds {
		t.Fatalf("应压到 5：%v", got)
	}
	if got := ClarifySuspendPollSeconds(MaxPollSeconds); got != MaxPollSeconds {
		t.Fatalf("恰好不该改：%v", got)
	}

	// 字符串
	if got := ClarifySuspendPollSeconds("3"); got != 3 {
		t.Fatalf("应解析字符串：%v", got)
	}
}

// ---------- run token ----------

func TestNewSuspendRunToken(t *testing.T) {
	// 全零
	token := NewSuspendRunToken(func() [16]byte {
		return [16]byte{}
	})
	if token != strings.Repeat("0", SuspendRunTokenChars) {
		t.Fatalf("应是 32 个 0：%q", token)
	}
	if !IsSuspendRunToken(token) {
		t.Fatal("应是合法 token")
	}

	// 全 ff
	token = NewSuspendRunToken(func() [16]byte {
		var raw [16]byte
		for index := range raw {
			raw[index] = 0xff
		}
		return raw
	})
	if token != strings.Repeat("ff", 16) {
		t.Fatalf("应是 32 个 f：%q", token)
	}

	// **混合**
	token = NewSuspendRunToken(func() [16]byte {
		var raw [16]byte
		raw[0] = 0x01
		raw[1] = 0xab
		return raw
	})
	if !strings.HasPrefix(token, "01ab") {
		t.Fatalf("前缀不对：%q", token)
	}
	if len(token) != SuspendRunTokenChars {
		t.Fatalf("长度不对：%d", len(token))
	}

	// nil source
	token = NewSuspendRunToken(nil)
	if len(token) != SuspendRunTokenChars {
		t.Fatalf("应有确定长度：%d", len(token))
	}
}

// **无连字符、全小写十六进制**。
func TestIsSuspendRunToken(t *testing.T) {
	valid := strings.Repeat("ab", 16)
	if !IsSuspendRunToken(valid) {
		t.Fatal("应合法")
	}

	invalid := []string{
		"",
		strings.Repeat("a", 31), // 太短
		strings.Repeat("a", 33), // 太长
		strings.Repeat("A", 32), // **大写不合法**
		strings.Repeat("g", 32), // 非十六进制
		strings.Repeat("a", 8) + "-" + strings.Repeat("a", 23), // **连字符**
	}
	for _, token := range invalid {
		if IsSuspendRunToken(token) {
			t.Errorf("%q 不该合法", token)
		}
	}
}

// ---------- SQL 行数解析 ----------

// **INSERT 取第三段**。
func TestParseSuspendRowCount(t *testing.T) {
	cases := map[string]int{
		"UPDATE 3":       3,
		"DELETE 3":       3,
		"UPDATE 0":       0,
		"INSERT 0 1":     1,
		"INSERT 0 0":     0,
		"INSERT 12345 7": 7,
		"":               0,
		"   ":            0,
		"SELECT 1":       0,
		"UPDATE":         0,
		"INSERT 1":       0,
		"UPDATE abc":     0,
		"INSERT 0 abc":   0,
		"BEGIN":          0,
	}

	for raw, want := range cases {
		if got := ParseSuspendRowCount(raw); got != want {
			t.Errorf("%q 应得 %d：%d", raw, want, got)
		}
	}
}

// **INSERT 的第二段是 OID 不是行数**。
func TestParseSuspendRowCountInsertOid(t *testing.T) {
	// `INSERT 0 1` 表示 1 行，不是 0 行
	if got := ParseSuspendRowCount("INSERT 0 1"); got != 1 {
		t.Fatalf("应是 1 而不是 0：%d", got)
	}
	// 大 OID
	if got := ParseSuspendRowCount("INSERT 999999 2"); got != 2 {
		t.Fatalf("应是 2：%d", got)
	}
}

// ---------- 轮询决策 ----------

// **已回答优先于超时**。
func TestDecideSuspendPoll(t *testing.T) {
	answered := []SuspendInteractionRow{{Status: SuspendStatusAnswered}}
	open := []SuspendInteractionRow{{Status: "open"}}

	// 1. 已回答
	decision := DecideSuspendPoll(answered, 10, 100, 1.0)
	if !decision.Answered {
		t.Fatal("应已回答")
	}
	if decision.Expired {
		t.Fatal("不该同时过期")
	}

	// 1'. **刚好在截止时刻回答 → 仍算成功**
	decision = DecideSuspendPoll(answered, 100, 100, 1.0)
	if !decision.Answered {
		t.Fatal("截止时刻回答应算成功")
	}

	// 2. 超时
	decision = DecideSuspendPoll(open, 100, 100, 1.0)
	if !decision.Expired {
		t.Fatal("应过期")
	}
	decision = DecideSuspendPoll(open, 101, 100, 1.0)
	if !decision.Expired {
		t.Fatal("过了截止应过期")
	}

	// 3. 继续等
	decision = DecideSuspendPoll(open, 10, 100, 1.0)
	if decision.Answered || decision.Expired {
		t.Fatal("应继续等")
	}
	if decision.SleepSeconds != 1.0 {
		t.Fatalf("应睡 1 秒：%v", decision.SleepSeconds)
	}

	// **不睡过头**
	decision = DecideSuspendPoll(open, 99.5, 100, 5.0)
	if decision.SleepSeconds != 0.5 {
		t.Fatalf("应只睡 0.5 秒：%v", decision.SleepSeconds)
	}
}

// 空列表继续等。
func TestDecideSuspendPollEmptyRows(t *testing.T) {
	decision := DecideSuspendPoll(nil, 10, 100, 1.0)

	if decision.Answered || decision.Expired {
		t.Fatal("应继续等")
	}
}

// 多行里任意一行已回答即可。
func TestAnySuspendAnswered(t *testing.T) {
	cases := []struct {
		rows []SuspendInteractionRow
		want bool
	}{
		{nil, false},
		{[]SuspendInteractionRow{{Status: "open"}}, false},
		{[]SuspendInteractionRow{{Status: "open"}, {Status: SuspendStatusAnswered}}, true},
		{[]SuspendInteractionRow{{Status: SuspendStatusAnswered}, {Status: "open"}}, true},
		{[]SuspendInteractionRow{
			{Status: "open"}, {Status: "open"}, {Status: SuspendStatusAnswered},
		}, true},
	}

	for _, testCase := range cases {
		if got := AnySuspendAnswered(testCase.rows); got != testCase.want {
			t.Errorf("%v 应得 %v：%v", testCase.rows, testCase.want, got)
		}
	}
}

// ---------- 代数 ----------

// **下限 1**。
func TestSuspendGeneration(t *testing.T) {
	cases := map[any]int{
		float64(1): 1,
		float64(5): 5,
		0:          1, // **0 → 1**
		-3:         1, // **负数 → 1**
		"7":        7,
		"0":        1,
		"abc":      1,
		nil:        1,
	}
	for input, want := range cases {
		if got := SuspendGeneration(input); got != want {
			t.Errorf("%v 应得 %d：%d", input, want, got)
		}
	}

	// **非整数浮点 → 1**
	if got := SuspendGeneration(2.5); got != 1 {
		t.Fatalf("小数应得 1：%d", got)
	}
	// NaN → 1
	if got := SuspendGeneration(math.NaN()); got != 1 {
		t.Fatalf("NaN 应得 1：%d", got)
	}
}

// ---------- 建行判定 ----------

// **两个字段都必须非空**。
func TestShouldEnsureSuspendRunRow(t *testing.T) {
	if !ShouldEnsureSuspendRunRow("s1", "token") {
		t.Fatal("应建行")
	}
	for _, pair := range [][2]string{
		{"", "token"},
		{"s1", ""},
		{"", ""},
		{"  ", "token"},
		{"s1", "  "},
	} {
		if ShouldEnsureSuspendRunRow(pair[0], pair[1]) {
			t.Errorf("%v 不该建行", pair)
		}
	}
}

// **四步顺序 + 异常降级**。
func TestDecideEnsureSuspendRunRow(t *testing.T) {
	// 1. UPDATE 成功
	outcome := DecideEnsureSuspendRunRow(1, false, false, false)
	if !outcome.OK || outcome.Step != "update" {
		t.Fatalf("应走 update：%+v", outcome)
	}

	// 2. **行已存在即成功**
	outcome = DecideEnsureSuspendRunRow(0, true, false, false)
	if !outcome.OK || outcome.Step != "exists" {
		t.Fatalf("应走 exists：%+v", outcome)
	}

	// 3. INSERT
	outcome = DecideEnsureSuspendRunRow(0, false, true, false)
	if !outcome.OK || outcome.Step != "insert" {
		t.Fatalf("应走 insert：%+v", outcome)
	}

	// 4. 全失败 → **降级**
	outcome = DecideEnsureSuspendRunRow(0, false, false, false)
	if outcome.OK {
		t.Fatal("不该成功")
	}
	if !outcome.Degraded {
		t.Fatal("应降级")
	}

	// **异常 → 降级（不管其他参数）**
	outcome = DecideEnsureSuspendRunRow(5, true, true, true)
	if outcome.OK {
		t.Fatal("异常不该成功")
	}
	if !outcome.Degraded {
		t.Fatal("异常应降级")
	}
	if outcome.Step != "failed" {
		t.Fatalf("步骤不对：%q", outcome.Step)
	}
}

// **降级的语义：委派继续**。
func TestEnsureSuspendRunRowDegradedMessage(t *testing.T) {
	outcome := DecideEnsureSuspendRunRow(0, false, false, true)
	desc := DescribeEnsureSuspendRunRow(outcome)

	if !strings.Contains(desc, "degraded") {
		t.Fatalf("应说降级：%q", desc)
	}
	if !strings.Contains(desc, "delegation continues") {
		t.Fatalf("应说明委派继续：%q", desc)
	}
}

// ---------- 收口判定 ----------

// **终态不可覆盖**。
func TestShouldFinishSuspendRunRow(t *testing.T) {
	// 正常
	if !ShouldFinishSuspendRunRow("s1", "completed", "running") {
		t.Fatal("应可改写")
	}

	// 字段为空
	if ShouldFinishSuspendRunRow("", "completed", "running") {
		t.Fatal("无 session 不该改写")
	}
	if ShouldFinishSuspendRunRow("s1", "", "running") {
		t.Fatal("无 status 不该改写")
	}

	// **五个终态都不可覆盖**
	for _, terminal := range SuspendTerminalStatuses {
		if ShouldFinishSuspendRunRow("s1", "expired", terminal) {
			t.Errorf("不该覆盖终态 %q", terminal)
		}
	}

	// awaiting_input 不是终态
	if !ShouldFinishSuspendRunRow("s1", "expired", "awaiting_input") {
		t.Fatal("awaiting_input 应可改写")
	}
}

// ---------- 等待信息 ----------

// **两条取值路径 + 返回副本**。
func TestSuspendAwaitingInfo(t *testing.T) {
	// 1. 可调用返回 dict
	callable := func() any {
		return map[string]any{"prompt": "要不要继续？"}
	}
	info := SuspendAwaitingInfo(callable, nil)
	if info == nil || info["prompt"] != "要不要继续？" {
		t.Fatalf("应从可调用取：%v", info)
	}
	// **是副本**
	info["prompt"] = "改过"
	again := SuspendAwaitingInfo(callable, nil)
	if again["prompt"] != "要不要继续？" {
		t.Fatal("应是副本")
	}

	// 2. **可调用返回非 dict → nil（不退回字段）**
	info = SuspendAwaitingInfo(func() any { return "not a dict" },
		map[string]any{"fallback": true})
	if info != nil {
		t.Fatalf("应返回 nil：%v", info)
	}

	// 3. 无可调用 → 读字段
	info = SuspendAwaitingInfo(nil, map[string]any{"field": true})
	if info == nil || info["field"] != true {
		t.Fatalf("应从字段取：%v", info)
	}

	// 4. 字段不是 dict → nil
	if info := SuspendAwaitingInfo(nil, "not a dict"); info != nil {
		t.Fatalf("应返回 nil：%v", info)
	}
	if info := SuspendAwaitingInfo(nil, nil); info != nil {
		t.Fatalf("应返回 nil：%v", info)
	}

	// 5. 可调用返回 nil → nil
	if info := SuspendAwaitingInfo(func() any { return nil }, nil); info != nil {
		t.Fatalf("应返回 nil：%v", info)
	}
}

// ---------- 描述 ----------

func TestDescribeSuspendWait(t *testing.T) {
	desc := DescribeSuspendWait(900, 1.0, 3)

	for _, expected := range []string{"wait=900.0s", "poll=1.00s", "rounds=3"} {
		if !strings.Contains(desc, expected) {
			t.Errorf("应含 %q：%q", expected, desc)
		}
	}
}

// ---------- 端到端 ----------

// 等待循环的完整链路：从开始到拿到答案。
func TestSuspendWaitAnsweredEndToEnd(t *testing.T) {
	limit := ResolveSuspendWaitSeconds("", "") // 900
	interval := ClarifySuspendPollSeconds(nil) // 1.0

	if limit != 900 || interval != 1.0 {
		t.Fatalf("配置不对：%v / %v", limit, interval)
	}

	// 模拟：第 3 次轮询时答上来
	elapsed := 0.0
	polls := 0
	var final SuspendPollDecision
	for {
		polls++
		rows := []SuspendInteractionRow{{Status: "open"}}
		if polls >= 3 {
			rows[0].Status = SuspendStatusAnswered
		}
		final = DecideSuspendPoll(rows, elapsed, limit, interval)
		if final.Answered || final.Expired {
			break
		}
		elapsed += final.SleepSeconds
	}

	if !final.Answered {
		t.Fatal("应拿到答案")
	}
	if polls != 3 {
		t.Fatalf("应第 3 次拿到：%d", polls)
	}
}

// 超时的完整链路。
func TestSuspendWaitExpiredEndToEnd(t *testing.T) {
	limit := 65.0
	interval := 1.0

	elapsed := 0.0
	polls := 0
	var final SuspendPollDecision
	for {
		polls++
		// **一直没答案**
		final = DecideSuspendPoll([]SuspendInteractionRow{{Status: "open"}},
			elapsed, limit, interval)
		if final.Answered || final.Expired {
			break
		}
		elapsed += final.SleepSeconds
		if polls > 1000 {
			t.Fatal("不该无限循环")
		}
	}

	if !final.Expired {
		t.Fatal("应过期")
	}
	// **65 秒窗口、1 秒间隔 → 66 次（含 elapsed=65 那次）**
	if polls < 65 || polls > 67 {
		t.Fatalf("轮询次数应在 65–67 之间：%d", polls)
	}
}

// **不睡过头**：最后一次睡觉被剩余时间截断。
func TestSuspendWaitLastSleepTruncated(t *testing.T) {
	decision := DecideSuspendPoll([]SuspendInteractionRow{{Status: "open"}},
		899.5, 900.0, 5.0)

	if decision.SleepSeconds != 0.5 {
		t.Fatalf("应只睡 0.5 秒：%v", decision.SleepSeconds)
	}
}

// 建行降级后委派仍能跑完的完整链路。
func TestSuspendDegradedEndToEnd(t *testing.T) {
	// 1. 检查能否建行
	if !ShouldEnsureSuspendRunRow("session-1", "0123456789abcdef0123456789abcdef") {
		t.Fatal("字段齐全应可建行")
	}

	// 2. 数据库不可用 → 降级
	outcome := DecideEnsureSuspendRunRow(0, false, false, true)
	if outcome.OK {
		t.Fatal("不该成功")
	}
	if !outcome.Degraded {
		t.Fatal("应降级")
	}

	// 3. **降级不影响收口判断**（收口是独立的一步）
	if !ShouldFinishSuspendRunRow("session-1", "completed", "running") {
		t.Fatal("仍应能收口")
	}

	// 4. 消息说明委派继续
	desc := DescribeEnsureSuspendRunRow(outcome)
	if !strings.Contains(desc, "delegation continues") {
		t.Fatalf("应说明委派继续：%q", desc)
	}
}
