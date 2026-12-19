// Package agent 是 python-engine/app/agent 的 Go 对等实现。
//
// agent 属于 SCC-5，按叶子文件推进：compaction 零 app 内依赖。
package agent

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	limits "github.com/JulyZ0/chiron-desktop/internal/config/limits"
	"sort"
	"strings"
	"unicode/utf8"
)

// 上下文压缩的阈值与默认值。对应 compaction.py:19-41。
const (
	// MaxContextTokens 是默认的上下文窗口上限。
	// ResumeBriefMaxChars 是续接摘要的字符上限。
	ResumeBriefMaxChars = 1500
	// MaxMessages 是保留的消息条数上限。

	// SnipThreshold 是开始裁剪工具结果的占比。
	SnipThreshold = 0.70
	// PruneThreshold 是开始压缩的占比。
	PruneThreshold = 0.85

	// ReserveTokens 是给输出预留的 token 数。
	ReserveTokens = 16_000
	// ReserveMaxWindowRatio 是预留量占窗口的最大比例。
	ReserveMaxWindowRatio = 0.25

	// ToolResultMaxChars 是工具结果的字符上限。
	// ToolResultHead 是截断时保留的头部字符数。
	ToolResultHead = 2000
	// ToolResultTail 是截断时保留的尾部字符数。
	ToolResultTail = 1000
	// ArgMaxChars 是工具参数的字符上限。
	ArgMaxChars = 2000

	// OutputReserveMinTokens 是输出预留的下限。
	// InputBudgetRatio 是输入预算占窗口的比例。
	InputBudgetRatio = 0.95

	// RecallBlockMaxChars 是召回块的长度上限。
	RecallBlockMaxChars = 64_000

	// FoldLineageVersion 是血缘记录的版本号。
	FoldLineageVersion = 1
)

// OutputReserveMinTokens 由 internal/config/limits 管理（config.toml 与环境变量可覆盖）。
var OutputReserveMinTokens = limits.Current.OutputReserveMinTokens

// ToolResultMaxChars 由 internal/config/limits 管理（config.toml 与环境变量可覆盖）。
var ToolResultMaxChars = limits.Current.ToolResultMaxChars

// TriggerTokens 计算触发压缩的 token 阈值。

// MaxMessages 由 internal/config/limits 管理（config.toml 与环境变量可覆盖）。
var MaxMessages = limits.Current.MaxMessages

//

// MaxContextTokens 由 internal/config/limits 管理（config.toml 与环境变量可覆盖）。
var MaxContextTokens = limits.Current.MaxContextTokens

// 对应 _trigger_tokens。上限不是 window*ratio，而是 `window - reserve`：
// 留出输出空间，否则压缩完仍然放不下回答。
//
// reserve 取 min(16000, window*0.25)。大窗口不必预留那么多，
// 小窗口也不能按 16000 预留——那会把阈值压到 0。
func TriggerTokens(window int, ratio float64) int {
	if window <= 0 || ratio <= 0 {
		return 0
	}

	reserve := ReserveTokens
	if scaled := int(float64(window) * ReserveMaxWindowRatio); scaled < reserve {
		reserve = scaled
	}

	ceiling := window - reserve
	byRatio := int(float64(window) * ratio)

	out := byRatio
	if out > ceiling {
		out = ceiling
	}
	if out < 1 {
		out = 1
	}
	return out
}

// CompactionConfig 是压缩配置。对应 CompactionConfig。
type CompactionConfig struct {
	Strategy           string
	MaxMessages        int
	MaxContextTokens   int
	Model              string
	Provider           string
	ContextWindow      int
	ThresholdRatio     float64
	SnipeRatio         float64
	ToolResultMaxChars int
	ToolResultHead     int
	ToolResultTail     int
	ArgMaxChars        int
	ToolsTokens        int
}

// DefaultCompactionConfig 返回带默认值的配置。
//
// strategy=auto：让实现自己按用量选策略，而不是要求调用方预先知道。
func DefaultCompactionConfig() CompactionConfig {
	return CompactionConfig{
		Strategy:           "auto",
		MaxMessages:        MaxMessages,
		MaxContextTokens:   0,
		ThresholdRatio:     PruneThreshold,
		SnipeRatio:         SnipThreshold,
		ToolResultMaxChars: ToolResultMaxChars,
		ToolResultHead:     ToolResultHead,
		ToolResultTail:     ToolResultTail,
		ArgMaxChars:        ArgMaxChars,
	}
}

// digestPrefix 是摘要的域分隔前缀。
//
// 加前缀而不是直接哈希载荷：不同用途的摘要即使载荷相同也不该撞车，
// 否则「这条消息被压缩覆盖过」和「这份投影来自这条消息」会混为一谈。
const digestPrefix = "chiron:compaction:v1\x00"

// DigestPayload 计算载荷的 SHA256 摘要。
//
// 对应 _digest_payload。键排序 + 紧凑分隔符：同一份数据无论字段顺序
// 如何都要得到同一个摘要，否则脏检查永远命中不了。
func DigestPayload(payload any) (string, error) {
	encoded, err := canonicalJSON(payload)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(append([]byte(digestPrefix), encoded...))
	return hex.EncodeToString(sum[:]), nil
}

// canonicalJSON 序列化成紧凑、键有序的形式。
func canonicalJSON(payload any) ([]byte, error) {
	// 先转成通用形态，让 map 的键能被排序
	normalized, err := normalizeJSON(payload)
	if err != nil {
		return nil, err
	}
	return json.Marshal(normalized)
}

// normalizeJSON 把值转成 json.Marshal 能稳定输出的形态。
func normalizeJSON(value any) (any, error) {
	switch typed := value.(type) {
	case map[string]any:
		keys := make([]string, 0, len(typed))
		for key := range typed {
			keys = append(keys, key)
		}
		sort.Strings(keys)

		ordered := make([]any, 0, len(typed)*2)
		for _, key := range keys {
			normalized, err := normalizeJSON(typed[key])
			if err != nil {
				return nil, err
			}
			ordered = append(ordered, key, normalized)
		}
		return ordered, nil

	case []any:
		out := make([]any, len(typed))
		for i, item := range typed {
			normalized, err := normalizeJSON(item)
			if err != nil {
				return nil, err
			}
			out[i] = normalized
		}
		return out, nil

	case string, bool, float64, int, int64, nil:
		return typed, nil

	default:
		// 未知类型用字符串表示，与 Python 的 default=str 行为一致
		return fmt.Sprint(value), nil
	}
}

// OrderedNonSystem 按 seq 排序非 system 消息。
//
// 对应 _ordered_non_system。system 消息不参与压缩——
// 它是行为约定，压缩掉就等于改了助手的人设。
func OrderedNonSystem(messages []map[string]any) []map[string]any {
	filtered := make([]map[string]any, 0, len(messages))
	for _, message := range messages {
		if role, _ := message["role"].(string); role == "system" {
			continue
		}
		filtered = append(filtered, message)
	}

	sort.SliceStable(filtered, func(i, j int) bool {
		return seqOf(filtered[i]) < seqOf(filtered[j])
	})
	return filtered
}

func seqOf(message map[string]any) int {
	switch typed := message["seq"].(type) {
	case int:
		return typed
	case int64:
		return int(typed)
	case float64:
		return int(typed)
	default:
		return 0
	}
}

// CoveredPrefixDigest 计算被压缩覆盖区间的摘要。
//
// 对应 covered_prefix_digest。只取 [from, to) 区间内的非 system 消息——
// 摘要要能精确回答「这一版摘要覆盖了哪一段」，区间之外的变动不该影响它。
func CoveredPrefixDigest(messages []map[string]any, from, to int) (string, error) {
	covered := make([]map[string]any, 0, len(messages))
	for _, message := range OrderedNonSystem(messages) {
		seq := seqOf(message)
		if seq >= from && seq < to {
			covered = append(covered, message)
		}
	}
	return DigestPayload(covered)
}

// ProjectionSourceDigest 计算投影来源的摘要。
func ProjectionSourceDigest(messages []map[string]any) (string, error) {
	return DigestPayload(messages)
}

// EstimateTokens 估算消息列表的 token 数（不依赖具体模型）。
//
// 对应 _estimate_tokens 的无 model 分支。粗估规则：
//   - 每条消息固定 4
//   - 字符串按 4 字符 1 token
//   - 列表按其 JSON 长度按 4 字符 1 token
//   - 尾部再加每条 2
//
// **用 rune 计数而不是字节数**：Python 的 len() 数字符，Go 的 len() 数字节，
// 中文一个字差 3 倍。按字节算会让中文内容被高估到 3 倍，压缩触发得太早。
func EstimateTokens(messages []map[string]any) int {
	total := 0
	for _, message := range messages {
		total += 4
		for _, value := range message {
			switch typed := value.(type) {
			case string:
				total += utf8.RuneCountInString(typed) / 4
			case []any:
				if encoded, err := json.Marshal(typed); err == nil {
					total += utf8.RuneCount(encoded) / 4
				}
			}
		}
	}
	total += len(messages) * 2
	return total
}

// ToolsTokens 估算工具定义的 token 数。
//
// 对应 _tools_tokens。把工具定义当成一条 system 消息来算——
// 它们确实会占据上下文，忽略不计会让预算超出。
func ToolsTokens(tools []map[string]any) int {
	if len(tools) == 0 {
		return 0
	}
	encoded, err := json.Marshal(tools)
	if err != nil {
		return 0
	}
	return EstimateTokens([]map[string]any{
		{"role": "system", "content": string(encoded)},
	})
}

// InputBudget 计算可用于输入的 token 预算。
//
// 对应 _input_budget。窗口的 95% 减去输出预留：
// 留出输出空间，否则输入塞满了就没地方写回答。
func InputBudget(window, maxOutput int) int {
	if window <= 0 {
		return 0
	}

	reserve := OutputReserveMinTokens
	if maxOutput > reserve {
		reserve = maxOutput
	}

	ceiling := int(float64(window)*InputBudgetRatio) - reserve
	if ceiling < 1 {
		ceiling = 1
	}
	return ceiling
}

// TruncateText 头尾保留、中间省略地截断文本。
//
// 对应 _truncate_text。**保留尾部**：日志和报错的结论通常在最后，
// 只截头部会让用户看到一堆无关的输出却看不到错误。
func TruncateText(text string, maxChars, headChars, tailChars int, recallRef string) string {
	if maxChars <= 0 {
		maxChars = ToolResultMaxChars
	}
	if headChars <= 0 {
		headChars = ToolResultHead
	}
	if tailChars <= 0 {
		tailChars = ToolResultTail
	}

	runes := []rune(text)
	if len(runes) <= maxChars {
		return text
	}

	head := string(runes[:headChars])
	tail := string(runes[len(runes)-tailChars:])
	middleLen := len(runes) - headChars - tailChars

	hint := ""
	if recallRef != "" {
		hint = fmt.Sprintf(`; 原文可用 read_tool_result("%s") 取回`, recallRef)
	}
	return fmt.Sprintf("%s...(truncated %d chars%s)...%s", head, middleLen, hint, tail)
}

// SerializeForRecall 把一条消息序列化成可读文本。
//
// 对应 _serialize_for_recall。带上 id 与 tool_call_id：
// 召回时需要这些引用才能把消息和它的来源对上。
func SerializeForRecall(message map[string]any) string {
	role := "unknown"
	if typed, ok := message["role"].(string); ok && typed != "" {
		role = typed
	}
	header := "## " + role

	if id, ok := message["id"]; ok && id != nil && fmt.Sprint(id) != "" {
		header += fmt.Sprintf(" (ref=%v)", id)
	}
	if toolCallID, ok := message["tool_call_id"]; ok && toolCallID != nil && fmt.Sprint(toolCallID) != "" {
		header += fmt.Sprintf(" (tool_call_id=%v)", toolCallID)
	}
	if calls, ok := message["tool_calls"]; ok && calls != nil {
		if encoded, err := json.Marshal(calls); err == nil {
			header += "\n[tool_calls] " + string(encoded)
		} else {
			header += "\n[tool_calls] " + fmt.Sprint(calls)
		}
	}

	content, _ := message["content"].(string)
	if content == "" {
		return header
	}
	return header + "\n" + content
}

// IsValidPrefixDigest 判断字符串是否是合法的 64 位小写十六进制摘要。
//
// 对应 _PREFIX_DIGEST_RE。用于校验从存储里读回的摘要——
// 格式不对说明数据损坏，继续用会做出错误的脏检查判断。
func IsValidPrefixDigest(value string) bool {
	if len(value) != 64 {
		return false
	}
	for _, char := range value {
		if (char < '0' || char > '9') && (char < 'a' || char > 'f') {
			return false
		}
	}
	return true
}

// SanitizeToolResult 把工具结果序列化成文本。
//
// 对应 _sanitize_tool_result 的序列化部分。输出过滤（OutputGuard）
// 属于另一个模块，这里只负责稳定序列化。
func SanitizeToolResult(result map[string]any) string {
	encoded, err := json.Marshal(result)
	if err != nil {
		return fmt.Sprint(result)
	}
	return string(encoded)
}

// TruncateToolResult 截断工具结果。
//
// 对应 _truncate_tool_result：先序列化，再按通用规则截断。
func TruncateToolResult(result map[string]any, maxChars, headChars, tailChars int, recallRef string) string {
	return TruncateText(SanitizeToolResult(result), maxChars, headChars, tailChars, recallRef)
}

// ExcerptOf 取字符串的前 n 个 rune，用于摘要。
//
// 单独抽出来是因为多处需要「安全截断」——按字节切会切碎多字节字符。
func ExcerptOf(text string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	runes := []rune(text)
	if len(runes) <= maxRunes {
		return text
	}
	return string(runes[:maxRunes]) + "…"
}

// JoinNonEmpty 用分隔符连接非空片段。
func JoinNonEmpty(separator string, parts ...string) string {
	kept := make([]string, 0, len(parts))
	for _, part := range parts {
		if strings.TrimSpace(part) != "" {
			kept = append(kept, part)
		}
	}
	return strings.Join(kept, separator)
}
