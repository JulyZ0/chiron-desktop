package tools

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestIsolationPolicyConstants(t *testing.T) {
	// 与 isolation_policy.py:10-12 一致
	if NetworkEnvKey != "isolation_network_policy" {
		t.Fatalf("网络策略环境变量名不对：%q", NetworkEnvKey)
	}
	if CredentialEnvKey != "isolation_credential_policy" {
		t.Fatalf("凭据策略环境变量名不对：%q", CredentialEnvKey)
	}
	if GitNetworkEnvKey != "isolation_git_network_policy" {
		t.Fatalf("git 网络策略环境变量名不对：%q", GitNetworkEnvKey)
	}
	if NetworkDefault != "default" || NetworkOffline != "offline" {
		t.Fatalf("策略取值不对：%q %q", NetworkDefault, NetworkOffline)
	}
}

func TestSandboxRootFromEnv(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(SandboxRootEnv, dir)

	got := SandboxRoot()
	if got != filepath.Clean(dir) {
		t.Fatalf("应使用环境变量，实际 %q", got)
	}
}

func TestSandboxRootDefault(t *testing.T) {
	t.Setenv(SandboxRootEnv, "")

	got := SandboxRoot()
	if !strings.HasSuffix(got, "chiron-sandbox") {
		t.Fatalf("默认值应以 chiron-sandbox 结尾，实际 %q", got)
	}
}

func TestSandboxDir(t *testing.T) {
	root := t.TempDir()

	got := SandboxDir(root, "tenant-a", "user-b")
	want := filepath.Join(root, "tenant-a", "user-b")
	if got != want {
		t.Fatalf("应拼出正确路径：%q", got)
	}

	// 空值用占位名
	got = SandboxDir(root, "", "")
	if !strings.HasSuffix(got, filepath.Join("default", "anonymous")) {
		t.Fatalf("空值应用占位名，实际 %q", got)
	}
}

// 租户/用户名里的路径分隔符要处理：一个叫 `../..` 的租户名会让目录跑到根上。
func TestSandboxDirSanitizesSegments(t *testing.T) {
	root := t.TempDir()

	got := SandboxDir(root, "../../etc", "a/b")
	if strings.Contains(got, "..") {
		t.Fatalf("不该保留 ..：%q", got)
	}
	if strings.Contains(filepath.Base(filepath.Dir(got)), string(filepath.Separator)) {
		t.Fatalf("不该保留分隔符：%q", got)
	}
	// 必须仍在 root 之下
	rel, err := filepath.Rel(root, got)
	if err != nil || strings.HasPrefix(rel, "..") {
		t.Fatalf("应仍在 root 之下：%q", got)
	}
}

// ---------- SafeJoin ----------

func TestSafeJoinNormal(t *testing.T) {
	base := t.TempDir()

	got, err := SafeJoin(base, "sub/file.txt")
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	want := filepath.Join(base, "sub", "file.txt")
	if got != want {
		t.Fatalf("路径不对：%q 期望 %q", got, want)
	}
}

// `..` 必须被 resolve 之后才发现越界：字面上 `base/a/../../../etc` 以 base 开头。
func TestSafeJoinRejectsParentTraversal(t *testing.T) {
	base := t.TempDir()

	cases := []string{
		"../outside.txt",
		"sub/../../outside.txt",
		"a/b/../../../outside.txt",
	}
	for _, rel := range cases {
		if _, err := SafeJoin(base, rel); err == nil {
			t.Errorf("%q 应被拒", rel)
		}
	}
}

// 用名单做前缀比较：`/sandbox-evil` 以 `/sandbox` 开头但不是它的子目录。
func TestSafeJoinRejectsSiblingPrefixEscape(t *testing.T) {
	parent := t.TempDir()
	base := filepath.Join(parent, "sandbox")
	sibling := filepath.Join(parent, "sandbox-evil")

	if err := os.MkdirAll(base, 0o755); err != nil {
		t.Fatalf("准备失败：%v", err)
	}
	if err := os.MkdirAll(sibling, 0o755); err != nil {
		t.Fatalf("准备失败：%v", err)
	}

	// 试图跳出到兄弟目录
	if _, err := SafeJoin(base, "../sandbox-evil/file.txt"); err == nil {
		t.Fatal("兄弟目录逃逸应被拒")
	}
}

func TestSafeJoinAcceptsAbsoluteInside(t *testing.T) {
	base := t.TempDir()
	inside := filepath.Join(base, "file.txt")

	got, err := SafeJoin(base, inside)
	if err != nil {
		t.Fatalf("base 之内的绝对路径应被接受：%v", err)
	}
	if got != filepath.Clean(inside) {
		t.Fatalf("路径不对：%q", got)
	}
}

// base 之外的绝对路径必须拒绝。
func TestSafeJoinRejectsAbsoluteOutside(t *testing.T) {
	base := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside.txt")

	if _, err := SafeJoin(base, outside); err == nil {
		t.Fatal("base 之外的绝对路径应被拒")
	}
}

func TestSafeJoinEmptyRel(t *testing.T) {
	base := t.TempDir()
	got, err := SafeJoin(base, "")
	if err != nil {
		t.Fatalf("空路径应解析成 base 本身：%v", err)
	}
	if filepath.Clean(got) != filepath.Clean(base) {
		t.Fatalf("应为 base，实际 %q", got)
	}
}

// 反斜杠路径要能处理（Windows 风格输入在 Unix 上也要一致）。
func TestSafeJoinBackslashInput(t *testing.T) {
	base := t.TempDir()
	got, err := SafeJoin(base, "sub\\file.txt")
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	want := filepath.Join(base, "sub", "file.txt")
	if got != want {
		t.Fatalf("路径不对：%q 期望 %q", got, want)
	}
}

// ---------- RaiseIfOutside ----------

func TestRaiseIfOutside(t *testing.T) {
	base := filepath.Join(string(filepath.Separator), "sandbox")

	// 同一路径
	if err := RaiseIfOutside(base, base, "x"); err != nil {
		t.Fatalf("同一路径不该报错：%v", err)
	}
	// 子路径
	if err := RaiseIfOutside(base, filepath.Join(base, "a", "b"), "x"); err != nil {
		t.Fatalf("子路径不该报错：%v", err)
	}
	// 父路径
	if err := RaiseIfOutside(base, filepath.Join(string(filepath.Separator), "other"), "x"); err == nil {
		t.Fatal("父路径应报错")
	}
	// 兄弟前缀（经典逃逸）
	if err := RaiseIfOutside(base, base+"-evil", "x"); err == nil {
		t.Fatal("兄弟前缀应报错")
	}
}

// Windows 上大小写不同的同一路径不该被判成逃逸。
func TestRaiseIfOutsideCaseInsensitiveOnWindows(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("只在 Windows 上验证大小写归一")
	}
	base := `C:\Sandbox`
	target := `c:\sandbox\file.txt`
	if err := RaiseIfOutside(base, target, "x"); err != nil {
		t.Fatalf("大小写不同不该判逃逸：%v", err)
	}
}

// ---------- 环境构造 ----------

func TestSandboxedEnvAllowlist(t *testing.T) {
	baseEnv := map[string]string{
		"PATH":       "/usr/bin",
		"SYSTEMROOT": "/sys",
		"HOME":       "/home/user",
		"SECRET_KEY": "should-be-dropped",
		"RANDOM_VAR": "should-be-dropped",
	}

	env := SandboxedEnv(EnvOptions{BaseEnv: baseEnv, Workspace: "/sandbox/ws"})

	if env["PATH"] != "/usr/bin" {
		t.Fatalf("白名单内的应保留：%v", env["PATH"])
	}
	// 白名单外的必须剔除
	if _, ok := env["SECRET_KEY"]; ok {
		t.Fatal("白名单外的变量不该保留")
	}
	if _, ok := env["RANDOM_VAR"]; ok {
		t.Fatal("白名单外的变量不该保留")
	}
}

// PYTHONPATH 能让子进程加载任意目录的模块，等于绕过整个沙箱。
func TestSandboxedEnvDropsPythonInjection(t *testing.T) {
	baseEnv := map[string]string{
		"PATH":          "/usr/bin",
		"PYTHONPATH":    "/evil/modules",
		"PYTHONHOME":    "/evil/home",
		"PYTHONSTARTUP": "/evil/startup.py",
	}

	env := SandboxedEnv(EnvOptions{BaseEnv: baseEnv, Workspace: "/ws"})

	for _, key := range pythonInjectionKeys {
		if _, ok := env[key]; ok {
			t.Errorf("%s 必须被剔除", key)
		}
	}
}

// 代理变量不剔除的话，子进程会走宿主机代理绕过网络策略。
func TestSandboxedEnvDropsProxy(t *testing.T) {
	baseEnv := map[string]string{"PATH": "/usr/bin"}
	for _, key := range proxyEnvKeys {
		baseEnv[key] = "http://proxy:8080"
	}

	env := SandboxedEnv(EnvOptions{BaseEnv: baseEnv, Workspace: "/ws"})

	for _, key := range proxyEnvKeys {
		if _, ok := env[key]; ok {
			t.Errorf("%s 必须被剔除", key)
		}
	}
}

func TestSandboxedEnvOverrides(t *testing.T) {
	env := SandboxedEnv(EnvOptions{
		BaseEnv:   map[string]string{"HOME": "/real-home", "TEMP": "/real-temp"},
		Workspace: "/sandbox/ws",
		TmpDir:    "/sandbox/tmp",
	})

	if env["HOME"] != "/sandbox/ws" {
		t.Fatalf("HOME 应指向工作区，实际 %q", env["HOME"])
	}
	if env["USERPROFILE"] != "/sandbox/ws" {
		t.Fatalf("USERPROFILE 应指向工作区，实际 %q", env["USERPROFILE"])
	}
	if env["TEMP"] != "/sandbox/tmp" || env["TMP"] != "/sandbox/tmp" {
		t.Fatalf("TEMP/TMP 应指向沙箱临时目录：%q %q", env["TEMP"], env["TMP"])
	}
	// 沙箱里不该有全局副作用
	if env["CHIRON_TOOLS_SKIP_REGISTRY"] != "1" {
		t.Fatal("应设置跳过注册表初始化")
	}
}

func TestSandboxedEnvNetworkPolicy(t *testing.T) {
	// 显式策略
	env := SandboxedEnv(EnvOptions{BaseEnv: map[string]string{}, NetworkPolicy: NetworkOffline})
	if env[NetworkEnvKey] != NetworkOffline {
		t.Fatalf("策略不对：%q", env[NetworkEnvKey])
	}

	// 未指定时用默认
	env = SandboxedEnv(EnvOptions{BaseEnv: map[string]string{}})
	if env[NetworkEnvKey] != NetworkDefault {
		t.Fatalf("应为默认策略：%q", env[NetworkEnvKey])
	}
}

// ---------- fail-closed ----------

// 策略读不到时退到 offline 而不是 default。
// 读不到说明某个环节坏了，此时放行网络等于在最需要限制的时候取消了限制。
func TestResolveNetworkPolicyFailsClosed(t *testing.T) {
	if got := ResolveNetworkPolicy(false, ""); got != NetworkOffline {
		t.Fatalf("策略未知时应 offline，实际 %q", got)
	}
	// 即使传了一个看起来正常的当前值，未知时也要 offline
	if got := ResolveNetworkPolicy(false, NetworkDefault); got != NetworkOffline {
		t.Fatalf("策略未知时应忽略当前值，实际 %q", got)
	}

	// 已知时空值用默认
	if got := ResolveNetworkPolicy(true, ""); got != NetworkDefault {
		t.Fatalf("已知且为空应 default，实际 %q", got)
	}
	// 已知且非空时原样
	if got := ResolveNetworkPolicy(true, NetworkOffline); got != NetworkOffline {
		t.Fatalf("应保留原值，实际 %q", got)
	}
}

func TestIsOffline(t *testing.T) {
	if !IsOffline(NetworkOffline) {
		t.Fatal("offline 应识别")
	}
	if IsOffline(NetworkDefault) {
		t.Fatal("default 不该识别为离线")
	}
}

func TestWrapEscape(t *testing.T) {
	if WrapEscape(nil) != nil {
		t.Fatal("nil 应返回 nil")
	}
	err := WrapEscape(errors.New("boom"))
	if !errors.Is(err, ErrPathEscape) {
		t.Fatalf("应可 errors.Is 到 ErrPathEscape：%v", err)
	}
}
