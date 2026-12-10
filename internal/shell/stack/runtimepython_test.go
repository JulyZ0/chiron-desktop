package stack

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestParseRuntimePythonManifest(t *testing.T) {
	good := []byte(`{"version":"3.14.4","platform":"win32-x64","url":"https://x/py.zip",
		"sha256":"` + strings.Repeat("a", 64) + `","entry":"cpython/python.exe"}`)
	manifest, err := ParseRuntimePythonManifest(good)
	if err != nil {
		t.Fatalf("合法清单应当通过：%v", err)
	}
	if manifest.Version != "3.14.4" || manifest.Entry != "cpython/python.exe" {
		t.Fatalf("字段解析不对：%+v", manifest)
	}

	cases := map[string]string{
		"缺 version": `{"url":"u","sha256":"` + strings.Repeat("a", 64) + `","entry":"e"}`,
		"缺 url":     `{"version":"1","sha256":"` + strings.Repeat("a", 64) + `","entry":"e"}`,
		"sha 太短":    `{"version":"1","url":"u","sha256":"abc","entry":"e"}`,
		"缺 entry":   `{"version":"1","url":"u","sha256":"` + strings.Repeat("a", 64) + `"}`,
		"非 JSON":    `not-json`,
	}
	for name, body := range cases {
		if _, err := ParseRuntimePythonManifest([]byte(body)); err == nil {
			t.Fatalf("%s 应当报错", name)
		}
	}
}

// makeRuntimeZip 造一个最小的「运行时压缩包」。
func makeRuntimeZip(t *testing.T, entry string) []byte {
	t.Helper()
	buf := new(bytes.Buffer)
	writer := zip.NewWriter(buf)
	file, err := writer.Create(entry)
	if err != nil {
		t.Fatalf("建 zip 条目失败：%v", err)
	}
	if _, err := file.Write([]byte("fake-python")); err != nil {
		t.Fatalf("写 zip 失败：%v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("关 zip 失败：%v", err)
	}
	return buf.Bytes()
}

func TestEnsureRuntimePythonDownloadsAndReuses(t *testing.T) {
	entry := "cpython-3.14.4-windows-x86_64-none/python.exe"
	payload := makeRuntimeZip(t, entry)
	sum := sha256.Sum256(payload)

	var hits int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		w.Header().Set("Content-Type", "application/zip")
		_, _ = w.Write(payload)
	}))
	defer server.Close()

	manifest := RuntimePythonManifest{
		Version: "3.14.4", Platform: "win32-x64",
		URL:    server.URL + "/py.zip",
		SHA256: hex.EncodeToString(sum[:]),
		Entry:  entry,
	}
	userData := t.TempDir()

	var progressCalls int32
	exe, err := EnsureRuntimePython(context.Background(), EnsureRuntimePythonOptions{
		UserDataDir: userData,
		Manifest:    manifest,
		OnProgress:  func(received, total int64) { atomic.AddInt32(&progressCalls, 1) },
	})
	if err != nil {
		t.Fatalf("下载应当成功：%v", err)
	}
	if !strings.HasSuffix(filepath.ToSlash(exe), "python.exe") {
		t.Fatalf("返回的解释器路径不对：%s", exe)
	}
	if data, readErr := os.ReadFile(exe); readErr != nil || string(data) != "fake-python" {
		t.Fatalf("解包内容不对：%v %q", readErr, string(data))
	}
	if atomic.LoadInt32(&progressCalls) == 0 {
		t.Fatal("应当有进度回调")
	}

	// 二次调用：直接复用，不再联网。
	again, err := EnsureRuntimePython(context.Background(), EnsureRuntimePythonOptions{
		UserDataDir: userData,
		Manifest:    manifest,
	})
	if err != nil || again != exe {
		t.Fatalf("二次调用应当复用：%v %s", err, again)
	}
	if atomic.LoadInt32(&hits) != 1 {
		t.Fatalf("二次调用不该再下载，命中次数 %d", hits)
	}
}

func TestEnsureRuntimePythonRejectsBadChecksum(t *testing.T) {
	entry := "py/python.exe"
	payload := makeRuntimeZip(t, entry)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(payload)
	}))
	defer server.Close()

	manifest := RuntimePythonManifest{
		Version: "3.14.4", URL: server.URL, SHA256: strings.Repeat("b", 64), Entry: entry,
	}
	userData := t.TempDir()
	if _, err := EnsureRuntimePython(context.Background(), EnsureRuntimePythonOptions{
		UserDataDir: userData, Manifest: manifest,
	}); err == nil {
		t.Fatal("校验失败必须报错")
	}
	// 失败后不能留下目标目录（否则下次会误判为已安装）。
	if _, statErr := os.Stat(RuntimePythonDir(userData, "3.14.4")); !os.IsNotExist(statErr) {
		t.Fatalf("失败后不该留下运行时目录：%v", statErr)
	}
}

func TestEnsureRuntimePythonRejectsTraversal(t *testing.T) {
	buf := new(bytes.Buffer)
	writer := zip.NewWriter(buf)
	file, _ := writer.Create("../evil.exe")
	_, _ = file.Write([]byte("x"))
	_ = writer.Close()
	payload := buf.Bytes()
	sum := sha256.Sum256(payload)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(payload)
	}))
	defer server.Close()

	manifest := RuntimePythonManifest{
		Version: "1.0", URL: server.URL, SHA256: hex.EncodeToString(sum[:]), Entry: "py/python.exe",
	}
	if _, err := EnsureRuntimePython(context.Background(), EnsureRuntimePythonOptions{
		UserDataDir: t.TempDir(), Manifest: manifest,
	}); err == nil || !strings.Contains(err.Error(), "越界") {
		t.Fatalf("越界路径必须被拒绝：%v", err)
	}
}

func TestRuntimePythonManifestJSONRoundTrip(t *testing.T) {
	manifest := RuntimePythonManifest{
		Version: "3.14.4", Platform: "win32-x64", URL: "https://x/y.zip",
		SHA256: strings.Repeat("c", 64), Entry: "a/python.exe",
	}
	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatalf("序列化失败：%v", err)
	}
	parsed, err := ParseRuntimePythonManifest(raw)
	if err != nil {
		t.Fatalf("往返失败：%v", err)
	}
	if parsed.Version != manifest.Version || parsed.Entry != manifest.Entry {
		t.Fatalf("往返字段不一致：%+v", parsed)
	}
}

func TestRuntimePythonManifestForReadsResources(t *testing.T) {
	resources := t.TempDir()
	if _, ok := RuntimePythonManifestFor(resources); ok {
		t.Fatal("没有清单时应当返回 false")
	}
	dir := filepath.Join(resources, "runtime-python")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := `{"version":"3.14.4","platform":"win32-x64","url":"https://x/y.zip","sha256":"` +
		strings.Repeat("d", 64) + `","entry":"cpython/python.exe"}`
	if err := os.WriteFile(filepath.Join(dir, RuntimePythonManifestName), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	manifest, ok := RuntimePythonManifestFor(resources)
	if !ok || manifest.Version != "3.14.4" {
		t.Fatalf("应当读到清单：%+v ok=%v", manifest, ok)
	}

	// 清单坏掉时不能当成「有清单」——否则启动时才炸。
	if err := os.WriteFile(filepath.Join(dir, RuntimePythonManifestName), []byte("{broken"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := RuntimePythonManifestFor(resources); ok {
		t.Fatal("坏清单应当返回 false")
	}
}

func TestRuntimePythonProgressThrottles(t *testing.T) {
	var lines []string
	progress := runtimePythonProgress(func(line string) { lines = append(lines, line) })
	for i := 1; i <= 100; i++ {
		progress(int64(i), 100)
	}
	if len(lines) != 10 {
		t.Fatalf("应当按 10%% 节流成 10 行，实际 %d 行：%v", len(lines), lines)
	}
	if !strings.Contains(lines[9], "100%") {
		t.Fatalf("最后一行应当是 100%%：%v", lines[9])
	}
}
