package api

import (
	"context"
	"net/http"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/knowledge"
)

// 知识库详情与文档列表的 Go 实现（P7-3）。
//
// 对应 Python：
//
//	get_knowledge_base  → 单行 + `_serialize_kb`（复用列表的序列化器）
//	list_documents      → 先做访问校验，再按 created_at DESC 取文档 + `_serialize_doc`
//
// **访问校验两条路必须一致**：详情用 SQL 里的三分支可见性条件，
// 文档列表用 `knowledge.KBAccessAllowed` 判同一条规则。两边不一致会出现
// 「列表看得到、点开 404」或反过来的怪现象，所以这里刻意复用同一个 helper。

// kbDetailSQL 与 Python 详情查询一致（三分支可见性内联在 WHERE 里）。
const kbDetailSQL = `SELECT ` + kbColumns + `
	                   FROM knowledge_bases
	                  WHERE id = $1
	                    AND (user_id = $2
	                         OR visibility = 'public'
	                         OR (visibility = 'tenant' AND tenant_id = $3))`

// kbAccessRowSQL 取访问校验需要的四列（Python `list_documents` 的 kb 查询）。
const kbAccessRowSQL = `SELECT id, user_id, visibility, tenant_id
	                      FROM knowledge_bases WHERE id = $1`

// kbDocumentsSQL 与 Python 文档列表查询一致。
const kbDocumentsSQL = `SELECT id, knowledge_base_id, name, file_type, file_size_bytes, page_count,
	       status, pageindex_doc_id, error_message, metadata, created_at, updated_at
	  FROM knowledge_documents
	 WHERE knowledge_base_id = $1
	 ORDER BY created_at DESC`

// KnowledgeBaseDetailResult 是详情查询的结果。
type KnowledgeBaseDetailResult struct {
	// Found 表示知识库存在且调用方可见。
	Found bool
	// Item 是序列化后的字典（Found 为 false 时为空）。
	Item map[string]any
}

// GetKnowledgeBaseLocal 查一条知识库。
//
// 不存在与不可见都返回 Found=false：Python 把两者都变成 404，
// 这样调用方无法用 404/403 的差异探测别人的知识库 id。
func GetKnowledgeBaseLocal(ctx context.Context, kbID, userID, tenantID string) KnowledgeBaseDetailResult {
	if db.GlobalDBManager == nil || kbID == "" {
		return KnowledgeBaseDetailResult{}
	}
	row, err := db.GlobalDBManager.FetchOne(ctx, kbDetailSQL, kbID, userID, tenantID)
	if err != nil || row == nil {
		return KnowledgeBaseDetailResult{}
	}
	return KnowledgeBaseDetailResult{Found: true, Item: SerializeKnowledgeBase(row)}
}

// ListKnowledgeDocumentsLocal 查某个知识库的文档。
//
// 返回 (结果, 状态码, 错误消息)：状态码 200 表示成功；404 表示库不存在；
// 403 表示存在但无权访问。
func ListKnowledgeDocumentsLocal(ctx context.Context, kbID, userID, tenantID string) (map[string]any, int, string) {
	if db.GlobalDBManager == nil {
		return nil, http.StatusServiceUnavailable, "database unavailable"
	}
	if kbID == "" {
		return nil, http.StatusBadRequest, "knowledge base id is required"
	}
	kbRow, err := db.GlobalDBManager.FetchOne(ctx, kbAccessRowSQL, kbID)
	if err != nil || kbRow == nil {
		return nil, http.StatusNotFound, "knowledge base not found"
	}

	tenantValue := knowledge.DefaultTenantID
	if parsed, ok := parseKBInt(tenantID); ok {
		tenantValue = parsed
	}
	if !knowledge.KBAccessAllowed(kbRow, userID, tenantValue) {
		return nil, http.StatusForbidden, "not authorized to view this knowledge base"
	}

	rows, err := db.GlobalDBManager.FetchAll(ctx, kbDocumentsSQL, kbID)
	if err != nil {
		return nil, http.StatusInternalServerError, "cannot read documents"
	}
	documents := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		documents = append(documents, SerializeKnowledgeDocument(row))
	}
	return map[string]any{"documents": documents, "count": len(documents)}, http.StatusOK, ""
}

// SerializeKnowledgeDocument 把一行文档映射成对外字典。
//
// 与 Python `_serialize_doc` 的 12 个键一一对应。`metadata` 与知识库的
// `config` 一样：无值/坏 JSON → **nil**（`null`），不是空 map。
func SerializeKnowledgeDocument(row map[string]any) map[string]any {
	var metadata any
	if parsed := asAnyMap(row["metadata"]); parsed != nil {
		metadata = parsed
	}
	return map[string]any{
		"id":                kbText(row["id"]),
		"knowledge_base_id": kbText(row["knowledge_base_id"]),
		"name":              kbText(row["name"]),
		"file_type":         kbText(row["file_type"]),
		"file_size_bytes":   intOf(row["file_size_bytes"]),
		"page_count":        intOf(row["page_count"]),
		"status":            kbText(row["status"]),
		"pageindex_doc_id":  kbText(row["pageindex_doc_id"]),
		"error_message":     kbText(row["error_message"]),
		"metadata":          metadata,
		"created_at":        kbISO(row["created_at"]),
		"updated_at":        kbISO(row["updated_at"]),
	}
}

// KnowledgeBaseDetailHandler 是 `GET /v1/kb/{id}` 的本地实现。
func KnowledgeBaseDetailHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		claims := auth.GetClaims(r.Context())
		if claims == nil {
			Unauthorized(w, ErrAuthRequired)
			return
		}
		kbID := r.PathValue("id")
		result := GetKnowledgeBaseLocal(r.Context(), kbID, claims.UserID, kbTenantString(claims))
		if !result.Found {
			JSONWithCode(w, http.StatusNotFound, "kb_not_found", nil, "knowledge base not found")
			return
		}
		OK(w, result.Item)
	}
}

// KnowledgeDocumentsHandler 是 `GET /v1/kb/{id}/documents` 的本地实现。
func KnowledgeDocumentsHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		claims := auth.GetClaims(r.Context())
		if claims == nil {
			Unauthorized(w, ErrAuthRequired)
			return
		}
		kbID := r.PathValue("id")
		payload, status, message := ListKnowledgeDocumentsLocal(
			r.Context(), kbID, claims.UserID, kbTenantString(claims))
		if status != http.StatusOK {
			if status == http.StatusNotFound {
				JSONWithCode(w, status, "kb_not_found", nil, message)
				return
			}
			if status == http.StatusForbidden {
				JSONWithCode(w, status, "kb_forbidden", nil, message)
				return
			}
			JSON(w, status, APIResponse{Success: false, Error: message})
			return
		}
		OK(w, payload)
	}
}

// parseKBInt 解析十进制整数（空/非法返回 false）。
func parseKBInt(text string) (int, bool) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return 0, false
	}
	value := 0
	for _, ch := range trimmed {
		if ch < '0' || ch > '9' {
			return 0, false
		}
		value = value*10 + int(ch-'0')
	}
	return value, true
}
