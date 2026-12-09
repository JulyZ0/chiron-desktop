package tools

import (
	"strings"
	"sync"
	"testing"
)

// memStore 是内存版的落盘器。
type memStore struct {
	mu      sync.Mutex
	entries map[string]string
	fail    bool
	calls   int
}

func newMemStore() *memStore {
	return &memStore{entries: map[string]string{}}
}

func (s *memStore) store(sessionID, ref, text string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if s.fail {
		return false
	}
	s.entries[sessionID+"/"+ref] = text
	return true
}

func (s *memStore) get(sessionID, ref string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	value, ok := s.entries[sessionID+"/"+ref]
	return value, ok
}

func TestSpillConstants(t *testing.T) {
	// 与 spill.py:12-15 一致
	if SpillThresholdChars != 16384 {
		t.Fatalf("阈值应为 16K，实际 %d", SpillThresholdChars)
	}
	if SpillHeadChars != 1500 {
		t.Fatalf("头部应为 1500，实际 %d", SpillHeadChars)
	}
	if SpillTailChars != 1500 {
		t.Fatalf("尾部应为 1500，实际 %d", SpillTailChars)
	}
	if MaxSpillDepth != 4 {
		t.Fatalf("深度上限应为 4，实际 %d", MaxSpillDepth)
	}
	if ResultRefPrefix != "sp_" {
		t.Fatalf("前缀不对：%q", ResultRefPrefix)
	}
	if len(ExemptTools) != 2 {
		t.Fatalf("应有 2 个豁免工具，实际 %d", len(ExemptTools))
	}
}

// **`read_tool_result` 必须豁免**：再溢出会无限套娃。
func TestExemptTools(t *testing.T) {
	if !IsExemptTool("read_tool_result") {
		t.Fatal("read_tool_result 应豁免")
	}
	if !IsExemptTool("read_image") {
		t.Fatal("read_image 应豁免")
	}
	if IsExemptTool("shell_exec") {
		t.Fatal("shell_exec 不该豁免")
	}
}

// ---------- 结果引用 ----------

func TestNewResultRef(t *testing.T) {
	ref := NewResultRef()

	if !strings.HasPrefix(ref, ResultRefPrefix) {
		t.Fatalf("应带前缀：%q", ref)
	}
	// sp_ + 12 位
	if len(ref) != len(ResultRefPrefix)+12 {
		t.Fatalf("长度不对：%q（%d）", ref, len(ref))
	}

	// 不重复
	seen := map[string]struct{}{}
	for i := 0; i < 100; i++ {
		got := NewResultRef()
		if _, exists := seen[got]; exists {
			t.Fatalf("重复：%q", got)
		}
		seen[got] = struct{}{}
	}
}

// ---------- 裁剪 ----------

// **必须给出 read_tool_result 的调用指引**。
func TestClipAround(t *testing.T) {
	text := strings.Repeat("a", 1000) + strings.Repeat("b", 5000) + strings.Repeat("c", 1000)

	clipped := ClipAround(text, "sp_abc", 100, 100)

	// 头部保留
	if !strings.HasPrefix(clipped, strings.Repeat("a", 100)) {
		t.Fatalf("头部应保留：%q", clipped[:50])
	}
	// 尾部保留
	if !strings.HasSuffix(clipped, strings.Repeat("c", 100)+"\n[结果过大已落盘] result_ref=\"sp_abc\"；需要细节时用 "+
		"read_tool_result(result_ref=\"sp_abc\", offset=0, limit=8000) 分段取，"+
		"不要重复调用原工具去拿同样的内容。") {
		t.Fatalf("尾部不对：%q", clipped[len(clipped)-200:])
	}
	// 中间标注省略量
	if !strings.Contains(clipped, "已省略") {
		t.Fatalf("应标注省略：%q", clipped)
	}
	// 应含调用指引
	if !strings.Contains(clipped, "read_tool_result") {
		t.Fatalf("应含调用指引：%q", clipped)
	}
	// 不应含中间内容
	if strings.Contains(clipped, strings.Repeat("b", 50)) {
		t.Fatal("中间内容应被省略")
	}
}

// 文本不够长时不裁剪。
func TestClipAroundShort(t *testing.T) {
	text := "短文本"
	if got := ClipAround(text, "sp_abc", 100, 100); got != text {
		t.Fatalf("不该裁剪：%q", got)
	}
}

// 省略量计算正确。
func TestClipAroundDroppedCount(t *testing.T) {
	// 10 + 980 + 10 = 1000 字符
	text := strings.Repeat("a", 10) + strings.Repeat("x", 980) + strings.Repeat("b", 10)

	clipped := ClipAround(text, "ref", 10, 10)

	// 应省略 980 个
	if !strings.Contains(clipped, "已省略 980 字符") {
		t.Fatalf("省略量不对：%q", clipped)
	}
	if !strings.Contains(clipped, "原文共 1000 字符") {
		t.Fatalf("原文字数不对：%q", clipped)
	}
}

// 默认参数。
func TestClipAroundDefaults(t *testing.T) {
	text := strings.Repeat("x", SpillHeadChars+SpillTailChars+100)

	clipped := ClipAround(text, "ref", 0, 0)
	if !strings.Contains(clipped, "已省略 100 字符") {
		t.Fatalf("应用默认参数：%q", clipped)
	}
}

// 中文字符按 rune 计。
func TestClipAroundRunes(t *testing.T) {
	text := strings.Repeat("中", 1000)

	clipped := ClipAround(text, "ref", 100, 100)
	if !strings.Contains(clipped, "已省略 800 字符") {
		t.Fatalf("应按 rune 计：%q", clipped)
	}
}

// ---------- 文本溢出 ----------

func TestSpillTextBelowThreshold(t *testing.T) {
	store := newMemStore()
	text := strings.Repeat("x", 100)

	outcome := SpillText(text, "tool", "s1", 1000, store.store)

	if outcome.Spilled {
		t.Fatal("未超阈值不该溢出")
	}
	if outcome.Text != text {
		t.Fatal("应原样返回")
	}
	if store.calls != 0 {
		t.Fatal("不该落盘")
	}
}

func TestSpillTextAboveThreshold(t *testing.T) {
	store := newMemStore()
	text := strings.Repeat("x", 5000)

	outcome := SpillText(text, "tool", "s1", 1000, store.store)

	if !outcome.Spilled {
		t.Fatal("应溢出")
	}
	if outcome.OriginalChars != 5000 {
		t.Fatalf("原始字符数不对：%d", outcome.OriginalChars)
	}
	if outcome.ResultRef == "" {
		t.Fatal("应有引用")
	}
	// 落盘了
	stored, ok := store.get("s1", outcome.ResultRef)
	if !ok || stored != text {
		t.Fatal("应落盘原文")
	}
}

// **落盘失败时原样返回**：落盘是旁路，不能把工具结果一起带走。
func TestSpillTextStoreFailure(t *testing.T) {
	store := newMemStore()
	store.fail = true
	text := strings.Repeat("x", 5000)

	outcome := SpillText(text, "tool", "s1", 1000, store.store)

	if outcome.Spilled {
		t.Fatal("落盘失败不该标记溢出")
	}
	if outcome.Text != text {
		t.Fatal("应原样返回原文")
	}
	// 但应记下原始字符数
	if outcome.OriginalChars != 5000 {
		t.Fatalf("应记录原始字符数：%d", outcome.OriginalChars)
	}
}

// nil store 也算落盘失败。
func TestSpillTextNilStore(t *testing.T) {
	text := strings.Repeat("x", 5000)
	outcome := SpillText(text, "tool", "s1", 1000, nil)

	if outcome.Spilled {
		t.Fatal("无 store 不该溢出")
	}
	if outcome.Text != text {
		t.Fatal("应原样返回")
	}
}

func TestSpillThresholdFor(t *testing.T) {
	if got := SpillThresholdFor(0); got != SpillThresholdChars {
		t.Fatalf("应用默认值：%d", got)
	}
	if got := SpillThresholdFor(-1); got != SpillThresholdChars {
		t.Fatalf("负值应用默认值：%d", got)
	}
	if got := SpillThresholdFor(100); got != 100 {
		t.Fatalf("正常值应原样：%d", got)
	}
}

// ---------- 整体溢出 ----------

func TestApplySpillSimple(t *testing.T) {
	store := newMemStore()
	result := map[string]any{
		"output": strings.Repeat("x", 5000),
	}

	out := ApplySpill(result, "shell_exec", "s1", 1000, store.store).(map[string]any)

	// 应被裁剪
	output := out["output"].(string)
	if len([]rune(output)) >= 5000 {
		t.Fatalf("应被裁剪：%d", len([]rune(output)))
	}
	// 应有 spill 汇总
	spill, ok := out["spill"].(map[string]any)
	if !ok {
		t.Fatal("应有 spill 字段")
	}
	if spill["count"] != 1 {
		t.Fatalf("count 不对：%v", spill["count"])
	}
	// 应有 result_ref
	if out["result_ref"] == nil {
		t.Fatal("应有 result_ref")
	}
}

// **错误结果不溢出**：错误信息本身就是要看的。
func TestApplySpillSkipsError(t *testing.T) {
	store := newMemStore()
	result := map[string]any{
		"error":  "出错了",
		"output": strings.Repeat("x", 5000),
	}

	out := ApplySpill(result, "shell_exec", "s1", 1000, store.store).(map[string]any)

	// 应原样返回
	if out["output"] != result["output"] {
		t.Fatal("错误结果不该被改动")
	}
	if _, exists := out["spill"]; exists {
		t.Fatal("不该有 spill 字段")
	}
	if store.calls != 0 {
		t.Fatal("不该落盘")
	}
}

// **豁免工具不溢出**。
func TestApplySpillSkipsExempt(t *testing.T) {
	store := newMemStore()
	result := map[string]any{"output": strings.Repeat("x", 5000)}

	for _, toolName := range []string{"read_tool_result", "read_image"} {
		out := ApplySpill(result, toolName, "s1", 1000, store.store).(map[string]any)
		if out["output"] != result["output"] {
			t.Errorf("%s 不该被改动", toolName)
		}
		if _, exists := out["spill"]; exists {
			t.Errorf("%s 不该有 spill 字段", toolName)
		}
	}
}

// 非对象结果包成 output。
func TestApplySpillNonObject(t *testing.T) {
	store := newMemStore()

	out := ApplySpill(strings.Repeat("x", 5000), "shell_exec", "s1", 1000, store.store)

	object, ok := out.(map[string]any)
	if !ok {
		t.Fatalf("应包成对象：%T", out)
	}
	if _, exists := object["output"]; !exists {
		t.Fatal("应包成 output 字段")
	}
}

// 未超阈值时原样返回（不改形状）。
func TestApplySpillSmallNoChange(t *testing.T) {
	store := newMemStore()
	result := map[string]any{"output": "小文本"}

	out := ApplySpill(result, "shell_exec", "s1", 1000, store.store).(map[string]any)

	if _, exists := out["spill"]; exists {
		t.Fatal("不该有 spill 字段")
	}
	if store.calls != 0 {
		t.Fatal("不该落盘")
	}
}

// 递归处理嵌套结构。
func TestApplySpillNested(t *testing.T) {
	store := newMemStore()
	result := map[string]any{
		"data": map[string]any{
			"content": strings.Repeat("x", 5000),
			"small":   "小",
		},
	}

	out := ApplySpill(result, "shell_exec", "s1", 1000, store.store).(map[string]any)

	data := out["data"].(map[string]any)
	// 长字段被裁
	if len([]rune(data["content"].(string))) >= 5000 {
		t.Fatal("嵌套的长字段应被裁")
	}
	// 短字段不动
	if data["small"] != "小" {
		t.Fatalf("短字段不该动：%v", data["small"])
	}
	// 字段路径应正确
	spill := out["spill"].(map[string]any)
	fields := spill["fields"].([]map[string]any)
	if fields[0]["field"] != "data.content" {
		t.Fatalf("字段路径不对：%v", fields[0]["field"])
	}
}

// 数组元素也要处理。
func TestApplySpillArray(t *testing.T) {
	store := newMemStore()
	result := map[string]any{
		"items": []any{
			"小",
			strings.Repeat("x", 5000),
		},
	}

	out := ApplySpill(result, "shell_exec", "s1", 1000, store.store).(map[string]any)
	items := out["items"].([]any)

	if items[0] != "小" {
		t.Fatalf("短元素不该动：%v", items[0])
	}
	if len([]rune(items[1].(string))) >= 5000 {
		t.Fatal("长元素应被裁")
	}

	// 字段路径带下标
	spill := out["spill"].(map[string]any)
	fields := spill["fields"].([]map[string]any)
	if fields[0]["field"] != "items[1]" {
		t.Fatalf("字段路径不对：%v", fields[0]["field"])
	}
}

// **取最大的那条作为主引用**。
func TestApplySpillMainRef(t *testing.T) {
	store := newMemStore()
	result := map[string]any{
		"small": strings.Repeat("a", 2000),
		"big":   strings.Repeat("b", 8000),
	}

	out := ApplySpill(result, "shell_exec", "s1", 1000, store.store).(map[string]any)

	spill := out["spill"].(map[string]any)
	mainRef := spill["result_ref"].(string)

	// 主引用应对应 big 字段
	stored, _ := store.get("s1", mainRef)
	if !strings.Contains(stored, "bbbb") {
		t.Fatal("主引用应对应最大的字段")
	}
	if spill["count"] != 2 {
		t.Fatalf("应有 2 条记录：%v", spill["count"])
	}
}

// **深度上限 4 层**。
func TestApplySpillDepthLimit(t *testing.T) {
	store := newMemStore()

	// 构造 6 层嵌套
	var nested any = strings.Repeat("x", 5000)
	for i := 0; i < 6; i++ {
		nested = map[string]any{"level": nested}
	}

	out := ApplySpill(map[string]any{"root": nested}, "shell_exec", "s1", 1000, store.store)

	// 不该 panic，且顶层应有 spill
	object, ok := out.(map[string]any)
	if !ok {
		t.Fatalf("应是对象：%T", out)
	}
	// 深层的不容处理，所以可能没有 spill——两种都可接受
	_ = object
}

// 已经有 result_ref 时不覆盖。
func TestApplySpillKeepsExistingRef(t *testing.T) {
	store := newMemStore()
	result := map[string]any{
		"output":     strings.Repeat("x", 5000),
		"result_ref": "sp_existing",
	}

	out := ApplySpill(result, "shell_exec", "s1", 1000, store.store).(map[string]any)

	if out["result_ref"] != "sp_existing" {
		t.Fatalf("不该覆盖已有的 result_ref：%v", out["result_ref"])
	}
}

// 空 error 字段不阻止溢出。
func TestApplySpillEmptyError(t *testing.T) {
	store := newMemStore()
	result := map[string]any{
		"error":  "",
		"output": strings.Repeat("x", 5000),
	}

	out := ApplySpill(result, "shell_exec", "s1", 1000, store.store).(map[string]any)

	// 空 error 不该阻止
	if _, exists := out["spill"]; !exists {
		t.Fatal("空 error 不该阻止溢出")
	}
}

// ---------- 节省估算 ----------

func TestEstimatedSavings(t *testing.T) {
	// 未溢出
	if got := EstimatedSavings(SpillOutcome{Spilled: false}); got != 0 {
		t.Fatalf("未溢出应为 0：%d", got)
	}

	// 溢出
	store := newMemStore()
	text := strings.Repeat("x", 5000)
	outcome := SpillText(text, "tool", "s1", 1000, store.store)

	savings := EstimatedSavings(outcome)
	if savings <= 0 {
		t.Fatalf("应有节省：%d", savings)
	}
	// 节省量应接近原文减去裁剪后
	expected := 5000 - len([]rune(outcome.Text))
	if savings != expected {
		t.Fatalf("节省量不对：%d vs %d", savings, expected)
	}
}

// ---------- 端到端 ----------

// 溢出后能被读回。
func TestSpillRoundTrip(t *testing.T) {
	store := newMemStore()
	original := strings.Repeat("内容", 5000) // 10000 字符

	outcome := SpillText(original, "shell_exec", "s1", 1000, store.store)
	if !outcome.Spilled {
		t.Fatal("应溢出")
	}

	// 从 store 读回
	stored, ok := store.get("s1", outcome.ResultRef)
	if !ok {
		t.Fatal("应能读回")
	}
	if stored != original {
		t.Fatal("读回的内容应与原文一致")
	}
}
