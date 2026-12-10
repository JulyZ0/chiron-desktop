package api

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"path/filepath"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/id"
	"github.com/JulyZ0/chiron-desktop/internal/storage"
)

// 市场文档导入知识库（`/v1/internal/market/kb-import`）的 Go 实现。
//
// 对应 Python `internal_market.internal_market_kb_import`：**先抓取、再入库**。
// 入库这段与 `UploadHandler.finalizeKBDoc` 是同一套语义（归属校验、后缀白名单、
// blob 落盘 + sha256、按内容去重、更新知识库计数），所以这里复用同样的 DB 语句，
// 而不是另写一套。
//
// 与 Python 的差异（明确记录）：
//
//  1. Python 会调 `_assert_provider_matches` 与 `upload_document` 里的
//     provider 索引逻辑；Go 侧插入 `status='pending'`，由索引 worker 处理。
//     也就是说：**这里只负责"文档进库"，不负责"文档被索引"**。
//  2. 错误码沿用 Python 的集合：`invalid_request` / `insecure_scheme` /
//     `blocked_url` / `payload_too_large` / `unsupported_document` /
//     `kb_not_found` / `kb_forbidden` / `kb_upload_failed`。

// MarketMaxCollectionDocumentBytes 与 Python `MAX_COLLECTION_DOCUMENT_BYTES` 一致（64 MiB）。
const MarketMaxCollectionDocumentBytes = 64 * 1024 * 1024

// MarketKBImportRequest 是一次导入请求。
type MarketKBImportRequest struct {
	KBID     string
	UserID   string
	Name     string
	FileType string
	URL      string
}

// MarketKBImportResult 是导入结果。
type MarketKBImportResult struct {
	OK       bool           `json:"ok"`
	Document map[string]any `json:"document,omitempty"`
	Bytes    int            `json:"bytes,omitempty"`
	Error    string         `json:"error,omitempty"`
	Detail   string         `json:"detail,omitempty"`
}

// ImportMarketDocumentToKB 抓取并入库。
//
// store 为 blob 存储；为 nil 时返回 `kb_upload_failed`（不静默降级成"只写库不落盘"——
// 那会让文档永远索引不出来）。
func ImportMarketDocumentToKB(ctx context.Context, req MarketKBImportRequest,
	store *storage.AtomicStore, tenantID string) MarketKBImportResult {

	kbID := strings.TrimSpace(req.KBID)
	userID := strings.TrimSpace(req.UserID)
	name := strings.TrimSpace(req.Name)
	if kbID == "" || userID == "" || name == "" {
		return MarketKBImportResult{Error: "invalid_request",
			Detail: "kb_id, user_id and name are required"}
	}
	rawURL := strings.TrimSpace(req.URL)
	if rawURL == "" {
		return MarketKBImportResult{Error: "invalid_request", Detail: "url is required"}
	}
	if store == nil {
		return MarketKBImportResult{Error: "kb_upload_failed", Detail: "blob store unavailable"}
	}
	if db.GlobalDBManager == nil {
		return MarketKBImportResult{Error: "kb_upload_failed", Detail: "database unavailable"}
	}

	fetch := FetchMarketDocument(ctx, rawURL, MarketMaxCollectionDocumentBytes)
	if !fetch.OK {
		return MarketKBImportResult{Error: fetch.Error, Detail: fetch.Detail}
	}
	raw := decodeBase64OrNil(fetch.Body)
	if raw == nil {
		return MarketKBImportResult{Error: "source_invalid", Detail: "undecodable body"}
	}

	// 归属与 provider 校验（与 finalizeKBDoc 同一套语句）。
	var owner, provider string
	if err := db.GlobalDBManager.QueryRow(ctx,
		`SELECT user_id, provider FROM knowledge_bases WHERE id = $1 AND tenant_id = $2`,
		kbID, tenantID).Scan(&owner, &provider); err != nil {
		return MarketKBImportResult{Error: "kb_not_found", Detail: "knowledge base not found"}
	}
	if owner != userID {
		return MarketKBImportResult{Error: "kb_forbidden",
			Detail: "not authorized to upload to this knowledge base"}
	}
	if !kbSuffixAllowed(provider, name) {
		return MarketKBImportResult{Error: "unsupported_document", Detail: kbTypeRejection(provider, name)}
	}

	ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(name)), ".")
	docID, idErr := id.UUID()
	if idErr != nil {
		return MarketKBImportResult{Error: "kb_upload_failed", Detail: "cannot allocate document id"}
	}
	storageKey := kbStorageKey(parseTenantID(tenantID), kbID, docID, name)
	objectPath := kbBlobPrefix + storageKey

	sum := sha256.Sum256(raw)
	contentSHA := hex.EncodeToString(sum[:])

	// 同一知识库里内容相同就不重复入库（与上传路径一致的去重语义）。
	var existingDocID string
	if err := db.GlobalDBManager.QueryRow(ctx,
		`SELECT id FROM knowledge_documents
		  WHERE tenant_id = $1 AND knowledge_base_id = $2 AND content_sha256 = $3
		  LIMIT 1`, tenantID, kbID, contentSHA).Scan(&existingDocID); err == nil && existingDocID != "" {
		return MarketKBImportResult{
			OK:       true,
			Bytes:    len(raw),
			Document: map[string]any{"id": existingDocID, "name": name, "deduplicated": true},
		}
	}

	if err := store.WriteStream(ctx, objectPath, strings.NewReader(string(raw)),
		int64(len(raw)), 0o644); err != nil {
		return MarketKBImportResult{Error: "kb_upload_failed", Detail: "store blob: " + err.Error()}
	}

	if _, err := db.GlobalDBManager.Exec(ctx,
		`INSERT INTO knowledge_documents (id, tenant_id, knowledge_base_id, user_id, name, file_type,
		        file_size_bytes, storage_key, content_sha256, status, created_at, updated_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, 'pending', NOW(), NOW())`,
		docID, tenantID, kbID, userID, name, ext, len(raw), storageKey, contentSHA); err != nil {
		_ = store.Delete(ctx, objectPath)
		return MarketKBImportResult{Error: "kb_upload_failed", Detail: "insert document: " + err.Error()}
	}
	_, _ = db.GlobalDBManager.Exec(ctx,
		`UPDATE knowledge_bases
		    SET document_count = (SELECT COUNT(*) FROM knowledge_documents
		                           WHERE knowledge_base_id = $1 AND tenant_id = $2),
		        total_size_bytes = COALESCE((SELECT SUM(file_size_bytes) FROM knowledge_documents
		                                      WHERE knowledge_base_id = $1 AND tenant_id = $2)::bigint, 0),
		        updated_at = NOW()
		  WHERE id = $1 AND tenant_id = $2`, kbID, tenantID)

	return MarketKBImportResult{
		OK:    true,
		Bytes: len(raw),
		Document: map[string]any{
			"id": docID, "name": name, "file_type": ext,
			"file_size_bytes": len(raw), "status": "pending",
		},
	}
}

// decodeBase64OrNil 解 base64；失败返回 nil。
func decodeBase64OrNil(text string) []byte {
	raw, err := base64.StdEncoding.DecodeString(text)
	if err != nil {
		return nil
	}
	return raw
}
