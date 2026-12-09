package isolation

import (
	"os"
	"runtime"
	"strings"
	"testing"
)

func TestCurrentUserSID(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("SID 只在 Windows 上存在")
	}
	sid, err := CurrentUserSID()
	if err != nil {
		t.Fatalf("CurrentUserSID 失败：%v", err)
	}
	if !strings.HasPrefix(sid, "S-1-") {
		t.Fatalf("用户 SID 应以 S-1- 开头，实际 %q", sid)
	}
}

func TestProcessIdentityOfSelf(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("进程令牌只在 Windows 上")
	}
	sid, elevated, err := ProcessIdentity(os.Getpid())
	if err != nil {
		t.Fatalf("ProcessIdentity(self) 失败：%v", err)
	}
	own, err := CurrentUserSID()
	if err != nil {
		t.Fatalf("CurrentUserSID 失败：%v", err)
	}
	if sid != own {
		t.Fatalf("同一进程的用户 SID 应一致：%q vs %q", sid, own)
	}

	ownElevated, err := IsCurrentProcessElevated()
	if err != nil {
		t.Fatalf("IsCurrentProcessElevated 失败：%v", err)
	}
	if elevated != ownElevated {
		t.Fatalf("提权状态应一致：%v vs %v", elevated, ownElevated)
	}
}

func TestProcessIdentityRejectsBadPID(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("进程令牌只在 Windows 上")
	}
	if _, _, err := ProcessIdentity(0); err == nil {
		t.Fatal("pid=0 必须报错")
	}
	// 一个几乎不可能存在的 pid：必须报错而不是返回空身份。
	if _, _, err := ProcessIdentity(0x7FFFFFFF); err == nil {
		t.Fatal("不存在的进程必须报错")
	}
}

func TestProcessCreationTime(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("进程时间只在 Windows 上")
	}
	created, err := ProcessCreationTime(os.Getpid())
	if err != nil {
		t.Fatalf("ProcessCreationTime 失败：%v", err)
	}
	if created == 0 {
		t.Fatal("创建时间不应为 0")
	}
	// 连读两次必须一致：这是防 PID 复用的依据。
	again, err := ProcessCreationTime(os.Getpid())
	if err != nil {
		t.Fatalf("第二次读取失败：%v", err)
	}
	if again != created {
		t.Fatalf("同一进程的创建时间应稳定：%d vs %d", created, again)
	}
}

func TestIsAdministratorIdentity(t *testing.T) {
	cases := []struct {
		sid      string
		elevated bool
		want     bool
	}{
		{"S-1-5-21-1-2-3-500", false, true},   // 内置 Administrator
		{"S-1-5-21-1-2-3-1001", false, false}, // 普通用户
		{"S-1-5-21-1-2-3-1001", true, true},   // 已提权
		{"", false, false},
		{"", true, true},
	}
	for _, c := range cases {
		if got := IsAdministratorIdentity(c.sid, c.elevated); got != c.want {
			t.Errorf("IsAdministratorIdentity(%q, %v) = %v，期望 %v", c.sid, c.elevated, got, c.want)
		}
	}
}
