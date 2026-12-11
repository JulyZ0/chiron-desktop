package api

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/memory"
)

// memoryBackfillPreviewSample 是预览最多返回的样本条数。
const memoryBackfillPreviewSample = 10

// MemoryBackfillPreview 预览摘要向量回填：统计缺向量的条数，并给出
// 前几条将送去嵌入的文本。
//
// SQL 与已删除的 Python backfill.py 逐字对应（embedding IS NULL、
// created_at ASC、同一批大小）。只读：不调模型、不写库。
func (h *SystemHandler) MemoryBackfillPreview(w http.ResponseWriter, r *http.Request) {
	limit := memory.BackfillDefaultLimit
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 1000 {
			limit = n
		}
	}

	rows, err := db.GlobalDBManager.FetchAll(r.Context(), `
		SELECT id::text, tenant_id, user_id, session_id, content, topics
		  FROM memory_summaries
		 WHERE embedding IS NULL
		 ORDER BY created_at ASC
		 LIMIT $1`, limit)
	if err != nil {
		InternalError(w, "memory backfill preview failed")
		return
	}

	sample := make([]map[string]any, 0, memoryBackfillPreviewSample)
	for i, row := range rows {
		if i >= memoryBackfillPreviewSample {
			break
		}
		entry := memory.EntryFromBackfillRow(memory.BackfillRow{
			ID:        stringField(row, "id"),
			TenantID:  int64Field(row, "tenant_id"),
			UserID:    stringField(row, "user_id"),
			SessionID: stringField(row, "session_id"),
			Content:   stringField(row, "content"),
			TopicsRaw: row["topics"],
		})
		sample = append(sample, map[string]any{
			"id":          entry.ID,
			"topics":      entry.Topics,
			"embed_input": truncateRunes(memory.EmbedInput(entry), 200),
		})
	}

	OK(w, map[string]any{
		"considered": len(rows),
		"dry_run":    true,
		"sample":     sample,
	})
}

func stringField(row map[string]any, key string) string {
	value, _ := row[key].(string)
	return value
}

func int64Field(row map[string]any, key string) int64 {
	value, _ := row[key].(int64)
	return value
}
