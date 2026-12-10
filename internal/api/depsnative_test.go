package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// 这些测试对付的是「P6-B 最后一刀」的三层：
//
//	depstool.go     子进程、环境白名单、脱敏、元数据扫描
//	depsjobs.go     作业表、并发口径、日志截断
//	deps_admin.go   九个端点的分支（正常/降级/冲突/404/校验）
//
// **不碰真实环境**：工具与工具调用都通过 depsResolveTool / depsRunTool
// 换成假的，唯一的真实子进程是「跑一条 echo 命令」本身。

// ---------- depsRunTool 的可控替身 ----------

// depsFakeTool 把工具解析与调用换成固定的答复。
type depsFakeTool struct {
	tool    DepsTool
	results map[string]DepsPipResult
	ran     map[string]bool
	calls   []string
}

func newDepsFakeTool(tool DepsTool) *depsFakeTool {
	return &depsFakeTool{
		tool:    tool,
		results: map[string]DepsPipResult{},
		ran:     map[string]bool{},
	}
}

func (f *depsFakeTool) install(t *testing.T) {
	t.Helper()
	previousResolve := depsResolveTool
	previousRun := depsRunTool
	depsResolveTool = func() DepsTool { return f.tool }
	depsRunTool = func(
		ctx context.Context, action string, operands []string, timeout time.Duration, onLine func(string),
	) DepsToolRun {
		f.calls = append(f.calls, action)
		if f.ran[action] {
			result := f.results[action]
			if onLine != nil {
				for _, line := range strings.Split(result.Output, "\n") {
					if line != "" {
						onLine(line + "\n")
					}
				}
			}
			return DepsToolRun{Tool: f.tool, Result: &result}
		}
		reason := DepsNoMutationToolMessage
		if action == "list" {
			reason = DepsReadOnlyToolHint
		}
		return DepsToolRun{Tool: f.tool, SkippedReason: reason}
	}
	t.Cleanup(func() {
		depsResolveTool = previousResolve
		depsRunTool = previousRun
	})
}

func (f *depsFakeTool) respond(action string, result DepsPipResult) *depsFakeTool {
	f.ran[action] = true
	f.results[action] = result
	return f
}

// depsTestHandler 造一个用临时数据目录的 handler。
func depsTestHandler(t *testing.T) *DepsHandler {
	t.Helper()
	return &DepsHandler{
		dataRoot: t.TempDir(),
		now:      func() time.Time { return time.Unix(1_760_000_000, 0).UTC() },
	}
}

// depsProgress 把「作业 map 里的进度值」统一成 int。
//
// 同一个作业来自两条路：handler 响应（过了一次 JSON，整数成了 float64）
// 与 registry.Get（还是 Go 的 int）。测试里两条路都要能断言。
func depsProgressValue(value any) int {
	switch typed := value.(type) {
	case int:
		return typed
	case float64:
		return int(typed)
	default:
		return -1
	}
}

// depsCall 直接调 handler，返回状态码与解码后的 data。
func depsCall(t *testing.T, handler http.HandlerFunc, request *http.Request) (int, map[string]any) {
	t.Helper()
	recorder := httptest.NewRecorder()
	handler(recorder, request)
	var payload map[string]any
	if body := recorder.Body.Bytes(); len(body) > 0 {
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Fatalf("响应不是 JSON：%v（%s）", err, string(body))
		}
	}
	return recorder.Code, payload
}

// ---------- 子进程与脱敏 ----------

func TestRunDepsProcessReturnsOutputAndLines(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("echo 的语气在 Windows 上由 cmd 决定，跳过")
	}
	var lines []string
	result := RunDepsProcess(context.Background(), DepsProcessRequest{
		Command: []string{"sh", "-c", "echo one; echo two"},
		Timeout: 10 * time.Second,
		Label:   "echo",
		OnLine:  func(line string) { lines = append(lines, strings.TrimSpace(line)) },
	})
	if !result.OK {
		t.Fatalf("应当成功：%+v", result)
	}
	if result.ReturnCode != 0 {
		t.Fatalf("退出码应当是 0：%d", result.ReturnCode)
	}
	if len(lines) != 2 || lines[0] != "one" || lines[1] != "two" {
		t.Fatalf("行回调不对：%#v", lines)
	}
	if !strings.Contains(result.Output, "one") || !strings.Contains(result.Output, "two") {
		t.Fatalf("输出不对：%q", result.Output)
	}
}

func TestRunDepsProcessStartFailure(t *testing.T) {
	result := RunDepsProcess(context.Background(), DepsProcessRequest{
		Command: []string{filepath.Join(t.TempDir(), "definitely-missing-binary")},
		Timeout: 5 * time.Second,
		Label:   "pip",
	})
	if result.OK || result.ReturnCode != -1 {
		t.Fatalf("启动失败应当是 -1 且 OK=false：%+v", result)
	}
	if !strings.Contains(result.Output, "failed to start pip") {
		t.Fatalf("输出应当说明启动失败：%q", result.Output)
	}
}

func TestRunDepsProcessTimeout(t *testing.T) {
	var command []string
	switch runtime.GOOS {
	case "windows":
		command = []string{"ping", "-n", "4", "127.0.0.1"}
	default:
		command = []string{"sleep", "4"}
	}
	started := time.Now()
	result := RunDepsProcess(context.Background(), DepsProcessRequest{
		Command: command,
		Timeout: 300 * time.Millisecond,
		Label:   "slow",
	})
	if !result.TimedOut {
		t.Fatalf("应当超时：%+v", result)
	}
	if result.ReturnCode != -9 {
		t.Fatalf("超时的退出码应当是 -9：%d", result.ReturnCode)
	}
	if result.OK {
		t.Fatal("超时不该算成功")
	}
	if elapsed := time.Since(started); elapsed > 3*time.Second {
		t.Fatalf("超时没有真的中断进程：%v", elapsed)
	}
}

func TestRedactDepsOutput(t *testing.T) {
	cases := map[string]string{
		"https://user:token@example.com/simple": "https://***@example.com/simple",
		"http://token@mirror.local/path":        "http://***@mirror.local/path",
		"no credentials here":                   "no credentials here",
	}
	for input, want := range cases {
		if got := RedactDepsOutput(input); got != want {
			t.Fatalf("脱敏不对：%q → %q（期望 %q）", input, got, want)
		}
	}
}

func TestDepsPipEnvAllowlist(t *testing.T) {
	t.Setenv("CHIRON_TEST_SECRET", "should-not-leak")
	t.Setenv("PIP_INDEX_URL", "https://mirror.local/simple")

	env := DepsPipEnv()
	joined := strings.Join(env, "\n")
	if strings.Contains(joined, "CHIRON_TEST_SECRET") {
		t.Fatal("白名单之外的环境变量不该出现在子进程环境里")
	}
	if !strings.Contains(joined, "PIP_INDEX_URL=https://mirror.local/simple") {
		t.Fatal("PIP_ 前缀应当放行（镜像源要能生效）")
	}
	for _, required := range []string{
		"PIP_DISABLE_PIP_VERSION_CHECK=1", "PIP_NO_INPUT=1",
		"PIP_PROGRESS_BAR=off", "PYTHONUNBUFFERED=1",
	} {
		if !strings.Contains(joined, required) {
			t.Fatalf("缺少固定变量 %s", required)
		}
	}
}

func TestListDepsMetadataPackages(t *testing.T) {
	root := t.TempDir()
	pythonExe := filepath.Join(root, "venv", "Scripts", "python.exe")
	sitePackages := filepath.Join(root, "venv", "Lib", "site-packages")
	writeMeta := func(dir, name, version string) {
		t.Helper()
		metaDir := filepath.Join(sitePackages, dir)
		if err := os.MkdirAll(metaDir, 0o755); err != nil {
			t.Fatalf("建目录失败：%v", err)
		}
		fileName := "METADATA"
		if strings.HasSuffix(dir, ".egg-info") {
			fileName = "PKG-INFO"
		}
		content := "Metadata-Version: 2.1\nName: " + name + "\nVersion: " + version + "\n\nlong description\n"
		if err := os.WriteFile(filepath.Join(metaDir, fileName), []byte(content), 0o644); err != nil {
			t.Fatalf("写元数据失败：%v", err)
		}
	}
	if err := os.MkdirAll(filepath.Dir(pythonExe), 0o755); err != nil {
		t.Fatalf("建 venv 失败：%v", err)
	}
	if err := os.WriteFile(pythonExe, []byte(""), 0o644); err != nil {
		t.Fatalf("写解释器占位失败：%v", err)
	}
	writeMeta("Django-5.0.dist-info", "Django", "5.0")
	writeMeta("django_extra.dist-info", "django", "4.2")
	writeMeta("requests-2.31.0.dist-info", "requests", "2.31.0")
	writeMeta("broken.dist-info", "", "")
	writeMeta("numpy-1.26.0.egg-info", "numpy", "1.26.0")

	packages := ListDepsMetadataPackages(pythonExe)
	if len(packages) != 3 {
		t.Fatalf("应当有 3 个包（大小写重复与空名都不算）：%+v", packages)
	}
	// 按小写名排序，且大小写重复时保留首次出现的写法。
	wantOrder := []string{"Django", "numpy", "requests"}
	for idx, pkg := range packages {
		if pkg.Name != wantOrder[idx] {
			t.Fatalf("第 %d 个应当是 %s：%+v", idx, wantOrder[idx], packages)
		}
	}
	if packages[0].Version != "5.0" {
		t.Fatalf("大小写重复应当保留首次出现的那条：%+v", packages[0])
	}
}

func TestDepsSitePackagesDirsHandlesPosixLayout(t *testing.T) {
	root := t.TempDir()
	pythonExe := filepath.Join(root, "venv", "bin", "python3")
	sitePackages := filepath.Join(root, "venv", "lib", "python3.12", "site-packages")
	if err := os.MkdirAll(sitePackages, 0o755); err != nil {
		t.Fatalf("建目录失败：%v", err)
	}
	dirs := depsSitePackagesDirs(pythonExe)
	found := false
	for _, dir := range dirs {
		if filepath.Clean(dir) == filepath.Clean(sitePackages) {
			found = true
		}
	}
	if !found {
		t.Fatalf("POSIX venv 的 site-packages 没被找到：%+v", dirs)
	}
}

// ---------- 作业表 ----------

func TestDepsJobsSingleRunningAndReuse(t *testing.T) {
	jobs := NewDepsJobs()
	job, ok := jobs.Create("install", "requests==2.31.0")
	if !ok {
		t.Fatal("第一次占用应当成功")
	}
	if _, ok := jobs.Create("install", "flask"); ok {
		t.Fatal("已经有任务时不该再建作业")
	}
	reused, found := jobs.FindReusable("requests==2.31.0")
	if !found || reused.ID != job.ID {
		t.Fatalf("同一个 target 应当复用：%+v", reused)
	}
	if _, found := jobs.FindReusable("flask"); found {
		t.Fatal("不同 target 不该复用")
	}

	jobs.Finish(job.ID)
	if running := jobs.Running(); running != "" {
		t.Fatalf("结束后名额应当释放：%q", running)
	}
	if _, ok := jobs.Create("install", "flask"); !ok {
		t.Fatal("名额释放后应当能再建")
	}
}

func TestDepsJobsOutputTailCap(t *testing.T) {
	jobs := NewDepsJobs()
	job, _ := jobs.Create("install", "requests")
	chunk := strings.Repeat("x", 1000)
	for i := 0; i < 12; i++ {
		jobs.AppendOutput(job.ID, chunk)
	}
	current, ok := jobs.Get(job.ID)
	if !ok {
		t.Fatal("作业不该消失")
	}
	output, _ := current["output"].(string)
	if len([]rune(output)) != DepsMaxJobLogChars {
		t.Fatalf("日志应当被截到 %d 字符：%d", DepsMaxJobLogChars, len([]rune(output)))
	}
}

func TestDepsJobsPruneKeepsUnfinished(t *testing.T) {
	jobs := NewDepsJobs()
	finished := float64(time.Now().Add(-2*DepsJobRetention).UnixNano()) / 1e9
	jobs.mu.Lock()
	jobs.jobs["stale"] = &DepsJob{ID: "stale", CreatedAt: finished, FinishedAt: &finished}
	jobs.jobs["queued"] = &DepsJob{ID: "queued", CreatedAt: finished}
	jobs.mu.Unlock()

	jobs.mu.Lock()
	jobs.pruneLocked()
	_, staleKept := jobs.jobs["stale"]
	_, queuedKept := jobs.jobs["queued"]
	jobs.mu.Unlock()

	if staleKept {
		t.Fatal("超过保留期的已完成作业应当被清掉")
	}
	if !queuedKept {
		t.Fatal("没完成的作业不该被清掉")
	}
}

func TestDepsJobsListOrdersByCreatedAtDesc(t *testing.T) {
	jobs := NewDepsJobs()
	jobs.mu.Lock()
	jobs.jobs["a"] = &DepsJob{ID: "a", CreatedAt: 100}
	jobs.jobs["b"] = &DepsJob{ID: "b", CreatedAt: 200}
	jobs.mu.Unlock()

	listed := jobs.List(false)
	items, _ := listed["jobs"].([]map[string]any)
	if len(items) != 2 || items[0]["id"] != "b" || items[1]["id"] != "a" {
		t.Fatalf("应当按创建时间逆序：%+v", items)
	}
	if listed["active"] != "" {
		t.Fatalf("active 应当是空串：%v", listed["active"])
	}
}

// ---------- 快照 ----------

func TestSaveAndLoadSnapshotFile(t *testing.T) {
	root := t.TempDir()
	packages := []DepsPackage{{Name: "requests", Version: "2.31.0"}, {Name: "flask", Version: "3.0.0"}}
	saved, err := SaveDepsSnapshot(context.Background(), root, packages, "manual", "before upgrade",
		1, "user-1", "3.12.4", "/venv/python", "abcdef", time.Unix(1_760_000_000, 0))
	if err != nil {
		t.Fatalf("写快照失败：%v", err)
	}
	if saved.Storage != DepsSnapshotStorageFile {
		t.Fatalf("没有数据库时应当落文件：%q", saved.Storage)
	}
	if !depsFileExists(filepath.Join(root, DepsSnapshotDirname, saved.ID+".json")) {
		t.Fatal("快照文件不存在")
	}

	loaded, err := LoadDepsSnapshot(context.Background(), root, saved.ID, 1)
	if err != nil || loaded == nil {
		t.Fatalf("读快照失败：%v", err)
	}
	if loaded.PackageCount != 2 || len(loaded.Packages) != 2 {
		t.Fatalf("包数不对：%+v", loaded)
	}

	store := ListDepsSnapshots(context.Background(), root, DepsMaxSnapshots, 1)
	if store.Storage != DepsSnapshotStorageFile || len(store.Snapshots) != 1 {
		t.Fatalf("列表不对：%+v", store)
	}
	if store.Snapshots[0].ID != saved.ID {
		t.Fatalf("列表里的 ID 不对：%+v", store.Snapshots[0])
	}
	if store.Directory != DepsSnapshotRoot(root) {
		t.Fatalf("目录字段不对：%q", store.Directory)
	}
}

func TestLoadSnapshotMissingReturnsNil(t *testing.T) {
	root := t.TempDir()
	doc, err := LoadDepsSnapshot(context.Background(), root, "20260101T000000000Z-abcdef", 1)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if doc != nil {
		t.Fatalf("不存在时应当返回 nil：%+v", doc)
	}
	if _, err := LoadDepsSnapshot(context.Background(), root, "../../etc/passwd", 1); err == nil {
		t.Fatal("非法快照 ID 应当报错")
	}
}

func TestSnapshotPruneKeepsNewest(t *testing.T) {
	root := t.TempDir()
	var lastID string
	for i := 0; i < DepsMaxSnapshots+3; i++ {
		random := strings.Repeat("a", 5) + string(rune('a'+i))
		now := time.Unix(1_760_000_000+int64(i), 0)
		doc, err := SaveDepsSnapshot(context.Background(), root,
			[]DepsPackage{{Name: "pkg", Version: "1.0"}}, "manual", "",
			1, "", "3.12.4", "/venv/python", random, now)
		if err != nil {
			t.Fatalf("第 %d 次写快照失败：%v", i, err)
		}
		lastID = doc.ID
	}
	store := ListDepsSnapshots(context.Background(), root, 100, 1)
	if len(store.Snapshots) != DepsMaxSnapshots {
		t.Fatalf("应当只留 %d 个：%d", DepsMaxSnapshots, len(store.Snapshots))
	}
	if store.Snapshots[0].ID != lastID {
		t.Fatalf("最新的应当是最后写入的 %s：%+v", lastID, store.Snapshots[0])
	}
	// 被删掉的应当是最早那三个。
	for _, meta := range store.Snapshots {
		if strings.HasSuffix(meta.ID, "aaaaaa") || strings.HasSuffix(meta.ID, "aaaaab") ||
			strings.HasSuffix(meta.ID, "aaaaac") {
			t.Fatalf("最早的三个应当已被清理：%+v", meta)
		}
	}
}

// ---------- 九个端点的分支 ----------

func TestDepsListFallsBackToMetadata(t *testing.T) {
	handler := depsTestHandler(t)
	newDepsFakeTool(DepsTool{Kind: DepsToolMetadata, Reason: "no uv"}).install(t)

	status, payload := depsCall(t, handler.List, httptest.NewRequest(http.MethodGet, "/v1/admin/deps/list", nil))
	if status != http.StatusOK {
		t.Fatalf("状态码不对：%d（%+v）", status, payload)
	}
	data, _ := payload["data"].(map[string]any)
	if data["degraded"] != true {
		t.Fatalf("降级标记不对：%+v", data)
	}
	if data["tool"] != DepsToolMetadata {
		t.Fatalf("工具应当是 metadata：%+v", data["tool"])
	}
	if data["note"] != DepsReadOnlyToolHint {
		t.Fatalf("提示文案不对：%+v", data["note"])
	}
}

func TestDepsListParsesPipJSON(t *testing.T) {
	handler := depsTestHandler(t)
	fake := newDepsFakeTool(DepsTool{Kind: DepsToolPip, Path: "/usr/bin/python", Reason: "pip"})
	fake.respond("list", DepsPipResult{
		OK: true,
		Output: `[{"name":"Flask","version":"3.0.0"},` +
			`{"name":"flask","version":"2.0.0"},{"name":"requests","version":"2.31.0"}]`,
	})
	fake.install(t)

	status, payload := depsCall(t, handler.List, httptest.NewRequest(http.MethodGet, "/v1/admin/deps/list", nil))
	if status != http.StatusOK {
		t.Fatalf("状态码不对：%d（%+v）", status, payload)
	}
	data, _ := payload["data"].(map[string]any)
	if data["degraded"] != false {
		t.Fatalf("不该标降级：%+v", data)
	}
	if count, _ := data["count"].(float64); count != 2 {
		t.Fatalf("大小写重复应当合并：%+v", data["count"])
	}
}

func TestDepsListToolFailureIs502(t *testing.T) {
	handler := depsTestHandler(t)
	fake := newDepsFakeTool(DepsTool{Kind: DepsToolPip, Reason: "pip"})
	fake.respond("list", DepsPipResult{OK: false, ReturnCode: 1, Output: "boom"})
	fake.install(t)

	status, payload := depsCall(t, handler.List, httptest.NewRequest(http.MethodGet, "/v1/admin/deps/list", nil))
	if status != http.StatusBadGateway {
		t.Fatalf("工具失败应当是 502：%d", status)
	}
	if !strings.Contains(payload["error"].(string), "exited with code 1") {
		t.Fatalf("错误文案不对：%+v", payload["error"])
	}
	params, _ := payload["params"].(map[string]any)
	if params["output"] != "boom" {
		t.Fatalf("应当带输出尾部：%+v", params)
	}
}

func TestDepsSearchRequiresName(t *testing.T) {
	handler := depsTestHandler(t)
	status, payload := depsCall(t, handler.Search,
		httptest.NewRequest(http.MethodGet, "/v1/admin/deps/search", nil))
	if status != http.StatusBadRequest || payload["error"] != "q is required" {
		t.Fatalf("空 q 应当 400：%d %+v", status, payload)
	}
}

func TestDepsSearchRejectsSpecifier(t *testing.T) {
	handler := depsTestHandler(t)
	status, _ := depsCall(t, handler.Search,
		httptest.NewRequest(http.MethodGet, "/v1/admin/deps/search?q=requests%3D%3D2.31", nil))
	if status != http.StatusBadRequest {
		t.Fatalf("带版本书写应当 400：%d", status)
	}
}

func TestDepsSearchUsesCache(t *testing.T) {
	depsResetPyPICache()
	t.Cleanup(depsResetPyPICache)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"info":{"name":"requests","version":"2.31.0",` +
			`"summary":"HTTP for Humans","requires_python":">=3.7",` +
			`"home_page":"","project_url":"https://requests.readthedocs.io"}}`))
	}))
	defer server.Close()
	previous := DepsPyPIBaseURL
	DepsPyPIBaseURL = server.URL
	t.Cleanup(func() { DepsPyPIBaseURL = previous })

	handler := depsTestHandler(t)
	request := func() map[string]any {
		status, payload := depsCall(t, handler.Search,
			httptest.NewRequest(http.MethodGet, "/v1/admin/deps/search?q=requests", nil))
		if status != http.StatusOK {
			t.Fatalf("查询应当成功：%d %+v", status, payload)
		}
		data, _ := payload["data"].(map[string]any)
		return data
	}

	first := request()
	if first["cached"] != false || first["found"] != true {
		t.Fatalf("第一次应当是未命中：%+v", first)
	}
	second := request()
	if second["cached"] != true {
		t.Fatalf("第二次应当命中缓存：%+v", second)
	}
	results, _ := second["results"].([]any)
	if len(results) != 1 {
		t.Fatalf("结果条数不对：%+v", results)
	}
	entry, _ := results[0].(map[string]any)
	if entry["homepage"] != "https://requests.readthedocs.io" {
		t.Fatalf("homepage 应当回退到 project_url：%+v", entry)
	}
}

func TestDepsSearchPyPIFailureIs502(t *testing.T) {
	depsResetPyPICache()
	t.Cleanup(depsResetPyPICache)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	previous := DepsPyPIBaseURL
	DepsPyPIBaseURL = server.URL
	t.Cleanup(func() { DepsPyPIBaseURL = previous })

	handler := depsTestHandler(t)
	status, payload := depsCall(t, handler.Search,
		httptest.NewRequest(http.MethodGet, "/v1/admin/deps/search?q=requests", nil))
	if status != http.StatusBadGateway {
		t.Fatalf("PyPI 5xx 应当 502：%d", status)
	}
	if !strings.Contains(payload["error"].(string), "PyPI is unreachable") {
		t.Fatalf("错误文案不对：%+v", payload["error"])
	}
}

func TestDepsInstallRejectsBadSpec(t *testing.T) {
	handler := depsTestHandler(t)
	body := strings.NewReader(`{"spec":"-e git+https://evil/repo"}`)
	status, payload := depsCall(t, handler.Install,
		httptest.NewRequest(http.MethodPost, "/v1/admin/deps/install", body))
	if status != http.StatusBadRequest {
		t.Fatalf("非法规格应当 400：%d %+v", status, payload)
	}
}

func TestDepsInstallUnavailableToolIs503(t *testing.T) {
	handler := depsTestHandler(t)
	newDepsFakeTool(DepsTool{Kind: DepsToolMetadata, Reason: "no uv; no pip"}).install(t)

	body := strings.NewReader(`{"spec":"requests"}`)
	status, payload := depsCall(t, handler.Install,
		httptest.NewRequest(http.MethodPost, "/v1/admin/deps/install", body))
	if status != http.StatusServiceUnavailable {
		t.Fatalf("只读工具下安装应当 503：%d %+v", status, payload)
	}
	params, _ := payload["params"].(map[string]any)
	if params["action"] != "install" || params["tool"] != DepsToolMetadata {
		t.Fatalf("参数不对：%+v", params)
	}
}

func TestDepsInstallQueuesJobAndReportsProgress(t *testing.T) {
	handler := depsTestHandler(t)
	fake := newDepsFakeTool(DepsTool{Kind: DepsToolPip, Path: "/venv/python", Reason: "pip"})
	fake.respond("check", DepsPipResult{OK: true})
	fake.respond("list", DepsPipResult{OK: true, Output: `[{"name":"requests","version":"2.30.0"}]`})
	fake.respond("install", DepsPipResult{OK: true, ReturnCode: 0, Output: "Successfully installed requests-2.31.0\n"})
	fake.install(t)

	body := strings.NewReader(`{"spec":"requests==2.31.0"}`)
	status, payload := depsCall(t, handler.Install,
		httptest.NewRequest(http.MethodPost, "/v1/admin/deps/install", body))
	if status != http.StatusOK {
		t.Fatalf("排队应当成功：%d %+v", status, payload)
	}
	data, _ := payload["data"].(map[string]any)
	job, _ := data["job"].(map[string]any)
	jobID, _ := job["id"].(string)
	if jobID == "" {
		t.Fatalf("响应里应当有作业 ID：%+v", data)
	}

	// 等作业落地（最多 5 秒）。
	deadline := time.Now().Add(5 * time.Second)
	var final map[string]any
	for time.Now().Before(deadline) {
		current, ok := handler.depsJobsRegistry().Get(jobID)
		if ok {
			final = current
			status, _ := current["status"].(string)
			if status == "succeeded" || status == "failed" {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if final == nil || final["status"] != "succeeded" {
		t.Fatalf("作业应当成功：%+v", final)
	}
	if final["restart_required"] != true {
		t.Fatalf("装完应当标记需要重启：%+v", final)
	}
	if depsProgressValue(final["progress"]) != 100 {
		t.Fatalf("进度应当是 100：%+v", final["progress"])
	}
	output, _ := final["output"].(string)
	if !strings.Contains(output, "snapshot created before install:requests==2.31.0") {
		t.Fatalf("作业日志里应当有快照记录：%q", output)
	}
}

func TestDepsInstallFailsOnConflicts(t *testing.T) {
	handler := depsTestHandler(t)
	fake := newDepsFakeTool(DepsTool{Kind: DepsToolPip, Reason: "pip"})
	fake.respond("check", DepsPipResult{OK: false, ReturnCode: 1, Output: "pkg 1.0 requires other<2"})
	fake.install(t)

	body := strings.NewReader(`{"spec":"requests"}`)
	status, payload := depsCall(t, handler.Install,
		httptest.NewRequest(http.MethodPost, "/v1/admin/deps/install", body))
	if status != http.StatusOK {
		t.Fatalf("排队阶段不该失败：%d %+v", status, payload)
	}
	data, _ := payload["data"].(map[string]any)
	job, _ := data["job"].(map[string]any)
	jobID, _ := job["id"].(string)

	deadline := time.Now().Add(5 * time.Second)
	var final map[string]any
	for time.Now().Before(deadline) {
		current, ok := handler.depsJobsRegistry().Get(jobID)
		if ok {
			final = current
			if status, _ := current["status"].(string); status == "failed" {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if final == nil || final["status"] != "failed" {
		t.Fatalf("冲突时作业应当失败：%+v", final)
	}
	if message, _ := final["message"].(string); !strings.Contains(message, "dependency conflicts") {
		t.Fatalf("失败原因应当指向冲突：%+v", final["message"])
	}
	if output, _ := final["output"].(string); !strings.Contains(output, "requires other<2") {
		t.Fatalf("冲突输出应当进作业日志：%q", output)
	}
}

func TestDepsJobUnknownIs404(t *testing.T) {
	handler := depsTestHandler(t)
	request := httptest.NewRequest(http.MethodGet, "/v1/admin/deps/jobs/deadbeef", nil)
	request.SetPathValue("id", "deadbeef")
	status, payload := depsCall(t, handler.Job, request)
	if status != http.StatusNotFound {
		t.Fatalf("未知作业应当 404：%d %+v", status, payload)
	}
}

func TestDepsJobInvalidIDIs400(t *testing.T) {
	handler := depsTestHandler(t)
	request := httptest.NewRequest(http.MethodGet, "/v1/admin/deps/jobs/na%2Fme", nil)
	request.SetPathValue("id", "na/me")
	status, _ := depsCall(t, handler.Job, request)
	if status != http.StatusBadRequest {
		t.Fatalf("非法作业 ID 应当 400：%d", status)
	}
}

func TestDepsJobsActiveFilter(t *testing.T) {
	handler := depsTestHandler(t)
	registry := handler.depsJobsRegistry()
	job, _ := registry.Create("install", "requests")
	status, payload := depsCall(t, handler.Jobs,
		httptest.NewRequest(http.MethodGet, "/v1/admin/deps/jobs?active=1", nil))
	if status != http.StatusOK {
		t.Fatalf("状态码不对：%d", status)
	}
	data, _ := payload["data"].(map[string]any)
	items, _ := data["jobs"].([]any)
	if len(items) != 1 {
		t.Fatalf("只该有一个未完成作业：%+v", items)
	}
	if data["active"] != job.ID {
		t.Fatalf("active 应当是作业 ID：%+v", data["active"])
	}

	registry.Finish(job.ID)
	_, payload = depsCall(t, handler.Jobs,
		httptest.NewRequest(http.MethodGet, "/v1/admin/deps/jobs?active=1", nil))
	data, _ = payload["data"].(map[string]any)
	items, _ = data["jobs"].([]any)
	if len(items) != 0 {
		t.Fatalf("完成后 active=1 应当为空：%+v", items)
	}
}

func TestDepsCreateSnapshotNoTool(t *testing.T) {
	handler := depsTestHandler(t)
	newDepsFakeTool(DepsTool{Kind: DepsToolMetadata, Reason: "no uv"}).install(t)

	status, payload := depsCall(t, handler.CreateSnapshot,
		httptest.NewRequest(http.MethodPost, "/v1/admin/deps/snapshots",
			strings.NewReader(`{"label":"  before   upgrade  "}`)))
	if status != http.StatusOK {
		t.Fatalf("应当成功（读元数据也能拍快照）：%d %+v", status, payload)
	}
	data, _ := payload["data"].(map[string]any)
	meta, _ := data["snapshot"].(map[string]any)
	if meta["label"] != "before upgrade" {
		t.Fatalf("标签应当被归一：%+v", meta["label"])
	}
	if data["storage"] != DepsSnapshotStorageFile {
		t.Fatalf("storage 应当是 file：%+v", data["storage"])
	}
	if meta["trigger"] != "manual" {
		t.Fatalf("trigger 应当是 manual：%+v", meta["trigger"])
	}
}

func TestDepsCreateSnapshotLabelTooLong(t *testing.T) {
	handler := depsTestHandler(t)
	body := `{"label":"` + strings.Repeat("a", DepsMaxSnapshotLabelLen+1) + `"}`
	status, _ := depsCall(t, handler.CreateSnapshot,
		httptest.NewRequest(http.MethodPost, "/v1/admin/deps/snapshots", strings.NewReader(body)))
	if status != http.StatusBadRequest {
		t.Fatalf("超长标签应当 400：%d", status)
	}
}

func TestDepsListSnapshotsEmpty(t *testing.T) {
	handler := depsTestHandler(t)
	status, payload := depsCall(t, handler.ListSnapshots,
		httptest.NewRequest(http.MethodGet, "/v1/admin/deps/snapshots", nil))
	if status != http.StatusOK {
		t.Fatalf("状态码不对：%d", status)
	}
	data, _ := payload["data"].(map[string]any)
	if count, _ := data["count"].(float64); count != 0 {
		t.Fatalf("初始应当没有快照：%+v", data)
	}
	if data["retention"] != float64(DepsMaxSnapshots) {
		t.Fatalf("保留数不对：%+v", data["retention"])
	}
}

func TestDepsRestoreDryRun(t *testing.T) {
	handler := depsTestHandler(t)
	fake := newDepsFakeTool(DepsTool{Kind: DepsToolPip, Reason: "pip"})
	fake.respond("list", DepsPipResult{OK: true,
		Output: `[{"name":"requests","version":"2.30.0"},{"name":"flask","version":"3.0.0"}]`})
	fake.install(t)

	saved, err := SaveDepsSnapshot(context.Background(), handler.dataRoot,
		[]DepsPackage{{Name: "requests", Version: "2.31.0"}}, "manual", "target",
		1, "", "3.12.4", "/venv/python", "abcdef", time.Unix(1_760_000_000, 0))
	if err != nil {
		t.Fatalf("写快照失败：%v", err)
	}

	request := httptest.NewRequest(http.MethodPost,
		"/v1/admin/deps/snapshots/"+saved.ID+"/restore", strings.NewReader(`{"dry_run":true}`))
	request.SetPathValue("id", saved.ID)
	status, payload := depsCall(t, handler.RestoreSnapshot, request)
	if status != http.StatusOK {
		t.Fatalf("dry_run 应当成功：%d %+v", status, payload)
	}
	data, _ := payload["data"].(map[string]any)
	if data["dry_run"] != true || data["job"] != nil {
		t.Fatalf("dry_run 不该建作业：%+v", data)
	}
	diff, _ := data["diff"].(map[string]any)
	if installCount, _ := diff["install_count"].(float64); installCount != 1 {
		t.Fatalf("应当要装 1 个（版本变化）：%+v", diff)
	}
	if uninstallCount, _ := diff["uninstall_count"].(float64); uninstallCount != 1 {
		t.Fatalf("应当要卸 1 个（flask 多余）：%+v", diff)
	}
}

func TestDepsRestoreNoopWhenIdentical(t *testing.T) {
	handler := depsTestHandler(t)
	fake := newDepsFakeTool(DepsTool{Kind: DepsToolPip, Reason: "pip"})
	fake.respond("list", DepsPipResult{OK: true, Output: `[{"name":"requests","version":"2.31.0"}]`})
	fake.install(t)

	saved, err := SaveDepsSnapshot(context.Background(), handler.dataRoot,
		[]DepsPackage{{Name: "requests", Version: "2.31.0"}}, "manual", "",
		1, "", "3.12.4", "/venv/python", "abcdef", time.Unix(1_760_000_000, 0))
	if err != nil {
		t.Fatalf("写快照失败：%v", err)
	}
	request := httptest.NewRequest(http.MethodPost,
		"/v1/admin/deps/snapshots/"+saved.ID+"/restore", nil)
	request.SetPathValue("id", saved.ID)
	status, payload := depsCall(t, handler.RestoreSnapshot, request)
	if status != http.StatusOK {
		t.Fatalf("无差异应当成功：%d %+v", status, payload)
	}
	data, _ := payload["data"].(map[string]any)
	if data["noop"] != true {
		t.Fatalf("应当标记 noop：%+v", data)
	}
}

func TestDepsRestoreMissingSnapshotIs404(t *testing.T) {
	handler := depsTestHandler(t)
	request := httptest.NewRequest(http.MethodPost,
		"/v1/admin/deps/snapshots/20260101T000000000Z-abcdef/restore", nil)
	request.SetPathValue("id", "20260101T000000000Z-abcdef")
	status, payload := depsCall(t, handler.RestoreSnapshot, request)
	if status != http.StatusNotFound {
		t.Fatalf("不存在的快照应当 404：%d %+v", status, payload)
	}
}

func TestDepsRestoreRejectsTooManyInstalls(t *testing.T) {
	handler := depsTestHandler(t)
	fake := newDepsFakeTool(DepsTool{Kind: DepsToolPip, Reason: "pip"})
	fake.respond("list", DepsPipResult{OK: true, Output: `[]`})
	fake.install(t)

	packages := make([]DepsPackage, 0, DepsMaxRestoreInstalls+1)
	for i := 0; i <= DepsMaxRestoreInstalls; i++ {
		packages = append(packages, DepsPackage{
			Name:    fmt.Sprintf("pkg%03d", i),
			Version: "1.0",
		})
	}
	saved, err := SaveDepsSnapshot(context.Background(), handler.dataRoot, packages, "manual", "",
		1, "", "3.12.4", "/venv/python", "abcdef", time.Unix(1_760_000_000, 0))
	if err != nil {
		t.Fatalf("写快照失败：%v", err)
	}
	request := httptest.NewRequest(http.MethodPost,
		"/v1/admin/deps/snapshots/"+saved.ID+"/restore", nil)
	request.SetPathValue("id", saved.ID)
	status, payload := depsCall(t, handler.RestoreSnapshot, request)
	if status != http.StatusBadRequest {
		t.Fatalf("超过安装上限应当 400：%d %+v", status, payload)
	}
	if !strings.Contains(payload["error"].(string), "restore would install") {
		t.Fatalf("错误文案不对：%+v", payload["error"])
	}
}

func TestDepsUninstallValidation(t *testing.T) {
	handler := depsTestHandler(t)
	body := strings.NewReader(`{"name":"requests==2.31.0"}`)
	status, _ := depsCall(t, handler.Uninstall,
		httptest.NewRequest(http.MethodPost, "/v1/admin/deps/uninstall", body))
	if status != http.StatusBadRequest {
		t.Fatalf("带版本号的卸载应当 400：%d", status)
	}
}

func TestDepsUninstallSucceeds(t *testing.T) {
	handler := depsTestHandler(t)
	fake := newDepsFakeTool(DepsTool{Kind: DepsToolPip, Reason: "pip"})
	fake.respond("list", DepsPipResult{OK: true, Output: `[{"name":"flask","version":"3.0.0"}]`})
	fake.respond("uninstall", DepsPipResult{OK: true, ReturnCode: 0, Output: "Successfully uninstalled flask-3.0.0\n"})
	fake.install(t)

	status, payload := depsCall(t, handler.Uninstall,
		httptest.NewRequest(http.MethodPost, "/v1/admin/deps/uninstall",
			strings.NewReader(`{"name":"flask"}`)))
	if status != http.StatusOK {
		t.Fatalf("卸载应当成功：%d %+v", status, payload)
	}
	data, _ := payload["data"].(map[string]any)
	if data["ok"] != true || data["restart_required"] != true {
		t.Fatalf("响应字段不对：%+v", data)
	}
	if !strings.Contains(data["output"].(string), "Successfully uninstalled") {
		t.Fatalf("输出不对：%+v", data["output"])
	}
}

func TestDepsUninstallFailureIs502(t *testing.T) {
	handler := depsTestHandler(t)
	fake := newDepsFakeTool(DepsTool{Kind: DepsToolPip, Reason: "pip"})
	fake.respond("list", DepsPipResult{OK: true, Output: `[]`})
	fake.respond("uninstall", DepsPipResult{OK: false, ReturnCode: 2, Output: "not installed"})
	fake.install(t)

	status, payload := depsCall(t, handler.Uninstall,
		httptest.NewRequest(http.MethodPost, "/v1/admin/deps/uninstall",
			strings.NewReader(`{"name":"flask"}`)))
	if status != http.StatusBadGateway {
		t.Fatalf("卸载失败应当 502：%d %+v", status, payload)
	}
	params, _ := payload["params"].(map[string]any)
	if !strings.Contains(params["output"].(string), "not installed") {
		t.Fatalf("应当带输出：%+v", params)
	}
}

func TestDepsUninstallBusyIs409(t *testing.T) {
	handler := depsTestHandler(t)
	newDepsFakeTool(DepsTool{Kind: DepsToolPip, Reason: "pip"}).install(t)
	registry := handler.depsJobsRegistry()
	job, _ := registry.Create("install", "requests")

	status, payload := depsCall(t, handler.Uninstall,
		httptest.NewRequest(http.MethodPost, "/v1/admin/deps/uninstall",
			strings.NewReader(`{"name":"flask"}`)))
	if status != http.StatusConflict {
		t.Fatalf("有任务在跑时应当 409：%d %+v", status, payload)
	}
	params, _ := payload["params"].(map[string]any)
	if params["job_id"] != job.ID {
		t.Fatalf("应当带上占用的作业 ID：%+v", params)
	}
}

func TestToolListFallsBackToBuiltinCatalog(t *testing.T) {
	handler := NewToolHandler(nil, nil)
	status, payload := depsCall(t, handler.ListTools,
		httptest.NewRequest(http.MethodGet, "/v1/tools", nil))
	if status != http.StatusOK {
		t.Fatalf("状态码不对：%d", status)
	}
	data, _ := payload["data"].(map[string]any)
	items, _ := data["tools"].([]any)
	if len(items) == 0 {
		t.Fatal("引擎不可用时应回落到内置目录，不该是空列表")
	}
	first, _ := items[0].(map[string]any)
	for _, key := range []string{"name", "description", "parameters", "source"} {
		if _, ok := first[key]; !ok {
			t.Fatalf("条目缺字段 %s：%+v", key, first)
		}
	}
	if first["source"] != "builtin" {
		t.Fatalf("source 应当是 builtin：%+v", first["source"])
	}
}
