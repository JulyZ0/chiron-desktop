package api

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/runtime"
)

// 管理面五个端点的行为（P8-2b）。

// newRuntimeTestServer 造一个只挂 runtime 端点的 mux。
func newRuntimeTestServer(t *testing.T, handler *RuntimeHandler) *http.ServeMux {
	t.Helper()
	mux := http.NewServeMux()
	handler.RegisterRuntimeRoutes(mux, "/v1")
	return mux
}

func newRuntimeTestHandler(t *testing.T) (*RuntimeHandler, *runtime.Manager, string) {
	t.Helper()
	prefix := t.TempDir()
	manager := runtime.NewManager(runtime.NewLayout(prefix), runtime.ManagerOptions{
		Now:            time.Now,
		LockStaleAfter: time.Minute,
		LockTimeout:    time.Second,
	})
	return &RuntimeHandler{manager: manager, MinFreeBytes: 1 << 30}, manager, prefix
}

// installFakeRuntime 用假 zip 装一个运行时，返回 Spec。
func installFakeRuntime(t *testing.T, manager *runtime.Manager, version string) runtime.Spec {
	t.Helper()
	dir := t.TempDir()
	archive := filepath.Join(dir, "payload.zip")
	writeZipFile(t, archive, map[string]string{
		"cpython-" + version + "/python.cmd": "@echo off\r\necho " + version + "\r\n",
	})
	raw, err := os.ReadFile(archive)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(raw)
	}))
	t.Cleanup(server.Close)

	spec := runtime.Spec{
		Kind: runtime.KindPython, Version: version, Platform: "windows-x86_64",
		URL: server.URL + "/payload.zip", SHA256: hashBytes(raw), SizeBytes: int64(len(raw)),
		Root: "cpython-" + version, Entry: "python.cmd", PathDirs: []string{"."},
	}
	if _, err := manager.Ensure(contextBackground(), spec); err != nil {
		t.Fatalf("安装失败：%v", err)
	}
	return spec
}

func TestRuntimeListShowsInstalledAndAvailable(t *testing.T) {
	handler, manager, _ := newRuntimeTestHandler(t)
	spec := installFakeRuntime(t, manager, "3.12.9")
	// 清单里多一个没装的版本
	handler.Manifest = runtime.Manifest{Schema: runtime.ManifestSchema, Runtimes: []runtime.Spec{
		spec,
		{Kind: runtime.KindNode, Version: "22.11.0", URL: "https://example.test/n.zip",
			SHA256: strings.Repeat("a", 64), Entry: "node.exe"},
	}}

	mux := newRuntimeTestServer(t, handler)
	recorder := httptest.NewRecorder()
	mux.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/v1/runtimes", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("状态码不对：%d %s", recorder.Code, recorder.Body.String())
	}
	var payload struct {
		Count   int                `json:"count"`
		Entries []runtimeListEntry `json:"entries"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Count != 2 {
		t.Fatalf("应当有已装 + 可用两条：%+v", payload.Entries)
	}
	var python, node *runtimeListEntry
	for index := range payload.Entries {
		switch payload.Entries[index].Kind {
		case "python":
			python = &payload.Entries[index]
		case "node":
			node = &payload.Entries[index]
		}
	}
	if python == nil || !python.Installed || python.State != string(runtime.StateInstalled) {
		t.Fatalf("python 应当是已装：%+v", python)
	}
	if node == nil || node.Installed {
		t.Fatalf("node 应当是可用未装：%+v", node)
	}
	if node.Blocked {
		t.Fatal("没有策略时不该标记 blocked")
	}
}

func TestRuntimeListMarksPolicyBlocked(t *testing.T) {
	handler, manager, _ := newRuntimeTestHandler(t)
	installFakeRuntime(t, manager, "3.10.0")
	handler.HasPolicy = true
	handler.Policy = runtime.Policy{Rules: []runtime.PolicyRule{
		{Kind: runtime.KindPython, Version: "3.10.0", State: runtime.PolicyDisabled, Note: "EOL"},
	}}

	mux := newRuntimeTestServer(t, handler)
	recorder := httptest.NewRecorder()
	mux.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/v1/runtimes", nil))

	var payload struct {
		Entries []runtimeListEntry `json:"entries"`
	}
	_ = json.Unmarshal(recorder.Body.Bytes(), &payload)
	if len(payload.Entries) != 1 || !payload.Entries[0].Blocked {
		t.Fatalf("应当标记被禁用：%+v", payload.Entries)
	}
	if payload.Entries[0].BlockReason != "EOL" {
		t.Fatalf("应当带禁用原因：%+v", payload.Entries[0])
	}
}

func TestRuntimeInstallRejectsBlockedVersion(t *testing.T) {
	handler, _, _ := newRuntimeTestHandler(t)
	handler.Manifest = runtime.Manifest{Schema: runtime.ManifestSchema, Runtimes: []runtime.Spec{
		{Kind: runtime.KindPython, Version: "3.10.0", URL: "https://example.test/p.zip",
			SHA256: strings.Repeat("b", 64), Entry: "python.exe"},
	}}
	handler.HasPolicy = true
	handler.Policy = runtime.Policy{Rules: []runtime.PolicyRule{
		{Kind: runtime.KindPython, Version: "3.10.0", State: runtime.PolicyDisabled, Note: "EOL"},
	}}

	mux := newRuntimeTestServer(t, handler)
	recorder := httptest.NewRecorder()
	mux.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/v1/runtimes/python/3.10.0/install", nil))
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("被禁用应当 403：%d %s", recorder.Code, recorder.Body.String())
	}
	if !strings.Contains(recorder.Body.String(), "EOL") {
		t.Fatalf("错误里应当带原因：%s", recorder.Body.String())
	}
}

func TestRuntimeInstallUnknownVersionIs404(t *testing.T) {
	handler, _, _ := newRuntimeTestHandler(t)
	mux := newRuntimeTestServer(t, handler)
	recorder := httptest.NewRecorder()
	mux.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/v1/runtimes/python/9.9.9/install", nil))
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("应当 404：%d", recorder.Code)
	}
}

func TestRuntimeInstallAndUninstall(t *testing.T) {
	handler, manager, _ := newRuntimeTestHandler(t)
	spec := installFakeRuntime(t, manager, "3.12.9")
	handler.Manifest = runtime.Manifest{Schema: runtime.ManifestSchema, Runtimes: []runtime.Spec{spec}}
	mux := newRuntimeTestServer(t, handler)

	// install 幂等（已装则 reused）
	recorder := httptest.NewRecorder()
	mux.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/v1/runtimes/python/3.12.9/install", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("安装应当成功：%d %s", recorder.Code, recorder.Body.String())
	}
	if !strings.Contains(recorder.Body.String(), `"reused":true`) {
		t.Fatalf("已装应当 reused：%s", recorder.Body.String())
	}

	// uninstall
	recorder = httptest.NewRecorder()
	mux.ServeHTTP(recorder, httptest.NewRequest(http.MethodDelete, "/v1/runtimes/python/3.12.9", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("卸载应当成功：%d %s", recorder.Code, recorder.Body.String())
	}
	if _, err := os.Stat(manager.Layout().Dir(runtime.KindPython, "3.12.9")); err == nil {
		t.Fatal("卸载后目录应当消失")
	}
}

func TestRuntimeUninstallWithoutForceIsConflictWhenReferenced(t *testing.T) {
	// 引用检查由 manager 的 Bindings 完成；这里用一个"总是有引用"的 manager。
	prefix := t.TempDir()
	manager := runtime.NewManager(runtime.NewLayout(prefix), runtime.ManagerOptions{
		Now:            time.Now,
		LockStaleAfter: time.Minute,
		LockTimeout:    time.Second,
		Bindings:       alwaysReferenced{},
	})
	handler := &RuntimeHandler{manager: manager}
	installFakeRuntime(t, manager, "3.12.9")

	mux := newRuntimeTestServer(t, handler)
	recorder := httptest.NewRecorder()
	mux.ServeHTTP(recorder, httptest.NewRequest(http.MethodDelete, "/v1/runtimes/python/3.12.9", nil))
	if recorder.Code != http.StatusConflict {
		t.Fatalf("有引用应当 409：%d %s", recorder.Code, recorder.Body.String())
	}

	// force=1 才允许
	recorder = httptest.NewRecorder()
	mux.ServeHTTP(recorder, httptest.NewRequest(http.MethodDelete, "/v1/runtimes/python/3.12.9?force=1", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("force 应当成功：%d %s", recorder.Code, recorder.Body.String())
	}
}

func TestRuntimeVerifyReportsBroken(t *testing.T) {
	handler, manager, _ := newRuntimeTestHandler(t)
	spec := installFakeRuntime(t, manager, "3.12.9")
	handler.Manifest = runtime.Manifest{Schema: runtime.ManifestSchema, Runtimes: []runtime.Spec{spec}}
	// 删掉入口 → broken
	entry := filepath.Join(manager.Layout().Dir(runtime.KindPython, "3.12.9"), spec.EntryPath())
	if err := os.Remove(entry); err != nil {
		t.Fatal(err)
	}

	mux := newRuntimeTestServer(t, handler)
	recorder := httptest.NewRecorder()
	mux.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/v1/runtimes/python/3.12.9/verify", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("校验应当返回 200（结论在 body 里）：%d", recorder.Code)
	}
	if !strings.Contains(recorder.Body.String(), `"state":"broken"`) {
		t.Fatalf("应当报 broken：%s", recorder.Body.String())
	}
}

func TestRuntimeImportNotImplementedByDefault(t *testing.T) {
	handler, _, _ := newRuntimeTestHandler(t)
	mux := newRuntimeTestServer(t, handler)
	recorder := httptest.NewRecorder()
	mux.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/v1/runtimes/import",
		strings.NewReader(`{"kind":"python","version":"3.12.9","archive_path":"x.zip"}`)))
	if recorder.Code != http.StatusNotImplemented {
		t.Fatalf("未启用导入应当 501：%d", recorder.Code)
	}
}

func TestRuntimeDiskReportsUsage(t *testing.T) {
	handler, manager, _ := newRuntimeTestHandler(t)
	installFakeRuntime(t, manager, "3.12.9")
	handler.FreeBytes = func(string) (int64, error) { return 100, nil }

	mux := newRuntimeTestServer(t, handler)
	recorder := httptest.NewRecorder()
	mux.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/v1/runtimes/disk", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("应当 200：%d", recorder.Code)
	}
	body := recorder.Body.String()
	for _, want := range []string{"total_bytes", "free_bytes", "under_pressure"} {
		if !strings.Contains(body, want) {
			t.Fatalf("缺少 %q：%s", want, body)
		}
	}
	if !strings.Contains(body, `"under_pressure":true`) {
		t.Fatalf("100 < 阈值时应当标记压力：%s", body)
	}
}

func TestRuntimeRouteRejectsBadKind(t *testing.T) {
	handler, _, _ := newRuntimeTestHandler(t)
	mux := newRuntimeTestServer(t, handler)
	recorder := httptest.NewRecorder()
	mux.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/v1/runtimes/ruby/3.0/install", nil))
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("未知 kind 应当 400：%d", recorder.Code)
	}
}

// alwaysReferenced 是"总有引用"的 Bindings。
type alwaysReferenced struct{}

func (alwaysReferenced) RefCount(runtime.Kind, string, string) (int, error) { return 1, nil }

func (alwaysReferenced) Refs(runtime.Kind, string, string) ([]string, error) {
	return []string{"ws-1"}, nil
}

// 测试辅助：造 zip、算 sha256、拿 context。
func writeZipFile(t *testing.T, path string, entries map[string]string) {
	t.Helper()
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	writer := zip.NewWriter(file)
	for name, content := range entries {
		entry, createErr := writer.Create(name)
		if createErr != nil {
			t.Fatal(createErr)
		}
		if _, writeErr := entry.Write([]byte(content)); writeErr != nil {
			t.Fatal(writeErr)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}

func hashBytes(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func contextBackground() context.Context { return context.Background() }
