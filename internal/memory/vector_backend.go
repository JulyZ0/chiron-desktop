package memory

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
)

// 向量后端。对应 vector_backend.py 的 PG / MILVUS。
const (
	// BackendPG 是 PostgreSQL + pgvector。
	BackendPG = "pg"
	// BackendMilvus 是 Milvus 向量库。
	BackendMilvus = "milvus"
)

// pgAliases 是 PG 后端的别名集合。
//
// 几种写法都要认：配置来自环境变量与前端表单，
// 用户写 `postgresql` 与 `pg` 是一个意思。
var pgAliases = map[string]struct{}{
	"pg": {}, "pgvector": {}, "postgres": {}, "postgresql": {},
}

// warnedBackends 记录已经警告过的未知后端。
//
// 只警告一次：配置读错时 resolve 会被高频调用，
// 每次都打日志会把真正的错误淹掉。
var warnedBackends = struct {
	mu   sync.Mutex
	seen map[string]struct{}
}{seen: map[string]struct{}{}}

// ResolveBackend 决定用哪个向量后端。
//
// 对应 resolve。三档：
//  1. milvus → Milvus
//  2. PG 的各种别名，或空 → PG
//  3. 其他 → **退回 PG** 并警告一次
//
// 退回 PG 而不是报错：PG 是唯一恒在的存储（业务数据本来就在那里），
// 退回它至少能让语义检索静默降级为空结果；报错会让整个记忆功能不可用。
func ResolveBackend(raw string) string {
	value := strings.ToLower(strings.TrimSpace(raw))

	if value == BackendMilvus {
		return BackendMilvus
	}
	if _, ok := pgAliases[value]; ok || value == "" {
		return BackendPG
	}

	warnedBackends.mu.Lock()
	_, alreadyWarned := warnedBackends.seen[value]
	if !alreadyWarned {
		warnedBackends.seen[value] = struct{}{}
	}
	warnedBackends.mu.Unlock()

	if !alreadyWarned {
		slog.Warn("未知的记忆向量后端，按 pg 走——"+
			"PG 是唯一恒在的存储，退回别的后端会把语义召回变成静默为空",
			"backend", value)
	}
	return BackendPG
}

// ParseVector 解析向量值。
//
// 对应 parse_vector。三种输入：
//   - nil → nil
//   - 字符串 → 按 JSON 解析（pgvector 列读出来是 `[0.1,0.2]` 形式的文本）
//   - 数组 → 直接转换
//
// **空向量返回 nil**：长度为 0 的向量算相似度会除零，
// 返回 nil 让调用方走「没有向量」的分支。
func ParseVector(value any) []float64 {
	if value == nil {
		return nil
	}

	parsed := value
	if text, ok := value.(string); ok {
		if strings.TrimSpace(text) == "" {
			return nil
		}
		var decoded any
		if err := json.Unmarshal([]byte(text), &decoded); err != nil {
			return nil
		}
		if decoded == nil {
			return nil
		}
		parsed = decoded
	}

	items, ok := parsed.([]any)
	if !ok {
		// 已经是 []float64
		if floats, ok := parsed.([]float64); ok {
			if len(floats) == 0 {
				return nil
			}
			return floats
		}
		return nil
	}

	if len(items) == 0 {
		return nil
	}

	vector := make([]float64, 0, len(items))
	for _, item := range items {
		number, ok := toFloat64Strict(item)
		if !ok {
			// 有非数值元素说明向量损坏，整条不用
			return nil
		}
		vector = append(vector, number)
	}
	if len(vector) == 0 {
		return nil
	}
	return vector
}

func toFloat64Strict(value any) (float64, bool) {
	switch typed := value.(type) {
	case float64:
		return typed, true
	case float32:
		return float64(typed), true
	case int:
		return float64(typed), true
	case int64:
		return float64(typed), true
	case json.Number:
		parsed, err := typed.Float64()
		return parsed, err == nil
	default:
		return 0, false
	}
}

// FailureLog 抑制重复的故障日志。对应 FailureLog。
//
// 从「首次失败」到「恢复」之间只打一条 error，之后都是 debug。
// 没有这个抑制的话，向量库挂掉期间每个请求都会打一条 error，
// 日志会被淹没到看不出真正的问题。
type FailureLog struct {
	name string
	mu   sync.Mutex
	// armed 为 true 表示「下次失败要打 error」。
	armed bool
}

// NewFailureLog 返回一个故障日志器。
func NewFailureLog(name string) *FailureLog {
	return &FailureLog{name: name, armed: true}
}

// Failure 记录一次失败。
func (f *FailureLog) Failure(reason string) {
	f.mu.Lock()
	shouldLog := f.armed
	f.armed = false
	f.mu.Unlock()

	if shouldLog {
		slog.Error("向量后端不可用，本次请求将退回 PG 侧读取"+
			"（同类故障之后降到 debug，直到它恢复一次为止）",
			"backend", f.name, "reason", reason)
		return
	}
	slog.Debug("向量后端仍不可用", "backend", f.name, "reason", reason)
}

// Success 记录一次成功，重新 arm。
func (f *FailureLog) Success() {
	f.mu.Lock()
	f.armed = true
	f.mu.Unlock()
}

// IsArmed 返回当前是否处于「下次失败要打 error」状态。测试用。
func (f *FailureLog) IsArmed() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.armed
}

// ---------- 向量空间 ----------

// spaceWarned 记录已经警告过的向量空间组合。
var spaceWarned = struct {
	mu   sync.Mutex
	seen map[string]struct{}
}{seen: map[string]struct{}{}}

// ActiveEmbeddingModel 返回当前生效的嵌入模型。
//
// 对应 active_embedding_model。**本地模型优先**：
// 配了本地模型说明用户想用本地的，全局模型只是兜底。
func ActiveEmbeddingModel(localModel, globalModel string) string {
	if trimmed := strings.TrimSpace(localModel); trimmed != "" {
		return trimmed
	}
	return strings.TrimSpace(globalModel)
}

// SameVectorSpace 判断两条记录的向量是否属于同一个空间。
//
// 对应 same_vector_space。**nil 视为「未知」，不参与比较**：
// 老数据没有记录模型与维度，把它们判成不匹配会让历史数据全部失效。
//
// 不同空间的向量不能互相算相似度——不同模型的 768 维向量
// 在数值上可以计算，但结果是噪声。
func SameVectorSpace(recordedModel any, recordedDim any, model string, dim int) bool {
	if recordedModel != nil {
		if fmt.Sprint(recordedModel) != model {
			return false
		}
	}
	if recordedDim != nil {
		recordedDimInt, ok := toFloat64Strict(recordedDim)
		if !ok || int(recordedDimInt) != dim {
			return false
		}
	}
	return true
}

// spaceKey 构造向量空间的展示用标识。
//
// 对应 _space_key。缺失的字段用占位符而不是空串：
// 空串在日志里看不出来「是空还是没读到」。
func spaceKey(model any, dim any) string {
	modelText := "口径未知"
	if model != nil && fmt.Sprint(model) != "" {
		modelText = fmt.Sprint(model)
	}
	dimText := "?"
	if dim != nil {
		dimText = fmt.Sprint(dim)
	}
	return modelText + "/" + dimText
}

// SkippedVector 是一条因向量空间不符而被跳过的记录。
type SkippedVector struct {
	Model any
	Dim   any
}

// ReportSpaceMismatch 报告向量空间不匹配，返回跳过的条数。
//
// 对应 report_space_mismatch。**每个空间组合只警告一次**：
// 一次查询可能跳过几百条，逐条警告没有额外信息量，
// 而且会把日志刷满。
func ReportSpaceMismatch(skipped []SkippedVector, model string, dim int) int {
	if len(skipped) == 0 {
		return 0
	}

	keys := make([]string, 0, len(skipped))
	unique := map[string]struct{}{}
	for _, item := range skipped {
		key := spaceKey(item.Model, item.Dim)
		if _, seen := unique[key]; seen {
			continue
		}
		unique[key] = struct{}{}
		keys = append(keys, key)
	}
	sort.Strings(keys)

	for _, key := range keys {
		spaceWarned.mu.Lock()
		_, alreadyWarned := spaceWarned.seen[key]
		if !alreadyWarned {
			spaceWarned.seen[key] = struct{}{}
		}
		spaceWarned.mu.Unlock()

		if alreadyWarned {
			continue
		}
		slog.Warn("摘要向量的口径与当前不一致，这些历史行不参与语义判定"+
			"（同类只警告一次）",
			"current", fmt.Sprintf("%s/%d", model, dim), "recorded", key)
	}

	return len(skipped)
}

// ResetWarnings 清除警告记录。仅测试用。
func ResetWarnings() {
	warnedBackends.mu.Lock()
	warnedBackends.seen = map[string]struct{}{}
	warnedBackends.mu.Unlock()

	spaceWarned.mu.Lock()
	spaceWarned.seen = map[string]struct{}{}
	spaceWarned.mu.Unlock()
}
