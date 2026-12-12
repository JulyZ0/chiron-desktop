//go:build windows

package isolation

import (
	"errors"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

// TestRestrictedTokenIsNotElevated 验证 DISABLE_MAX_PRIVILEGE 的核心效果。
//
// 不能只用 TokenElevation 判断：它表达的是「令牌以提升后的身份运行」。
// 从**已提权**进程派生的受限令牌仍会报告 elevated=true（GitHub Actions 的
// Windows runner 就是管理员）。所以这里验证受限令牌的实际效果：
//
//  1. 令牌确实是 restricted token；
//  2. 普通用户环境下 TokenElevation 必须为 false；
//  3. 源进程本身已提权时，特权数量必须严格少于源令牌——直接证明
//     DISABLE_MAX_PRIVILEGE 把特权剥掉了。
func TestRestrictedTokenIsNotElevated(t *testing.T) {
	sourceElevated, _ := IsCurrentProcessElevated()

	rt, err := CreateRestrictedToken()
	if err != nil {
		t.Skipf("创建受限令牌失败（环境不支持）：%v", err)
	}
	defer func() { _ = rt.Close() }()

	restricted, err := rt.Token.IsRestricted()
	if err != nil {
		t.Fatalf("读受限状态失败：%v", err)
	}
	if !restricted {
		t.Fatal("令牌不是受限令牌——restricting SID 没生效")
	}

	elevated, err := TokenElevated(rt.Token)
	if err != nil {
		t.Fatalf("读受限令牌的提权状态失败：%v", err)
	}
	if !elevated {
		return
	}
	if !sourceElevated {
		t.Fatal("受限令牌仍处于提权状态——DISABLE_MAX_PRIVILEGE 没生效")
	}

	sourceCount, err := tokenPrivilegeCount(windows.GetCurrentProcessToken())
	if err != nil {
		t.Fatalf("读源令牌特权失败：%v", err)
	}
	restrictedCount, err := tokenPrivilegeCount(rt.Token)
	if err != nil {
		t.Fatalf("读受限令牌特权失败：%v", err)
	}
	if restrictedCount >= sourceCount {
		t.Fatalf("受限令牌仍有 %d 项特权（源令牌 %d 项）——DISABLE_MAX_PRIVILEGE 没生效",
			restrictedCount, sourceCount)
	}
}

// tokenPrivilegeCount 返回令牌的 TOKEN_PRIVILEGES.PrivilegeCount。
//
// 只用于测试：DISABLE_MAX_PRIVILEGE 的效果是「特权被删掉」，
// 数量变化足以发现标志位被误删的回归。
func tokenPrivilegeCount(token windows.Token) (int, error) {
	var need uint32
	err := windows.GetTokenInformation(token, windows.TokenPrivileges, nil, 0, &need)
	if err != nil && !errors.Is(err, windows.ERROR_INSUFFICIENT_BUFFER) {
		return 0, err
	}
	if need == 0 {
		return 0, nil
	}
	buf := make([]byte, need)
	if err := windows.GetTokenInformation(
		token, windows.TokenPrivileges, &buf[0], need, &need); err != nil {
		return 0, err
	}
	return int(*(*uint32)(unsafe.Pointer(&buf[0]))), nil
}
