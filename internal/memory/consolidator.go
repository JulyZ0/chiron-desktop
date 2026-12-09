package memory

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode"
)

// ConsolidateResult 是一次记忆巩固的结果。对应 ConsolidateResult。
type ConsolidateResult struct {
	Summary         *SummaryEntry
	Deduplicated    bool
	NearDuplicateOf string
	Skipped         bool
	Error           string
}

// Dict 转成对外字典。
//
// 对应 to_dict。Error 为空时输出 nil 而不是空串——
// 前端据此区分「有错误」与「没错误」。
func (r ConsolidateResult) Dict() map[string]any {
	var summary any
	if r.Summary != nil {
		summary = r.Summary.Dict()
	}

	var nearDuplicate any
	if r.NearDuplicateOf != "" {
		nearDuplicate = r.NearDuplicateOf
	}

	var errorValue any
	if r.Error != "" {
		errorValue = r.Error
	}

	return map[string]any{
		"summary":           summary,
		"deduplicated":      r.Deduplicated,
		"near_duplicate_of": nearDuplicate,
		"skipped":           r.Skipped,
		"error":             errorValue,
	}
}

// snippetMaxChars 是抽取式摘要里每条消息保留的字符数。
// 对应 _extract_summary 的 `content[:200]`。
const snippetMaxChars = 200

// NoContentMarker 是抽取式摘要全部为空时的占位。
// 对应 _extract_summary 返回的 `"(no content)"`。
const NoContentMarker = "(no content)"

// ExtractSummary 从消息列表里抽取一段摘要。
//
// 对应 _extract_summary。这是**兜底路径**：LLM 摘要失败时用它。
//
// 每条消息取前 200 个字符（按 rune），换行替换成空格——
// 摘要会被拼成一行行文本，保留换行会让一条消息占好几行。
func ExtractSummary(messages []map[string]any) string {
	parts := make([]string, 0, len(messages))

	for _, message := range messages {
		role := "user"
		if value, ok := message["role"].(string); ok && value != "" {
			role = value
		}

		content, ok := message["content"].(string)
		if !ok || strings.TrimSpace(content) == "" {
			continue
		}

		runes := []rune(content)
		if len(runes) > snippetMaxChars {
			runes = runes[:snippetMaxChars]
		}
		snippet := strings.ReplaceAll(string(runes), "\n", " ")
		parts = append(parts, "["+role+"]: "+snippet)
	}

	if len(parts) == 0 {
		return NoContentMarker
	}
	return strings.Join(parts, "\n")
}

// 实体提取的正则。
var (
	urlPattern   = regexp.MustCompile(`https?://[^\s<>"'\)\]]+`)
	emailPattern = regexp.MustCompile(`[\w.+-]+@[\w-]+\.[\w.-]+`)
	// phonePattern 只匹配 11 位手机号本体。
	//
	// 源实现用 `(?<!\d)1[3-9]\d{9}(?!\d)`，那两个断言是环视，
	// RE2 不支持。改为匹配后用代码检查前后边界（见 extractPhones）。
	phonePattern = regexp.MustCompile(`1[3-9]\d{9}`)
	// pathPattern 匹配带扩展名的路径，或已知源码后缀的文件名。
	pathPattern = regexp.MustCompile(`(?:[/\\][\w./\\-]+\.\w+|[\w./\\-]+\.(?:py|js|ts|go|rs|java|cpp|c|md|yaml|yml|json|toml))`)
	datePattern = regexp.MustCompile(`\d{4}[-/]\d{1,2}[-/]\d{1,2}`)
	// amountPattern 匹配金额。
	//
	// 源实现的正则在文件里被编码破坏了，按上下文还原为
	// 「货币符号 + 数字 + 可选的货币单位」。
	amountPattern = regexp.MustCompile(`[¥$￥]\s*[\d,]+(?:\.\d+)?(?:元|块)?`)
	ipPattern     = regexp.MustCompile(
		`\b(?:(?:25[0-5]|2[0-4]\d|[01]?\d\d?)\.){3}(?:25[0-5]|2[0-4]\d|[01]?\d\d?)\b`)
	codeRefPattern = regexp.MustCompile(`\b([A-Z][a-zA-Z0-9_]*)\.([a-z][a-zA-Z0-9_]*)\(`)
)

// EntityKeys 是实体提取的八类。顺序即输出顺序。
var EntityKeys = []string{
	"urls", "emails", "phones", "file_paths",
	"dates", "amounts", "ip_addresses", "code_refs",
}

// ExtractEntities 从文本里提取结构化实体。
//
// 对应 _extract_entities。八类：URL、邮箱、手机号、文件路径、
// 日期、金额、IP、代码引用。
//
// 只保留有命中的类别——空数组会让下游多一层判断。
func ExtractEntities(text string) map[string][]string {
	entities := make(map[string][]string, len(EntityKeys))

	if matches := urlPattern.FindAllString(text, -1); len(matches) > 0 {
		entities["urls"] = matches
	}
	if matches := emailPattern.FindAllString(text, -1); len(matches) > 0 {
		entities["emails"] = matches
	}
	if phones := extractPhones(text); len(phones) > 0 {
		entities["phones"] = phones
	}
	if matches := pathPattern.FindAllString(text, -1); len(matches) > 0 {
		entities["file_paths"] = matches
	}
	if matches := datePattern.FindAllString(text, -1); len(matches) > 0 {
		entities["dates"] = matches
	}
	if matches := amountPattern.FindAllString(text, -1); len(matches) > 0 {
		entities["amounts"] = matches
	}
	if matches := ipPattern.FindAllString(text, -1); len(matches) > 0 {
		entities["ip_addresses"] = matches
	}
	if matches := codeRefPattern.FindAllStringSubmatch(text, -1); len(matches) > 0 {
		refs := make([]string, 0, len(matches))
		for _, match := range matches {
			refs = append(refs, match[1]+"."+match[2]+"()")
		}
		entities["code_refs"] = refs
	}

	return entities
}

// extractPhones 提取手机号，并保证前后不是数字。
//
// 源实现用环视 `(?<!\d)...(?!\d)`，RE2 不支持。这里在匹配后用
// 字节位置检查边界——效果相同且不依赖引擎特性。
func extractPhones(text string) []string {
	indices := phonePattern.FindAllStringIndex(text, -1)
	if len(indices) == 0 {
		return nil
	}

	phones := make([]string, 0, len(indices))
	for _, span := range indices {
		start, end := span[0], span[1]

		// 前一个字符不能是数字
		if start > 0 && unicode.IsDigit(rune(text[start-1])) {
			continue
		}
		// 后一个字符不能是数字
		if end < len(text) && unicode.IsDigit(rune(text[end])) {
			continue
		}
		phones = append(phones, text[start:end])
	}
	return phones
}

// maxTopics 是提取的主题数上限。对应 _extract_topics 的 `[:5]`。
const maxTopics = 5

// minTopicFrequency 是词频提取的最小出现次数。
// 对应 `count >= 2`：只出现一次的词多半是噪音。
const minTopicFrequency = 2

// topicLinePattern 匹配 `topics: a, b, c` 形式。
var topicLinePattern = regexp.MustCompile(`(?i)topics?\s*[:：]\s*(.+)`)

// wordPattern 提取候选词：中文 2-4 字，或英文 3 个字母以上。
var wordPattern = regexp.MustCompile(`[\x{4e00}-\x{9fff}]{2,4}|[a-zA-Z]{3,}`)

// ExtractTopics 从文本里提取主题词。
//
// 对应 _extract_topics。两条路径：
//  1. 文本里有 `topics: a, b, c` → 直接切分（最多 5 个）
//  2. 否则按词频：中文 2-4 字与英文 3+ 字母的词，出现 >= 2 次的前 5 个
//
// 第 1 条优先：显式标注的主题一定比词频推测更准。
func ExtractTopics(text string) []string {
	if match := topicLinePattern.FindStringSubmatch(text); len(match) > 1 {
		raw := strings.TrimSpace(match[1])
		parts := splitTopics(raw)
		if len(parts) > 0 {
			if len(parts) > maxTopics {
				parts = parts[:maxTopics]
			}
			return parts
		}
	}

	return topicsByFrequency(text)
}

// splitTopics 按逗号/顿号/分号切分主题行，并去掉引号与方括号。
func splitTopics(raw string) []string {
	fields := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == '，' || r == '、' || r == ';' || r == '；'
	})

	parts := make([]string, 0, len(fields))
	for _, field := range fields {
		cleaned := strings.TrimSpace(field)
		cleaned = strings.Trim(cleaned, `"'[]`)
		cleaned = strings.TrimSpace(cleaned)
		if cleaned != "" {
			parts = append(parts, cleaned)
		}
	}
	return parts
}

// topicsByFrequency 按词频提取主题。
func topicsByFrequency(text string) []string {
	words := wordPattern.FindAllString(text, -1)
	if len(words) == 0 {
		return []string{}
	}

	counts := make(map[string]int, len(words))
	for _, word := range words {
		counts[word]++
	}

	// 只保留出现次数达标的
	type candidate struct {
		word  string
		count int
	}
	candidates := make([]candidate, 0, len(counts))
	for word, count := range counts {
		if count >= minTopicFrequency {
			candidates = append(candidates, candidate{word: word, count: count})
		}
	}
	if len(candidates) == 0 {
		return []string{}
	}

	// 按次数降序，次数相同时按词字典序（保证结果确定）
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].count != candidates[j].count {
			return candidates[i].count > candidates[j].count
		}
		return candidates[i].word < candidates[j].word
	})

	limit := len(candidates)
	if limit > maxTopics {
		limit = maxTopics
	}

	topics := make([]string, 0, limit)
	for _, item := range candidates[:limit] {
		topics = append(topics, item.word)
	}
	return topics
}

// ConsolidateInput 是一次巩固的输入。
type ConsolidateInput struct {
	TenantID  int64
	UserID    string
	SessionID string
	Messages  []map[string]any
	TurnStart int
	TurnEnd   int
}

// ValidateConsolidateInput 校验巩固输入。
//
// 对应 consolidate 开头的两个前置检查。返回空串表示可以继续。
func ValidateConsolidateInput(input ConsolidateInput) string {
	if len(input.Messages) == 0 {
		return "no messages to consolidate"
	}
	return ""
}

// BuildSummaryEntry 构造一条摘要条目。
//
// 对应 consolidate 里构造 SummaryEntry 的那段。这里只做纯逻辑部分，
// 向量与去重由调用方注入。
func BuildSummaryEntry(
	summaryID string,
	input ConsolidateInput,
	content string,
	topics []string,
	entities map[string][]string,
) (*SummaryEntry, error) {
	trimmed := strings.TrimSpace(content)
	if trimmed == "" {
		return nil, fmt.Errorf("memory: 摘要内容为空")
	}
	if summaryID == "" {
		return nil, fmt.Errorf("memory: 摘要 ID 为空")
	}
	if topics == nil {
		topics = []string{}
	}
	if entities == nil {
		entities = map[string][]string{}
	}

	return &SummaryEntry{
		ID:          summaryID,
		TenantID:    input.TenantID,
		UserID:      input.UserID,
		SessionID:   input.SessionID,
		Content:     trimmed,
		Topics:      topics,
		Entities:    entities,
		TurnStart:   input.TurnStart,
		TurnEnd:     input.TurnEnd,
		ContentHash: ComputeHash(input.TenantID, input.UserID, trimmed),
		Status:      MemoryStatusActive,
	}, nil
}

// ConsolidateFromMessages 只用抽取式摘要做一次最小化的巩固。
//
// 对应 consolidate 在不注入 summariser 时的路径。LLM 不可用时
// 系统仍然能产出摘要——质量差一些，但记忆不会断。
func ConsolidateFromMessages(input ConsolidateInput) (*SummaryEntry, error) {
	if reason := ValidateConsolidateInput(input); reason != "" {
		return nil, fmt.Errorf("memory: %s", reason)
	}

	content := ExtractSummary(input.Messages)
	if content == NoContentMarker {
		return nil, fmt.Errorf("memory: 摘要内容为空")
	}

	summaryID, err := NewSummaryID()
	if err != nil {
		return nil, err
	}

	return BuildSummaryEntry(
		summaryID,
		input,
		content,
		ExtractTopics(content),
		ExtractEntities(content),
	)
}
