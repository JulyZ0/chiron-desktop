package isolation

import (
	"strings"
	"testing"
)

// 本文件只补 `status_test.go` 没覆盖的部分。
//
// `status_test.go` 已有 `TestBuildEgressCapabilityCooperative`（level /
// limitation 非空 / 含 socket / effective_isolation）与
// `TestBuildEgressCapabilityEnforced`（level / limitation 为空），所以这里
// **不重复那些断言**。

// **`reason` 的开头必须与 Python 逐字一致**。
//
// 这条测试锁的是一个真实修正：第 240 轮做跨语言对比时发现 Go 写成了
// 「它**不置管**网络」而 Python 是「它**不管**网络」——多一个「置」字。
//
// 用户可见文案的一个字差异不影响功能，但两个实现应该看起来一致。只断言
// 前缀是因为 `reason` 的后半段依赖本机是否有可用的 container 档，不可控。
func TestEgressCapabilityReasonMatchesPython(t *testing.T) {
	decision := IsolationDecision{Requested: LevelLowIL, Effective: LevelLowIL}
	got := BuildEgressCapability(decision)

	// **与 python-engine/app/isolation/__init__.py 的 egress_capability() 一致**
	const wantPrefix = "生效档位是 low_il，它不管网络；"
	if !strings.HasPrefix(got.Reason, wantPrefix) {
		t.Fatalf("reason 前缀应与 Python 一致\n  期望前缀：%q\n  实际：%q",
			wantPrefix, got.Reason)
	}

	// **不该再有已修正的错字**
	if strings.Contains(got.Reason, "不置管") {
		t.Fatalf("reason 里出现了已修正的错字「不置管」：%q", got.Reason)
	}
}

// **none / job 档也是 cooperative**。
//
// `status_test.go` 只测了 low_il（cooperative）与 container（enforced），
// 没测另外两个档位。**只有 container 才是 enforced**——这一点值得锁住，
// 因为它决定 `limitation` 有没有值。
func TestEgressCapabilityOtherLevels(t *testing.T) {
	for _, level := range []Level{LevelNone, LevelJob} {
		decision := IsolationDecision{Requested: level, Effective: level}
		got := BuildEgressCapability(decision)

		if got.Level != "cooperative" {
			t.Errorf("%q 应得 cooperative：%q", level, got.Level)
		}
		// **reason 里应出现档位名**（便于运维判断当前是什么档）
		if !strings.Contains(got.Reason, string(level)) {
			t.Errorf("%q 的 reason 应包含档位名：%q", level, got.Reason)
		}
		// **cooperative 必须有 limitation**
		if got.Limitation == "" {
			t.Errorf("%q 的 cooperative 分支应有 limitation", level)
		}
	}
}

// **enforced 分支的 reason 里不该出现档位名以外的误导**。
//
// Python 的 enforced 文案是固定的（不提 decision.effective 之外的变量），
// 所以这里断言它包含 "container"。
func TestEgressCapabilityEnforcedReason(t *testing.T) {
	decision := IsolationDecision{Requested: LevelContainer, Effective: LevelContainer}
	got := BuildEgressCapability(decision)

	if !strings.Contains(got.Reason, "container") {
		t.Fatalf("enforced 的 reason 应提到 container：%q", got.Reason)
	}
	if !strings.Contains(got.Reason, "--network none") {
		t.Fatalf("enforced 的 reason 应提到 --network none：%q", got.Reason)
	}
}
