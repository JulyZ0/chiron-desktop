package tools

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
)

// 读写工具的上限。对应 tools/core.py:23-56。
const (
	// ReadFileDefaultLimit 是默认读取行数。
	ReadFileDefaultLimit = 2000
	// ReadFileMaxLineChars 是单行预览的字符上限。
	ReadFileMaxLineChars = 500
	// ReadFileMaxBytes 是单次读取的字节上限（64KB）。
	ReadFileMaxBytes = 64 * 1024
	// GrepMaxLineChars 是 grep 结果单行的字符上限。
	//
	// 240：比 read_file 的 500 更紧——grep 返回的是**多条**
	// 匹配行，单行太宽会让结果很快撞上字节预算。
	GrepMaxLineChars = 240
	// GrepMaxBytes 是 grep 结果的字节预算（48KB）。
	GrepMaxBytes = 48 * 1024
	// GrepCollectMaxHits 是收集阶段的最大命中数。
	GrepCollectMaxHits = 2000
	// GrepOverCapEnv 是超限策略的环境变量名。
	GrepOverCapEnv = "CHIRON_GREP_OVER_CAP"
	// GrepOverCapDefault 是默认的超限策略。
	GrepOverCapDefault = "head"
	// OutlineMaxLines 是结构提取的最大行数。
	OutlineMaxLines = 400
)

// GrepOverCapPolicies 是超限策略的合法取值。
//
// **两种策略**：`head` 保留原文顺序，`sample` 按目录轮转采样。
var GrepOverCapPolicies = []string{"head", "sample"}

// GrepOverCapPoliciesText 是策略列表的可读形式（错误消息用）。
func GrepOverCapPoliciesText() string {
	return strings.Join(GrepOverCapPolicies, ", ")
}

// OutlinePatterns 是各语言的结构提取正则。
//
// 对应 OUTLINE_PATTERNS。键是小写扩展名（含点）。
var OutlinePatterns = map[string]string{
	".py":   `^(\s*)(?:async\s+)?(?:def|class)\s+\w+`,
	".js":   `^(\s*)(?:export\s+)?(?:async\s+)?(?:function|class)\s+\w+|^(\s*)(?:export\s+)?const\s+\w+\s*=\s*(?:async\s*)?\(`,
	".ts":   `^(\s*)(?:export\s+)?(?:async\s+)?(?:function|class|interface|type|enum)\s+\w+`,
	".vue":  `^(\s*)(?:export\s+)?(?:async\s+)?(?:function|class)\s+\w+|^(\s*)(?:const|function)\s+\w+\s*[=(]`,
	".go":   `^func\s|^type\s+\w+\s+(?:struct|interface)|^var\s+\w+\s*=`,
	".rs":   `^(\s*)(?:pub\s+)?(?:async\s+)?(?:fn|struct|enum|trait|impl)\s+`,
	".java": `^(\s*)(?:public|private|protected)?\s*(?:static\s+)?(?:class|interface|enum)\s+\w+`,
	".rb":   `^(\s*)(?:def|class|module)\s+`,
	".sh":   `^(\s*)\w+\s*\(\)\s*\{`,
	".sql":  `^\s*(?:CREATE|ALTER)\s+(?:TABLE|VIEW|INDEX|FUNCTION)`,
}

// OutlineFallback 是不认识的语言的兜底正则。
const OutlineFallback = `^(\s*)(?:def|class|function|func|fn|struct|interface|impl|type|enum|module)\s+\w+`

// OutlineRegex 按扩展名选结构提取正则。
//
// 对应 _outline_regex。返回 (正则, 是否兜底)。
//
// **兜底标志要返回**：命中兜底时结果可能不全，
// 调用方需要在响应里说明「这个语言没有专门支持」。
func OutlineRegex(suffix string) (string, bool) {
	key := strings.ToLower(suffix)
	if pattern, ok := OutlinePatterns[key]; ok && pattern != "" {
		return pattern, false
	}
	return OutlineFallback, true
}

// ClipLine 截断超宽行。
//
// 对应 _clip_line。**用字符数（rune）而不是字节数**：
// 中文一行 100 字是 300 字节，按字节截会把字切一半。
//
// 后缀格式给出原始总长度——让调用方知道「这里还有内容」。
func ClipLine(line string, limit int) string {
	runes := []rune(line)
	if len(runes) <= limit {
		return line
	}
	return string(runes[:limit]) + fmt.Sprintf("... [line truncated: %d chars total]", len(runes))
}

// ResolveGrepOverCapPolicy 解析超限策略。
//
// 对应 resolve_grep_over_cap_policy。返回 (策略, 错误消息)。
//
// **三级优先**：环境变量 → 配置 → 默认。
// **非法值返回错误而不是回落默认**：配置写错时静默用默认，
// 运维永远发现不了自己拼错了。
func ResolveGrepOverCapPolicy(envValue, configValue string) (string, string) {
	raw := strings.ToLower(strings.TrimSpace(envValue))
	if raw == "" {
		raw = strings.ToLower(strings.TrimSpace(configValue))
	}
	if raw == "" {
		return GrepOverCapDefault, ""
	}

	for _, policy := range GrepOverCapPolicies {
		if raw == policy {
			return raw, ""
		}
	}

	return "", fmt.Sprintf(
		"invalid grep over-cap policy %q (from %s / grep_over_cap); choose one of: %s",
		raw, GrepOverCapEnv, GrepOverCapPoliciesText())
}

// GrepFailure 构造 grep 失败的结果。
//
// 对应 _grep_failure。**九个字段全给默认值**：失败时字段缺失
// 会让调用方在错误处理里还要判空。
func GrepFailure(message string) map[string]any {
	return map[string]any{
		"error":       message,
		"count":       0,
		"matches":     []map[string]any{},
		"offset":      0,
		"next_offset": 0,
		"eof":         true,
		"total":       0,
	}
}

// TopLevelGroup 取路径的顶层目录名（用于采样分组）。
//
// 对应 _top_level_group。**三道归一**：
//
//  1. 反斜杠换成斜杠（Windows 路径）
//  2. 去掉 root 前缀
//  3. **只有超过一段才返回第一段**，否则返回空串
//
// 第 3 条把「根目录下的散文件」全部归进 "" 桶——
// 它们在采样时共享一轮，不会因为数量多而挤占子目录。
func TopLevelGroup(path, root string) string {
	norm := strings.ReplaceAll(path, "\\", "/")

	base := strings.ReplaceAll(root, "\\", "/")
	base = strings.TrimRight(base, "/")
	if base != "" && base != "." && strings.HasPrefix(norm, base+"/") {
		norm = norm[len(base)+1:]
	}

	parts := make([]string, 0, 4)
	for _, piece := range strings.Split(norm, "/") {
		if piece != "" {
			parts = append(parts, piece)
		}
	}
	if len(parts) > 1 {
		return parts[0]
	}
	return ""
}

// GrepHit 是一条 grep 命中。
type GrepHit struct {
	Path string
	Line int
	Text string
}

// CanonicalHits 按规范顺序排序命中。
//
// 对应 _canonical_hits。排序键：**(修改时间降序, 路径升序, 行号升序)**。
//
// 修改时间降序意味着**最近改过的文件先出现**——那通常是
// 用户正在看的东西。同时间戳时按路径与行号保证确定性。
func CanonicalHits(pool []GrepHit, mtimes map[string]float64) []GrepHit {
	out := make([]GrepHit, len(pool))
	copy(out, pool)

	sort.SliceStable(out, func(i, j int) bool {
		left, right := out[i], out[j]

		leftTime := mtimes[left.Path]
		rightTime := mtimes[right.Path]
		if leftTime != rightTime {
			return leftTime > rightTime
		}
		if left.Path != right.Path {
			return left.Path < right.Path
		}
		return left.Line < right.Line
	})
	return out
}

// SampleHits 按顶层目录轮转采样。
//
// 对应 _sample_hits。**这是超限时避免大目录垄断的核心**。
//
// 算法：按顶层目录分桶 → 桶名排序 → 每轮从每个桶取一条 →
// 直到所有桶耗尽。
//
// 效果：`src/` 有 5000 条命中、`docs/` 有 3 条时，
// 前几条结果里 `docs/` 的 3 条一定出现。直接截断的话
// `docs/` 永远不会被看到。
//
// 排序桶名（而不是按文件数量）保证确定性。
func SampleHits(hits []GrepHit, root string) []GrepHit {
	buckets := map[string][]GrepHit{}
	for _, hit := range hits {
		key := TopLevelGroup(hit.Path, root)
		buckets[key] = append(buckets[key], hit)
	}

	order := make([]string, 0, len(buckets))
	for key := range buckets {
		order = append(order, key)
	}
	sort.Strings(order)

	out := make([]GrepHit, 0, len(hits))
	for roundIndex := 0; ; roundIndex++ {
		added := false
		for _, key := range order {
			bucket := buckets[key]
			if roundIndex < len(bucket) {
				out = append(out, bucket[roundIndex])
				added = true
			}
		}
		if !added {
			return out
		}
	}
}

// OrderHits 按策略排序命中。
//
// 对应 _order_hits。**`head` 不动顺序，`sample` 轮转采样**。
func OrderHits(pool []GrepHit, root, policy string, mtimes map[string]float64) []GrepHit {
	ordered := CanonicalHits(pool, mtimes)
	if policy == "sample" {
		return SampleHits(ordered, root)
	}
	return ordered
}

// GrepPage 是一页 grep 结果。
type GrepPage struct {
	Matches   []map[string]any
	NextIndex int
	// BudgetHit 表示因字节预算提前结束。
	BudgetHit bool
}

// SlicePage 从命中列表切出一页。
//
// 对应 _slice_page。**三条关键语义**：
//
//  1. **第一项无条件入页**（`if page and used+cost > MAX`）：
//     否则单个超长行会让结果永远为空，分页就死锁了
//  2. 成本按**字节**算（`len(text.encode()) + 1`），因为
//     预算约束的是传输体积
//  3. `NextIndex` 指向下一条未消费的命中
//
// 第 1 与第 2 条的方向相反：截断用字符，预算用字节。
// 这不是笔误——字符决定可读性，字节决定传输成本。
func SlicePage(hits []GrepHit, start, maxResults int) GrepPage {
	page := make([]map[string]any, 0, maxResults)
	used := 0
	budgetHit := false

	end := start + maxResults
	if end > len(hits) {
		end = len(hits)
	}

	index := start
	for index < end {
		hit := hits[index]
		text := ClipLine(hit.Text, GrepMaxLineChars)
		cost := len([]byte(text)) + 1

		// **第一项无条件加入**
		if len(page) > 0 && used+cost > GrepMaxBytes {
			budgetHit = true
			break
		}

		page = append(page, map[string]any{
			"path": hit.Path,
			"line": hit.Line,
			"text": text,
		})
		used += cost
		index++
	}

	return GrepPage{Matches: page, NextIndex: index, BudgetHit: budgetHit}
}

// BuildGrepResult 组装 grep 响应。
//
// 对应 grep_files 的返回构造。**分页字段四个**：
// `count` / `offset` / `next_offset` / `eof` / `total`。
//
// `eof` 由 `next_offset >= total` 推出，不是单独维护的状态。
func BuildGrepResult(hits []GrepHit, start, maxResults int) map[string]any {
	page := SlicePage(hits, start, maxResults)

	result := map[string]any{
		"count":       len(page.Matches),
		"matches":     page.Matches,
		"offset":      start,
		"next_offset": page.NextIndex,
		"eof":         page.NextIndex >= len(hits),
		"total":       len(hits),
	}
	if page.BudgetHit {
		result["budget_truncated"] = true
	}
	return result
}

// NormalizeGrepRoot 归一搜索根目录。
func NormalizeGrepRoot(root string) string {
	cleaned := strings.ReplaceAll(root, "\\", "/")
	cleaned = strings.TrimRight(cleaned, "/")
	if cleaned == "" {
		return "."
	}
	return cleaned
}

// GrepSuffix 取路径的小写扩展名。
//
// **用 filepath.Ext 而不是 strings.LastIndex**：它处理了
// 无扩展名、隐藏文件、末位点等边界。
func GrepSuffix(path string) string {
	return strings.ToLower(filepath.Ext(path))
}

// DescribeGrepPage 返回一页结果的一行描述。
func DescribeGrepPage(result map[string]any) string {
	total := 0
	if value, ok := result["total"].(int); ok {
		total = value
	}
	count := 0
	if value, ok := result["count"].(int); ok {
		count = value
	}
	return fmt.Sprintf("grep page: %d of %d (next offset %v)",
		count, total, result["next_offset"])
}
