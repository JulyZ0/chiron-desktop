package agent

import (
	"encoding/json"
	"fmt"
	limits "github.com/JulyZ0/chiron-desktop/internal/config/limits"
	"regexp"
	"sort"
	"strings"
)

// 结果压缩的三层阈值。对应 result_compactor.py:8-9。
const (
	// ResultInlineLimit 是内联上限（16KB）。
	//
	// 16KB：比这小的结果直接放进上下文，无需摘要。
	ResultInlineLimit = 16 * 1024
	// ResultSummaryLimit 是摘要上限（256KB）。
	//
	// 256KB：超过这个大小连摘要都不够——要外部存储（ref_only）。
	// 摘要本身对 256KB 的输入也只能保留结构，不如让调用方按需取。
	ResultSummaryLimit = 256 * 1024
)

// 结果的三个层级。对应 INLINE / COMPACT / REF_ONLY。
const (
	// ResultTierInline 表示可以内联。
	ResultTierInline = "inline"
	// ResultTierCompact 表示需要压缩。
	ResultTierCompact = "compact"
	// ResultTierRefOnly 表示只保留引用。
	ResultTierRefOnly = "ref_only"
)

// 压缩策略。对应 STRATEGY_*。
const (
	// StrategyJSON 表示按 JSON 结构摘要。
	StrategyJSON = "json"
	// StrategyLines 表示按行摘要（开头 + 重要行 + 结尾）。
	StrategyLines = "lines"
	// StrategyPaths 表示按目录聚合的路径列表摘要。
	StrategyPaths = "paths"
	// StrategyHeadTail 表示头尾截断。
	StrategyHeadTail = "head_tail"
)

// 截断原因。对应 CLIP_*。
const (
	// ClipNone 表示没有截断。
	ClipNone = "none"
	// ClipByteCap 表示因预算被截断。
	ClipByteCap = "byte_cap"
	// ClipHeadTail 表示头尾截断。
	ClipHeadTail = "head_tail"
)

// ResultDefaultBudgetChars 是摘要的默认字符预算。
// ResultDefaultBudgetChars 由 internal/config/limits 管理（config.toml 与环境变量可覆盖）。
var ResultDefaultBudgetChars = limits.Current.ResultDefaultBudgetChars

// importantLinePattern 匹配重要行（错误/失败等）。
//
// **中英文都要认**：工具输出可能是任一语言的。
var importantLinePattern = regexp.MustCompile(
	`(?i)\b(error|failed|failure|exception|traceback|denied|timeout|panic|warning|fatal)\b` +
		`|错误|失败|异常|警告|报错`)

// pathLinePattern 匹配「整行就是一个路径」。
var pathLinePattern = regexp.MustCompile(`^[^\s]*[/\\][^\s]*$`)

// Compaction 是一次压缩的结果。对应 Compaction。
type Compaction struct {
	Text          string
	Tier          string
	Strategy      string
	ClipReason    string
	OriginalBytes int
}

// Dict 转成对外字典。
func (c Compaction) Dict() map[string]any {
	return map[string]any{
		"text":           c.Text,
		"tier":           c.Tier,
		"strategy":       c.Strategy,
		"clip_reason":    c.ClipReason,
		"original_bytes": c.OriginalBytes,
	}
}

// ClassifyResultSize 判断结果属于哪一层。
//
// 对应 classify。**按字节数分层**：token 预算最终是字节预算，
// 按字符算会让中文场景低估三倍。
func ClassifyResultSize(text string) string {
	size := len([]byte(text))
	if size <= ResultInlineLimit {
		return ResultTierInline
	}
	if size <= ResultSummaryLimit {
		return ResultTierCompact
	}
	return ResultTierRefOnly
}

// CompactResult 压缩一段工具结果。
//
// 对应 compact。**四种策略按优先级尝试**：
//
//  1. 是 JSON → 按结构摘要（保留键名与形状，丢弃具体值）
//  2. ≥8 行且 80% 以上是路径 → 按目录聚合
//  3. ≥8 行 → 开头 3 行 + 重要行 + 结尾 3 行
//  4. 否则 → 头尾截断
//
// 顺序的理由：越靠前的策略保留的信息越多。
// JSON 摘要保留了结构；行摘要丢了中间的行；
// 头尾截断丢得最多。
func CompactResult(text string, budgetChars int) Compaction {
	if budgetChars <= 0 {
		budgetChars = ResultDefaultBudgetChars
	}

	size := len([]byte(text))
	tier := ClassifyResultSize(text)

	// 第 1 道：JSON
	if trimmed := strings.TrimLeft(text, " \t\r\n"); trimmed != "" &&
		(trimmed[0] == '{' || trimmed[0] == '[') {
		if parsed, ok := tryJSON(text); ok {
			out, clip := summarizeJSON(parsed, budgetChars)
			return Compaction{
				Text: out, Tier: tier, Strategy: StrategyJSON,
				ClipReason: clip, OriginalBytes: size,
			}
		}
	}

	// 第 2、3 道：多行文本
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	if len(lines) >= 8 {
		if looksLikePathList(lines) {
			out, clip := summarizePaths(lines, budgetChars)
			return Compaction{
				Text: out, Tier: tier, Strategy: StrategyPaths,
				ClipReason: clip, OriginalBytes: size,
			}
		}
		out, clip := summarizeLines(lines, budgetChars)
		return Compaction{
			Text: out, Tier: tier, Strategy: StrategyLines,
			ClipReason: clip, OriginalBytes: size,
		}
	}

	// 第 4 道：头尾截断
	out, clip := headTail(text, budgetChars)
	return Compaction{
		Text: out, Tier: tier, Strategy: StrategyHeadTail,
		ClipReason: clip, OriginalBytes: size,
	}
}

// SummarizeResult 只返回压缩后的文本。
//
// 对应 summarize。
func SummarizeResult(text string, budgetChars int) string {
	return CompactResult(text, budgetChars).Text
}

// tryJSON 尝试解析 JSON。
func tryJSON(text string) (any, bool) {
	var parsed any
	if err := json.Unmarshal([]byte(text), &parsed); err != nil {
		return nil, false
	}
	return parsed, true
}

// summarizeJSON 按 JSON 结构生成摘要。
//
// 对应 _summarize_json。**只保留形状不保留值**：
// 一个 100KB 的 JSON 数组，调用方最需要知道的是「有 500 项，
// 每项是 object(3 keys)」，而不是第一项的具体内容。
func summarizeJSON(value any, budgetChars int) (string, string) {
	switch typed := value.(type) {
	case map[string]any:
		parts := []string{fmt.Sprintf("JSON dict（%d 个键）", len(typed))}

		// 键名排序保证确定性
		keys := make([]string, 0, len(typed))
		for key := range typed {
			keys = append(keys, key)
		}
		sort.Strings(keys)

		total := len(parts[0])
		for index, key := range keys {
			if index >= 20 {
				parts = append(parts, "  …（其余键省略）")
				break
			}
			line := fmt.Sprintf("  - %s: %s", key, shapeOf(typed[key]))
			parts = append(parts, line)
			total += len(line)
			if total > budgetChars {
				parts = append(parts, "  …（其余键省略）")
				break
			}
		}
		return strings.Join(parts, "\n"), ClipNone

	case []any:
		parts := []string{fmt.Sprintf("JSON 数组（%d 项）", len(typed))}

		limit := 3
		if len(typed) < limit {
			limit = len(typed)
		}
		for index := 0; index < limit; index++ {
			parts = append(parts, fmt.Sprintf("  - [%d]: %s", index, shapeOf(typed[index])))
		}
		if len(typed) > 3 {
			parts = append(parts, fmt.Sprintf("  …（其余 %d 项省略）", len(typed)-3))
		}
		return strings.Join(parts, "\n"), ClipNone

	default:
		encoded, err := marshalNoEscape(value)
		if err != nil {
			encoded = fmt.Sprint(value)
		}
		return headTail("JSON 值: "+encoded, budgetChars)
	}
}

// shapeOf 描述一个值的形状。
//
// 对应 _shape。**给类型与大小而不是内容**：
// `object(3 keys)`、`array(500) e.g. ...`、`str(1024B) 前80字符`。
func shapeOf(value any) string {
	switch typed := value.(type) {
	case map[string]any:
		return fmt.Sprintf("object(%d keys)", len(typed))

	case []any:
		previews := make([]string, 0, 2)
		limit := 2
		if len(typed) < limit {
			limit = len(typed)
		}
		for i := 0; i < limit; i++ {
			previews = append(previews, shortValue(typed[i], 40))
		}
		preview := strings.Join(previews, ", ")
		if preview != "" {
			return fmt.Sprintf("array(%d) e.g. %s", len(typed), preview)
		}
		return fmt.Sprintf("array(%d)", len(typed))

	case string:
		size := len([]byte(typed))
		return fmt.Sprintf("str(%dB) %s", size, shortValue(typed, 80))

	default:
		return fmt.Sprintf("%s=%s", typeName(value), shortValue(value, 40))
	}
}

// typeName 返回 JSON 类型名。
func typeName(value any) string {
	switch value.(type) {
	case nil:
		return "null"
	case bool:
		return "bool"
	case float64, int, int64:
		return "number"
	case string:
		return "str"
	case map[string]any:
		return "object"
	case []any:
		return "array"
	default:
		return fmt.Sprintf("%T", value)
	}
}

// shortValue 把值压成一行并截断。
func shortValue(value any, limit int) string {
	// 空白折叠成单个空格
	text := strings.Join(strings.Fields(fmt.Sprint(value)), " ")
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…"
}

// summarizeLines 生成行摘要。
//
// 对应 _summarize_lines。结构是「开头 / 关键行 / 结尾」三段：
// 开头给出上下文，关键行指出问题，结尾往往是结论。
//
// **中间的行被完全丢弃**——那通常是重复的进度输出。
func summarizeLines(lines []string, budgetChars int) (string, string) {
	total := len(lines)

	// 提取重要行（最多 10 条）
	type importantLine struct {
		number int
		text   string
	}
	important := make([]importantLine, 0, 10)
	for index, line := range lines {
		if !importantLinePattern.MatchString(line) {
			continue
		}
		important = append(important, importantLine{number: index + 1, text: line})
		if len(important) >= 10 {
			break
		}
	}

	parts := []string{
		fmt.Sprintf("共 %d 行；下面按「开头 / 关键行 / 结尾」摘要（非原文全文）", total),
		"--- 开头 ---",
	}
	headLimit := 3
	if len(lines) < headLimit {
		headLimit = len(lines)
	}
	parts = append(parts, lines[:headLimit]...)

	if len(important) > 0 {
		parts = append(parts, fmt.Sprintf(
			"--- 关键行（error/warn/失败，共命中 %d 条）---", len(important)))
		for _, item := range important {
			parts = append(parts, fmt.Sprintf("[L%d] %s", item.number, item.text))
		}
	} else {
		parts = append(parts, "--- 关键行：无 error/warn/失败 命中 ---")
	}

	parts = append(parts, "--- 结尾 ---")
	tailLimit := 3
	if len(lines) < tailLimit {
		tailLimit = len(lines)
	}
	parts = append(parts, lines[len(lines)-tailLimit:]...)

	text := strings.Join(parts, "\n")
	runes := []rune(text)
	if len(runes) <= budgetChars {
		return text, ClipNone
	}
	return string(runes[:budgetChars]) + "\n…（摘要本身已截断）", ClipByteCap
}

// summarizePaths 生成路径列表摘要。
//
// 对应 _summarize_paths。**按目录聚合**：1000 个文件分布在
// 10 个目录里比「前 5 个文件路径」有用得多。
func summarizePaths(lines []string, budgetChars int) (string, string) {
	entries := make([]string, 0, len(lines))
	for _, line := range lines {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			entries = append(entries, trimmed)
		}
	}

	// 按顶层目录聚合
	directories := map[string]int{}
	for _, path := range entries {
		normalized := strings.ReplaceAll(path, `\`, "/")
		top := "."
		if index := strings.LastIndex(normalized, "/"); index >= 0 {
			top = normalized[:index]
		}
		directories[top]++
	}

	parts := []string{fmt.Sprintf(
		"文件列表：共 %d 项，分布在 %d 个目录", len(entries), len(directories))}

	// 按数量降序，同数量按名字排序保证确定性
	type dirCount struct {
		dir   string
		count int
	}
	sorted := make([]dirCount, 0, len(directories))
	for dir, count := range directories {
		sorted = append(sorted, dirCount{dir: dir, count: count})
	}
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].count != sorted[j].count {
			return sorted[i].count > sorted[j].count
		}
		return sorted[i].dir < sorted[j].dir
	})

	limit := 15
	if len(sorted) < limit {
		limit = len(sorted)
	}
	for i := 0; i < limit; i++ {
		parts = append(parts, fmt.Sprintf("  - %s/: %d 项", sorted[i].dir, sorted[i].count))
	}

	parts = append(parts, "前 5 项样例：")
	sampleLimit := 5
	if len(entries) < sampleLimit {
		sampleLimit = len(entries)
	}
	for i := 0; i < sampleLimit; i++ {
		parts = append(parts, "  "+entries[i])
	}

	text := strings.Join(parts, "\n")
	runes := []rune(text)
	if len(runes) <= budgetChars {
		return text, ClipNone
	}
	return string(runes[:budgetChars]) + "\n…（摘要本身已截断）", ClipByteCap
}

// looksLikePathList 判断是否是路径列表。
//
// 对应 _looks_like_path_list。**阈值 80%**：
// 允许少量非路径行（比如「以下是文件：」这样的标题）。
func looksLikePathList(lines []string) bool {
	sample := make([]string, 0, 20)
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		sample = append(sample, trimmed)
		if len(sample) >= 20 {
			break
		}
	}

	if len(sample) < 8 {
		return false
	}

	hits := 0
	for _, line := range sample {
		if pathLinePattern.MatchString(line) {
			hits++
		}
	}
	return float64(hits)/float64(len(sample)) >= 0.8
}

// headTail 头尾截断。
//
// 对应 _head_tail。**对半分**：开头与结尾各占一半预算。
// 中间是被丢弃的部分。
func headTail(text string, budgetChars int) (string, string) {
	runes := []rune(text)
	if len(runes) <= budgetChars {
		return text, ClipNone
	}

	half := budgetChars / 2
	head := string(runes[:half])
	tail := string(runes[len(runes)-half:])
	dropped := len(runes) - half - half

	return fmt.Sprintf("%s\n…（省略 %d 字符）…\n%s", head, dropped, tail), ClipHeadTail
}
