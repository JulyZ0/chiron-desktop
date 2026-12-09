package secure

import (
	"strings"
	"testing"
)

// localEnv 准备一个「本地模式 + 账户密码 correct-horse」的测试环境。
func localEnv(t *testing.T) *testEnv {
	t.Helper()
	harness := newTestEnv(t)
	harness.writeConfig(t, `{"mode":"local"}`)
	return harness
}

// enableTwoFactor 走完启用流程，返回服务与当前可用的 TOTP 验证码。
func enableTwoFactor(t *testing.T, harness *testEnv) (*TwoFactorService, string, []string) {
	t.Helper()
	service := NewTwoFactorService(harness.env)
	begin := service.Begin()
	if !begin.OK {
		t.Fatalf("begin 失败: %+v", begin)
	}
	code := totpAt(begin.Secret, testNow.Unix())
	confirm := service.Confirm(code)
	if !confirm.OK {
		t.Fatalf("confirm 失败: %+v", confirm)
	}
	return service, begin.Secret, confirm.RecoveryCodes
}

// TestTwoFactorEnrollConfirm 覆盖启用流程：种子形态、otpauth、恢复码数量、落盘。
func TestTwoFactorEnrollConfirm(t *testing.T) {
	harness := localEnv(t)
	service := NewTwoFactorService(harness.env)

	if status := service.Status(); !status.OK || status.Status.Enabled {
		t.Fatalf("初始状态应为未启用: %+v", status)
	}
	begin := service.Begin()
	if !begin.OK || begin.Secret == "" || begin.OTPAuth == "" {
		t.Fatalf("begin 应返回种子与 otpauth: %+v", begin)
	}
	if !strings.HasPrefix(begin.OTPAuth, "otpauth://totp/Chiron%3A") {
		t.Fatalf("otpauth 前缀不对: %s", begin.OTPAuth)
	}
	// 错误验证码必须被拒绝，且不落盘。
	if bad := service.Confirm("000000"); bad.OK || bad.Reason != "mismatch" {
		t.Fatalf("错误验证码必须拒绝: %+v", bad)
	}
	if harness.exists(twoFactorFileName) {
		t.Fatal("验证失败时不应写出 2FA 配置")
	}

	confirm := service.Confirm(totpAt(begin.Secret, testNow.Unix()))
	if !confirm.OK || len(confirm.RecoveryCodes) != recoveryCodeCount {
		t.Fatalf("confirm 应返回 %d 个恢复码: %+v", recoveryCodeCount, confirm)
	}
	if !harness.exists(twoFactorFileName) {
		t.Fatal("启用后必须写出 two-factor.bin")
	}
	raw := string(harness.readFile(t, twoFactorFileName))
	if strings.Contains(raw, begin.Secret) {
		t.Fatal("落盘的 2FA 配置里出现了明文种子")
	}
	// 恢复码原文不能落盘（只存 hash）。
	if strings.Contains(raw, confirm.RecoveryCodes[0]) {
		t.Fatal("恢复码原文不应落盘")
	}
	status := service.Status().Status
	if !status.Enabled || status.RecoveryCodesLeft != recoveryCodeCount || status.Unreadable {
		t.Fatalf("启用后的状态不对: %+v", status)
	}
	// 已启用时再次 begin 必须拒绝。
	if again := service.Begin(); again.OK || again.Reason != "already-enabled" {
		t.Fatalf("已启用时 begin 应返回 already-enabled: %+v", again)
	}
}

// TestTwoFactorEnabledPersistsAcrossRestart 覆盖「重开进程后仍启用」：状态从磁盘读回。
func TestTwoFactorEnabledPersistsAcrossRestart(t *testing.T) {
	harness := localEnv(t)
	_, secret, _ := enableTwoFactor(t, harness)

	restarted := NewTwoFactorService(harness.env)
	status := restarted.Status().Status
	if !status.Enabled {
		t.Fatal("重启后应仍处于启用状态")
	}
	// 新进程没有内存里的种子，但磁盘上有；解锁应能用新验证码通过。
	result := restarted.VerifyLockPassword(LockVerifyPayload{
		Password: "correct-horse",
		Token:    totpAt(secret, testNow.Unix()+totpStepSeconds),
	})
	if !result.OK {
		t.Fatalf("重启后解锁校验应通过: %+v", result)
	}
}

// TestTwoFactorLockVerifyFailurePaths 覆盖信任边界上的每一条拒绝分支。
func TestTwoFactorLockVerifyFailurePaths(t *testing.T) {
	t.Run("非本地模式", func(t *testing.T) {
		harness := newTestEnv(t)
		harness.writeConfig(t, `{"mode":"cloud"}`)
		result := NewTwoFactorService(harness.env).VerifyLockPassword(LockVerifyPayload{Password: "correct-horse"})
		if result.OK || result.Reason != "not-local" {
			t.Fatalf("cloud 模式必须拒绝解锁: %+v", result)
		}
	})

	t.Run("缺密码", func(t *testing.T) {
		service := NewTwoFactorService(localEnv(t).env)
		result := service.VerifyLockPassword(LockVerifyPayload{})
		if result.OK || result.Reason != "needs-password" {
			t.Fatalf("缺密码必须拒绝: %+v", result)
		}
	})

	t.Run("密码错误", func(t *testing.T) {
		service := NewTwoFactorService(localEnv(t).env)
		result := service.VerifyLockPassword(LockVerifyPayload{Password: "wrong"})
		if result.OK || result.Reason != "bad-credential" {
			t.Fatalf("密码错误必须拒绝: %+v", result)
		}
		if result.Account == "" {
			t.Fatal("拒绝结果应带上账户名，便于前端提示")
		}
	})

	t.Run("账户校验不可用", func(t *testing.T) {
		harness := newTestEnv(t, func(env *secureEnv) {
			env.account = accountVerifier{run: func(accountParts, string) (*logonVerdict, error) {
				return &logonVerdict{Code: 1311}, nil
			}}
		})
		harness.writeConfig(t, `{"mode":"local"}`)
		result := NewTwoFactorService(harness.env).VerifyLockPassword(LockVerifyPayload{Password: "whatever"})
		if result.OK || result.Reason != "verification-unavailable" {
			t.Fatalf("账户校验不可用应报 verification-unavailable: %+v", result)
		}
	})

	t.Run("缺第二因素", func(t *testing.T) {
		harness := localEnv(t)
		enableTwoFactor(t, harness)
		result := NewTwoFactorService(harness.env).VerifyLockPassword(LockVerifyPayload{Password: "correct-horse"})
		if result.OK || result.Reason != "needs-second-factor" {
			t.Fatalf("启用 2FA 后缺验证码必须拒绝: %+v", result)
		}
	})

	t.Run("验证码错误", func(t *testing.T) {
		harness := localEnv(t)
		enableTwoFactor(t, harness)
		service := NewTwoFactorService(harness.env)
		result := service.VerifyLockPassword(LockVerifyPayload{Password: "correct-horse", Token: "000000"})
		if result.OK || result.Reason != "mismatch" || result.Message != "验证码不正确" {
			t.Fatalf("错误验证码必须拒绝: %+v", result)
		}
	})

	t.Run("配置不可读", func(t *testing.T) {
		harness := localEnv(t)
		if err := writeFileForTest(harness, twoFactorFileName, []byte("corrupted-blob")); err != nil {
			t.Fatalf("准备损坏文件失败: %v", err)
		}
		service := NewTwoFactorService(harness.env)
		if !service.Status().Status.Unreadable {
			t.Fatal("损坏的配置应被判定为不可读")
		}
		result := service.VerifyLockPassword(LockVerifyPayload{Password: "correct-horse"})
		if result.OK || result.Reason != "second-factor-unreadable" {
			t.Fatalf("配置不可读必须拒绝解锁: %+v", result)
		}
		if result.Recoverable != "reset-two-factor" {
			t.Fatalf("应提示可恢复路径: %+v", result)
		}
	})
}

// TestTwoFactorReplayRejected 覆盖重放保护：同一个步长的验证码只能用一次。
func TestTwoFactorReplayRejected(t *testing.T) {
	harness := localEnv(t)
	service, secret, _ := enableTwoFactor(t, harness)

	// 启用时用掉的验证码属于当前步长，再来一次必须被判重放。
	replayed := service.VerifyLockPassword(LockVerifyPayload{
		Password: "correct-horse",
		Token:    totpAt(secret, testNow.Unix()),
	})
	if replayed.OK || replayed.Reason != "replayed" {
		t.Fatalf("同一步长的验证码重复使用必须拒绝: %+v", replayed)
	}
	if replayed.Message != "这个验证码刚用过，请等下一个" {
		t.Fatalf("提示文案应与源实现一致: %q", replayed.Message)
	}

	// 下一步长的验证码可以通过，且通过后再次使用被拒。
	next := totpAt(secret, testNow.Unix()+totpStepSeconds)
	if result := service.VerifyLockPassword(LockVerifyPayload{Password: "correct-horse", Token: next}); !result.OK {
		t.Fatalf("下一个验证码应通过: %+v", result)
	}
	if result := service.VerifyLockPassword(LockVerifyPayload{Password: "correct-horse", Token: next}); result.OK {
		t.Fatal("用过的验证码不能再通过")
	}
}

// TestTwoFactorRecoveryCodes 覆盖恢复码：可用一次、用完即失效、计数递减。
func TestTwoFactorRecoveryCodes(t *testing.T) {
	harness := localEnv(t)
	service, _, codes := enableTwoFactor(t, harness)

	result := service.VerifyLockPassword(LockVerifyPayload{Password: "correct-horse", Token: codes[0]})
	if !result.OK {
		t.Fatalf("恢复码应可用于解锁: %+v", result)
	}
	if left := service.Status().Status.RecoveryCodesLeft; left != recoveryCodeCount-1 {
		t.Fatalf("恢复码剩余数应为 %d，实际 %d", recoveryCodeCount-1, left)
	}
	if again := service.VerifyLockPassword(LockVerifyPayload{Password: "correct-horse", Token: codes[0]}); again.OK {
		t.Fatal("已使用的恢复码必须失效")
	}
}

// TestTwoFactorDisable 覆盖停用：必须验密码，失败不动配置。
func TestTwoFactorDisable(t *testing.T) {
	harness := localEnv(t)
	service, _, _ := enableTwoFactor(t, harness)

	if result := service.Disable(""); result.OK || result.Reason != "needs-password" {
		t.Fatalf("空密码必须拒绝: %+v", result)
	}
	if result := service.Disable("wrong"); result.OK || result.Reason != "bad-credential" {
		t.Fatalf("错误密码必须拒绝: %+v", result)
	}
	if !harness.exists(twoFactorFileName) {
		t.Fatal("验证失败时不应删除配置")
	}
	// 重复停用必须幂等（源实现的 A1 缺陷正是「重复调用抛错」）。
	if result := service.Disable("correct-horse"); !result.OK {
		t.Fatalf("正确密码应停用成功: %+v", result)
	}
	if result := service.Disable("correct-horse"); !result.OK {
		t.Fatalf("重复停用应仍然成功（幂等）: %+v", result)
	}
	if harness.exists(twoFactorFileName) {
		t.Fatal("停用后配置应被删除")
	}
}

// TestTwoFactorResetOnlyWhenUnreadable 覆盖重置的安全前提：状态正常不允许重置。
func TestTwoFactorResetOnlyWhenUnreadable(t *testing.T) {
	harness := localEnv(t)
	service, _, _ := enableTwoFactor(t, harness)

	normal := service.Reset()
	if normal.OK || normal.Reason != "not-unreadable" {
		t.Fatalf("状态正常时不允许重置: %+v", normal)
	}
	if !harness.exists(twoFactorFileName) {
		t.Fatal("拒绝重置时不应删除配置")
	}

	// 破坏文件 → 状态不可读 → 允许重置。
	if err := writeFileForTest(harness, twoFactorFileName, []byte("corrupted")); err != nil {
		t.Fatalf("准备损坏文件失败: %v", err)
	}
	reset := service.Reset()
	if !reset.OK || reset.Reason != "reset" {
		t.Fatalf("不可读状态应允许重置: %+v", reset)
	}
	if harness.exists(twoFactorFileName) {
		t.Fatal("重置后应删除损坏的配置")
	}
	if reset.Status.Enabled || reset.Status.Unreadable {
		t.Fatalf("重置后状态应回到干净的未启用: %+v", reset.Status)
	}
}

// TestTwoFactorRegenerateRecoveryCodes 覆盖重新生成恢复码：旧码立即失效。
func TestTwoFactorRegenerateRecoveryCodes(t *testing.T) {
	harness := localEnv(t)
	service, _, oldCodes := enableTwoFactor(t, harness)

	if result := service.RegenerateRecoveryCodes("wrong"); result.OK || result.Reason != "bad-credential" {
		t.Fatalf("错误密码必须拒绝: %+v", result)
	}
	fresh := service.RegenerateRecoveryCodes("correct-horse")
	if !fresh.OK || len(fresh.RecoveryCodes) != recoveryCodeCount {
		t.Fatalf("重新生成应返回新恢复码: %+v", fresh)
	}
	if fresh.RecoveryCodes[0] == oldCodes[0] {
		t.Fatal("重新生成后恢复码不应与旧码相同")
	}
	if result := service.VerifyLockPassword(LockVerifyPayload{Password: "correct-horse", Token: oldCodes[0]}); result.OK {
		t.Fatal("旧恢复码必须失效")
	}
}

// TestTwoFactorWriteFailureIsExplicit 覆盖写入失败：返回 ok=false 且不留半截配置。
func TestTwoFactorWriteFailureIsExplicit(t *testing.T) {
	harness := localEnv(t)
	harness.env.box = fakeBox{available: false} // 加密不可用 → 任何写盘都失败
	service := NewTwoFactorService(harness.env)

	begin := service.Begin()
	if !begin.OK {
		t.Fatalf("加密不可用时 begin 仍然只生成内存种子: %+v", begin)
	}
	confirm := service.Confirm(totpAt(begin.Secret, testNow.Unix()))
	if confirm.OK || confirm.Reason != "write-failed" {
		t.Fatalf("写盘失败必须显式返回 write-failed: %+v", confirm)
	}
	if harness.exists(twoFactorFileName) {
		t.Fatal("写盘失败时不应留下配置文件")
	}
	// 恢复码也不能「先给出去再失败」。
	if len(confirm.RecoveryCodes) != 0 {
		t.Fatalf("失败时不应返回恢复码: %v", confirm.RecoveryCodes)
	}
}

// TestAccountKeyNormalization 覆盖「拿不到账户名」时 begin/confirm 仍落在同一个键上。
func TestAccountKeyNormalization(t *testing.T) {
	if accountKey("") != "local" || accountKey("   ") != "local" {
		t.Fatal("空账户名应归一成 local（two-factor.cjs accountKey）")
	}
	if accountKey("CORP\\alice") != "CORP\\alice" {
		t.Fatal("非空账户名应原样保留")
	}
}

// TestTwoFactorNotLocalMode 覆盖非本地模式下 2FA 管理通道的拒绝面。
func TestTwoFactorNotLocalMode(t *testing.T) {
	harness := newTestEnv(t)
	harness.writeConfig(t, `{"mode":"cloud"}`)
	service := NewTwoFactorService(harness.env)

	if result := service.Begin(); result.OK || result.Reason != "not-local" {
		t.Fatalf("cloud 模式 begin 必须拒绝: %+v", result)
	}
	if result := service.Confirm("123456"); result.OK || result.Reason != "not-local" {
		t.Fatalf("cloud 模式 confirm 必须拒绝: %+v", result)
	}
	if result := service.Disable("correct-horse"); result.OK || result.Reason != "not-local" {
		t.Fatalf("cloud 模式 disable 必须拒绝: %+v", result)
	}
	if result := service.RegenerateRecoveryCodes("correct-horse"); result.OK || result.Reason != "not-local" {
		t.Fatalf("cloud 模式 regenerate 必须拒绝: %+v", result)
	}
	// 状态查询本身不写盘，允许在任意模式读。
	if status := service.Status(); !status.OK {
		t.Fatalf("状态查询应始终可用: %+v", status)
	}
}
