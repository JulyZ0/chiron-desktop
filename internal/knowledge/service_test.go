package knowledge

import (
	"errors"
	"strings"
	"testing"
)

// ---------- 配置解析 ----------

func TestAsDict(t *testing.T) {
	// 已经是 map
	got := AsDict(map[string]any{"a": 1})
	if got["a"] != 1 {
		t.Fatalf("map 应原样返回：%v", got)
	}

	// JSON 字符串
	got = AsDict(`{"b":2}`)
	if got["b"] != float64(2) {
		t.Fatalf("应解析 JSON：%v", got)
	}

	// 字节
	got = AsDict([]byte(`{"c":3}`))
	if got["c"] != float64(3) {
		t.Fatalf("应解析字节：%v", got)
	}

	// 非法 JSON → 空 map（不报错：配置坏了应退回默认行为）
	for _, raw := range []any{"not json", `[1,2]`, "", nil, 42} {
		if got := AsDict(raw); len(got) != 0 {
			t.Errorf("%v 应返回空 map，实际 %v", raw, got)
		}
	}
}

func TestContextFromRow(t *testing.T) {
	row := map[string]any{
		"id":        "kb-1",
		"tenant_id": int64(42),
		"user_id":   "u1",
		"index_ref": "idx",
		"config":    `{"index_model":"m"}`,
	}
	ctx := ContextFromRow(row, []string{"d1"})

	if ctx.KBID != "kb-1" || ctx.TenantID != 42 {
		t.Fatalf("基础字段不对：%+v", ctx)
	}
	if ctx.UserID != "u1" || ctx.IndexRef != "idx" {
		t.Fatalf("字段不对：%+v", ctx)
	}
	if ctx.Config["index_model"] != "m" {
		t.Fatalf("config 应解析：%v", ctx.Config)
	}
	if len(ctx.DocIDs) != 1 || ctx.DocIDs[0] != "d1" {
		t.Fatalf("docIDs 不对：%v", ctx.DocIDs)
	}
}

func TestToTenantInt(t *testing.T) {
	cases := []struct {
		value any
		want  int64
	}{
		{int(42), 42},
		{int32(42), 42},
		{int64(42), 42},
		{float64(42), 42},
		{"42", 42},
		{"  42  ", 42},
		{"", 0},
		{"not a number", 0},
		{nil, 0},
	}
	for _, c := range cases {
		if got := toTenantInt(c.value); got != c.want {
			t.Errorf("toTenantInt(%v) = %d，期望 %d", c.value, got, c.want)
		}
	}
}

// ---------- 启用状态 ----------

// **三态处理**：字段缺失 → true，NULL → true，有值 → 按值。
// 把「字段缺失」当停用会让所有老数据一夜之间不可用。
func TestKBEnabled(t *testing.T) {
	// 字段缺失（老数据）
	if !KBEnabled(map[string]any{}) {
		t.Fatal("缺 enabled 字段应视为启用")
	}

	// NULL
	if !KBEnabled(map[string]any{"enabled": nil}) {
		t.Fatal("NULL 应视为启用")
	}

	// 显式值
	cases := []struct {
		value any
		want  bool
	}{
		{true, true},
		{false, false},
		{int(1), true},
		{int(0), false},
		{int64(1), true},
		{float64(0), false},
		{"true", true},
		{"false", false},
		{"1", true},
		{"0", false},
		{"TRUE", true},
	}
	for _, c := range cases {
		row := map[string]any{"enabled": c.value}
		if got := KBEnabled(row); got != c.want {
			t.Errorf("enabled=%v 应为 %v，实际 %v", c.value, c.want, got)
		}
	}
}

func TestRequireEnabled(t *testing.T) {
	if err := RequireEnabled(map[string]any{}); err != nil {
		t.Fatalf("启用时不该报错：%v", err)
	}

	err := RequireEnabled(map[string]any{"enabled": false})
	if err == nil {
		t.Fatal("停用时应报错")
	}
	if !errors.Is(err, ErrKnowledgeDisabled) {
		t.Fatalf("应是停用错误：%v", err)
	}
	// 提示要带「去哪里重新启用」
	if !strings.Contains(err.Error(), "详情页") {
		t.Fatalf("应指明操作入口：%v", err)
	}
}

// ---------- 访问控制 ----------

// 两类拒绝给不同的错误：前者是调用方的问题，后者是被访问对象的问题。
func TestRequireCallerAccess(t *testing.T) {
	row := map[string]any{"id": "kb-1"}
	allowAll := func(map[string]any, string, int64) bool { return true }
	denyAll := func(map[string]any, string, int64) bool { return false }

	// 缺身份
	err := RequireCallerAccess(row, "", 0, allowAll)
	if err == nil {
		t.Fatal("缺身份应报错")
	}
	if !errors.Is(err, ErrKnowledgeAccessDenied) {
		t.Fatalf("应是访问拒绝：%v", err)
	}
	if !strings.Contains(err.Error(), "caller identity") {
		t.Fatalf("应说明缺身份：%v", err)
	}

	// 空白身份也算缺
	err = RequireCallerAccess(row, "   ", 0, allowAll)
	if err == nil {
		t.Fatal("空白身份应报错")
	}

	// 有身份但无权限
	err = RequireCallerAccess(row, "u1", 1, denyAll)
	if err == nil {
		t.Fatal("无权限应报错")
	}
	if !strings.Contains(err.Error(), "not accessible") {
		t.Fatalf("应说明无权访问：%v", err)
	}

	// 有权限
	if err := RequireCallerAccess(row, "u1", 1, allowAll); err != nil {
		t.Fatalf("有权限不该报错：%v", err)
	}

	// 无检查器时放行（上层已鉴权）
	if err := RequireCallerAccess(row, "u1", 1, nil); err != nil {
		t.Fatalf("无检查器应放行：%v", err)
	}
}

// 身份要 trim 之后再传给检查器。
func TestRequireCallerAccessTrimsIdentity(t *testing.T) {
	var received string
	checker := func(_ map[string]any, userID string, _ int64) bool {
		received = userID
		return true
	}
	_ = RequireCallerAccess(map[string]any{}, "  u1  ", 0, checker)

	if received != "u1" {
		t.Fatalf("应传入 trim 后的身份：%q", received)
	}
}

// ---------- 序列化 ----------

// answer 要 TrimSpace：模型常返回带前后空白的文本。
func TestSerializeAnswer(t *testing.T) {
	result := AnswerResult{
		Answer: "  答案  ",
		Citations: []Citation{
			{DocName: "abc-1", Page: PageOf(1)},
		},
	}
	serialized := SerializeAnswer(result)

	if serialized.Answer != "答案" {
		t.Fatalf("应去掉前后空白：%q", serialized.Answer)
	}
	if len(serialized.Citations) != 1 {
		t.Fatalf("引用数不对：%v", serialized.Citations)
	}
}

// 空引用要变成空数组而不是 null。
func TestSerializeAnswerEmptyCitations(t *testing.T) {
	serialized := SerializeAnswer(AnswerResult{Answer: "x"})
	if serialized.Citations == nil {
		t.Fatal("引用应是空数组而不是 nil")
	}
	if len(serialized.Citations) != 0 {
		t.Fatalf("应为空：%v", serialized.Citations)
	}
}

// ---------- 执行器状态修正 ----------

// 解决「索引卡住」：状态显示 indexing 但执行器已死，记录也不再更新。
func TestApplyWorkerStatusFixesStuckIndexing(t *testing.T) {
	dead := false
	progress := Progress{
		KBID:   "kb",
		Status: StatusIndexing,
		Active: true,
	}

	fixed := ApplyWorkerStatus(progress, WorkerStatusInput{
		Provider:    ProviderSelfhosted,
		Stale:       true,
		WorkerAlive: &dead,
	})

	if fixed.Status != StatusError {
		t.Fatalf("应改判为 error，实际 %q", fixed.Status)
	}
	if fixed.Active {
		t.Fatal("不该再是 active")
	}
	if !strings.Contains(fixed.ErrorMessage, "pageindex-worker") {
		t.Fatalf("应说明执行器问题：%q", fixed.ErrorMessage)
	}
	if !strings.Contains(fixed.ErrorMessage, "重试") {
		t.Fatalf("应给出行动建议：%q", fixed.ErrorMessage)
	}
}

// 三个条件缺一不可。
func TestApplyWorkerStatusRequiresAllConditions(t *testing.T) {
	dead := false
	alive := true

	cases := []struct {
		name     string
		progress Progress
		input    WorkerStatusInput
	}{
		{
			"状态不是 indexing",
			Progress{Status: StatusReady},
			WorkerStatusInput{Provider: ProviderSelfhosted, Stale: true, WorkerAlive: &dead},
		},
		{
			"记录没过期",
			Progress{Status: StatusIndexing},
			WorkerStatusInput{Provider: ProviderSelfhosted, Stale: false, WorkerAlive: &dead},
		},
		{
			"心跳是活的",
			Progress{Status: StatusIndexing},
			WorkerStatusInput{Provider: ProviderSelfhosted, Stale: true, WorkerAlive: &alive},
		},
		{
			"云端模式",
			Progress{Status: StatusIndexing},
			WorkerStatusInput{Provider: ProviderCloud, Stale: true, WorkerAlive: &dead},
		},
	}

	for _, c := range cases {
		got := ApplyWorkerStatus(c.progress, c.input)
		if got.Status != c.progress.Status {
			t.Errorf("%s：不该改判，从 %q 变成 %q", c.name, c.progress.Status, got.Status)
		}
	}
}

// **nil 与 false 的区别很关键**：Redis 连不上时心跳是 nil，
// 此时改判会把正常运行中的索引标成失败。
func TestApplyWorkerStatusNilHeartbeat(t *testing.T) {
	progress := Progress{Status: StatusIndexing, Active: true}

	got := ApplyWorkerStatus(progress, WorkerStatusInput{
		Provider:    ProviderSelfhosted,
		Stale:       true,
		WorkerAlive: nil, // 查不到
	})

	if got.Status != StatusIndexing {
		t.Fatalf("查不到心跳时不该改判，实际 %q", got.Status)
	}
	if !got.Active {
		t.Fatal("应保持 active")
	}
}

func TestWorkerAliveForCloud(t *testing.T) {
	if WorkerAliveForCloud() != nil {
		t.Fatal("云端应返回 nil（不适用），不是 false")
	}
}

func TestStaleThreshold(t *testing.T) {
	if StaleThresholdSeconds != 120.0 {
		t.Fatalf("阈值应为 120 秒，实际 %v", StaleThresholdSeconds)
	}
}

// ---------- 指标 ----------

// zero_hit 的判定是**既没有引用也没有答案**：
// 只有其中一个说明检索到了东西。
func TestBuildSuccessMetrics(t *testing.T) {
	cases := []struct {
		name     string
		result   AnswerResult
		wantHits int
		wantZero bool
	}{
		{"有引用有答案", AnswerResult{Answer: "a", Citations: []Citation{{DocName: "x-1"}}}, 1, false},
		{"只有答案", AnswerResult{Answer: "a"}, 0, false},
		{"只有引用", AnswerResult{Citations: []Citation{{DocName: "x-1"}}}, 1, false},
		{"都没有", AnswerResult{}, 0, true},
		{"答案只有空白", AnswerResult{Answer: "   "}, 0, true},
	}

	for _, c := range cases {
		metrics := BuildSuccessMetrics("kb", "u1", c.result, 100)
		if metrics.Hits != c.wantHits {
			t.Errorf("%s：hits 应为 %d，实际 %d", c.name, c.wantHits, metrics.Hits)
		}
		if metrics.ZeroHit != c.wantZero {
			t.Errorf("%s：zero_hit 应为 %v，实际 %v", c.name, c.wantZero, metrics.ZeroHit)
		}
		if metrics.LatencyMS != 100 {
			t.Errorf("%s：延迟不对 %d", c.name, metrics.LatencyMS)
		}
	}
}

func TestBuildFailureMetrics(t *testing.T) {
	err := errors.New("超时")
	metrics := BuildFailureMetrics("kb", "u1", err, 500)

	if metrics.Err != err {
		t.Fatal("错误未记录")
	}
	if metrics.Hits != 0 || metrics.ZeroHit {
		t.Fatalf("失败时不该有 hits：%+v", metrics)
	}
	if metrics.LatencyMS != 500 {
		t.Fatalf("延迟不对：%d", metrics.LatencyMS)
	}
}

func TestErrorTypes(t *testing.T) {
	// 两个专用错误都应可 Is 到基类
	for _, err := range []error{ErrKnowledgeDisabled, ErrKnowledgeAccessDenied} {
		if !errors.Is(err, ErrKnowledge) {
			t.Errorf("%v 应是知识库错误", err)
		}
	}
	// 彼此可区分
	if errors.Is(ErrKnowledgeDisabled, ErrKnowledgeAccessDenied) {
		t.Fatal("停用与无权限应可区分")
	}
}
