package isolation

import (
	"fmt"
	"os"
	"runtime"
	"strings"
	"testing"
)

func TestAppContainerName(t *testing.T) {
	cases := []struct{ in, want string }{
		{"default", "chiron-sandbox-default"},
		{"", "chiron-sandbox-default"},
		{"   ", "chiron-sandbox-default"},
		{"a b/c", "chiron-sandbox-abc"},
		{"keep-_both", "chiron-sandbox-keep-_both"},
		// 非 ASCII 全部过滤掉：名字要进 SID 与路径，限制为 ASCII 更安全。
		{"üñî", "chiron-sandbox-default"},
		{"---", "chiron-sandbox----"},
	}
	for _, c := range cases {
		if got := AppContainerName(c.in); got != c.want {
			t.Errorf("AppContainerName(%q) = %q，期望 %q", c.in, got, c.want)
		}
	}
}

// 真实创建 AppContainer 配置文件。失败时 skip 而不是 fail：创建需要相应权限，
// 在没有沙箱权限的机器上失败是环境问题，不是代码问题。
func TestEnsureAppContainerRoundTrip(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("AppContainer 只在 Windows 上存在")
	}
	name := AppContainerName(fmt.Sprintf("gotest-%d", os.Getpid()))

	sid, err := EnsureAppContainer(name)
	if err != nil {
		t.Skipf("创建 AppContainer 失败（环境权限）：%v", err)
	}
	defer func() { _ = DeleteAppContainer(name) }()

	if !strings.HasPrefix(sid, "S-1-15-2-") {
		t.Fatalf("AppContainer SID 应以 S-1-15-2- 开头，实际 %q", sid)
	}

	// 已存在时必须走 Derive 分支并拿到同一个 SID——沙箱重启就靠这条沿用旧 ACL。
	again, err := EnsureAppContainer(name)
	if err != nil {
		t.Fatalf("重复 EnsureAppContainer 失败：%v", err)
	}
	if again != sid {
		t.Fatalf("重复创建应返回同一 SID：%q vs %q", sid, again)
	}
}

func TestEnsureAppContainerRejectsEmptyName(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("AppContainer 只在 Windows 上存在")
	}
	if _, err := EnsureAppContainer(""); err == nil {
		t.Fatal("空名字必须报错")
	}
}

func TestGrantAppContainerPathRejectsEmptySID(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("icacls 只在 Windows 上")
	}
	if err := GrantAppContainerPath("", os.TempDir(), true); err == nil {
		t.Fatal("空 SID 必须报错")
	}
	if err := RemoveAppContainerPath("", os.TempDir()); err == nil {
		t.Fatal("空 SID 必须报错")
	}
}

func TestCurrentUserPrincipal(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("whoami 只在 Windows 上")
	}
	name, err := CurrentUserPrincipal()
	if err != nil {
		t.Skipf("whoami 不可用：%v", err)
	}
	if strings.TrimSpace(name) == "" {
		t.Fatal("当前用户主体名不应为空")
	}
}
