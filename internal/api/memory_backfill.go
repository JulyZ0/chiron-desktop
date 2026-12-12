package api

import (
	"context"
	"net/http"
	"os"
	"strconv"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/llm"
	"github.com/JulyZ0/chiron-desktop/internal/memory"
)

const (
	// memoryBackfillPreviewSample 是预览最多返回的样本条数。
	memoryBackfillPreviewSample = 10
	// memoryBackfillMaxLimit 是单次回填/预览的硬上限。
	memoryBackfillMaxLimit = 1000
	// memoryBackfillModelEnv 是 embedding 模型的环境变量。
	memoryBackfillModelEnv = "CHIRON_EMBEDDING_MODEL"
	// memoryBackfillProviderEnv 是可选的 provider 提示。
	memoryBackfillProviderEnv = "CHIRON_EMBEDDING_PROVIDER"
	// memoryBackfillDefaultModel 是未显式配置时的默认模型。
	memoryBackfillDefaultModel = "text-embedding-3-small"
)

// backfillLimit 归一化请求里的批量：非正数用默认值，过大截到硬上限。
func backfillLimit(raw int) int {
	if raw <= 0 {
		return memory.BackfillDefaultLimit
	}
	if raw > memoryBackfillMaxLimit {
		return memoryBackfillMaxLimit
	}
	return raw
}

// loadBackfillRows 读取缺向量的摘要。
//
// SQL 与已删除的 Python backfill.py 逐字对应（embedding IS NULL、
// created_at ASC、同一批大小）。
func loadBackfillRows(ctx context.Context, limit int) ([]map[string]any, error) {
	return db.GlobalDBManager.FetchAll(ctx, `
		SELECT id::text, tenant_id, user_id, session_id, content, topics
		  FROM memory_summaries
		 WHERE embedding IS NULL
		 ORDER BY created_at ASC
		 LIMIT $1`, limit)
}

func backfillRow(row map[string]any) memory.BackfillRow {
	return memory.BackfillRow{
		ID:        stringField(row, "id"),
		TenantID:  int64Field(row, "tenant_id"),
		UserID:    stringField(row, "user_id"),
		SessionID: stringField(row, "session_id"),
		Content:   stringField(row, "content"),
		TopicsRaw: row["topics"],
	}
}

// MemoryBackfillPreview 预览摘要向量回填：统计缺向量的条数，并给出
// 前几条将送去嵌入的文本。只读：不调模型、不写库。
func (h *SystemHandler) MemoryBackfillPreview(w http.ResponseWriter, r *http.Request) {
	limit := memory.BackfillDefaultLimit
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil {
			limit = backfillLimit(n)
		}
	}

	rows, err := loadBackfillRows(r.Context(), limit)
	if err != nil {
		InternalError(w, "memory backfill preview failed")
		return
	}

	sample := make([]map[string]any, 0, memoryBackfillPreviewSample)
	for i, row := range rows {
		if i >= memoryBackfillPreviewSample {
			break
		}
		entry := memory.EntryFromBackfillRow(backfillRow(row))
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

// MemoryBackfillApply 执行摘要向量回填。
//
// **默认 dry_run=true**：只统计不写库。显式传 dry_run=false 才调模型并
// UPDATE；未配置 embedding provider 时返回 503 embedding_not_configured。
func (h *SystemHandler) MemoryBackfillApply(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Limit  int   `json:"limit"`
		DryRun *bool `json:"dry_run"`
	}
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, ErrInvalidReq)
		return
	}

	dryRun := true
	if body.DryRun != nil {
		dryRun = *body.DryRun
	}

	rows, err := loadBackfillRows(r.Context(), backfillLimit(body.Limit))
	if err != nil {
		InternalError(w, "memory backfill failed")
		return
	}

	result := memory.BackfillResult{Considered: len(rows), DryRun: dryRun}
	if dryRun || len(rows) == 0 {
		OK(w, result.Dict())
		return
	}

	model := strings.TrimSpace(os.Getenv(memoryBackfillModelEnv))
	if model == "" {
		model = memoryBackfillDefaultModel
	}
	providerHint := strings.TrimSpace(os.Getenv(memoryBackfillProviderEnv))

	built, err := llm.BuildFromEnv(llm.EnvBuildOptions{})
	if err != nil || built.Orchestrator == nil {
		JSONWithCode(w, http.StatusServiceUnavailable, "embedding_not_configured", nil,
			"no embedding provider configured (set OPENAI_API_KEY or LLM_API_KEY)")
		return
	}
	defer func() { _ = built.Orchestrator.Close() }()

	for _, row := range rows {
		entry := memory.EntryFromBackfillRow(backfillRow(row))
		response := built.Orchestrator.Embed(r.Context(), memory.EmbedInput(entry), model, providerHint)
		if msg := memory.ValidateEmbedding(response.Embedding); msg != "" {
			// 空向量也走这里：Orchestrator.Embed 失败时返回空结构。
			result.AddError(msg)
			continue
		}

		update := memory.BuildBackfillUpdate(entry.ID, response.Embedding, model)
		tag, err := db.GlobalDBManager.Exec(r.Context(), `
			UPDATE memory_summaries
			   SET embedding = $1, embedding_model = $2, embedding_dim = $3
			 WHERE id = $4 AND embedding IS NULL`,
			update.Embedding, update.Model, update.Dim, update.ID)
		if err != nil {
			result.AddError("update failed")
			continue
		}
		if tag.RowsAffected() == 0 {
			// 回填可能跑很久，期间正常写入路径已经填过；覆盖它等于用旧数据盖新数据。
			continue
		}
		result.Filled++
	}

	result.LogIfFailed()
	OK(w, result.Dict())
}

func stringField(row map[string]any, key string) string {
	value, _ := row[key].(string)
	return value
}

func int64Field(row map[string]any, key string) int64 {
	value, _ := row[key].(int64)
	return value
}
