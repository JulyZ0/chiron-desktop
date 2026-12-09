package agent

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
)

// 循环检测的三种类型。对应 REPEAT / NO_PROGRESS / OSCILLATION。
const (
	// LoopRepeat 表示连续多次完全相同的调用。
	LoopRepeat = "repeat"
	// LoopNoProgress 表示连续多次完全相同的结结果。
	LoopNoProgress = "no_progress"
	// LoopOscillation 表示在两个调用之间来回切换。
	LoopOscillation = "oscillation"
)

// LoopWindow 是观察窗口的深度。
//
// 12：够覆盖「调用 → 结果 → 再调用」的几轮往返，
// 又小到不会把早期的正常重复算进来。
const LoopWindow = 12

// 三个检测的默认阈值。
const (
	// DefaultRepeatThreshold 是连续重复的判定次数。
	//
	// 3：第一次可能是偶然，第二次可能是重试，第三次就是卡住了。
	DefaultRepeatThreshold = 3
	// DefaultNoProgressThreshold 是连续相同结果的判定次数。
	//
	// 3：与重复调用同值。结果连续三次一样说明信息没有增加。
	DefaultNoProgressThreshold = 3
	// DefaultOscillationThreshold 是振荡的判定长度。
	//
	// 4：至少要走完 A→B→A→B 才能确认是振荡而不是一次正常的来回。
	DefaultOscillationThreshold = 4
)

// LoopVerdict 是一次循环检测的结果。对应 LoopVerdict。
type LoopVerdict struct {
	Kind   string
	Count  int
	Detail string
}

// Hit 判断是否命中。
func (v LoopVerdict) Hit() bool {
	return v.Kind != ""
}

// Dict 转成对外字典。
func (v LoopVerdict) Dict() map[string]any {
	if !v.Hit() {
		return map[string]any{"hit": false}
	}
	return map[string]any{
		"hit":    true,
		"kind":   v.Kind,
		"count":  v.Count,
		"detail": v.Detail,
	}
}

// resultDigest 计算结果摘要。
//
// 对应 _result_digest。**键排序保证确定性**：
// 同一份内容的不同序列化顺序应得到同一摘要，否则
// 「连续相同结果」会被误判成不同。
func resultDigest(result any) string {
	encoded, err := json.Marshal(result)
	if err != nil {
		// 不可序列化时退化为字符串
		encoded = []byte(fmt.Sprint(result))
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])[:32]
}

// resultDigestSorted 用排序后的键计算结果摘要。
func resultDigestSorted(result any) string {
	payload, err := marshalCanonical(result)
	if err != nil {
		payload = fmt.Sprint(result)
	}
	sum := sha256.Sum256([]byte(payload))
	return hex.EncodeToString(sum[:])[:32]
}

// marshalCanonical 序列化且保证键排序。
//
// Go 的 json.Marshal 对 map 已经按键排序输出，
// 这里只需关掉 HTML 转义以免影响摘要。
func marshalCanonical(value any) (string, error) {
	return marshalNoEscape(value)
}

// LoopGuard 检测 agent 的调用循环。对应 LoopGuard。
//
// 三种模式覆盖了三类卡死：
//   - 重复：一直做同一件事
//   - 无进展：一直拿到同样的结果（信息没增加）
//   - 振荡：在两个选择之间来回摇摆
type LoopGuard struct {
	repeatThreshold      int
	noProgressThreshold  int
	oscillationThreshold int

	// calls 是 (工具名|参数哈希) 的滑动窗口。
	calls []string
	// results 是结果摘要的滑动窗口。
	results []string
}

// NewLoopGuard 返回一个守卫。
func NewLoopGuard(repeatThreshold, noProgressThreshold, oscillationThreshold int) *LoopGuard {
	return &LoopGuard{
		repeatThreshold:      clampNonNegative(repeatThreshold),
		noProgressThreshold:  clampNonNegative(noProgressThreshold),
		oscillationThreshold: clampNonNegative(oscillationThreshold),
	}
}

// NewDefaultLoopGuard 返回使用默认阈值的守卫。
func NewDefaultLoopGuard() *LoopGuard {
	return NewLoopGuard(
		DefaultRepeatThreshold,
		DefaultNoProgressThreshold,
		DefaultOscillationThreshold,
	)
}

func clampNonNegative(value int) int {
	if value < 0 {
		return 0
	}
	return value
}

// appendBounded 追加并保持窗口大小。
func appendBounded(window []string, value string, limit int) []string {
	window = append(window, value)
	if len(window) > limit {
		window = window[len(window)-limit:]
	}
	return window
}

// ObserveCall 记录一次工具调用并检测循环。
//
// 对应 observe_call。**先检测重复再检测振荡**：
// 重复是振荡的特例（A A A A 既是重复也可能被看成振荡），
// 先报更具体的那个。
func (g *LoopGuard) ObserveCall(toolName string, args any) LoopVerdict {
	// 字符串参数尝试解析成 JSON
	parsedArgs := args
	if text, ok := args.(string); ok {
		var decoded any
		if err := json.Unmarshal([]byte(text), &decoded); err == nil {
			parsedArgs = decoded
		} else {
			// 半截 JSON 按空参数处理（与框架的拒绝策略一致）
			parsedArgs = map[string]any{}
		}
	}

	argsMap, ok := parsedArgs.(map[string]any)
	if !ok {
		argsMap = map[string]any{}
	}

	signature := toolName + "|" + ArgsHash(toolName, argsMap)
	g.calls = appendBounded(g.calls, signature, LoopWindow)

	if verdict := g.detectRepeat(); verdict.Hit() {
		return verdict
	}
	return g.detectOscillation()
}

// ObserveResult 记录一次结果并检测无进展。
func (g *LoopGuard) ObserveResult(result any) LoopVerdict {
	g.results = appendBounded(g.results, resultDigestSorted(result), LoopWindow)
	return g.detectNoProgress()
}

// Reset 清空窗口。
func (g *LoopGuard) Reset() {
	g.calls = nil
	g.results = nil
}

// ConfigureNoProgress 调整无进展的阈值。
//
// 对应 configure。只允许调这一个：另外两个阈值
// 与工具种类相关，运行时改会让行为难以预测。
func (g *LoopGuard) ConfigureNoProgress(threshold *int) {
	if threshold != nil {
		g.noProgressThreshold = clampNonNegative(*threshold)
	}
}

// detectRepeat 检测连续重复。
//
// 对应 _detect_repeat。**要求窗口尾部恰好 n 个完全相同**。
func (g *LoopGuard) detectRepeat() LoopVerdict {
	n := g.repeatThreshold
	if n <= 0 || len(g.calls) < n {
		return LoopVerdict{}
	}

	recent := g.calls[len(g.calls)-n:]
	for _, item := range recent[1:] {
		if item != recent[0] {
			return LoopVerdict{}
		}
	}

	name := recent[0]
	if index := strings.Index(name, "|"); index > 0 {
		name = name[:index]
	}
	return LoopVerdict{
		Kind:   LoopRepeat,
		Count:  n,
		Detail: fmt.Sprintf("same call repeated %d times in a row: %s", n, name),
	}
}

// detectNoProgress 检测无进展。
//
// 对应 _detect_no_progress。**结果摘要完全相同**说明
// 这些调用没有带来新信息。
func (g *LoopGuard) detectNoProgress() LoopVerdict {
	m := g.noProgressThreshold
	if m <= 0 || len(g.results) < m {
		return LoopVerdict{}
	}

	recent := g.results[len(g.results)-m:]
	for _, item := range recent[1:] {
		if item != recent[0] {
			return LoopVerdict{}
		}
	}
	return LoopVerdict{
		Kind:  LoopNoProgress,
		Count: m,
		Detail: fmt.Sprintf(
			"last %d tool calls returned identical results (no new information)", m),
	}
}

// detectOscillation 检测振荡。
//
// 对应 _detect_oscillation。**两个条件都要满足**：
//
//  1. 窗口尾部恰好有两个不同的值
//  2. **相邻的值都不相等**（否则是 A A B B 这种，不是振荡）
//
// 第 2 条是关键：`A A B B A A` 有两个不同值但不是振荡，
// 只是在两个选择上各停留了一会儿。
func (g *LoopGuard) detectOscillation() LoopVerdict {
	k := g.oscillationThreshold
	if k <= 0 || len(g.calls) < k {
		return LoopVerdict{}
	}

	recent := g.calls[len(g.calls)-k:]

	// 条件 1：恰好两个不同值
	distinct := map[string]struct{}{}
	for _, item := range recent {
		distinct[item] = struct{}{}
		if len(distinct) > 2 {
			return LoopVerdict{}
		}
	}
	if len(distinct) != 2 {
		return LoopVerdict{}
	}

	// 条件 2：相邻不相等
	for i := 0; i < len(recent)-1; i++ {
		if recent[i] == recent[i+1] {
			return LoopVerdict{}
		}
	}

	return LoopVerdict{
		Kind:  LoopOscillation,
		Count: k,
		Detail: fmt.Sprintf(
			"alternating between two calls for %d steps without new information", k),
	}
}

// 三种循环的提示模板。对应 LOOP_HINTS。
//
// **每种都给出具体动作**：只说「你卡住了」不会让模型脱困，
// 告诉它「换个工具或直接作答」才有用。
const (
	// HintRepeat 是重复调用的提示。
	HintRepeat = "你正在重复同一次工具调用（连续 %d 次）。" +
		"若结果确实没有变化，请改变做法：" +
		"换一个工具或参数、或直接用已有信息作答；不要再发同一个调用。"
	// HintNoProgress 是无进展的提示。
	HintNoProgress = "最近 %d 次工具调用的结果完全相同，说明这条路没有带来新信息。" +
		"请换一种方式获取所需信息，或基于现有信息直接给出结论。"
	// HintOscillation 是振荡的提示。
	HintOscillation = "你在两种工具调用之间来回切换了 %d 次，没有任何进展。" +
		"请停下来判断：缺的是信息还是判断？需要信息就换渠道，不需要就直接作答。"
)

// LoopHint 生成循环提示。
//
// 对应 loop_hint。未命中时返回空串。
func LoopHint(verdict LoopVerdict) string {
	var template string
	switch verdict.Kind {
	case LoopRepeat:
		template = HintRepeat
	case LoopNoProgress:
		template = HintNoProgress
	case LoopOscillation:
		template = HintOscillation
	default:
		return ""
	}
	return fmt.Sprintf(template, verdict.Count)
}

// WindowSize 返回当前窗口的深度（便于测试与观测）。
func (g *LoopGuard) WindowSize() (calls, results int) {
	return len(g.calls), len(g.results)
}
