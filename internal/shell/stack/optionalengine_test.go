package stack

import (
	"testing"
)

func TestAllowNoEngine(t *testing.T) {
	cases := map[string]bool{
		"1": true, "true": true, "YES": true, "on": true, " On ": true,
		"": false, "0": false, "false": false, "nope": false,
	}
	for value, want := range cases {
		t.Setenv(AllowNoEngineEnv, value)
		if got := allowNoEngine(); got != want {
			t.Fatalf("%q 应当 %v，实际 %v", value, want, got)
		}
	}
}

func TestEngineFailureIsFatal(t *testing.T) {
	noLaunch := EngineResult{OK: false, Reason: EngineReasonNoLaunch}
	crash := EngineResult{OK: false, Reason: "exit", Message: "code=1"}
	ok := EngineResult{OK: true}

	// 没配引擎 + 允许无引擎 → 不致命（纯 Go 运行）。
	if engineFailureIsFatal(noLaunch, true) {
		t.Fatal("允许无引擎时 no-launch 不该致命")
	}
	// 没配引擎 + 不允许 → 致命（保持原来的 fail-closed 行为）。
	if !engineFailureIsFatal(noLaunch, false) {
		t.Fatal("不允许无引擎时 no-launch 必须致命")
	}
	// **配置了却崩溃**：即使允许无引擎也致命——静默降级会让用户以为功能坏了。
	if !engineFailureIsFatal(crash, true) {
		t.Fatal("引擎崩溃必须致命，不能被'允许无引擎'吞掉")
	}
	if engineFailureIsFatal(ok, true) || engineFailureIsFatal(ok, false) {
		t.Fatal("成功不该算失败")
	}
}

func TestExpectedReasonAndMessage(t *testing.T) {
	noLaunch := EngineResult{OK: false, Reason: EngineReasonNoLaunch}
	if got := expectedReason(noLaunch, true); got != "not-configured" {
		t.Fatalf("纯 Go 运行应当报 not-configured：%q", got)
	}
	if got := expectedReason(noLaunch, false); got != EngineReasonNoLaunch {
		t.Fatalf("不允许时应当原样透出：%q", got)
	}
	if got := expectedMessage(noLaunch, true); got == "" {
		t.Fatal("纯 Go 运行应当有说明")
	}

	crash := EngineResult{OK: false, Reason: "exit", Message: "boom"}
	if got := expectedReason(crash, true); got != "exit" {
		t.Fatalf("崩溃应当原样透出 reason：%q", got)
	}
	if got := expectedMessage(crash, true); got != "boom" {
		t.Fatalf("崩溃应当原样透出 message：%q", got)
	}

	ok := EngineResult{OK: true}
	if expectedReason(ok, true) != "" || expectedMessage(ok, true) != "" {
		t.Fatal("成功时不该有 reason/message")
	}
}

func TestEngineStateCarriesReasonFields(t *testing.T) {
	// 对外结构要能表达"为什么没有引擎"。
	state := EngineState{OK: false, Reason: "not-configured", Message: "纯 Go"}
	if state.Reason == "" || state.Message == "" {
		t.Fatalf("字段没生效：%+v", state)
	}
}
