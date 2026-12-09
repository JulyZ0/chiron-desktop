package agent

import (
	"strings"
	"testing"
)

func TestInterruptConstants(t *testing.T) {
	// 与 interrupt.py:10 一致
	if InterruptTTLSeconds != 300 {
		t.Fatalf("TTL 应为 300，实际 %d", InterruptTTLSeconds)
	}
	if InterruptKeyPrefix != "engine:interrupt:" {
		t.Fatalf("前缀不对：%q", InterruptKeyPrefix)
	}
	if LegacyInterruptValue != "1" {
		t.Fatalf("旧格式值不对：%q", LegacyInterruptValue)
	}
}

// ---------- 围栏 ----------

func TestInterruptFence(t *testing.T) {
	// 空围栏 = 旧格式
	empty := InterruptFence{}
	if !empty.IsEmpty() || empty.IsValid() {
		t.Fatal("空围栏应 IsEmpty 且非 IsValid")
	}

	// 有效围栏
	valid := InterruptFence{RunToken: "run-1", Generation: 3}
	if valid.IsEmpty() || !valid.IsValid() {
		t.Fatal("应非空且有效")
	}

	// **部分有效是错误**：有 token 但 generation 为 0
	partial := InterruptFence{RunToken: "run-1", Generation: 0}
	if partial.IsEmpty() {
		t.Fatal("有 token 不该算空")
	}
	if partial.IsValid() {
		t.Fatal("generation 为 0 不该算有效")
	}

	// 有 generation 但没 token
	partial = InterruptFence{Generation: 5}
	if partial.IsValid() {
		t.Fatal("没 token 不该算有效")
	}
}

func TestInterruptKey(t *testing.T) {
	if got := InterruptKey("session-1"); got != "engine:interrupt:session-1" {
		t.Fatalf("键不对：%q", got)
	}
}

// ---------- 标记匹配 ----------

// **旧格式与空围栏是两个方向的条件**：混着判会让一次老的中断打在新一轮上。
func TestMatchesInterruptLegacy(t *testing.T) {
	// 旧值 "1" 只匹配空围栏
	if !MatchesInterrupt("1", InterruptFence{}) {
		t.Fatal("旧值应匹配空围栏")
	}
	if MatchesInterrupt("1", InterruptFence{RunToken: "run-1", Generation: 1}) {
		t.Fatal("旧值不该匹配有效围栏")
	}
}

func TestMatchesInterruptFence(t *testing.T) {
	fence := InterruptFence{RunToken: "run-1", Generation: 3}

	// 完全匹配
	if !MatchesInterrupt(InterruptFence{RunToken: "run-1", Generation: 3}, fence) {
		t.Fatal("应匹配")
	}

	// 不匹配的几种
	cases := []any{
		InterruptFence{RunToken: "run-2", Generation: 3},
		InterruptFence{RunToken: "run-1", Generation: 4},
		InterruptFence{},
	}
	for _, value := range cases {
		if MatchesInterrupt(value, fence) {
			t.Errorf("%+v 不该匹配", value)
		}
	}
}

// 三元素切片取前两个（第三个是时间戳）。
func TestMatchesInterruptThreeElements(t *testing.T) {
	fence := InterruptFence{RunToken: "run-1", Generation: 2}

	three := []any{"run-1", 2, 1796916600.123}
	if !MatchesInterrupt(three, fence) {
		t.Fatal("三元素应取前两个匹配")
	}

	two := []any{"run-1", 2}
	if !MatchesInterrupt(two, fence) {
		t.Fatal("两元素应匹配")
	}

	// 元素不是两个或三个
	for _, value := range [][]any{{"run-1"}, {"a", "b", "c", "d"}} {
		if MatchesInterrupt(value, fence) {
			t.Errorf("%v 不该匹配", value)
		}
	}
}

// Redis 返回的原始字节。
func TestMatchesInterruptBytes(t *testing.T) {
	fence := InterruptFence{RunToken: "run-1", Generation: 2}

	if !MatchesInterrupt([]byte(`{"run_token":"run-1","generation":2}`), fence) {
		t.Fatal("字节应被解析")
	}
	if !MatchesInterrupt([]byte("1"), InterruptFence{}) {
		t.Fatal("旧格式字节应匹配空围栏")
	}
}

// JSON 新格式。
func TestMatchesInterruptJSON(t *testing.T) {
	fence := InterruptFence{RunToken: "run-1", Generation: 2}

	if !MatchesInterrupt(`{"run_token":"run-1","generation":2}`, fence) {
		t.Fatal("JSON 应匹配")
	}
	// 不匹配的值
	if MatchesInterrupt(`{"run_token":"run-2","generation":2}`, fence) {
		t.Fatal("token 不同不该匹配")
	}
	if MatchesInterrupt(`{"run_token":"run-1","generation":9}`, fence) {
		t.Fatal("generation 不同不该匹配")
	}
	// 坏 JSON
	if MatchesInterrupt("not json", fence) {
		t.Fatal("坏 JSON 不该匹配")
	}
	// 数组 JSON（不是对象）
	if MatchesInterrupt(`[1,2]`, fence) {
		t.Fatal("非对象 JSON 不该匹配")
	}
}

// 空围栏不匹配新格式。
func TestMatchesInterruptEmptyFenceRejectsJSON(t *testing.T) {
	fence := InterruptFence{}

	if MatchesInterrupt(`{"run_token":"run-1","generation":2}`, fence) {
		t.Fatal("空围栏不该匹配新格式")
	}
}

func TestMatchesInterruptNilAndEmpty(t *testing.T) {
	if MatchesInterrupt(nil, InterruptFence{}) {
		t.Fatal("nil 不该匹配")
	}
	if MatchesInterrupt("", InterruptFence{}) {
		t.Fatal("空串不该匹配")
	}
}

// ---------- 编码 ----------

func TestEncodeInterruptValue(t *testing.T) {
	// 空围栏写旧格式
	if got := EncodeInterruptValue(InterruptFence{}); got != LegacyInterruptValue {
		t.Fatalf("空围栏应写旧格式，实际 %q", got)
	}

	// 有效围栏写 JSON
	got := EncodeInterruptValue(InterruptFence{RunToken: "run-1", Generation: 3})
	if !strings.Contains(got, `"run_token":"run-1"`) {
		t.Fatalf("应含 token：%q", got)
	}
	if !strings.Contains(got, `"generation":3`) {
		t.Fatalf("应含 generation：%q", got)
	}

	// 编码后的值应能被自己解析回来
	fence := InterruptFence{RunToken: "run-1", Generation: 3}
	if !MatchesInterrupt(EncodeInterruptValue(fence), fence) {
		t.Fatal("往返应匹配")
	}
}

// ---------- 三态探测 ----------

// **读取失败不能报「未中断」**：那会让取消逻辑继续跑下去。
func TestProbeResultFrom(t *testing.T) {
	cases := []struct {
		interrupted bool
		known       bool
		want        string
	}{
		{true, true, ProbeInterrupted},
		{false, true, ProbeClear},
		{true, false, ProbeUnknown},
		{false, false, ProbeUnknown},
	}

	for _, c := range cases {
		got := ProbeResultFrom(c.interrupted, c.known)
		if got != c.want {
			t.Errorf("(%v, %v) = %q，期望 %q", c.interrupted, c.known, got, c.want)
		}
	}
}

func TestIsProbeInterrupted(t *testing.T) {
	if !IsProbeInterrupted(ProbeInterrupted) {
		t.Fatal("interrupted 应判定")
	}
	if IsProbeInterrupted(ProbeClear) || IsProbeInterrupted(ProbeUnknown) {
		t.Fatal("其他不该判定为中断")
	}
}

// unknown 与 clear 都要继续轮询。
func TestShouldKeepPolling(t *testing.T) {
	if ShouldKeepPolling(ProbeInterrupted) {
		t.Fatal("已中断应停止")
	}
	if !ShouldKeepPolling(ProbeClear) {
		t.Fatal("未中断应继续")
	}
	if !ShouldKeepPolling(ProbeUnknown) {
		t.Fatal("不知道应继续")
	}
}

// ---------- 请求结果 ----------

func TestRequestOutcome(t *testing.T) {
	// 成功
	ok := NewRequestOutcome(false)
	if !ok.OK {
		t.Fatal("应成功")
	}
	dict := ok.Dict()
	if dict["ok"] != true {
		t.Fatalf("ok 不对：%v", dict)
	}
	if _, exists := dict["reason"]; exists {
		t.Fatalf("成功不该有 reason：%v", dict)
	}

	// 只设了本地标记
	localOnly := NewRequestOutcome(true)
	if !localOnly.LocalOnly {
		t.Fatal("应标记 local_only")
	}

	// 失败
	failed := RejectedRequest(RejectFenceStale)
	if failed.OK {
		t.Fatal("应失败")
	}
	dict = failed.Dict()
	if dict["reason"] != RejectFenceStale {
		t.Fatalf("reason 不对：%v", dict)
	}
}

func TestRejectReasons(t *testing.T) {
	reasons := []string{
		RejectNoSession, RejectFenceStale, RejectOwnerMismatch,
		RejectLegacyConflict, RejectStoreUnavailable, RejectWriteFailed,
	}
	// 每个原因都要能说清是什么
	for _, reason := range reasons {
		if reason == "" {
			t.Error("原因不该为空")
		}
	}

	// 六个原因该各不相同——用户需要知道具体是哪种失败
	seen := map[string]struct{}{}
	for _, reason := range reasons {
		if _, exists := seen[reason]; exists {
			t.Errorf("原因重复：%q", reason)
		}
		seen[reason] = struct{}{}
	}
}

// ---------- 脚本选择 ----------

// 空围栏用旧脚本，有效围栏用新脚本。
func TestLuaScriptFor(t *testing.T) {
	// 空围栏
	if got := LuaScriptFor(InterruptFence{}, false); got != LuaInterruptRequestLegacy {
		t.Fatal("空围栏应用旧请求脚本")
	}
	if got := LuaScriptFor(InterruptFence{}, true); got != LuaInterruptClearLegacy {
		t.Fatal("空围栏应用旧清除脚本")
	}

	// 有效围栏
	valid := InterruptFence{RunToken: "r", Generation: 1}
	if got := LuaScriptFor(valid, false); got != LuaInterruptRequest {
		t.Fatal("有效围栏应用新请求脚本")
	}
	if got := LuaScriptFor(valid, true); got != LuaInterruptClear {
		t.Fatal("有效围栏应用新清除脚本")
	}

	// **部分有效返回空串**让调用方拒绝请求，而不是猜一个脚本
	partial := InterruptFence{RunToken: "r", Generation: 0}
	if got := LuaScriptFor(partial, false); got != "" {
		t.Fatalf("部分有效应返回空，实际 %q", got)
	}
}

// 四段脚本的关键约束。
func TestLuaScripts(t *testing.T) {
	// 请求脚本必须先校验持有者
	if !strings.Contains(LuaInterruptRequest, "GET', KEYS[1]") {
		t.Fatal("请求脚本应先读持有者")
	}
	// 必须校验 run_token 与 generation
	if !strings.Contains(LuaInterruptRequest, "run_token") {
		t.Fatal("请求脚本应校验 token")
	}
	if !strings.Contains(LuaInterruptRequest, "generation") {
		t.Fatal("请求脚本应校验 generation")
	}

	// 旧格式请求脚本不能覆盖新格式标记
	if !strings.Contains(LuaInterruptRequestLegacy, "cur ~= '1'") {
		t.Fatal("旧请求脚本应拒绝覆盖新格式")
	}

	// 清除脚本先校验持有者
	if !strings.Contains(LuaInterruptClear, "owner") {
		t.Fatal("清除脚本应校验持有者")
	}
	// 清除脚本最后要 DEL
	if !strings.Contains(LuaInterruptClear, "DEL") {
		t.Fatal("清除脚本应删除")
	}

	// 旧格式清除只处理 "1"
	if !strings.Contains(LuaInterruptClearLegacy, "cur == '1'") {
		t.Fatal("旧清除脚本应只处理旧格式")
	}
}

// ---------- 描述与解析 ----------

func TestDescribeFence(t *testing.T) {
	if got := DescribeFence(InterruptFence{}); !strings.Contains(got, "legacy") {
		t.Fatalf("空围栏应说明是旧格式：%q", got)
	}

	got := DescribeFence(InterruptFence{RunToken: "run-1", Generation: 3})
	if got != "run-1#3" {
		t.Fatalf("格式不对：%q", got)
	}
}

func TestParseFence(t *testing.T) {
	raw := map[string]any{
		"run_token":  "run-1",
		"generation": 3,
	}
	fence := ParseFence(raw)
	if fence.RunToken != "run-1" || fence.Generation != 3 {
		t.Fatalf("解析不对：%+v", fence)
	}

	// token 要去空白
	fence = ParseFence(map[string]any{"run_token": "  run-2  ", "generation": 1})
	if fence.RunToken != "run-2" {
		t.Fatalf("应去空白：%q", fence.RunToken)
	}

	// nil
	if fence := ParseFence(nil); !fence.IsEmpty() {
		t.Fatalf("nil 应为空围栏：%+v", fence)
	}

	// 缺字段
	if fence := ParseFence(map[string]any{}); !fence.IsEmpty() {
		t.Fatalf("缺字段应为空围栏：%+v", fence)
	}
}
