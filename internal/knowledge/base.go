// Package knowledge 是 python-engine/app/knowledge 的 Go 对等实现。
//
// knowledge 是 SCC-5 的最后一个包。它与 tools 互相引用，
// 但内部有零依赖的文件——按叶子文件推进。
package knowledge

import (
	"errors"
	"fmt"
	"strings"
)

// 知识库状态。对应 status.py。
const (
	StatusDisabled = "disabled"
	StatusIndexing = "indexing"
	StatusReady    = "ready"
	StatusError    = "error"
)

// KBStatuses 是全部合法状态。对应 KB_STATUSES。
var KBStatuses = []string{StatusDisabled, StatusIndexing, StatusReady, StatusError}

// buildingStatuses 是「正在构建」的状态。对应 BUILDING_STATUSES。
//
// 只有 indexing 一个：构建中既不是终态也不可用，单独一类。
var buildingStatuses = map[string]struct{}{StatusIndexing: {}}

// terminalStatuses 是终态。对应 TERMINAL_STATUSES。
//
// ready 与 error 都是终态：error 不会自己变成 ready，
// 需要重新触发索引。
var terminalStatuses = map[string]struct{}{
	StatusReady: {},
	StatusError: {},
}

// IsBuilding 判断状态是否为「正在构建」。
func IsBuilding(status string) bool {
	_, ok := buildingStatuses[status]
	return ok
}

// IsTerminal 判断状态是否为终态。
func IsTerminal(status string) bool {
	_, ok := terminalStatuses[status]
	return ok
}

// IsValidStatus 判断状态是否在已知集合内。
func IsValidStatus(status string) bool {
	for _, known := range KBStatuses {
		if status == known {
			return true
		}
	}
	return false
}

// ---------- 错误 ----------

// 知识库错误。对应 errors.py 的五个异常类型。
//
// Go 没有继承，用哨兵错误 + errors.Is 替代 isinstance 判断。
var (
	// ErrKnowledge 是所有知识库错误的基类。
	ErrKnowledge = errors.New("knowledge: 知识库错误")
	// ErrProviderUnavailable 表示 provider 不可用（未配置或连不上）。
	ErrProviderUnavailable = fmt.Errorf("%w: provider 不可用", ErrKnowledge)
	// ErrProviderFailed 表示 provider 调用失败（连上了但返回错误）。
	ErrProviderFailed = fmt.Errorf("%w: provider 调用失败", ErrKnowledge)
	// ErrUnsupportedDocument 表示文档类型不受支持。
	ErrUnsupportedDocument = fmt.Errorf("%w: 不支持的文档类型", ErrKnowledge)
	// ErrBlobMissing 表示存储里的文件缺失。
	ErrBlobMissing = fmt.Errorf("%w: 文件不存在", ErrKnowledge)
)

// WrapProviderUnavailable 给不可用错误附上具体原因。
func WrapProviderUnavailable(reason string) error {
	return fmt.Errorf("%w: %s", ErrProviderUnavailable, reason)
}

// WrapProviderFailed 给调用失败附上原因。
func WrapProviderFailed(reason string) error {
	return fmt.Errorf("%w: %s", ErrProviderFailed, reason)
}

// WrapUnsupportedDocument 给不支持的类型附上文件名。
func WrapUnsupportedDocument(filename string) error {
	return fmt.Errorf("%w: %s", ErrUnsupportedDocument, filename)
}

// WrapBlobMissing 给缺失的文件附上路径。
func WrapBlobMissing(path string) error {
	return fmt.Errorf("%w: %s", ErrBlobMissing, path)
}

// ---------- provider 常量 ----------

// Provider 类型。对应 providers/base.py:8-10。
const (
	// ProviderSelfhosted 表示自建的知识库服务。
	ProviderSelfhosted = "selfhosted"
	// ProviderCloud 表示云端服务。
	ProviderCloud = "cloud"
)

// KnownProviders 是全部已知 provider 类型。
var KnownProviders = []string{ProviderSelfhosted, ProviderCloud}

// IsKnownProvider 判断 provider 名是否已知。
func IsKnownProvider(name string) bool {
	for _, known := range KnownProviders {
		if name == known {
			return true
		}
	}
	return false
}

// ---------- 引用解析 ----------

// DocPrefix 把 doc_id 变成引用里用的前缀。
//
// 对应 doc_prefix：**去掉所有横线**。doc_id 是 UUID 形式
// （`abc-def-...`），引用里用它会出现歧义——引用格式是
// `<前缀>-<页码>`，UUID 自带的横线会被当成页码分隔符。
func DocPrefix(docID string) string {
	return strings.ReplaceAll(docID, "-", "")
}

// CitationDocID 从引用名里解析出 doc 前缀。
//
// 对应 citation_doc_id：取**第一个**横线之前的部分。
// 没有横线说明这不是一个有效引用，返回空串。
func CitationDocID(docName string) string {
	trimmed := strings.TrimSpace(docName)
	head, _, found := strings.Cut(trimmed, "-")
	if !found {
		return ""
	}
	return head
}

// CitationInScope 判断引用是否属于给定的文档集合。
//
// 对应 citation_in_scope。**解析不出前缀时返回 true**：
// 那不是标准引用格式（可能是用户直接写的文档名），
// 拦掉它会让正常引用也失效。
func CitationInScope(docName string, docIDs []string) bool {
	parsed := CitationDocID(docName)
	if parsed == "" {
		return true
	}

	for _, docID := range docIDs {
		if docID != "" && DocPrefix(docID) == parsed {
			return true
		}
	}
	return false
}

// CitationDocKey 返回引用对应的原始 doc_id。
//
// 对应 citation_doc_key。返回原始 id 而不是前缀：
// 下游要用它去查库，而库里存的是带横线的形式。
func CitationDocKey(docName string, docIDs []string) string {
	parsed := CitationDocID(docName)
	if parsed == "" {
		return ""
	}

	for _, docID := range docIDs {
		if docID != "" && DocPrefix(docID) == parsed {
			return docID
		}
	}
	return ""
}

// ---------- 数据类 ----------

// ProviderContext 是一次 provider 调用的上下文。
//
// 对应 ProviderContext。TenantID 是 int64 而不是 int：
// 它来自数据库的 bigint 列，用 int 在 32 位平台上会截断。
type ProviderContext struct {
	KBID     string
	TenantID int64
	UserID   string
	IndexRef string
	Config   map[string]any
	DocIDs   []string
}

// HealthResult 是健康检查结果。对应 HealthResult。
type HealthResult struct {
	OK     bool
	Status string
	Detail string
}

// SubmitResult 是文档提交结果。对应 SubmitResult。
type SubmitResult struct {
	DocID     string
	PageCount int
}

// Citation 是一条引用。对应 Citation。
type Citation struct {
	DocName string
	// Page 为 nil 表示引用没有页码（整篇引用）。
	Page    *int
	BlockID string
	Snippet string
	DocID   string
	KBID    string
}

// AnswerResult 是一次问答的结果。对应 AnswerResult。
type AnswerResult struct {
	Answer    string
	Citations []Citation
}

// KnowledgeProvider 是知识库 provider 的接口。对应 KnowledgeProvider Protocol。
//
// 方法与源实现一一对应。Go 的接口是结构化类型，不需要显式声明实现——
// 这与 Python 的 Protocol 语义相同，所以不需要额外的适配层。
type KnowledgeProvider interface {
	// Name 返回 provider 名。
	Name() string
	// Health 检查连通性。
	Health() HealthResult
	// Supports 判断该 provider 是否支持这种文件。
	Supports(filename string) bool
	// PrepareIndex 准备索引，返回索引引用。
	PrepareIndex(ctx ProviderContext) (string, error)
	// SubmitDocument 提交文档。
	SubmitDocument(ctx ProviderContext, docID, filename string, data []byte, fileType string) (SubmitResult, error)
	// DeleteDocument 删除文档。
	DeleteDocument(ctx ProviderContext, pageindexDocID string) error
	// Answer 回答一个问题。
	Answer(ctx ProviderContext, question string) (AnswerResult, error)
	// AgentTools 返回可以暴露给 agent 的工具。
	AgentTools(ctx ProviderContext) []any
	// AgentInstructions 返回给 agent 的说明。
	AgentInstructions(ctx ProviderContext) string
}

// PageOf 把引用页码转成指针。
//
// 单独抽出来是因为 Go 里取「可能不存在的整数」的地址需要先声明变量，
// 直接写 `&5` 不合法。这个辅助让调用方少写三行。
func PageOf(page int) *int { return &page }

// PageValue 安全地取出页码，没有时返回 0。
func PageValue(citation Citation) int {
	if citation.Page == nil {
		return 0
	}
	return *citation.Page
}
