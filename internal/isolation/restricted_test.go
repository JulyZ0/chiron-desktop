package isolation

import (
	"runtime"
	"testing"
)

func TestCreateRestrictedToken(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("受限令牌只在 Windows 上")
	}
	rt, err := CreateRestrictedToken()
	if err != nil {
		t.Skipf("创建受限令牌失败（环境不支持）：%v", err)
	}
	defer func() { _ = rt.Close() }()

	if rt.Token == 0 {
		t.Fatal("令牌句柄不应为 0")
	}
	if rt.SID != SyntheticSID {
		t.Fatalf("合成 SID 应为 %q，实际 %q", SyntheticSID, rt.SID)
	}
}

// DISABLE_MAX_PRIVILEGE 的核心效果：受限令牌不能再是提权的。
// 如果这条不成立，整个沙箱假设就塌了。
func TestRestrictedTokenIsNotElevated(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("受限令牌只在 Windows 上")
	}
	rt, err := CreateRestrictedToken()
	if err != nil {
		t.Skipf("创建受限令牌失败（环境不支持）：%v", err)
	}
	defer func() { _ = rt.Close() }()

	elevated, err := TokenElevated(rt.Token)
	if err != nil {
		t.Fatalf("读受限令牌的提权状态失败：%v", err)
	}
	if elevated {
		t.Fatal("受限令牌仍处于提权状态——DISABLE_MAX_PRIVILEGE 没生效")
	}
}

// 受限令牌的用户 SID 必须与原令牌一致：它剥的是特权与写权限，不是身份。
func TestRestrictedTokenKeepsUserIdentity(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("受限令牌只在 Windows 上")
	}
	own, err := CurrentUserSID()
	if err != nil {
		t.Skipf("取当前 SID 失败：%v", err)
	}
	rt, err := CreateRestrictedToken()
	if err != nil {
		t.Skipf("创建受限令牌失败（环境不支持）：%v", err)
	}
	defer func() { _ = rt.Close() }()

	sid, err := TokenUserSID(rt.Token)
	if err != nil {
		t.Fatalf("读受限令牌的用户 SID 失败：%v", err)
	}
	if sid != own {
		t.Fatalf("受限令牌应保留原用户身份：%q vs %q", sid, own)
	}
}

func TestRestrictedTokenCloseIsIdempotent(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("受限令牌只在 Windows 上")
	}
	rt, err := CreateRestrictedToken()
	if err != nil {
		t.Skipf("创建受限令牌失败（环境不支持）：%v", err)
	}
	if err := rt.Close(); err != nil {
		t.Fatalf("首次 Close 失败：%v", err)
	}
	if err := rt.Close(); err != nil {
		t.Fatalf("重复 Close 应返回 nil，实际 %v", err)
	}
	// nil 接收者也要安全
	var nilRT *RestrictedToken
	if err := nilRT.Close(); err != nil {
		t.Fatalf("nil Close 应返回 nil，实际 %v", err)
	}
}

func TestSyntheticSIDConstant(t *testing.T) {
	// 与 win_token.py:17 一致。改它等于改 ACL 授权目标。
	if SyntheticSID != "S-1-0-0" {
		t.Fatalf("SyntheticSID 应为 S-1-0-0，实际 %q", SyntheticSID)
	}
}
