package knowledge

import (
	"strings"
	"testing"
)

// ---------- 令牌指纹 ----------

func TestTokenFingerprint(t *testing.T) {
	fp := TokenFingerprint("internal-token-abc")

	if len(fp) != 12 {
		t.Fatalf("应为 12 个字符，实际 %d：%q", len(fp), fp)
	}
	for _, char := range fp {
		if (char < '0' || char > '9') && (char < 'a' || char > 'f') {
			t.Fatalf("应全是小写十六进制：%q", fp)
		}
	}
	// 确定性
	if TokenFingerprint("internal-token-abc") != fp {
		t.Fatal("同一输入应得同一指纹")
	}
	// 不同输入不同指纹
	if TokenFingerprint("internal-token-xyz") == fp {
		t.Fatal("不同输入该得不同指纹")
	}
}

// ---------- 端点脱敏 ----------

// 只保留 scheme://host:port，去掉 path、query 与 userinfo。
func TestDisplayEndpoint(t *testing.T) {
	cases := map[string]string{
		"http://localhost:8080":                   "http://localhost:8080",
		"http://localhost:8080/v1/prepare":        "http://localhost:8080",
		"https://api.example.com/path?key=secret": "https://api.example.com",
		"http://user:pass@host:9000/x":            "http://host:9000",
		"http://host":                             "http://host",
	}
	for input, want := range cases {
		if got := DisplayEndpoint(input); got != want {
			t.Errorf("DisplayEndpoint(%q) = %q，期望 %q", input, got, want)
		}
	}
}

// 脱敏的关键：不能把 token 漏进错误消息。
func TestDisplayEndpointHidesCredentials(t *testing.T) {
	got := DisplayEndpoint("http://admin:supersecret@host:8080/api?token=abc123")

	if strings.Contains(got, "supersecret") {
		t.Fatalf("不该泄露密码：%q", got)
	}
	if strings.Contains(got, "abc123") {
		t.Fatalf("不该泄露 query 里的 token：%q", got)
	}
	if got != "http://host:8080" {
		t.Fatalf("应只剩 host:port：%q", got)
	}
}

// IPv6 要加方括号，否则无法区分哪部分是端口。
func TestDisplayEndpointIPv6(t *testing.T) {
	got := DisplayEndpoint("http://[::1]:8080/path")
	if got != "http://[::1]:8080" {
		t.Fatalf("IPv6 应保留方括号：%q", got)
	}
}

func TestDisplayEndpointInvalid(t *testing.T) {
	for _, raw := range []string{"", "   ", "not a url", "://missing-scheme", "http://"} {
		if got := DisplayEndpoint(raw); got != "(invalid endpoint)" {
			t.Errorf("%q 应返回 (invalid endpoint)，实际 %q", raw, got)
		}
	}
}

// ---------- 文件类型 ----------

func TestSupportsFile(t *testing.T) {
	cases := []struct {
		mode     string
		filename string
		want     bool
	}{
		{ProviderSelfhosted, "doc.pdf", true},
		{ProviderSelfhosted, "doc.PDF", true}, // 大小写不敏感
		{ProviderSelfhosted, "doc.docx", false},
		{ProviderSelfhosted, "doc.pptx", false},
		{ProviderCloud, "doc.pdf", true},
		{ProviderCloud, "doc.docx", true},
		{ProviderCloud, "doc.pptx", true},
		{ProviderCloud, "doc.ppt", true},
		{ProviderCloud, "doc.doc", true},
		{ProviderCloud, "doc.txt", false},
		{ProviderCloud, "noext", false},
		{ProviderCloud, "", false},
	}
	for _, c := range cases {
		if got := SupportsFile(c.mode, c.filename); got != c.want {
			t.Errorf("SupportsFile(%q, %q) = %v，期望 %v", c.mode, c.filename, got, c.want)
		}
	}
}

// 多个点时取最后一个：`a.b.pdf` 是 PDF。
func TestSupportsFileMultipleDots(t *testing.T) {
	if !SupportsFile(ProviderSelfhosted, "archive.backup.pdf") {
		t.Fatal("应取最后一个点之后的后缀")
	}
	if SupportsFile(ProviderSelfhosted, "file.pdf.exe") {
		t.Fatal("派生的 exe 不该被支持")
	}
}

func TestSupportedSuffixes(t *testing.T) {
	local := SupportedSuffixes(ProviderSelfhosted)
	if len(local) != 1 || local[0] != ".pdf" {
		t.Fatalf("本地应只支持 pdf：%v", local)
	}

	cloud := SupportedSuffixes(ProviderCloud)
	if len(cloud) != 5 {
		t.Fatalf("云端应支持 5 种，实际 %d：%v", len(cloud), cloud)
	}
	// 顺序固定（map 遍历无序，前端依赖顺序展示）
	for i := 1; i < len(cloud); i++ {
		if cloud[i] < cloud[i-1] {
			t.Fatalf("应已排序：%v", cloud)
		}
	}
}

// ---------- 配置检查 ----------

// health 只做配置检查不发请求：它会被频繁调用。
func TestHealthCheck(t *testing.T) {
	// 缺 BaseURL
	result := HealthCheck(RemoteConfig{})
	if result.OK || result.Status != StatusDisabled {
		t.Fatalf("缺地址应 disabled：%+v", result)
	}
	if !strings.Contains(result.Detail, "KNOWLEDGE_SERVICE_URL") {
		t.Fatalf("应指出缺哪个配置：%q", result.Detail)
	}

	// 缺 token
	result = HealthCheck(RemoteConfig{BaseURL: "http://x"})
	if result.OK || !strings.Contains(result.Detail, "INTERNAL_TOKEN") {
		t.Fatalf("缺 token 应 disabled 且指出原因：%+v", result)
	}

	// 云端缺 key
	result = HealthCheck(RemoteConfig{
		BaseURL: "http://x", InternalToken: "t", Mode: ProviderCloud,
	})
	if result.OK || !strings.Contains(result.Detail, "API key") {
		t.Fatalf("云端缺 key 应 disabled：%+v", result)
	}

	// 本地模式不需要 API key
	result = HealthCheck(RemoteConfig{
		BaseURL: "http://x", InternalToken: "t", Mode: ProviderSelfhosted,
	})
	if !result.OK || result.Status != StatusReady {
		t.Fatalf("本地模式配置齐全应 ready：%+v", result)
	}
}

// ---------- 探测结果解释 ----------

func TestInterpretProbe(t *testing.T) {
	// 健康
	result := InterpretProbe(ProbeResult{OK: true}, ProviderSelfhosted, "http://x:8080")
	if !result.OK || result.Status != StatusReady {
		t.Fatalf("应 ready：%+v", result)
	}

	// 自报不可用
	result = InterpretProbe(
		ProbeResult{OK: false, Status: StatusDisabled, Detail: "已停用"},
		ProviderSelfhosted, "http://x:8080")
	if result.OK || result.Status != StatusDisabled {
		t.Fatalf("应 disabled：%+v", result)
	}
	if !strings.Contains(result.Detail, "已停用") {
		t.Fatalf("应含原因：%q", result.Detail)
	}
	if !strings.Contains(result.Detail, "http://x:8080") {
		t.Fatalf("应含端点：%q", result.Detail)
	}
}

// 未知状态不该被当成健康。
func TestInterpretProbeUnknownStatus(t *testing.T) {
	result := InterpretProbe(
		ProbeResult{OK: false, Status: "weird"},
		ProviderSelfhosted, "http://x")
	if result.Status != StatusError {
		t.Fatalf("未知状态应归 error，实际 %q", result.Status)
	}
}

// 自报不可用但没给原因时要有兜底文案。
func TestInterpretProbeNoDetail(t *testing.T) {
	result := InterpretProbe(ProbeResult{OK: false}, ProviderSelfhosted, "http://x")
	if !strings.Contains(result.Detail, "自报不可用") {
		t.Fatalf("应有兜底文案：%q", result.Detail)
	}
}

// worker 没心跳说明能连上但干不了活。
func TestInterpretProbeWorkerDead(t *testing.T) {
	alive := false
	result := InterpretProbe(
		ProbeResult{OK: true, WorkerAlive: &alive},
		ProviderSelfhosted, "http://x")
	if result.OK || result.Status != StatusError {
		t.Fatalf("worker 没心跳应 error：%+v", result)
	}
	if !strings.Contains(result.Detail, "worker") {
		t.Fatalf("应提到 worker：%q", result.Detail)
	}
}

// 云端模式没有本地 worker，不该检查它。
func TestInterpretProbeCloudIgnoresWorker(t *testing.T) {
	alive := false
	result := InterpretProbe(
		ProbeResult{OK: true, WorkerAlive: &alive},
		ProviderCloud, "http://x")
	if !result.OK {
		t.Fatalf("云端模式不该检查 worker：%+v", result)
	}
}

// worker_alive 未提供时不该误判。
func TestInterpretProbeWorkerUnknown(t *testing.T) {
	result := InterpretProbe(ProbeResult{OK: true, WorkerAlive: nil}, ProviderSelfhosted, "http://x")
	if !result.OK {
		t.Fatalf("未提供 worker_alive 时不该误判：%+v", result)
	}
}

// ---------- HTTP 状态分类 ----------

// 401 说明令牌不一致，不是服务故障——两者要采取的动作完全不同。
func TestClassifyHTTPStatus401(t *testing.T) {
	err := ClassifyHTTPStatus(401, "", "http://x:8080", "token-abc")
	if err == nil {
		t.Fatal("401 应报错")
	}
	if !errorsIs(err, ErrProviderUnavailable) {
		t.Fatalf("401 应是「不可用」：%v", err)
	}
	// 要带令牌指纹帮助排障，但不能带令牌本身
	if !strings.Contains(err.Error(), TokenFingerprint("token-abc")) {
		t.Fatalf("应含令牌指纹：%v", err)
	}
	if strings.Contains(err.Error(), "token-abc") {
		t.Fatalf("不该泄露令牌本身：%v", err)
	}
	if !strings.Contains(err.Error(), "INTERNAL_TOKEN") {
		t.Fatalf("应指出排查方向：%v", err)
	}
}

func TestClassifyHTTPStatusOther(t *testing.T) {
	// 带 detail
	err := ClassifyHTTPStatus(500, "数据库连接失败", "http://x", "t")
	if !errorsIs(err, ErrProviderFailed) {
		t.Fatalf("5xx 应是「调用失败」：%v", err)
	}
	if !strings.Contains(err.Error(), "数据库连接失败") {
		t.Fatalf("应含 detail：%v", err)
	}

	// 无 detail 时用状态码
	err = ClassifyHTTPStatus(503, "", "http://x", "t")
	if !strings.Contains(err.Error(), "503") {
		t.Fatalf("应含状态码：%v", err)
	}

	// 2xx/3xx 不报错
	if err := ClassifyHTTPStatus(200, "", "http://x", "t"); err != nil {
		t.Fatalf("200 不该报错：%v", err)
	}
	if err := ClassifyHTTPStatus(302, "", "http://x", "t"); err != nil {
		t.Fatalf("302 不该报错：%v", err)
	}
}

// ---------- detail 提取 ----------

func TestExtractDetail(t *testing.T) {
	// 正常 JSON
	if got := ExtractDetail([]byte(`{"detail":"出错了"}`), 200); got != "出错了" {
		t.Fatalf("应提取 detail：%q", got)
	}

	// 非 JSON 时退回原始文本
	if got := ExtractDetail([]byte("plain text error"), 200); got != "plain text error" {
		t.Fatalf("应退回原文：%q", got)
	}

	// 长文本截断
	long := strings.Repeat("x", 500)
	if got := ExtractDetail([]byte(long), 100); len([]rune(got)) != 100 {
		t.Fatalf("应截到 100 个字符，实际 %d", len([]rune(got)))
	}

	// detail 为空时退回原文
	if got := ExtractDetail([]byte(`{"detail":""}`), 200); !strings.Contains(got, "detail") {
		t.Fatalf("空 detail 应退回原文：%q", got)
	}
}

// ---------- 请求体 ----------

func TestContextPayload(t *testing.T) {
	ctx := ProviderContext{
		KBID:     "kb-1",
		TenantID: 42,
		UserID:   "u1",
		IndexRef: "idx",
		DocIDs:   []string{"d1", "d2"},
	}
	config := RemoteConfig{
		Mode:         ProviderSelfhosted,
		FolderID:     "folder",
		UserFolderID: "user-folder",
		APIKey:       "key",
	}

	payload := ContextPayload(ctx, config, nil)

	if payload["mode"] != ProviderSelfhosted {
		t.Fatalf("mode 不对：%v", payload["mode"])
	}
	// tenant_id 用字符串：可能超出 JS 的安全整数范围
	if payload["tenant_id"] != "42" {
		t.Fatalf("tenant_id 应是字符串 \"42\"，实际 %T %v",
			payload["tenant_id"], payload["tenant_id"])
	}
	if payload["index_ref"] != "idx" {
		t.Fatalf("index_ref 不对：%v", payload["index_ref"])
	}
}

func TestContextPayloadDefaults(t *testing.T) {
	ctx := ProviderContext{KBID: "kb"}
	config := RemoteConfig{Mode: ProviderSelfhosted, FolderID: "folder"}

	payload := ContextPayload(ctx, config, nil)

	// tenant_id 为 0 时发空串
	if payload["tenant_id"] != "" {
		t.Fatalf("tenant_id=0 应发空串：%v", payload["tenant_id"])
	}
	// index_ref 为空时退回 folder_id
	if payload["index_ref"] != "folder" {
		t.Fatalf("应退回 folder_id：%v", payload["index_ref"])
	}
	// doc_ids 为空时发空数组而不是 nil
	docIDs, ok := payload["doc_ids"].([]string)
	if !ok || len(docIDs) != 0 {
		t.Fatalf("doc_ids 应是空数组：%T %v", payload["doc_ids"], payload["doc_ids"])
	}
	// models 为空时发空 map
	if models, ok := payload["models"].(map[string]any); !ok || len(models) != 0 {
		t.Fatalf("models 应是空 map：%v", payload["models"])
	}
}

// ---------- 引用过滤 ----------

// 远程服务可能返回其他知识库的引用，不过滤会让用户看到别人的片段。
func TestScopeCitations(t *testing.T) {
	citations := []Citation{
		{DocName: "abcdef-1", Snippet: "在范围内"},
		{DocName: "other999-2", Snippet: "不在范围内"},
		{DocName: "无横线名字", Snippet: "无法解析，放行"},
	}
	docIDs := []string{"abc-def"}

	kept := ScopeCitations(citations, docIDs)

	// 第一条在范围内（abc-def 去横线是 abcdef）
	// 第二条不在
	// 第三条无横线，按 CitationInScope 的规则放行
	if len(kept) != 2 {
		t.Fatalf("应保留 2 条，实际 %d：%v", len(kept), kept)
	}
	if kept[0].Snippet != "在范围内" {
		t.Fatalf("第一条应保留：%v", kept[0])
	}
	if kept[1].Snippet != "无法解析，放行" {
		t.Fatalf("无横线的应放行：%v", kept[1])
	}
}

// 补全 doc_id。
func TestScopeCitationsFillsDocID(t *testing.T) {
	citations := []Citation{{DocName: "abcdef-1", DocID: ""}}
	kept := ScopeCitations(citations, []string{"abc-def"})

	if len(kept) != 1 || kept[0].DocID != "abc-def" {
		t.Fatalf("应补全 doc_id：%v", kept)
	}
}

// 空 docIDs 时不过滤。
func TestScopeCitationsNoFilter(t *testing.T) {
	citations := []Citation{
		{DocName: "a-1"},
		{DocName: "b-2"},
	}
	if got := ScopeCitations(citations, nil); len(got) != 2 {
		t.Fatalf("无 docIDs 时不该过滤：%v", got)
	}
}
