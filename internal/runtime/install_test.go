package runtime

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// serveZip 起一个只提供某个 zip 的测试服务器，返回 URL 与内容哈希。
func serveZip(t *testing.T, entries map[string]string) (string, string, int64) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "payload.zip")
	writeZip(t, path, entries)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", itoa(int64(len(raw))))
		_, _ = w.Write(raw)
	}))
	t.Cleanup(server.Close)
	return server.URL + "/payload.zip", hex.EncodeToString(sum[:]), int64(len(raw))
}

func itoa(value int64) string {
	if value == 0 {
		return "0"
	}
	var digits []byte
	for value > 0 {
		digits = append([]byte{byte('0' + value%10)}, digits...)
		value /= 10
	}
	return string(digits)
}

func TestInstallDownloadsVerifiesAndReuses(t *testing.T) {
	url, sum, size := serveZip(t, map[string]string{
		"cpython-3.12.9/python.exe": "MZ",
		"cpython-3.12.9/Lib/os.py":  "print(1)",
	})
	prefix := t.TempDir()
	spec := Spec{
		Kind: KindPython, Version: "3.12.9", Platform: "windows-x86_64",
		URL: url, SHA256: sum, SizeBytes: size,
		Root: "cpython-3.12.9", Entry: "python.exe", PathDirs: []string{"."},
	}

	var progressCalls int
	result, err := Install(context.Background(), spec, InstallOptions{
		Prefix:   prefix,
		Progress: func(received, total int64) { progressCalls++ },
	})
	if err != nil {
		t.Fatalf("安装失败：%v", err)
	}
	if result.Reused {
		t.Fatal("首次安装不该标记为复用")
	}
	if _, statErr := os.Stat(result.EntryPath); statErr != nil {
		t.Fatalf("入口不存在：%v", statErr)
	}
	if progressCalls == 0 {
		t.Fatal("应当有进度回调")
	}

	// 第二次：复用，不再下载
	result2, err := Install(context.Background(), spec, InstallOptions{Prefix: prefix})
	if err != nil {
		t.Fatalf("第二次安装失败：%v", err)
	}
	if !result2.Reused {
		t.Fatal("已安装应当复用")
	}
	if result2.EntryPath != result.EntryPath {
		t.Fatalf("路径应一致：%q ≠ %q", result2.EntryPath, result.EntryPath)
	}
}

func TestInstallRejectsBadChecksum(t *testing.T) {
	url, _, size := serveZip(t, map[string]string{"root/python.exe": "MZ"})
	prefix := t.TempDir()
	spec := Spec{
		Kind: KindPython, Version: "3.12.9",
		URL: url, SHA256: "0000000000000000000000000000000000000000000000000000000000000000",
		SizeBytes: size, Root: "root", Entry: "python.exe",
	}
	if _, err := Install(context.Background(), spec, InstallOptions{Prefix: prefix}); err == nil {
		t.Fatal("校验和不符应当报错")
	}
	// 关键：失败后不留任何运行时目录
	target := NewLayout(prefix).Dir(KindPython, "3.12.9")
	if _, statErr := os.Stat(target); statErr == nil {
		t.Fatalf("校验失败不该留下目录：%s", target)
	}
}

func TestInstallRejectsMissingEntry(t *testing.T) {
	url, sum, size := serveZip(t, map[string]string{"root/other.txt": "x"})
	prefix := t.TempDir()
	spec := Spec{
		Kind: KindPython, Version: "3.12.9", URL: url, SHA256: sum, SizeBytes: size,
		Root: "root", Entry: "python.exe",
	}
	_, err := Install(context.Background(), spec, InstallOptions{Prefix: prefix})
	if err == nil {
		t.Fatal("解包后找不到入口应当报错")
	}
	if _, statErr := os.Stat(NewLayout(prefix).Dir(KindPython, "3.12.9")); statErr == nil {
		t.Fatal("失败不该留下目标目录")
	}
}

func TestInstallRejectsOversizeDeclared(t *testing.T) {
	url, sum, _ := serveZip(t, map[string]string{"root/python.exe": "MZ"})
	spec := Spec{
		Kind: KindPython, Version: "3.12.9", URL: url, SHA256: sum,
		SizeBytes: 10 << 20, Root: "root", Entry: "python.exe",
	}
	if _, err := Install(context.Background(), spec, InstallOptions{
		Prefix: t.TempDir(), MaxBytes: 1 << 10,
	}); err == nil {
		t.Fatal("清单声明超过上限时应当提前报错")
	}
}

func TestInstallRequiresPrefix(t *testing.T) {
	spec := Spec{Kind: KindNode, Version: "22.11.0", URL: "https://x/y.zip",
		SHA256: "abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789",
		Entry:  "node.exe"}
	if _, err := Install(context.Background(), spec, InstallOptions{}); err == nil {
		t.Fatal("没有 prefix 应当报错")
	}
}

func TestInstallRejectsSymlinkEntry(t *testing.T) {
	dir := t.TempDir()
	archive := filepath.Join(dir, "link.zip")
	writeZipWithSymlink(t, archive)
	if err := ExtractZip(archive, filepath.Join(dir, "out")); err == nil {
		t.Fatal("符号链接应当被拒绝")
	}
}

func TestInstallSupportsJDKStyleLayout(t *testing.T) {
	// JDK 的形态：entry 在 bin/ 下、根目录里还有 include/ 与 lib/
	url, sum, size := serveZip(t, map[string]string{
		"jdk-21.0.5/bin/java.exe":  "MZ",
		"jdk-21.0.5/include/jni.h": "x",
		"jdk-21.0.5/lib/modules":   "x",
	})
	prefix := t.TempDir()
	spec := Spec{
		Kind: KindJDK, Version: "21.0.5+11", URL: url, SHA256: sum, SizeBytes: size,
		Root: "jdk-21.0.5", Entry: "bin/java.exe", PathDirs: []string{"bin"},
		Env: map[string]string{"JAVA_HOME": "{root}"},
	}
	result, err := Install(context.Background(), spec, InstallOptions{Prefix: prefix})
	if err != nil {
		t.Fatalf("JDK 安装失败：%v", err)
	}
	if filepath.Base(result.EntryPath) != "java.exe" {
		t.Fatalf("入口不对：%s", result.EntryPath)
	}
	// 版本号里的 `+` 变成目录名里的 `_`
	if filepath.Base(result.Dir) != "21.0.5_11" {
		t.Fatalf("目录名不对：%s", result.Dir)
	}
	dirs := spec.PathDirsFromRoot(result.Dir)
	if len(dirs) != 1 || filepath.Base(dirs[0]) != "bin" {
		t.Fatalf("PATH 目录不对：%v", dirs)
	}
}
