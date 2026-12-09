package knowledge

import (
	"fmt"
	"math"
	"strings"
)

// 文档级状态。对应 progress.py 的 DOC_*。
const (
	// DocPending 表示文档待处理。
	DocPending = "pending"
	// DocIndexing 表示文档正在索引。
	DocIndexing = "indexing"
	// DocReady 表示文档已就绪。
	DocReady = "ready"
	// DocError 表示文档索引失败。
	DocError = "error"
)

// DocStatuses 是全部合法的文档状态。对应 _DOC_STATUSES。
var DocStatuses = []string{DocPending, DocIndexing, DocReady, DocError}

// DocItem 是一个文档的展示信息。对应 _doc_item 的返回。
type DocItem struct {
	ID            string
	Name          string
	Status        string
	PageCount     int
	ErrorMessage  string
	FileSizeBytes int64
}

// DocItemFromRow 把一行查询结果转成文档项。
//
// 对应 _doc_item。两处默认值处理：
//   - 状态为空或非法时归到 pending（不是 error：没写状态说明还没开始）
//   - page_count 不是整数时归 0
func DocItemFromRow(row map[string]any) DocItem {
	status := strings.ToLower(strings.TrimSpace(toString(row["status"])))
	if !IsValidDocStatus(status) {
		status = DocPending
	}

	pageCount := 0
	switch typed := row["page_count"].(type) {
	case int:
		pageCount = typed
	case int64:
		pageCount = int(typed)
	case float64:
		pageCount = int(typed)
	}

	fileSize := int64(0)
	switch typed := row["file_size_bytes"].(type) {
	case int:
		fileSize = int64(typed)
	case int64:
		fileSize = typed
	case float64:
		fileSize = int64(typed)
	}

	return DocItem{
		ID:            toString(row["id"]),
		Name:          toString(row["name"]),
		Status:        status,
		PageCount:     pageCount,
		ErrorMessage:  toString(row["error_message"]),
		FileSizeBytes: fileSize,
	}
}

// IsValidDocStatus 判断文档状态是否合法。
func IsValidDocStatus(status string) bool {
	for _, known := range DocStatuses {
		if status == known {
			return true
		}
	}
	return false
}

// Progress 是一个知识库的索引进度。对应 aggregate 的返回。
type Progress struct {
	KBID            string    `json:"kb_id"`
	Status          string    `json:"status"`
	Percent         int       `json:"percent"`
	Active          bool      `json:"active"`
	Total           int       `json:"total"`
	Indexed         int       `json:"indexed"`
	Failed          int       `json:"failed"`
	Pending         int       `json:"pending"`
	Indexing        int       `json:"indexing"`
	ErrorMessage    string    `json:"error_message"`
	Documents       []DocItem `json:"documents"`
	FailedDocuments []DocItem `json:"failed_documents"`
}

// Aggregate 汇总一个知识库的索引进度。
//
// 对应 aggregate。状态判定的优先级很关键：
//  1. 有文档在索引，或知识库在索引且有文档待处理 → indexing
//  2. 有文档失败 → error
//  3. 全部就绪 → ready
//  4. 否则沿用知识库自身的状态（非法时归 error）
//
// 第 1 条把「知识库在索引且有待处理文档」也算作 indexing：
// 知识库刚建好、文档还没开始处理时，报 ready 会误导人。
func Aggregate(kbID, kbStatus, kbError string, documents []map[string]any) Progress {
	docs := make([]DocItem, 0, len(documents))
	counts := map[string]int{
		DocPending: 0, DocIndexing: 0, DocReady: 0, DocError: 0,
	}

	for _, row := range documents {
		item := DocItemFromRow(row)
		docs = append(docs, item)
		counts[item.Status]++
	}

	total := len(docs)
	done := counts[DocReady] + counts[DocError]

	percent := 0
	if total > 0 {
		percent = int(math.Round(float64(done) * 100 / float64(total)))
	}

	failedDocs := make([]DocItem, 0, counts[DocError])
	for _, doc := range docs {
		if doc.Status == DocError {
			failedDocs = append(failedDocs, doc)
		}
	}

	errorMessage := strings.TrimSpace(kbError)
	if errorMessage == "" && len(failedDocs) > 0 {
		// 最多取前 3 个失败文档：全列出来的话消息会长到没法看
		limit := len(failedDocs)
		if limit > 3 {
			limit = 3
		}
		parts := make([]string, 0, limit)
		for _, doc := range failedDocs[:limit] {
			if doc.ErrorMessage != "" {
				parts = append(parts, fmt.Sprintf("%s: %s", doc.Name, doc.ErrorMessage))
			} else {
				parts = append(parts, doc.Name)
			}
		}
		errorMessage = strings.Join(parts, "; ")
	}

	kbIndexing := kbStatus == StatusIndexing
	var status string
	switch {
	case counts[DocIndexing] > 0 || (kbIndexing && counts[DocPending] > 0):
		status = StatusIndexing
	case counts[DocError] > 0:
		status = StatusError
	case total > 0 && counts[DocReady] == total:
		status = StatusReady
	default:
		raw := strings.ToLower(strings.TrimSpace(kbStatus))
		if raw == "" {
			raw = StatusDisabled
		}
		if IsValidStatus(raw) {
			status = raw
		} else {
			status = StatusError
		}
	}

	return Progress{
		KBID:            kbID,
		Status:          status,
		Percent:         percent,
		Active:          status == StatusIndexing,
		Total:           total,
		Indexed:         counts[DocReady],
		Failed:          counts[DocError],
		Pending:         counts[DocPending],
		Indexing:        counts[DocIndexing],
		ErrorMessage:    errorMessage,
		Documents:       docs,
		FailedDocuments: failedDocs,
	}
}
