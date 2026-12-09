package knowledge

import (
	"strings"
	"testing"
)

// ---------- 文档项 ----------

func TestDocItemFromRow(t *testing.T) {
	row := map[string]any{
		"id":              "doc-1",
		"name":            "report.pdf",
		"status":          "ready",
		"page_count":      42,
		"error_message":   "",
		"file_size_bytes": int64(1024),
	}

	item := DocItemFromRow(row)
	if item.ID != "doc-1" || item.Name != "report.pdf" {
		t.Fatalf("基础字段不对：%+v", item)
	}
	if item.Status != DocReady || item.PageCount != 42 {
		t.Fatalf("状态或页数不对：%+v", item)
	}
	if item.FileSizeBytes != 1024 {
		t.Fatalf("文件大小不对：%d", item.FileSizeBytes)
	}
}

// 状态为空或非法时归到 pending，不是 error：
// 没写状态说明还没开始，而不是失败了。
func TestDocItemFromRowDefaultStatus(t *testing.T) {
	for _, raw := range []any{nil, "", "bogus", "READY"} {
		row := map[string]any{"id": "x", "status": raw}
		item := DocItemFromRow(row)

		// "READY" 大写应被归一化成 "ready"
		if raw == "READY" {
			if item.Status != DocReady {
				t.Errorf("大写应归一化，实际 %q", item.Status)
			}
			continue
		}
		if item.Status != DocPending {
			t.Errorf("status=%v 应归到 pending，实际 %q", raw, item.Status)
		}
	}
}

func TestDocItemFromRowPageCountTypes(t *testing.T) {
	cases := []struct {
		value any
		want  int
	}{
		{42, 42},
		{int64(42), 42},
		{float64(42), 42},
		{"not a number", 0},
		{nil, 0},
	}
	for _, c := range cases {
		row := map[string]any{"id": "x", "page_count": c.value}
		if got := DocItemFromRow(row).PageCount; got != c.want {
			t.Errorf("page_count=%v 应得 %d，实际 %d", c.value, c.want, got)
		}
	}
}

// ---------- 聚合 ----------

func TestAggregateEmpty(t *testing.T) {
	progress := Aggregate("kb-1", StatusDisabled, "", nil)

	if progress.Total != 0 || progress.Percent != 0 {
		t.Fatalf("空集合的总数与百分比应为 0：%+v", progress)
	}
	// 没有文档时沿用知识库状态
	if progress.Status != StatusDisabled {
		t.Fatalf("状态应沿用 kb_status，实际 %q", progress.Status)
	}
	if progress.Active {
		t.Fatal("不该是活跃状态")
	}
}

// 全部就绪 → ready，百分比 100。
func TestAggregateAllReady(t *testing.T) {
	docs := []map[string]any{
		{"id": "1", "name": "a.pdf", "status": "ready"},
		{"id": "2", "name": "b.pdf", "status": "ready"},
	}
	progress := Aggregate("kb", StatusIndexing, "", docs)

	if progress.Status != StatusReady {
		t.Fatalf("全就绪应为 ready，实际 %q", progress.Status)
	}
	if progress.Percent != 100 || progress.Indexed != 2 {
		t.Fatalf("计数不对：%+v", progress)
	}
}

// 有文档在索引 → indexing。
func TestAggregateIndexing(t *testing.T) {
	docs := []map[string]any{
		{"id": "1", "status": "ready"},
		{"id": "2", "status": "indexing"},
	}
	progress := Aggregate("kb", StatusReady, "", docs)

	if progress.Status != StatusIndexing {
		t.Fatalf("应为 indexing，实际 %q", progress.Status)
	}
	if !progress.Active {
		t.Fatal("indexing 应是 active")
	}
}

// **知识库在索引且有文档待处理也算 indexing**：
// 知识库刚建好、文档还没开始处理时，报 ready 会误导人。
func TestAggregateKbIndexingWithPending(t *testing.T) {
	docs := []map[string]any{
		{"id": "1", "status": "pending"},
	}
	progress := Aggregate("kb", StatusIndexing, "", docs)

	if progress.Status != StatusIndexing {
		t.Fatalf("应为 indexing，实际 %q", progress.Status)
	}
}

// 知识库不在索引时，pending 文档不该让状态变 indexing。
func TestAggregatePendingWithoutKbIndexing(t *testing.T) {
	docs := []map[string]any{
		{"id": "1", "status": "pending"},
	}
	progress := Aggregate("kb", StatusDisabled, "", docs)

	if progress.Status == StatusIndexing {
		t.Fatal("知识库不在索引时不该报 indexing")
	}
}

// 有失败文档 → error。
func TestAggregateError(t *testing.T) {
	docs := []map[string]any{
		{"id": "1", "status": "ready"},
		{"id": "2", "name": "bad.pdf", "status": "error", "error_message": "解析失败"},
	}
	progress := Aggregate("kb", StatusReady, "", docs)

	if progress.Status != StatusError {
		t.Fatalf("应为 error，实际 %q", progress.Status)
	}
	if progress.Failed != 1 {
		t.Fatalf("失败数应为 1，实际 %d", progress.Failed)
	}
	if len(progress.FailedDocuments) != 1 {
		t.Fatalf("失败文档列表应有 1 项：%v", progress.FailedDocuments)
	}
}

// 百分比按「就绪 + 失败」算已完成。
func TestAggregatePercent(t *testing.T) {
	docs := []map[string]any{
		{"id": "1", "status": "ready"},
		{"id": "2", "status": "error"},
		{"id": "3", "status": "pending"},
		{"id": "4", "status": "pending"},
	}
	progress := Aggregate("kb", StatusIndexing, "", docs)

	// (1+1)/4 = 50%
	if progress.Percent != 50 {
		t.Fatalf("应为 50%%，实际 %d", progress.Percent)
	}
}

// 错误消息：知识库级优先，否则汇总前 3 个失败文档。
func TestAggregateErrorMessage(t *testing.T) {
	docs := []map[string]any{
		{"id": "1", "name": "a.pdf", "status": "error", "error_message": "错1"},
		{"id": "2", "name": "b.pdf", "status": "error", "error_message": "错2"},
		{"id": "3", "name": "c.pdf", "status": "error"}, // 无消息
		{"id": "4", "name": "d.pdf", "status": "error", "error_message": "错4"},
	}

	// 知识库级错误优先
	progress := Aggregate("kb", StatusError, "知识库整体失败", docs)
	if progress.ErrorMessage != "知识库整体失败" {
		t.Fatalf("应用知识库级消息：%q", progress.ErrorMessage)
	}

	// 无知识库级消息时汇总前 3 个
	progress = Aggregate("kb", StatusError, "", docs)
	if !strings.Contains(progress.ErrorMessage, "a.pdf: 错1") {
		t.Fatalf("应含第一个失败：%q", progress.ErrorMessage)
	}
	if !strings.Contains(progress.ErrorMessage, "b.pdf: 错2") {
		t.Fatalf("应含第二个失败：%q", progress.ErrorMessage)
	}
	// 只有名字的也要包含
	if !strings.Contains(progress.ErrorMessage, "c.pdf") {
		t.Fatalf("应含第三个：%q", progress.ErrorMessage)
	}
	// 第四个不该出现（只取前 3 个，否则消息会长到没法看）
	if strings.Contains(progress.ErrorMessage, "d.pdf") {
		t.Fatalf("只应取前 3 个：%q", progress.ErrorMessage)
	}
}

// 非法 kb_status 归到 error。
func TestAggregateInvalidKbStatus(t *testing.T) {
	docs := []map[string]any{{"id": "1", "status": "pending"}}
	progress := Aggregate("kb", "bogus", "", docs)

	if progress.Status != StatusError {
		t.Fatalf("非法状态应归 error，实际 %q", progress.Status)
	}
}

// ---------- 模式 ----------

func TestNormalizeMode(t *testing.T) {
	cases := map[string]string{
		"local":   ModeLocal,
		"remote":  ModeRemote,
		"  LOCAL": ModeLocal,
		"Remote ": ModeRemote,
		"bogus":   ModeLocal, // 未知退到 local
		"":        ModeLocal,
	}
	for input, want := range cases {
		if got := NormalizeMode(input); got != want {
			t.Errorf("NormalizeMode(%q) = %q，期望 %q", input, got, want)
		}
	}
}

func TestIsKnownMode(t *testing.T) {
	for _, mode := range []string{"local", "remote", "LOCAL", " Remote "} {
		if !IsKnownMode(mode) {
			t.Errorf("%q 应合法", mode)
		}
	}
	for _, mode := range []string{"", "bogus", "cloud"} {
		if IsKnownMode(mode) {
			t.Errorf("%q 不该合法", mode)
		}
	}
}

// ---------- 运行时 ----------

func TestNewRuntime(t *testing.T) {
	rt := NewRuntime("http://bootstrap:8080/")

	if rt.BootstrapURLOf() != "http://bootstrap:8080" {
		t.Fatalf("应去掉尾部斜杠：%q", rt.BootstrapURLOf())
	}
	if rt.CurrentMode() != ModeLocal {
		t.Fatalf("初始应为 local，实际 %q", rt.CurrentMode())
	}
	if rt.CurrentURL() != "http://bootstrap:8080" {
		t.Fatalf("初始地址应为 bootstrap：%q", rt.CurrentURL())
	}
}

func TestRuntimeApplyRemote(t *testing.T) {
	rt := NewRuntime("http://bootstrap:8080")

	ok := rt.Apply(map[string]any{
		"mode":        "remote",
		"service_url": "http://remote:9090/",
	})
	if !ok {
		t.Fatal("应接受配置")
	}
	if rt.CurrentMode() != ModeRemote {
		t.Fatalf("模式应为 remote，实际 %q", rt.CurrentMode())
	}
	if rt.CurrentURL() != "http://remote:9090" {
		t.Fatalf("应去掉尾部斜杠：%q", rt.CurrentURL())
	}
}

// local 模式回到 bootstrap 地址。
func TestRuntimeApplyLocal(t *testing.T) {
	rt := NewRuntime("http://bootstrap:8080")
	_ = rt.Apply(map[string]any{"mode": "remote", "service_url": "http://remote:9090"})

	ok := rt.Apply(map[string]any{"mode": "local", "service_url": "http://remote:9090"})
	if !ok {
		t.Fatal("应接受配置")
	}
	if rt.CurrentURL() != "http://bootstrap:8080" {
		t.Fatalf("local 应回到 bootstrap：%q", rt.CurrentURL())
	}
}

// 三种拒绝情形都是「保持现状」而不是「切到默认」。
func TestRuntimeApplyRejects(t *testing.T) {
	rt := NewRuntime("http://bootstrap:8080")
	_ = rt.Apply(map[string]any{"mode": "remote", "service_url": "http://remote:9090"})

	cases := []struct {
		name   string
		config map[string]any
	}{
		{"空配置", nil},
		{"空 map", map[string]any{}},
		{"未知模式", map[string]any{"mode": "bogus"}},
		{"remote 无地址", map[string]any{"mode": "remote"}},
		{"remote 空地址", map[string]any{"mode": "remote", "service_url": "   "}},
	}
	for _, c := range cases {
		if rt.Apply(c.config) {
			t.Errorf("%s 应被拒", c.name)
		}
		// 状态必须保持原样
		if rt.CurrentMode() != ModeRemote || rt.CurrentURL() != "http://remote:9090" {
			t.Errorf("%s 之后状态不该变：mode=%q url=%q",
				c.name, rt.CurrentMode(), rt.CurrentURL())
		}
	}
}

func TestRuntimeState(t *testing.T) {
	rt := NewRuntime("http://bootstrap:8080")
	state := rt.State()

	if state.Mode != ModeLocal || state.ServiceURL != "http://bootstrap:8080" {
		t.Fatalf("状态不对：%+v", state)
	}
	if !state.UsingBootstrap {
		t.Fatal("local 模式应标记用 bootstrap")
	}

	// 切到 remote 之后不再 using bootstrap
	_ = rt.Apply(map[string]any{"mode": "remote", "service_url": "http://remote:9090"})
	state = rt.State()
	if state.UsingBootstrap {
		t.Fatal("remote 模式不该标记用 bootstrap")
	}
	if state.ServiceURL != "http://remote:9090" {
		t.Fatalf("地址不对：%q", state.ServiceURL)
	}
}

// 没有 bootstrap 地址时，UsingBootstrap 应为 false。
func TestRuntimeStateNoBootstrap(t *testing.T) {
	rt := NewRuntime("")
	state := rt.State()

	if state.UsingBootstrap {
		t.Fatal("无 bootstrap 地址时不该标记为使用它")
	}
}

func TestRuntimeConstants(t *testing.T) {
	if SettingsChangedChannel != "chiron:settings:changed" {
		t.Fatalf("频道名不对：%q", SettingsChangedChannel)
	}
	if KnowledgeCategory != "knowledge" {
		t.Fatalf("分类名不对：%q", KnowledgeCategory)
	}
	if ReconnectDelaySeconds != 5.0 {
		t.Fatalf("重连间隔不对：%v", ReconnectDelaySeconds)
	}
}
