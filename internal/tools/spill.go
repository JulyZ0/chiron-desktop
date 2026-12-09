package tools

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
)

// 工具结果溢出到磁盘的常量。对应 spill.py:12-15。
const (
	// SpillThresholdChars 是触发溢出的字符数。
	//
	// 16K 字符：单个工具结果超过这个量，留在上下文里就是浪费。
	// 未压缩的 JSON 或日志输出很容易到这个量级。
	SpillThresholdChars = 16 * 1024
	// SpillHeadChars 是保留的头部字符数。
	SpillHeadChars = 1500
	// SpillTailChars 是保留的尾部字符数。
	//
	// 头尾各 1500：结果的开头通常是结构（JSON 的键）或摘要，
	// 结尾通常是结论或错误信息。中间的大段数据是溢出对象。
	SpillTailChars = 1500
	// MaxSpillDepth 是递归遍历的深度上限。
	//
	// 4 层：工具结果通常是 2-3 层嵌套。再深的遍历收益递减，
	// 而每条字符串都要落一次盘。
	MaxSpillDepth = 4
	// ResultRefPrefix 是结果引用的前缀。
	ResultRefPrefix = "sp_"
)

// ExemptTools 是不做溢出的工具。对应 EXEMPT_TOOLS。
//
// **`read_tool_result` 必须豁免**：它就是用来读 spilled 内容的，
// 对它再溢出会无限套娃（读出来的又是溢出，又要读）。
var ExemptTools = map[string]struct{}{
	"read_tool_result": {},
	"read_image":       {},
}

// SpillOutcome 是一次溢出的结果。对应 SpillOutcome。
type SpillOutcome struct {
	// Text 是替换后的文本（未溢出时是原文）。
	Text string
	// Spilled 表示是否真的溢出了。
	Spilled bool
	// ResultRef 是落盘后的引用。
	ResultRef string
	// OriginalChars 是原文的字符数。
	OriginalChars int
}

// NewResultRef 生成一个结果引用。
//
// 对应 new_result_ref。12 位十六进制：约 2.8e14 种组合，
// 会话内的碰撞概率可以忽略。
func NewResultRef() string {
	buffer := make([]byte, 6)
	if _, err := rand.Read(buffer); err != nil {
		// crypto/rand 失败极罕见；退化成时间戳形态也比 panic 好
		return ResultRefPrefix + "000000000000"
	}
	return ResultRefPrefix + hex.EncodeToString(buffer)
}

// ClipAround 保留头尾并标注省略量。
//
// 对应 clip_around。**必须给出 read_tool_result 的调用指引**：
// 只说"结果太大"会让模型反复重试原工具；给出具体调用方式
// 它才知道该怎么取回。
func ClipAround(text, resultRef string, headChars, tailChars int) string {
	if headChars <= 0 {
		headChars = SpillHeadChars
	}
	if tailChars <= 0 {
		tailChars = SpillTailChars
	}

	runes := []rune(text)
	total := len(runes)

	// 文本太短时不裁剪
	if total <= headChars+tailChars {
		return text
	}

	head := string(runes[:headChars])
	tail := string(runes[total-tailChars:])
	dropped := total - headChars - tailChars

	var builder strings.Builder
	builder.Grow(len(head) + len(tail) + 256)
	builder.WriteString(head)
	builder.WriteString(fmt.Sprintf(
		"\n…（已省略 %d 字符，原文共 %d 字符）…\n", dropped, total))
	builder.WriteString(tail)
	builder.WriteString(fmt.Sprintf(
		"\n[结果过大已落盘] result_ref=\"%s\"；需要细节时用 "+
			"read_tool_result(result_ref=\"%s\", offset=0, limit=8000) 分段取，"+
			"不要重复调用原工具去拿同样的内容。",
		resultRef, resultRef))
	return builder.String()
}

// ResultStore 把工具结果落盘。
//
// 返回是否成功。**落盘是旁路，不能把工具结果一起带走**——
// 失败时原样返回文本。
type ResultStore func(sessionID, ref, text string) bool

// SpillText 溢出超长的文本。
//
// 对应 spill_text。三处判断：
//   - 未超阈值 → 原样返回
//   - 落盘失败 → 原样返回（但记下原始字符数供上层判断）
//   - 成功 → 返回裁剪后的文本
func SpillText(text string, toolName, sessionID string, threshold int, store ResultStore) SpillOutcome {
	if threshold <= 0 {
		threshold = SpillThresholdChars
	}

	charCount := len([]rune(text))
	if charCount <= threshold {
		return SpillOutcome{Text: text}
	}

	ref := NewResultRef()
	if store == nil || !store(sessionID, ref, text) {
		// 落盘失败：原样返回，但保留原始字符数
		return SpillOutcome{Text: text, OriginalChars: charCount}
	}

	return SpillOutcome{
		Text:          ClipAround(text, ref, SpillHeadChars, SpillTailChars),
		Spilled:       true,
		ResultRef:     ref,
		OriginalChars: charCount,
	}
}

// SpillRef 记录一个被溢出字段的信息。
type SpillRef struct {
	// Field 是字段路径（`a.b[0].c` 形式）。
	Field         string
	OriginalChars int
	ResultRef     string
}

// spillContext 承载递归遍历的状态。
type spillContext struct {
	toolName  string
	sessionID string
	threshold int
	store     ResultStore
	refs      []SpillRef
}

// spillNode 递归遍历一个值并溢出其中的长字符串。
//
// 对应 _spill_node。返回 (新值, 是否改动过)。
//
// **返回原值而不是副本**（未改动时）：避免为没变化的结构
// 做无谓的深拷贝。
func (c *spillContext) spillNode(node any, path string, depth int) (any, bool) {
	if depth > MaxSpillDepth {
		return node, false
	}

	switch typed := node.(type) {
	case string:
		outcome := SpillText(typed, c.toolName, c.sessionID, c.threshold, c.store)
		if !outcome.Spilled {
			return node, false
		}
		field := path
		if field == "" {
			field = "output"
		}
		c.refs = append(c.refs, SpillRef{
			Field:         field,
			OriginalChars: outcome.OriginalChars,
			ResultRef:     outcome.ResultRef,
		})
		return outcome.Text, true

	case map[string]any:
		rebuilt := make(map[string]any, len(typed))
		changed := false
		for key, value := range typed {
			childPath := key
			if path != "" {
				childPath = path + "." + key
			}
			newValue, childChanged := c.spillNode(value, childPath, depth+1)
			rebuilt[key] = newValue
			changed = changed || childChanged
		}
		if !changed {
			return node, false
		}
		return rebuilt, true

	case []any:
		rebuilt := make([]any, 0, len(typed))
		changed := false
		for index, item := range typed {
			childPath := fmt.Sprintf("%s[%d]", path, index)
			newItem, childChanged := c.spillNode(item, childPath, depth+1)
			rebuilt = append(rebuilt, newItem)
			changed = changed || childChanged
		}
		if !changed {
			return node, false
		}
		return rebuilt, true

	default:
		return node, false
	}
}

// ApplySpill 对工具结果做溢出处理。
//
// 对应 apply_spill。四处关键判断：
//
//  1. 非对象结果包成 `{"output": ...}`——统一形状便于递归
//  2. **有 error 的结果不动**：错误信息本身就是要看的，
//     把它溢出掉等于让模型看不到为什么失败
//  3. **豁免工具不动**：`read_tool_result` 就是读溢出内容的
//  4. 遍历后没改动就返回原值
//
// 最后取**最大的那条**作为主 result_ref：调用方拿一个引用
// 就能读到最需要的内容，不用逐个试。
func ApplySpill(result any, toolName, sessionID string, threshold int, store ResultStore) any {
	object, ok := result.(map[string]any)
	if !ok {
		// 非对象：包一层再处理
		return ApplySpill(map[string]any{"output": result}, toolName, sessionID, threshold, store)
	}

	// 错误结果不溢出
	if errValue, exists := object["error"]; exists && errValue != nil {
		if text, ok := errValue.(string); !ok || text != "" {
			return result
		}
	}

	// 豁免工具不溢出
	if _, exempt := ExemptTools[toolName]; exempt {
		return result
	}

	context := &spillContext{
		toolName:  toolName,
		sessionID: sessionID,
		threshold: threshold,
		store:     store,
	}

	rebuilt, changed := context.spillNode(object, "", 0)
	if !changed || len(context.refs) == 0 {
		return result
	}

	rebuiltObject, ok := rebuilt.(map[string]any)
	if !ok {
		return result
	}

	// 取最大的那条作为主引用
	main := context.refs[0]
	for _, ref := range context.refs[1:] {
		if ref.OriginalChars > main.OriginalChars {
			main = ref
		}
	}

	out := make(map[string]any, len(rebuiltObject)+2)
	for key, value := range rebuiltObject {
		out[key] = value
	}
	// setdefault 语义：已有则不覆盖
	if _, exists := out["result_ref"]; !exists {
		out["result_ref"] = main.ResultRef
	}

	fields := make([]map[string]any, 0, len(context.refs))
	for _, ref := range context.refs {
		fields = append(fields, map[string]any{
			"field":          ref.Field,
			"original_chars": ref.OriginalChars,
			"result_ref":     ref.ResultRef,
		})
	}

	out["spill"] = map[string]any{
		"result_ref": main.ResultRef,
		"count":      len(context.refs),
		"fields":     fields,
		"note":       "被裁字段的原文已落盘；用 read_tool_result(result_ref=...) 分段取回。",
	}
	return out
}

// SpillThresholdFor 归一化阈值。
func SpillThresholdFor(threshold int) int {
	if threshold <= 0 {
		return SpillThresholdChars
	}
	return threshold
}

// IsExemptTool 判断工具是否豁免溢出。
func IsExemptTool(toolName string) bool {
	_, exempt := ExemptTools[toolName]
	return exempt
}

// EstimatedSavings 估算一次溢出省下的字符数。
//
// 用于日志与统计：知道溢出实际帮了多少，才能判断阈值是否合理。
func EstimatedSavings(outcome SpillOutcome) int {
	if !outcome.Spilled {
		return 0
	}
	saved := outcome.OriginalChars - len([]rune(outcome.Text))
	if saved < 0 {
		return 0
	}
	return saved
}
