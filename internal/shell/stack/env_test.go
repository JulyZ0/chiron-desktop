package stack

// env_test.go：引擎开关的规范化与落盘、挂载依赖的清单与校验。

import (
	"context"
	"github.com/JulyZ0/chiron-desktop/internal/filehash"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNormalizeToggles(t *testing.T) {
	raw := map[string]any{
		"SUPERAGENT_TAKEOVER_ENABLED": true,
		"MEMORY_DISTILL_ENABLED":      "yes",
		"UNKNOWN_TOGGLE":              true, // 未知键丢弃
	}
	got := NormalizeToggles(raw)
	if len(got) != 2 || !got["SUPERAGENT_TAKEOVER_ENABLED"] || !got["MEMORY_DISTILL_ENABLED"] {
		t.Fatalf("规范化结果不对：%+v", got)
	}

	// 数字与字符串都要认；非法字符串丢弃。
	if value, ok := normalizeEngineValue("boolean", 1); !ok || !value {
		t.Fatal("1 应当认成 true")
	}
	if value, ok := normalizeEngineValue("boolean", "off"); !ok || value {
		t.Fatal("off 应当认成 false")
	}
	if _, ok := normalizeEngineValue("boolean", "maybe"); ok {
		t.Fatal("maybe 不该被接受")
	}
	if _, ok := normalizeEngineValue("string", "x"); ok {
		t.Fatal("非 boolean 类型应当直接丢弃")
	}
}

func TestTogglesToEnvAndMerge(t *testing.T) {
	env := TogglesToEnv(map[string]bool{
		"SUPERAGENT_TAKEOVER_ENABLED": true,
		"MEMORY_DISTILL_ENABLED":      false,
	})
	if env["SUPERAGENT_TAKEOVER_ENABLED"] != "true" || env["MEMORY_DISTILL_ENABLED"] != "false" {
		t.Fatalf("开关转环境变量不对：%+v", env)
	}
	merged := MergeIntoEnv(map[string]string{"A": "1"}, map[string]bool{"MEMORY_DISTILL_ENABLED": true})
	if merged["A"] != "1" || merged["MEMORY_DISTILL_ENABLED"] != "true" {
		t.Fatalf("合并结果不对：%+v", merged)
	}
}

func TestEngineEnvSettingsRoundTrip(t *testing.T) {
	dataDir := t.TempDir()
	if got := ReadEngineEnvSettings(dataDir); len(got) != 0 {
		t.Fatalf("没有文件时应当是空设置：%+v", got)
	}

	saved, err := WriteEngineEnvSettings(dataDir, map[string]bool{
		"SUPERAGENT_TAKEOVER_ENABLED": true,
		"NOT_A_TOGGLE":                true,
	})
	if err != nil {
		t.Fatalf("写设置失败：%v", err)
	}
	if len(saved) != 1 || !saved["SUPERAGENT_TAKEOVER_ENABLED"] {
		t.Fatalf("写回的设置没过滤未知键：%+v", saved)
	}

	body, err := os.ReadFile(EngineEnvPath(dataDir))
	if err != nil {
		t.Fatalf("读文件失败：%v", err)
	}
	if !strings.Contains(string(body), `"toggles"`) || !strings.HasSuffix(string(body), "\n") {
		t.Fatalf("落盘格式不对：%q", string(body))
	}

	read := ReadEngineEnvSettings(dataDir)
	if !read["SUPERAGENT_TAKEOVER_ENABLED"] {
		t.Fatalf("读回来的设置不对：%+v", read)
	}

	// 坏 JSON 当作空设置（源文件 catch 后返回 {}）。
	if err := os.WriteFile(EngineEnvPath(dataDir), []byte("{oops"), 0o644); err != nil {
		t.Fatalf("写坏文件失败：%v", err)
	}
	if got := ReadEngineEnvSettings(dataDir); len(got) != 0 {
		t.Fatalf("坏 JSON 应当当作空设置：%+v", got)
	}
}

func TestEngineToggleSpecs(t *testing.T) {
	if len(EngineToggles) != 2 {
		t.Fatalf("开关数量不对：%d", len(EngineToggles))
	}
	if EngineToggles[0].Env != "SUPERAGENT_TAKEOVER_ENABLED" || EngineToggles[0].Type != "boolean" {
		t.Fatalf("开关顺序/类型不对：%+v", EngineToggles[0])
	}
	if _, ok := toggleSpec("NOPE"); ok {
		t.Fatal("未知开关不该被认出来")
	}
}

func TestParseWinFspUninstall(t *testing.T) {
	sample := strings.Join([]string{
		"",
		"HKEY_LOCAL_MACHINE\\SOFTWARE\\Microsoft\\Windows\\CurrentVersion\\Uninstall\\WinFsp",
		"    DisplayName    REG_SZ    WinFsp 2023",
		"    DisplayVersion    REG_SZ    2.2.26323",
		"",
	}, "\r\n")
	name, version, ok := ParseWinFspUninstall(sample)
	if !ok || name != "WinFsp 2023" || version != "2.2.26323" {
		t.Fatalf("解析结果不对：%q %q %v", name, version, ok)
	}

	if _, _, ok := ParseWinFspUninstall("    DisplayName    REG_SZ    rclone\r\n"); ok {
		t.Fatal("非 WinFsp 应当返回 false")
	}
	if _, _, ok := ParseWinFspUninstall(""); ok {
		t.Fatal("空输出应当返回 false")
	}
}

func TestMountDepsUnsupportedPlatform(t *testing.T) {
	deps := NewMountDeps(MountDepsOptions{UserDataDir: t.TempDir(), Platform: "linux", Arch: "x64"})
	status := deps.Status(context.Background())
	if status.Supported {
		t.Fatal("linux 不该标记为支持")
	}
	if status.Rclone.Installed || status.WinFSP.Installed {
		t.Fatalf("不支持的平台不该报已安装：%+v", status)
	}
	result := deps.Install(context.Background(), "rclone")
	if result.OK || result.Reason != "unsupported-platform" {
		t.Fatalf("不支持的平台应当拒绝安装：%+v", result)
	}
}

func TestMountDepsGuards(t *testing.T) {
	deps := NewMountDeps(MountDepsOptions{UserDataDir: t.TempDir(), Platform: "win32", Arch: "x64"})
	if result := deps.Install(context.Background(), "bogus"); result.Reason != "unknown-dependency" {
		t.Fatalf("未知依赖应当被拒：%+v", result)
	}

	// 同一依赖并发安装只允许一个进场。
	deps.busy.Store("rclone", true)
	if result := deps.Install(context.Background(), "rclone"); result.Reason != "busy" {
		t.Fatalf("并发安装应当返回 busy：%+v", result)
	}
	deps.busy.Delete("rclone")
}

func TestMountDepsStatusReadsInstalledRclone(t *testing.T) {
	root := t.TempDir()
	deps := NewMountDeps(MountDepsOptions{UserDataDir: root, Platform: "win32", Arch: "x64"})
	if status := deps.Status(context.Background()); status.Rclone.Installed {
		t.Fatal("还没装就报已安装")
	}
	targetDir := filepath.Join(root, "deps", "rclone", MountDepManifest["rclone"].Version)
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		t.Fatalf("建目录失败：%v", err)
	}
	if err := os.WriteFile(filepath.Join(targetDir, "rclone.exe"), []byte("MZ"), 0o644); err != nil {
		t.Fatalf("写文件失败：%v", err)
	}
	status := deps.Status(context.Background())
	if !status.Rclone.Installed || status.Rclone.Path == "" {
		t.Fatalf("已安装的 rclone 没被识别：%+v", status.Rclone)
	}
	if status.Rclone.Version != MountDepManifest["rclone"].Version {
		t.Fatalf("版本字段不对：%+v", status.Rclone)
	}
}

func TestFindFileAndCopyTree(t *testing.T) {
	root := t.TempDir()
	nested := filepath.Join(root, "a", "b", "c")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatalf("建目录失败：%v", err)
	}
	target := filepath.Join(nested, "Rclone.EXE")
	if err := os.WriteFile(target, []byte("bin"), 0o644); err != nil {
		t.Fatalf("写文件失败：%v", err)
	}
	if got := findFile(root, "rclone.exe"); got != target {
		t.Fatalf("findFile 结果不对：%s", got)
	}
	if got := findFile(root, "missing.exe"); got != "" {
		t.Fatalf("找不到时应当返回空：%s", got)
	}

	dst := t.TempDir()
	if err := copyTreeContents(filepath.Join(root, "a"), dst); err != nil {
		t.Fatalf("复制失败：%v", err)
	}
	copied := filepath.Join(dst, "b", "c", "Rclone.EXE")
	if _, err := os.Stat(copied); err != nil {
		t.Fatalf("复制后的文件不存在：%v", err)
	}
}

func TestSHA256File(t *testing.T) {
	path := filepath.Join(t.TempDir(), "blob")
	if err := os.WriteFile(path, []byte("chiron"), 0o644); err != nil {
		t.Fatalf("写文件失败：%v", err)
	}
	digest, err := filehash.SHA256File(path)
	if err != nil {
		t.Fatalf("算哈希失败：%v", err)
	}
	if len(digest) != 64 {
		t.Fatalf("sha256 长度不对：%s", digest)
	}
	if _, err := filehash.SHA256File(filepath.Join(t.TempDir(), "absent")); err == nil {
		t.Fatal("不存在的文件应当报错")
	}
}

func TestRunRawCommand(t *testing.T) {
	stdout, _, ok := runRawCommand(context.Background(), helperExecutable(t),
		[]string{"-m", "app.stream"}, 5*time.Second)
	if !ok {
		t.Fatal("helper 应当成功")
	}
	if !strings.Contains(stdout, "line-1") {
		t.Fatalf("stdout 没抓到：%q", stdout)
	}

	if _, _, ok := runRawCommand(context.Background(), "chiron-definitely-missing-binary",
		nil, 5*time.Second); ok {
		t.Fatal("不存在的命令不该报成功")
	}
}
