package api

import (
	"context"
	"fmt"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/knowledge"
)

// memoryToolStore 是 remember/recall/forget/memory_search 的数据面。
//
// 主表 user_memory_entries（L2），memory_search 同时扫 memory_summaries（L3）。
// 所有查询都按 tenant_id + user_id 收敛，避免跨用户泄漏。
type memoryToolStore struct {
	tenant string
	userID string
	store  subagentToolDB
}

func (s *memoryToolStore) db() subagentToolDB {
	if s.store != nil {
		return s.store
	}
	if db.GlobalDBManager != nil {
		return db.GlobalDBManager
	}
	return nil
}

func (s *memoryToolStore) tenantID() int {
	if parsed, ok := parseKBInt(s.tenant); ok {
		return parsed
	}
	return 0
}

func normalizeMemorySlot(slot string) string {
	switch strings.ToLower(strings.TrimSpace(slot)) {
	case "identity":
		return "identity"
	case "preference":
		return "preference"
	case "decision":
		return "decision"
	default:
		return "fact"
	}
}

func (s *memoryToolStore) Remember(ctx context.Context, key, value, slot string) (map[string]any, error) {
	store := s.db()
	if store == nil {
		return map[string]any{"ok": false, "error": "memory store unavailable: database is not configured"}, nil
	}
	key = strings.TrimSpace(key)
	value = strings.TrimSpace(value)
	if key == "" || value == "" {
		return map[string]any{"ok": false, "error": "key and value are required"}, nil
	}
	slot = normalizeMemorySlot(slot)
	tenant := s.tenantID()

	row, err := store.FetchOne(ctx, `
		SELECT id FROM user_memory_entries
		 WHERE tenant_id = $1 AND user_id = $2 AND slot = $3 AND item_key = $4
		   AND status = 'active'
		 LIMIT 1`, tenant, s.userID, slot, key)
	if err != nil {
		return map[string]any{"ok": false, "error": err.Error()}, nil
	}
	if row != nil && stringOf(row["id"]) != "" {
		if _, err := store.Execute(ctx, `
			UPDATE user_memory_entries
			   SET item_value = $1, confidence = $2, source = 'agent', updated_at = now()
			 WHERE id = $3`, value, 0.9, stringOf(row["id"])); err != nil {
			return map[string]any{"ok": false, "error": err.Error()}, nil
		}
		return map[string]any{"ok": true, "key": key, "value": value, "slot": slot, "updated": true}, nil
	}

	if _, err := store.Execute(ctx, `
		INSERT INTO user_memory_entries
		    (tenant_id, user_id, slot, item_key, item_value, confidence, source, status)
		VALUES ($1, $2, $3, $4, $5, $6, 'agent', 'active')`,
		tenant, s.userID, slot, key, value, 0.9); err != nil {
		return map[string]any{"ok": false, "error": err.Error()}, nil
	}
	return map[string]any{"ok": true, "key": key, "value": value, "slot": slot, "updated": false}, nil
}

func (s *memoryToolStore) Recall(ctx context.Context, query, slot string) (map[string]any, error) {
	store := s.db()
	if store == nil {
		return map[string]any{"memories": []map[string]any{}, "count": 0}, nil
	}
	query = strings.TrimSpace(query)
	slot = strings.ToLower(strings.TrimSpace(slot))
	rows, err := store.FetchAll(ctx, `
		SELECT id, slot, item_key, item_value, confidence, access_count, last_accessed_at, updated_at
		  FROM user_memory_entries
		 WHERE tenant_id = $1 AND user_id = $2 AND status = 'active'
		   AND ($3 = '' OR slot = $3)
		   AND ($4 = '' OR item_key ILIKE '%' || $4 || '%' OR item_value ILIKE '%' || $4 || '%')
		 ORDER BY updated_at DESC
		 LIMIT 50`, s.tenantID(), s.userID, slot, query)
	if err != nil {
		return map[string]any{"error": err.Error()}, nil
	}
	items := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		items = append(items, map[string]any{
			"id":               stringOf(row["id"]),
			"slot":             stringOf(row["slot"]),
			"key":              stringOf(row["item_key"]),
			"value":            stringOf(row["item_value"]),
			"confidence":       row["confidence"],
			"access_count":     intOf(row["access_count"]),
			"last_accessed_at": kbISO(row["last_accessed_at"]),
			"updated_at":       kbISO(row["updated_at"]),
		})
	}
	return map[string]any{"memories": items, "count": len(items)}, nil
}

func (s *memoryToolStore) Forget(ctx context.Context, key, slot string) (map[string]any, error) {
	store := s.db()
	if store == nil {
		return map[string]any{"ok": false, "error": "memory store unavailable: database is not configured"}, nil
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return map[string]any{"ok": false, "error": "key is required"}, nil
	}
	slot = strings.ToLower(strings.TrimSpace(slot))
	deleted, err := store.Execute(ctx, `
		UPDATE user_memory_entries
		   SET status = 'deleted', updated_at = now()
		 WHERE tenant_id = $1 AND user_id = $2 AND item_key = $3
		   AND status = 'active'
		   AND ($4 = '' OR slot = $4)`, s.tenantID(), s.userID, key, slot)
	if err != nil {
		return map[string]any{"ok": false, "error": err.Error()}, nil
	}
	return map[string]any{"ok": true, "key": key, "deleted": deleted}, nil
}

func (s *memoryToolStore) Search(ctx context.Context, query string, limit int) (map[string]any, error) {
	store := s.db()
	if store == nil {
		return map[string]any{"results": []map[string]any{}, "count": 0}, nil
	}
	query = strings.TrimSpace(query)
	if query == "" {
		return map[string]any{"ok": false, "error": "query is required"}, nil
	}
	if limit <= 0 {
		limit = 10
	}
	if limit > 50 {
		limit = 50
	}
	entries, err := store.FetchAll(ctx, `
		SELECT id, slot, item_key, item_value, confidence, updated_at
		  FROM user_memory_entries
		 WHERE tenant_id = $1 AND user_id = $2 AND status = 'active'
		   AND (item_key ILIKE '%' || $3 || '%' OR item_value ILIKE '%' || $3 || '%')
		 ORDER BY updated_at DESC
		 LIMIT $4`, s.tenantID(), s.userID, query, limit)
	if err != nil {
		return map[string]any{"error": err.Error()}, nil
	}
	summaries, err := store.FetchAll(ctx, `
		SELECT id, content, created_at
		  FROM memory_summaries
		 WHERE tenant_id = $1 AND user_id = $2 AND status = 'active'
		   AND content ILIKE '%' || $3 || '%'
		 ORDER BY created_at DESC
		 LIMIT $4`, s.tenantID(), s.userID, query, limit)
	if err != nil {
		return map[string]any{"error": err.Error()}, nil
	}

	items := make([]map[string]any, 0, len(entries)+len(summaries))
	for _, row := range entries {
		items = append(items, map[string]any{
			"type":       "memory",
			"id":         stringOf(row["id"]),
			"slot":       stringOf(row["slot"]),
			"key":        stringOf(row["item_key"]),
			"value":      stringOf(row["item_value"]),
			"confidence": row["confidence"],
			"updated_at": kbISO(row["updated_at"]),
		})
	}
	for _, row := range summaries {
		items = append(items, map[string]any{
			"type":       "summary",
			"id":         stringOf(row["id"]),
			"content":    stringOf(row["content"]),
			"created_at": kbISO(row["created_at"]),
		})
	}
	return map[string]any{"results": items, "count": len(items)}, nil
}

// knowledgeToolStore 是 kb_list/kb_search 的数据面。
type knowledgeToolStore struct {
	tenant string
	userID string
	store  subagentToolDB
}

func (s *knowledgeToolStore) db() subagentToolDB {
	if s.store != nil {
		return s.store
	}
	if db.GlobalDBManager != nil {
		return db.GlobalDBManager
	}
	return nil
}

func (s *knowledgeToolStore) tenantID() int {
	if parsed, ok := parseKBInt(s.tenant); ok {
		return parsed
	}
	return 0
}

func (s *knowledgeToolStore) List(ctx context.Context, query string, limit int) (map[string]any, error) {
	store := s.db()
	if store == nil {
		return map[string]any{"knowledge_bases": []map[string]any{}, "count": 0}, nil
	}
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	rows, err := store.FetchAll(ctx, kbListSQL, s.userID, s.tenant)
	if err != nil {
		return map[string]any{"error": err.Error()}, nil
	}
	query = strings.ToLower(strings.TrimSpace(query))
	items := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		item := SerializeKnowledgeBase(row)
		if query != "" && !strings.Contains(strings.ToLower(stringOf(item["name"])), query) {
			continue
		}
		items = append(items, item)
		if len(items) >= limit {
			break
		}
	}
	return map[string]any{"knowledge_bases": items, "count": len(items)}, nil
}

func (s *knowledgeToolStore) Search(ctx context.Context, kbID, query string, topK int) (map[string]any, error) {
	store := s.db()
	if store == nil {
		return map[string]any{"ok": false, "error": "knowledge store unavailable: database is not configured"}, nil
	}
	kbID = strings.TrimSpace(kbID)
	query = strings.TrimSpace(query)
	if kbID == "" || query == "" {
		return map[string]any{"ok": false, "error": "kb_id and query are required"}, nil
	}
	if topK <= 0 {
		topK = 5
	}
	if topK > 20 {
		topK = 20
	}

	kbRow, err := store.FetchOne(ctx, kbAccessRowSQL, kbID)
	if err != nil {
		return map[string]any{"ok": false, "error": err.Error()}, nil
	}
	if kbRow == nil {
		return map[string]any{"ok": false, "error": "knowledge base not found"}, nil
	}
	if !knowledge.KBAccessAllowed(kbRow, s.userID, s.tenantID()) {
		return map[string]any{"ok": false, "error": "not authorized to search this knowledge base"}, nil
	}

	rows, err := store.FetchAll(ctx, `
		SELECT id, name, file_type, page_count, metadata, created_at
		  FROM knowledge_documents
		 WHERE knowledge_base_id = $1
		   AND name ILIKE '%' || $2 || '%'
		 ORDER BY created_at DESC
		 LIMIT $3`, kbID, query, topK)
	if err != nil {
		return map[string]any{"ok": false, "error": err.Error()}, nil
	}
	documents := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		documents = append(documents, map[string]any{
			"document_id": stringOf(row["id"]),
			"name":        stringOf(row["name"]),
			"file_type":   stringOf(row["file_type"]),
			"page_count":  intOf(row["page_count"]),
			"created_at":  kbISO(row["created_at"]),
		})
	}
	payload := map[string]any{
		"ok":        true,
		"kb_id":     kbID,
		"query":     query,
		"documents": documents,
		"count":     len(documents),
		"citations": documents,
		"answer":    "",
		"retrieval": "document-name",
		"note":      "document bodies are not indexed in this build; matches are by document name",
	}
	if len(documents) == 0 {
		payload["note"] = fmt.Sprintf("no document name matches %q in this knowledge base", query)
	}
	return payload, nil
}
