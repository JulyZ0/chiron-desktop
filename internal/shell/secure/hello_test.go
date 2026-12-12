//go:build windows

package secure

import (
	"errors"
	"strings"
	"testing"
)

// TestHelloAvailability 覆盖可用性映射：只有 Available 才算可用。
func TestHelloAvailability(t *testing.T) {
	cases := []struct {
		name         string
		availability string
		err          error
		available    bool
		label        string
	}{
		{"可用", helloAvailabilityAvailable, nil, true, helloAvailabilityAvailable},
		{"未配置", "NotConfiguredForUser", nil, false, "NotConfiguredForUser"},
		{"策略禁用", "DisabledByPolicy", nil, false, "DisabledByPolicy"},
		{"探测返回空", "", nil, false, "unknown"},
		{"探测出错", "", errors.New("boom"), false, "unknown"},
	}
	for _, tc := range cases {
		harness := newTestEnv(t, func(env *secureEnv) {
			env.hello = &fakeHello{availability: tc.availability, availabilityErr: tc.err}
		})
		result := NewHelloService(harness.env).Availability()
		if result.Available != tc.available || result.Availability != tc.label {
			t.Fatalf("%s: got %+v", tc.name, result)
		}
	}
}

// TestHelloNonWindowsIsUnavailable 覆盖非 Windows：可用性为假，平台字段回传。
func TestHelloNonWindowsIsUnavailable(t *testing.T) {
	harness := newTestEnv(t, func(env *secureEnv) { env.goos = "linux" })
	service := NewHelloService(harness.env)
	if result := service.Availability(); result.Available || result.Platform != "linux" {
		t.Fatalf("非 Windows 应不可用: %+v", result)
	}
}

// TestHelloConfirmStartupDegradation 逐条覆盖 confirmUnlockWithHello 的降级路径。
//
// 源实现的语义（main.cjs:1502-1537）：
//
//	探测抛错 / 不可用 / 调用抛错 → 跳过确认，继续启动
//	Verified                     → 通过
//	其它结果（Canceled 等）       → 拒绝启动
func TestHelloConfirmStartupDegradation(t *testing.T) {
	t.Run("非Windows跳过", func(t *testing.T) {
		harness := newTestEnv(t, func(env *secureEnv) { env.goos = "darwin" })
		result := newHelloGuard(harness.env).ConfirmStartup("")
		if !result.OK || !result.Skipped || result.Reason != "not-windows" {
			t.Fatalf("非 Windows 应跳过而不是拒绝: %+v", result)
		}
	})

	t.Run("探测失败跳过", func(t *testing.T) {
		harness := newTestEnv(t, func(env *secureEnv) {
			env.hello = &fakeHello{availabilityErr: errors.New("winrt missing")}
		})
		result := newHelloGuard(harness.env).ConfirmStartup("")
		if !result.OK || !result.Skipped || result.Reason != "probe-failed" {
			t.Fatalf("探测失败应跳过（与源实现一致）: %+v", result)
		}
	})

	t.Run("不可用跳过", func(t *testing.T) {
		harness := newTestEnv(t, func(env *secureEnv) {
			env.hello = &fakeHello{availability: "NotConfiguredForUser"}
		})
		result := newHelloGuard(harness.env).ConfirmStartup("")
		if !result.OK || !result.Skipped || result.Reason != "unavailable" {
			t.Fatalf("Hello 不可用应跳过: %+v", result)
		}
		if result.Availability != "NotConfiguredForUser" {
			t.Fatalf("应回报不可用原因: %+v", result)
		}
	})

	t.Run("调用失败跳过", func(t *testing.T) {
		harness := newTestEnv(t, func(env *secureEnv) {
			env.hello = &fakeHello{availability: helloAvailabilityAvailable, verificationErr: errors.New("boom")}
		})
		result := newHelloGuard(harness.env).ConfirmStartup("")
		if !result.OK || !result.Skipped || result.Reason != "request-failed" {
			t.Fatalf("调用失败应跳过: %+v", result)
		}
	})

	t.Run("验证通过", func(t *testing.T) {
		service := newHelloGuard(newTestEnv(t).env)
		result := service.ConfirmStartup("确认是你")
		if !result.OK || !result.Verified || result.Skipped {
			t.Fatalf("Verified 应放行: %+v", result)
		}
	})

	t.Run("被取消必须拒绝启动", func(t *testing.T) {
		harness := newTestEnv(t, func(env *secureEnv) {
			env.hello = &fakeHello{availability: helloAvailabilityAvailable, verification: "Canceled"}
		})
		result := newHelloGuard(harness.env).ConfirmStartup("")
		if result.OK || result.Reason != "denied" {
			t.Fatalf("非 Verified 必须拒绝启动: %+v", result)
		}
		if result.Title == "" || result.Body == "" {
			t.Fatalf("拒绝时要给调用方弹框文案: %+v", result)
		}
	})
}

// TestHelloConfirmSensitive 覆盖敏感操作确认：Hello 优先，失败即拒绝，口令兜底。
func TestHelloConfirmSensitive(t *testing.T) {
	t.Run("非Windows拒绝", func(t *testing.T) {
		harness := newTestEnv(t, func(env *secureEnv) { env.goos = "linux" })
		result := newHelloGuard(harness.env).ConfirmSensitive("", "")
		if result.OK || result.Reason != "verification-unavailable" {
			t.Fatalf("非 Windows 必须拒绝: %+v", result)
		}
	})

	t.Run("Hello通过", func(t *testing.T) {
		service := newHelloGuard(newTestEnv(t).env)
		result := service.ConfirmSensitive("确认", "")
		if !result.OK || !result.Verified {
			t.Fatalf("Hello 通过应放行: %+v", result)
		}
	})

	t.Run("Hello被取消拒绝", func(t *testing.T) {
		harness := newTestEnv(t, func(env *secureEnv) {
			env.hello = &fakeHello{availability: helloAvailabilityAvailable, verification: "Canceled"}
		})
		result := newHelloGuard(harness.env).ConfirmSensitive("", "correct-horse")
		if result.OK || result.Reason != "denied" {
			t.Fatalf("取消后不应偷偷退回口令: %+v", result)
		}
	})

	t.Run("重试耗尽拒绝", func(t *testing.T) {
		harness := newTestEnv(t, func(env *secureEnv) {
			env.hello = &fakeHello{availability: helloAvailabilityAvailable, verification: "RetriesExhausted"}
		})
		if result := newHelloGuard(harness.env).ConfirmSensitive("", ""); result.OK || result.Reason != "denied" {
			t.Fatalf("重试耗尽必须拒绝: %+v", result)
		}
	})

	t.Run("Hello不可用转口令", func(t *testing.T) {
		harness := newTestEnv(t, func(env *secureEnv) {
			env.hello = &fakeHello{availability: "NotConfiguredForUser"}
		})
		service := newHelloGuard(harness.env)
		if result := service.ConfirmSensitive("", ""); result.OK || result.Reason != "needs-password" {
			t.Fatalf("没有 Hello 也没有口令时应要求口令: %+v", result)
		}
		if result := service.ConfirmSensitive("", "wrong"); result.OK || result.Reason != "bad-credential" {
			t.Fatalf("口令错误必须拒绝: %+v", result)
		}
		if result := service.ConfirmSensitive("", "correct-horse"); !result.OK {
			t.Fatalf("口令正确应放行: %+v", result)
		}
	})

	t.Run("Hello调用异常转口令", func(t *testing.T) {
		harness := newTestEnv(t, func(env *secureEnv) {
			env.hello = &fakeHello{availability: helloAvailabilityAvailable, verificationErr: errors.New("boom")}
		})
		result := newHelloGuard(harness.env).ConfirmSensitive("", "correct-horse")
		if !result.OK {
			t.Fatalf("Hello 调用异常应退回口令校验: %+v", result)
		}
	})
}

// TestHelloScripts 覆盖 WinRT 脚本：可用性脚本形态、消息里的单引号转义。
func TestHelloScripts(t *testing.T) {
	availability := helloAvailabilityScript()
	for _, want := range []string{
		"CheckAvailabilityAsync",
		"Write-Output ('Availability=' + $r)",
		"UserConsentVerifier",
	} {
		if !strings.Contains(availability, want) {
			t.Fatalf("可用性脚本缺少 %q", want)
		}
	}
	verify := helloVerificationScript("it's me")
	if !strings.Contains(verify, "RequestVerificationAsync('it''s me')") {
		t.Fatalf("消息里的单引号必须双写转义: %s", verify)
	}
	if !strings.Contains(verify, "Write-Output ('Verification=' + $r)") {
		t.Fatal("校验脚本缺少输出行")
	}
}
