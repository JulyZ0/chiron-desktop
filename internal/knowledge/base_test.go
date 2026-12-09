package knowledge

import (
	"errors"
	"strings"
	"testing"
)

func TestStatusConstants(t *testing.T) {
	// 与 status.py 一致
	if StatusDisabled != "disabled" || StatusIndexing != "indexing" ||
		StatusReady != "ready" || StatusError != "error" {
		t.Fatal("状态常量不对")
	}
	if len(KBStatuses) != 4 {
		t.Fatalf("应有 4 个状态，实际 %d", len(KBStatuses))
	}

	for _, status := range KBStatuses {
		if !IsValidStatus(status) {
			t.Errorf("%q 应合法", status)
		}
	}
	if IsValidStatus("bogus") || IsValidStatus("") {
		t.Fatal("非法状态不该通过")
	}
}

// 只有 indexing 是构建中：它既不是终态也不可用。
func TestIsBuilding(t *testing.T) {
	if !IsBuilding(StatusIndexing) {
		t.Fatal("indexing 应算构建中")
	}
	for _, status := range []string{StatusDisabled, StatusReady, StatusError, "", "bogus"} {
		if IsBuilding(status) {
			t.Errorf("%q 不该算构建中", status)
		}
	}
}

// ready 与 error 都是终态：error 不会自己变成 ready。
func TestIsTerminal(t *testing.T) {
	if !IsTerminal(StatusReady) {
		t.Fatal("ready 应是终态")
	}
	if !IsTerminal(StatusError) {
		t.Fatal("error 应是终态")
	}
	for _, status := range []string{StatusDisabled, StatusIndexing, "", "bogus"} {
		if IsTerminal(status) {
			t.Errorf("%q 不该算终态", status)
		}
	}
}

// ---------- 错误 ----------

func TestErrorHierarchy(t *testing.T) {
	// 所有错误都应可 errors.Is 到基类
	cases := []error{
		ErrProviderUnavailable,
		ErrProviderFailed,
		ErrUnsupportedDocument,
		ErrBlobMissing,
	}
	for _, err := range cases {
		if !errors.Is(err, ErrKnowledge) {
			t.Errorf("%v 应是知识库错误", err)
		}
	}

	// 具体错误之间不该混淆
	if errors.Is(ErrProviderUnavailable, ErrProviderFailed) {
		t.Fatal("不可用与调用失败应可区分")
	}
}

func TestWrapErrors(t *testing.T) {
	err := WrapProviderUnavailable("未配置 token")
	if !errors.Is(err, ErrProviderUnavailable) {
		t.Fatalf("应可 errors.Is：%v", err)
	}
	if !strings.Contains(err.Error(), "未配置 token") {
		t.Fatalf("应含具体原因：%v", err)
	}

	err = WrapProviderFailed("HTTP 500")
	if !errors.Is(err, ErrProviderFailed) {
		t.Fatalf("应可 errors.Is：%v", err)
	}
	if !strings.Contains(err.Error(), "HTTP 500") {
		t.Fatalf("应含具体原因：%v", err)
	}

	err = WrapUnsupportedDocument("file.xyz")
	if !errors.Is(err, ErrUnsupportedDocument) {
		t.Fatalf("应可 errors.Is：%v", err)
	}
	if !strings.Contains(err.Error(), "file.xyz") {
		t.Fatalf("应含文件名：%v", err)
	}

	err = WrapBlobMissing("/tmp/x.pdf")
	if !errors.Is(err, ErrBlobMissing) {
		t.Fatalf("应可 errors.Is：%v", err)
	}
	if !strings.Contains(err.Error(), "/tmp/x.pdf") {
		t.Fatalf("应含路径：%v", err)
	}
}

// ---------- provider 常量 ----------

func TestProviderConstants(t *testing.T) {
	if ProviderSelfhosted != "selfhosted" || ProviderCloud != "cloud" {
		t.Fatal("provider 常量不对")
	}
	if !IsKnownProvider(ProviderSelfhosted) || !IsKnownProvider(ProviderCloud) {
		t.Fatal("已知类型应通过")
	}
	if IsKnownProvider("bogus") || IsKnownProvider("") {
		t.Fatal("未知类型不该通过")
	}
}

// ---------- 引用解析 ----------

// doc_prefix 去掉所有横线：UUID 自带的横线会被当成页码分隔符。
func TestDocPrefix(t *testing.T) {
	cases := map[string]string{
		"abc-def-123": "abcdef123",
		"abcdef":      "abcdef",
		"":            "",
		"a-b-c-d":     "abcd",
	}
	for input, want := range cases {
		if got := DocPrefix(input); got != want {
			t.Errorf("DocPrefix(%q) = %q，期望 %q", input, got, want)
		}
	}
}

// citation_doc_id 取第一个横线之前的部分。
func TestCitationDocID(t *testing.T) {
	cases := []struct {
		name string
		want string
	}{
		{"abcdef-3", "abcdef"},
		{"abcdef-3-5", "abcdef"}, // 只取第一个
		{"abcdef", ""},           // 没有横线不是有效引用
		{"", ""},
		{"  abc-1  ", "abc"}, // 去空白
		{"-1", ""},           // 前缀为空
	}
	for _, c := range cases {
		if got := CitationDocID(c.name); got != c.want {
			t.Errorf("CitationDocID(%q) = %q，期望 %q", c.name, got, c.want)
		}
	}
}

func TestCitationInScope(t *testing.T) {
	docIDs := []string{"abc-def-123", "xyz-789"}

	// 在范围内
	if !CitationInScope("abcdef123-3", docIDs) {
		t.Fatal("应判定在范围内")
	}

	// 不在范围内
	if CitationInScope("other999-3", docIDs) {
		t.Fatal("应判定不在范围内")
	}

	// **解析不出前缀时返回 true**：那不是标准引用格式，
	// 可能是用户直接写的文档名，拦掉会让正常引用失效。
	// 注意「无前缀」指名字里**没有横线**——有横线的会被解析出前缀。
	if !CitationInScope("plainname", docIDs) {
		t.Fatal("无横线的引用应放行")
	}
	if !CitationInScope("", docIDs) {
		t.Fatal("空引用应放行")
	}

	// 空集合
	if CitationInScope("abc-1", nil) {
		t.Fatal("空集合应判定不在范围内")
	}
}

func TestCitationDocKey(t *testing.T) {
	docIDs := []string{"abc-def-123", "xyz-789"}

	// 返回原始 doc_id 而不是前缀：下游要用它查库
	if got := CitationDocKey("abcdef123-3", docIDs); got != "abc-def-123" {
		t.Fatalf("应返回原始 id，实际 %q", got)
	}

	// 找不到
	if got := CitationDocKey("other-1", docIDs); got != "" {
		t.Fatalf("找不到应返回空，实际 %q", got)
	}

	// 无前缀
	if got := CitationDocKey("plain", docIDs); got != "" {
		t.Fatalf("无前缀应返回空，实际 %q", got)
	}

	// 集合里有空串时跳过（docID 必须与前缀精确匹配，
	// "abc-def" 的前缀是 "abcdef" 而不是 "abc"）
	if got := CitationDocKey("abc-1", []string{"", "abc"}); got != "abc" {
		t.Fatalf("应跳过空串，实际 %q", got)
	}
}

// 完整链路：doc_id → 引用名 → 解析回原始 id
func TestCitationRoundTrip(t *testing.T) {
	original := "abc-def-123"
	docIDs := []string{original}

	// 构造引用名
	citationName := DocPrefix(original) + "-3"

	if !CitationInScope(citationName, docIDs) {
		t.Fatalf("%q 应在范围内", citationName)
	}
	if got := CitationDocKey(citationName, docIDs); got != original {
		t.Fatalf("应还原成原始 id，实际 %q", got)
	}
}

// ---------- 数据类 ----------

func TestProviderContext(t *testing.T) {
	ctx := ProviderContext{
		KBID:     "kb-1",
		TenantID: 42,
		UserID:   "u1",
		IndexRef: "idx",
		Config:   map[string]any{"key": "value"},
		DocIDs:   []string{"d1", "d2"},
	}
	if ctx.TenantID != 42 || ctx.KBID != "kb-1" {
		t.Fatalf("字段不对：%+v", ctx)
	}
}

func TestCitationPage(t *testing.T) {
	// 有页码
	citation := Citation{DocName: "abc-3", Page: PageOf(3)}
	if PageValue(citation) != 3 {
		t.Fatalf("应取到页码 3，实际 %d", PageValue(citation))
	}

	// 无页码（整篇引用）
	whole := Citation{DocName: "abc"}
	if PageValue(whole) != 0 {
		t.Fatalf("无页码应返回 0，实际 %d", PageValue(whole))
	}
}

func TestHealthResult(t *testing.T) {
	ok := HealthResult{OK: true, Status: StatusReady}
	if !ok.OK || ok.Status != StatusReady {
		t.Fatalf("字段不对：%+v", ok)
	}

	bad := HealthResult{OK: false, Status: StatusError, Detail: "连不上"}
	if bad.OK || bad.Detail == "" {
		t.Fatalf("失败结果应带原因：%+v", bad)
	}
}

func TestAnswerResult(t *testing.T) {
	result := AnswerResult{
		Answer: "答案",
		Citations: []Citation{
			{DocName: "abc-1", Page: PageOf(1), Snippet: "片段"},
		},
	}
	if result.Answer != "答案" || len(result.Citations) != 1 {
		t.Fatalf("字段不对：%+v", result)
	}
}

// ---------- 接口 ----------

// stubProvider 验证接口可以被实现。
type stubProvider struct{ name string }

func (s stubProvider) Name() string                                 { return s.name }
func (s stubProvider) Health() HealthResult                         { return HealthResult{OK: true} }
func (s stubProvider) Supports(string) bool                         { return true }
func (s stubProvider) PrepareIndex(ProviderContext) (string, error) { return "ref", nil }
func (s stubProvider) SubmitDocument(ProviderContext, string, string, []byte, string) (SubmitResult, error) {
	return SubmitResult{DocID: "d1"}, nil
}
func (s stubProvider) DeleteDocument(ProviderContext, string) error { return nil }
func (s stubProvider) Answer(ProviderContext, string) (AnswerResult, error) {
	return AnswerResult{Answer: "a"}, nil
}
func (s stubProvider) AgentTools(ProviderContext) []any         { return nil }
func (s stubProvider) AgentInstructions(ProviderContext) string { return "" }

func TestKnowledgeProviderInterface(t *testing.T) {
	var provider KnowledgeProvider = stubProvider{name: "test"}
	if provider.Name() != "test" {
		t.Fatalf("名字不对：%q", provider.Name())
	}
	if !provider.Supports("file.pdf") {
		t.Fatal("应支持")
	}
}
