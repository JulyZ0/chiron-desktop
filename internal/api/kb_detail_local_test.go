package api

import (
	"context"
	"net/http"
	"testing"
	"time"
)

func TestSerializeKnowledgeDocumentFull(t *testing.T) {
	row := map[string]any{
		"id":                "doc-1",
		"knowledge_base_id": "kb-1",
		"name":              "规格.pdf",
		"file_type":         "pdf",
		"file_size_bytes":   int64(1024),
		"page_count":        int64(12),
		"status":            "ready",
		"pageindex_doc_id":  "pid-9",
		"error_message":     "",
		"metadata":          `{"pages":12}`,
		"created_at":        time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC),
		"updated_at":        nil,
	}
	doc := SerializeKnowledgeDocument(row)
	for _, key := range []string{
		"id", "knowledge_base_id", "name", "file_type", "file_size_bytes", "page_count",
		"status", "pageindex_doc_id", "error_message", "metadata", "created_at", "updated_at",
	} {
		if _, ok := doc[key]; !ok {
			t.Fatalf("缺字段 %s：%+v", key, doc)
		}
	}
	if doc["file_size_bytes"] != 1024 || doc["page_count"] != 12 {
		t.Fatalf("计数不对：%+v", doc)
	}
	metadata, ok := doc["metadata"].(map[string]any)
	if !ok || metadata["pages"] != float64(12) {
		t.Fatalf("metadata 没解出来：%+v", doc["metadata"])
	}
	if doc["created_at"] != "2026-02-03T04:05:06Z" {
		t.Fatalf("时间格式不对：%v", doc["created_at"])
	}
	if doc["updated_at"] != "" {
		t.Fatalf("nil 时间应当空串：%v", doc["updated_at"])
	}
}

func TestSerializeKnowledgeDocumentDefaults(t *testing.T) {
	doc := SerializeKnowledgeDocument(map[string]any{"id": "d"})
	if doc["metadata"] != nil {
		t.Fatalf("没有 metadata 时应当是 nil（JSON null）：%+v", doc["metadata"])
	}
	if doc["file_size_bytes"] != 0 || doc["page_count"] != 0 {
		t.Fatalf("计数缺省应当 0：%+v", doc)
	}
	if doc["status"] != "" || doc["pageindex_doc_id"] != "" {
		t.Fatalf("字符串缺省应当空：%+v", doc)
	}
}

func TestGetKnowledgeBaseLocalWithoutDB(t *testing.T) {
	restore := dbGlobalManagerForTest(t)
	defer restore()

	result := GetKnowledgeBaseLocal(context.Background(), "kb-1", "u1", "1")
	if result.Found {
		t.Fatalf("没有数据库时不应当找到：%+v", result)
	}
	if result.Item != nil {
		t.Fatalf("未找到时 Item 应当为 nil：%+v", result.Item)
	}
}

func TestGetKnowledgeBaseLocalEmptyID(t *testing.T) {
	// 空 id 直接判定未找到，不打库。
	if result := GetKnowledgeBaseLocal(context.Background(), "", "u1", "1"); result.Found {
		t.Fatal("空 id 不该命中")
	}
}

func TestListKnowledgeDocumentsLocalWithoutDB(t *testing.T) {
	restore := dbGlobalManagerForTest(t)
	defer restore()

	_, status, message := ListKnowledgeDocumentsLocal(context.Background(), "kb-1", "u1", "1")
	if status != http.StatusServiceUnavailable {
		t.Fatalf("没有数据库应当 503：%d %s", status, message)
	}
}

func TestListKnowledgeDocumentsLocalRequiresID(t *testing.T) {
	_, status, message := ListKnowledgeDocumentsLocal(context.Background(), "", "u1", "1")
	if status != http.StatusBadRequest {
		t.Fatalf("空 id 应当 400：%d %s", status, message)
	}
}

func TestParseKBInt(t *testing.T) {
	if value, ok := parseKBInt("42"); !ok || value != 42 {
		t.Fatalf("解析失败：%d %v", value, ok)
	}
	for _, bad := range []string{"", "  ", "1x", "-1", "1.5"} {
		if _, ok := parseKBInt(bad); ok {
			t.Fatalf("%q 不该解析成功", bad)
		}
	}
}

// TestKBDetailAndListUseSameAccessRule 是这轮最要紧的一致性断言：
// 详情用 SQL 条件、文档列表用 helper，两者必须表达同一条规则。
func TestKBDetailAndListUseSameAccessRule(t *testing.T) {
	// 两条 SQL 的参数号不同（详情是 $1=id/$2=user/$3=tenant，列表是 $1=user/$2=tenant），
	// 所以只比对**分支形状**，不比参数号。
	for _, want := range []string{
		"user_id = $", "visibility = 'public'", "visibility = 'tenant' AND tenant_id = $",
	} {
		if !containsText(kbDetailSQL, want) {
			t.Fatalf("详情 SQL 缺少可见性分支 %q：%s", want, kbDetailSQL)
		}
		if !containsText(kbListSQL, want) {
			t.Fatalf("列表 SQL 缺少可见性分支 %q：%s", want, kbListSQL)
		}
	}
	// 访问校验用的是 knowledge 包的 helper（见 ListKnowledgeDocumentsLocal），
	// 这里只钉住「详情与列表的 SQL 条件是同一套分支」，避免改一边忘另一边。
}

func containsText(haystack, needle string) bool {
	return len(needle) == 0 || (len(haystack) >= len(needle) && indexOf(haystack, needle) >= 0)
}

func indexOf(haystack, needle string) int {
	for i := 0; i+len(needle) <= len(haystack); i++ {
		if haystack[i:i+len(needle)] == needle {
			return i
		}
	}
	return -1
}
