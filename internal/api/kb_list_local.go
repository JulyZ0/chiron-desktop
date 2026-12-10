package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/knowledge"
)

// 知识库列表的 Go 实现（P7-3）。
//
// 对应 Python `knowledge.list_knowledge_bases` + `_serialize_kb`：
// **可见性规则**是重点，不是简单按 user 过滤——
//
//	user_id = $1            → 自己的
//	visibility = 'public'   → 所有人可见
//	visibility = 'tenant'   → 同租户可见
//
// 字段必须**逐一对齐**：前端与知识库卡片都按 `_serialize_kb` 的键取值，
// 少一个字段就是一处静默的 UI 回归。所以这里保留 Python 的 15 个键，
// 包括 `enabled`（NULL 视为 true）、`index_model`/`chat_model`（来自 config）、
// `config`（对象）与 ISO 时间。
const (
	// kbColumns 与 Python `_KB_COLUMNS` 一致。
	kbColumns = `id, name, COALESCE(description, '') AS description, provider, visibility, status,
	             enabled, document_count, total_size_bytes, config, error_message, created_at, updated_at`

	// kbListSQL 与 Python 列表查询一致（含可见性三分支与倒序）。
	kbListSQL = `SELECT ` + kbColumns + `
	               FROM knowledge_bases
	              WHERE user_id = $1
	                 OR visibility = 'public'
	                 OR (visibility = 'tenant' AND tenant_id = $2)
	              ORDER BY created_at DESC`
)

// SerializeKnowledgeBase 把一行映射成对外字典。
//
// 与 Python `_serialize_kb` 逐字段对应。缺列时按 Python 的默认值处理：
// 字符串空、计数 0、`enabled` 缺省为 true。
func SerializeKnowledgeBase(row map[string]any) map[string]any {
	parsedConfig := asAnyMap(row["config"])
	models := knowledge.KBModelOverrides(parsedConfig)

	// `config` **必须是 nil 而不是空 map**：Python `_maybe_json` 对 NULL/坏 JSON
	// 返回 None，序列化成 `"config": null`；给空 map 会变成 `{}`，前端判空逻辑就错了。
	var configValue any
	if parsedConfig != nil {
		configValue = parsedConfig
	}

	enabled := true
	if value, ok := row["enabled"]; ok && value != nil {
		if flag, isBool := value.(bool); isBool {
			enabled = flag
		}
	}

	return map[string]any{
		"id":               kbText(row["id"]),
		"name":             kbText(row["name"]),
		"description":      kbText(row["description"]),
		"provider":         kbText(row["provider"]),
		"visibility":       kbText(row["visibility"]),
		"status":           kbText(row["status"]),
		"enabled":          enabled,
		"document_count":   intOf(row["document_count"]),
		"total_size_bytes": intOf(row["total_size_bytes"]),
		"credits_consumed": intOf(row["credits_consumed"]),
		"error_message":    kbText(row["error_message"]),
		"index_model":      models["index_model"],
		"chat_model":       models["chat_model"],
		"config":           configValue,
		"created_at":       kbISO(row["created_at"]),
		"updated_at":       kbISO(row["updated_at"]),
	}
}

// ListKnowledgeBasesLocal 查询并序列化列表。
//
// 没有数据库时返回**空列表**而不是错误：Python 侧同样是
// `{"knowledge_bases": [], "count": 0}`——知识库是可选功能，
// 库里没有数据不代表调用方做错了什么。
func ListKnowledgeBasesLocal(ctx context.Context, userID string, tenantID string) map[string]any {
	empty := map[string]any{"knowledge_bases": []map[string]any{}, "count": 0}
	if db.GlobalDBManager == nil {
		return empty
	}
	rows, err := db.GlobalDBManager.FetchAll(ctx, kbListSQL, userID, tenantID)
	if err != nil {
		return empty
	}
	items := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		items = append(items, SerializeKnowledgeBase(row))
	}
	return map[string]any{"knowledge_bases": items, "count": len(items)}
}

// KnowledgeBaseListHandler 是 `GET /v1/kb` 的本地实现。
func KnowledgeBaseListHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		claims := auth.GetClaims(r.Context())
		if claims == nil {
			Unauthorized(w, ErrAuthRequired)
			return
		}
		OK(w, ListKnowledgeBasesLocal(r.Context(), claims.UserID, kbTenantString(claims)))
	}
}

// kbTenantString 把 claims 的租户号转成查询用字符串。
func kbTenantString(claims *auth.Claims) string {
	if claims == nil {
		return ""
	}
	return tenantStr(claims.TenantID)
}

// asAnyMap 把 JSON/JSONB 列转成 map（已是 map 就原样）。
func asAnyMap(value any) map[string]any {
	switch typed := value.(type) {
	case map[string]any:
		return typed
	case []byte:
		return decodeJSONMap(string(typed))
	case string:
		return decodeJSONMap(typed)
	}
	return nil
}

// kbISO 把时间列渲染成 ISO 字符串。
//
// Python 用 `value.isoformat()`；驱动给的是 time.Time，这里统一成 RFC3339
// （秒精度足够，前端只做展示与排序）。
func kbISO(value any) string {
	switch typed := value.(type) {
	case time.Time:
		return typed.Format(time.RFC3339)
	case *time.Time:
		if typed == nil {
			return ""
		}
		return typed.Format(time.RFC3339)
	}
	return kbText(value)
}

// decodeJSONMap 解 JSON 对象；失败返回 nil。
func decodeJSONMap(text string) map[string]any {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return nil
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(trimmed), &out); err != nil {
		return nil
	}
	return out
}
