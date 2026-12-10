package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/knowledge"
	"github.com/JulyZ0/chiron-desktop/internal/storage"
)

// 知识库更新 / 删除（`PUT /v1/kb/{id}`、`DELETE /v1/kb/{id}`）的 Go 实现。
//
// 对齐 Python `knowledge.update_knowledge_base` / `delete_knowledge_base`：
//
//	更新  归属必须是创建者（管理员也不行）→ 404/403
//	      模型覆盖写进 `config` JSONB：`(config - removals) || updates`
//	      一个字段都没给 → 400 "no fields to update"
//	删除  创建者或管理员 → 404/403
//	      先删 blob，最后删行（顺序反了会留下无法定位的孤儿对象）
//
// **删除时的一处刻意取舍**：Python 还会调 provider 删远端索引文档。Go 侧还没有
// provider 注册表，这里**只删 blob + 行**，并把 `provider_docs_removed=false` 放进结果——
// 让调用方知道远端可能残留，而不是假装干净。

// kbUpdateColumns 是允许更新的列（白名单，防注入）。
var kbUpdateColumns = map[string]string{
	"name":        "name",
	"description": "description",
	"visibility":  "visibility",
}

// KBUpdateRequest 是更新请求体（nil 表示该字段不出现在请求里）。
type KBUpdateRequest struct {
	Name        *string `json:"name"`
	Description *string `json:"description"`
	Visibility  *string `json:"visibility"`
	IndexModel  *string `json:"index_model"`
	ChatModel   *string `json:"chat_model"`
}

// KBWriteResult 是写操作结果。
type KBWriteResult struct {
	Payload map[string]any
	Status  int
	Code    string
	Error   string
}

// UpdateKnowledgeBaseLocal 更新知识库。
func UpdateKnowledgeBaseLocal(ctx context.Context, kbID, userID string, req KBUpdateRequest) KBWriteResult {
	if db.GlobalDBManager == nil {
		return KBWriteResult{Status: http.StatusServiceUnavailable, Code: "db_unavailable",
			Error: "database unavailable"}
	}

	existing, err := db.GlobalDBManager.FetchOne(ctx,
		`SELECT id, user_id FROM knowledge_bases WHERE id = $1`, kbID)
	if err != nil || existing == nil {
		return KBWriteResult{Status: http.StatusNotFound, Code: "kb_not_found",
			Error: "knowledge base not found"}
	}
	if kbText(existing["user_id"]) != userID {
		return KBWriteResult{Status: http.StatusForbidden, Code: "kb_forbidden",
			Error: "not authorized to update this knowledge base"}
	}

	// ---- 模型覆盖（写 config JSONB）----
	modelsChanged := req.IndexModel != nil || req.ChatModel != nil
	updates := map[string]string{}
	removals := []string{}
	if req.IndexModel != nil {
		if value, normErr := knowledge.NormalizeModelName(*req.IndexModel); normErr == nil && value != "" {
			updates["index_model"] = value
		} else if normErr != nil {
			return KBWriteResult{Status: http.StatusBadRequest, Code: "invalid_model", Error: normErr.Error()}
		} else {
			removals = append(removals, "index_model")
		}
	}
	if req.ChatModel != nil {
		if value, normErr := knowledge.NormalizeModelName(*req.ChatModel); normErr == nil && value != "" {
			updates["chat_model"] = value
		} else if normErr != nil {
			return KBWriteResult{Status: http.StatusBadRequest, Code: "invalid_model", Error: normErr.Error()}
		} else {
			removals = append(removals, "chat_model")
		}
	}
	if modelsChanged && (len(updates) > 0 || len(removals) > 0) {
		patchRaw, _ := json.Marshal(updates)
		if _, execErr := db.GlobalDBManager.Exec(ctx,
			`UPDATE knowledge_bases
			    SET config = ((COALESCE(config, '{}'::jsonb) - $2::text[]) || $3::jsonb),
			        updated_at = NOW()
			  WHERE id = $1`, kbID, removals, json.RawMessage(patchRaw)); execErr != nil {
			return KBWriteResult{Status: http.StatusInternalServerError, Code: "kb_update_failed",
				Error: "update model overrides failed"}
		}
	}

	// ---- 普通字段（动态 SET；语句构造是纯函数，便于逐分支测试）----
	statement, status, code, errMsg := BuildKBUpdateStatement(kbID, req)
	if status != http.StatusOK {
		if status == http.StatusBadRequest && code == "no_fields" && modelsChanged {
			// 只改了模型：回当前生效值，与 Python 同形。
			models := currentKBModels(ctx, kbID)
			return KBWriteResult{Status: http.StatusOK, Payload: map[string]any{
				"id": kbID, "updated": true,
				"index_model": models["index_model"], "chat_model": models["chat_model"],
			}}
		}
		return KBWriteResult{Status: status, Code: code, Error: errMsg}
	}
	if _, execErr := db.GlobalDBManager.Exec(ctx, statement.SQL, statement.Args...); execErr != nil {
		return KBWriteResult{Status: http.StatusInternalServerError, Code: "kb_update_failed",
			Error: "update knowledge base failed"}
	}

	models := currentKBModels(ctx, kbID)
	return KBWriteResult{Status: http.StatusOK, Payload: map[string]any{
		"id": kbID, "updated": true,
		"index_model": models["index_model"], "chat_model": models["chat_model"],
	}}
}

// DeleteKnowledgeBaseLocal 删除知识库。
//
// 顺序固定：**先删 blob，再删行**。反过来会出现"行没了但对象还在"，
// 那种孤儿对象以后既查不到也删不掉。
func DeleteKnowledgeBaseLocal(ctx context.Context, kbID, userID string, isAdmin bool,
	store *storage.AtomicStore) KBWriteResult {

	if db.GlobalDBManager == nil {
		return KBWriteResult{Status: http.StatusServiceUnavailable, Code: "db_unavailable",
			Error: "database unavailable"}
	}
	kbRow, err := db.GlobalDBManager.FetchOne(ctx,
		`SELECT id, user_id, tenant_id, provider, COALESCE(index_ref,'') AS index_ref
		   FROM knowledge_bases WHERE id = $1`, kbID)
	if err != nil || kbRow == nil {
		return KBWriteResult{Status: http.StatusNotFound, Code: "kb_not_found",
			Error: "knowledge base not found"}
	}
	if !isAdmin && kbText(kbRow["user_id"]) != userID {
		return KBWriteResult{Status: http.StatusForbidden, Code: "kb_forbidden",
			Error: "not authorized to delete this knowledge base"}
	}

	docs, _ := db.GlobalDBManager.FetchAll(ctx,
		`SELECT id, COALESCE(storage_key,'') AS storage_key,
		        COALESCE(pageindex_doc_id,'') AS pageindex_doc_id
		   FROM knowledge_documents WHERE knowledge_base_id = $1`, kbID)

	blobsDeleted := 0
	providerDocs := 0
	for _, doc := range docs {
		if kbText(doc["pageindex_doc_id"]) != "" {
			providerDocs++
		}
		storageKey := strings.TrimSpace(kbText(doc["storage_key"]))
		if storageKey == "" || store == nil {
			continue
		}
		if delErr := store.Delete(ctx, kbBlobPrefix+storageKey); delErr == nil {
			blobsDeleted++
		}
	}

	if _, delErr := db.GlobalDBManager.Exec(ctx,
		`DELETE FROM knowledge_bases WHERE id = $1`, kbID); delErr != nil {
		return KBWriteResult{Status: http.StatusInternalServerError, Code: "kb_delete_failed",
			Error: "delete knowledge base failed"}
	}

	return KBWriteResult{Status: http.StatusOK, Payload: map[string]any{
		"id":            kbID,
		"deleted":       true,
		"blobs_deleted": blobsDeleted,
		// 明确告知远端索引没删：Go 侧还没有 provider 注册表。
		"provider_docs_pending": providerDocs,
		"provider_docs_removed": false,
	}}
}

// currentKBModels 读一个知识库当前生效的模型覆盖。
func currentKBModels(ctx context.Context, kbID string) map[string]string {
	if db.GlobalDBManager == nil {
		return map[string]string{"index_model": "", "chat_model": ""}
	}
	row, err := db.GlobalDBManager.FetchOne(ctx,
		`SELECT config FROM knowledge_bases WHERE id = $1`, kbID)
	if err != nil || row == nil {
		return map[string]string{"index_model": "", "chat_model": ""}
	}
	models := knowledge.KBModelOverrides(asAnyMap(row["config"]))
	out := map[string]string{"index_model": "", "chat_model": ""}
	for key, value := range models {
		out[key] = value
	}
	return out
}

// KnowledgeBaseUpdateHandler 是 `PUT /v1/kb/{id}` 的本地实现。
func KnowledgeBaseUpdateHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		claims := auth.GetClaims(r.Context())
		if claims == nil {
			Unauthorized(w, ErrAuthRequired)
			return
		}
		var body KBUpdateRequest
		if err := DecodeJSON(w, r, &body); err != nil {
			BadRequest(w, ErrInvalidReq)
			return
		}
		result := UpdateKnowledgeBaseLocal(r.Context(), r.PathValue("id"), claims.UserID, body)
		if result.Status != http.StatusOK {
			JSONWithCode(w, result.Status, result.Code, nil, result.Error)
			return
		}
		OK(w, result.Payload)
	}
}

// KnowledgeBaseDeleteHandler 是 `DELETE /v1/kb/{id}` 的本地实现。
func KnowledgeBaseDeleteHandler(store *storage.AtomicStore) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		claims := auth.GetClaims(r.Context())
		if claims == nil {
			Unauthorized(w, ErrAuthRequired)
			return
		}
		isAdmin := auth.HasPermission(claims, auth.PermAdminWrite)
		result := DeleteKnowledgeBaseLocal(r.Context(), r.PathValue("id"),
			claims.UserID, isAdmin, store)
		if result.Status != http.StatusOK {
			JSONWithCode(w, result.Status, result.Code, nil, result.Error)
			return
		}
		OK(w, result.Payload)
	}
}

// KBUpdateStatement 是一条待执行的更新语句。
type KBUpdateStatement struct {
	SQL  string
	Args []any
}

// BuildKBUpdateStatement 构造 `UPDATE knowledge_bases` 语句。
//
// 抽成纯函数的理由：动态 SET 最容易出错（列名注入、占位符错位、把 id 当参数），
// 而这部分逻辑一旦埋在 handler 里就必须连数据库才能测。这里返回语句与参数，
// 测试可以直接比对字符串与参数顺序。
//
// 返回 (语句, 状态码, 错误码, 错误消息)；状态码 200 表示可用。
func BuildKBUpdateStatement(kbID string, req KBUpdateRequest) (KBUpdateStatement, int, string, string) {
	assignments := make([]string, 0, 3)
	args := make([]any, 0, 4)

	if req.Name != nil {
		name := strings.TrimSpace(*req.Name)
		if name == "" {
			return KBUpdateStatement{}, http.StatusBadRequest, "invalid_name", "name must not be empty"
		}
		args = append(args, name)
		assignments = append(assignments, kbUpdateColumns["name"]+" = $"+itoaKB(len(args)))
	}
	if req.Description != nil {
		args = append(args, *req.Description)
		assignments = append(assignments, kbUpdateColumns["description"]+" = $"+itoaKB(len(args)))
	}
	if req.Visibility != nil {
		visibility := strings.TrimSpace(*req.Visibility)
		if !isAllowedKBVisibility(visibility) {
			return KBUpdateStatement{}, http.StatusBadRequest, "invalid_visibility",
				"visibility must be 'public', 'private', or 'tenant'"
		}
		args = append(args, visibility)
		assignments = append(assignments, kbUpdateColumns["visibility"]+" = $"+itoaKB(len(args)))
	}
	if len(assignments) == 0 {
		return KBUpdateStatement{}, http.StatusBadRequest, "no_fields", "no fields to update"
	}

	args = append(args, kbID)
	sql := "UPDATE knowledge_bases SET " + strings.Join(assignments, ", ") +
		", updated_at = NOW() WHERE id = $" + itoaKB(len(args))
	return KBUpdateStatement{SQL: sql, Args: args}, http.StatusOK, "", ""
}
