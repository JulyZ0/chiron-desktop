package agent

import (
	"fmt"
	"strings"
	"sync"
	"time"
)

// ---------- 规划与委派指引 ----------

// PlanningGuidanceHeader 是规划指引的标题。
const PlanningGuidanceHeader = "## Planning and delegation"

// PlanningPlanRule 是「先规划再动手」的规则。
//
// **触发条件是两条之一**：超过约三步，或涉及多个文件。
// 单文件单步的小改动不该走清单——那会让流程比任务还重。
const PlanningPlanRule = "- **Plan before you act, when the work needs more than about three steps or " +
	"touches more than one file.** Call `todo_write` once with the full list, then keep " +
	"the same list current: mark an item `in_progress` when you start it and switch it " +
	"to `completed` the moment it is actually done. Do not re-plan on every message and " +
	"do not batch several completions into one late update — the list is what you " +
	"re-read to know what is still owed."

// PlanningDelegateRule 是「该委派什么、不该委派什么」的规则。
//
// **两个方向都写了**：该委派的是「独立且自包含、事后不再需要」
// 的支线；不该委派的是关键路径、需要当前上下文的、
// 以及只需一次工具调用的——后者交接成本大于收益。
const PlanningDelegateRule = "- **Delegate work that is independent and self-contained.** Use `subagent` for side " +
	"quests that would otherwise flood this conversation with material you will not need " +
	"afterwards: reading and summarising several files, researching an area you know " +
	"nothing about, drafting a document, or a read-only review pass. Give it the goal and " +
	"the constraints, not a script. Do **not** delegate work on your own critical path, " +
	"work that needs the context you already hold, or a task that is a single tool call — " +
	"the handoff costs more than it saves."

// PlanningBackgroundRule 是「长命令放后台」的规则。
//
// **明确排除交互式命令**：它们等不到提示会挂住，
// 后台化只会让挂住变得更难发现。
const PlanningBackgroundRule = "- **Run long commands in the background.** Builds, test suites, dev servers and " +
	"anything likely to exceed about 30 seconds should go through `run_in_background` " +
	"with the full command instead of blocking the turn. Poll with `job_output(job_id)`, " +
	"use `job_list` to recover job ids and status after a long stretch, and call " +
	"`job_kill` only when the user asks to stop it or the process is clearly runaway. " +
	"Do not background interactive commands that need prompts — they will hang."

// PlanningFinishRule 是「清单没清完就不算完成」的规则。
//
// **报告部分结果当作完成，比报告「我停下了」更糟**：
// 前者会让用户以为一切就绪。
const PlanningFinishRule = "- **A turn is not finished while the list still has `pending` or `in_progress` " +
	"items.** If you are blocked, say which item is blocked and what you need, instead of " +
	"stopping quietly. Reporting a partial result as if it were complete is worse than " +
	"reporting that you stopped."

// PlanningConciseNote 是「简短只约束措辞」的说明。
//
// **这是唯一无条件的规则**：用户说「简短回答」时，
// 模型容易把「省略必要步骤」当成遵守指令。
const PlanningConciseNote = `- Instructions to be brief ("Reply briefly", "be concise", "简短回答") constrain ` +
	"wording only. They never mean skipping a step you already know the task needs."

// PlanningGuidanceFlags 是可用工具的标志。
type PlanningGuidanceFlags struct {
	HasTodo       bool
	HasSubagent   bool
	HasBackground bool
}

// RenderPlanningGuidance 渲染规划与委派指引。
//
// 对应 render_planning_guidance。**四条规则的组装逻辑**：
//
//  1. 按标志收集前三条（plan / delegate / background）
//  2. **一条都没有 → 返回空串**（一个相关工具都没有，说这些是噪音）
//  3. `_FINISH_RULE` **只在有 todo 时**追加——没有清单就谈不上「没清完」
//  4. `_CONCISE_NOTE` 总是追加
//
// 注意 join 的两层不同：**标题与规则块之间是单换行**，
// 规则之间是双换行。
func RenderPlanningGuidance(flags PlanningGuidanceFlags) string {
	rules := make([]string, 0, 5)

	if flags.HasTodo {
		rules = append(rules, PlanningPlanRule)
	}
	if flags.HasSubagent {
		rules = append(rules, PlanningDelegateRule)
	}
	if flags.HasBackground {
		rules = append(rules, PlanningBackgroundRule)
	}

	if len(rules) == 0 {
		return ""
	}

	// **只在有 todo 时**
	if flags.HasTodo {
		rules = append(rules, PlanningFinishRule)
	}
	rules = append(rules, PlanningConciseNote)

	return PlanningGuidanceHeader + "\n" + strings.Join(rules, "\n\n")
}

// ---------- 模型能力缓存 ----------

// ModelCapabilityTTLSeconds 是能力缓存的有效期（5 分钟）。
//
// 300：模型能力基本不变，但「刚刚被拒绝过」这件事需要
// 在短时间内生效。5 分钟是「同一轮对话内记住」的粒度。
const ModelCapabilityTTLSeconds = 300

// VisionHints 是模型名里表示支持视觉的片段。
//
// **注意：这一组在当前实现里没有被任何函数读取**。
// 它是给外部启发式用的（例如在没有缓存时猜一次），
// 迁移时保留定义以维持契约，但本文件不使用。
var VisionHints = []string{
	"-vision",
	"vision-",
	"gpt-4o",
	"gpt-4.1",
	"gpt-5",
	"claude-3",
	"claude-4",
	"gemini",
	"glm-4v",
	"glm-5v",
	"qwen-vl",
	"qwen2-vl",
	"qwen3-vl",
	"llava",
	"internvl",
	"pixtral",
	"minicpm-v",
}

// capabilityEntry 是一条缓存。
type capabilityEntry struct {
	supported bool
	at        float64
}

// VisionCapabilityCache 是模型视觉能力的缓存。
type VisionCapabilityCache struct {
	mu      sync.Mutex
	entries map[string]capabilityEntry
	now     func() float64
}

// NewVisionCapabilityCache 返回一个空缓存。
func NewVisionCapabilityCache() *VisionCapabilityCache {
	return &VisionCapabilityCache{
		entries: map[string]capabilityEntry{},
		now:     func() float64 { return float64(time.Now().UnixNano()) / 1e9 },
	}
}

// SetClock 注入时钟（测试用）。
func (c *VisionCapabilityCache) SetClock(clock func() float64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if clock != nil {
		c.now = clock
	}
}

// Cached 查询缓存。
//
// 对应 cached_supports_vision。返回 (值, 是否命中)。
// **过期的条目返回未命中**，不主动删除——下次写入会覆盖。
func (c *VisionCapabilityCache) Cached(model string) (bool, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	entry, exists := c.entries[model]
	if !exists {
		return false, false
	}
	if c.now()-entry.at >= ModelCapabilityTTLSeconds {
		return false, false
	}
	return entry.supported, true
}

// Remember 记录一次能力判定。
//
// 对应 remember_supports_vision。**空模型名不记录**：
// 那不是一个有意义的键。
func (c *VisionCapabilityCache) Remember(model string, supported bool) {
	if model == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries[model] = capabilityEntry{supported: supported, at: c.now()}
}

// RecordRefusal 记录一次「模型拒绝了图像输入」。
//
// 对应 record_vision_refusal。**返回是否首次发现**（供调用方决定是否记日志）。
//
// 判定条件是「之前认为是 True」：`_cache` 里没有记录时
// 默认当 True（乐观假设），所以第一次拒绝也算「首次发现」。
// 之后同一模型的重复拒绝不再报告——避免刷日志。
func (c *VisionCapabilityCache) RecordRefusal(model string) bool {
	if model == "" {
		return false
	}

	previouslySupported := true
	if supported, hit := c.Cached(model); hit {
		previouslySupported = supported
	}

	c.Remember(model, false)
	return previouslySupported
}

// Clear 清空缓存。
func (c *VisionCapabilityCache) Clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries = map[string]capabilityEntry{}
}

// Size 返回缓存条数。
func (c *VisionCapabilityCache) Size() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries)
}

// SupportsVision 判断模型是否支持视觉。
//
// 对应 supports_vision。**默认是 True（乐观假设）**。
//
// 先假设支持、等真的被拒绝再记下来，比先假设不支持更合理：
// 大多数现代模型支持视觉，先禁掉会白白浪费能力。
// `RecordRefusal` 就是这条路径的纠正机制。
func (c *VisionCapabilityCache) SupportsVision(model string) bool {
	if model == "" {
		return false
	}
	if supported, hit := c.Cached(model); hit {
		return supported
	}
	c.Remember(model, true)
	return true
}

// ---------- 提示改写 ----------

// 提示改写的常量。对应 prompt_refine.py:11-12。
const (
	// PromptRefineMaxTokens 是改写输出的 token 上限。
	PromptRefineMaxTokens = 1200
	// PromptRefineMaxInputChars 是输入提示的字符上限。
	PromptRefineMaxInputChars = 4000
)

// PromptRefineSystemPrompt 是改写的系统提示。
//
// **五条规则的优先顺序值得注意**：
//
//  1. 保持意图与原语言，绝不翻译
//  2. 不添加用户没提到的需求/文件/技术
//  3. **不要回答或执行，只改写**
//  4. 具体标识符逐字保留
//  5. 优先「目标+约束+预期输出」而不是含糊散文
//
// 第 3 条是最容易被违反的：模型看到「帮我看看这个 bug」
// 会直接去分析 bug 而不是改写成更好的提问。
const PromptRefineSystemPrompt = "You rewrite a user's rough request into a clearer, more actionable prompt for a " +
	"coding agent.\n" +
	"Rules:\n" +
	"- Preserve the user's intent and their language EXACTLY. Never translate.\n" +
	"- Never add requirements, files, or technologies the user did not mention or clearly imply.\n" +
	"- Do NOT answer or execute the request; only rewrite it.\n" +
	"- Keep concrete identifiers (names, paths, versions, error messages) verbatim.\n" +
	"- Prefer explicit goal + constraints + expected output over vague prose.\n" +
	"Output only the rewritten prompt, with no preface or explanation."

// 提示改写的错误消息。
const (
	// PromptRefineEmptyInput 表示输入为空。
	PromptRefineEmptyInput = "empty prompt"
	// PromptRefineEmptyOutput 表示改写结果为空。
	PromptRefineEmptyOutput = "refine produced empty output"
	// PromptRefinePurpose 是这次调用的用途标签。
	PromptRefinePurpose = "prompt-refine"
)

// PromptRefineResult 是一次改写的结果。
type PromptRefineResult struct {
	Refined string
	OK      bool
	Error   string
}

// InputTokens 恒定返回 0。
//
// 源实现的 `input_tokens` 属性恒为 0：`call_bounded` 的用量
// 记录在别处，这个结果类型不承载它。保留以维持契约。
func (r PromptRefineResult) InputTokens() int {
	return 0
}

// Dict 转成对外字典。
func (r PromptRefineResult) Dict() map[string]any {
	out := map[string]any{
		"refined": r.Refined,
		"ok":      r.OK,
	}
	if r.Error != "" {
		out["error"] = r.Error
	}
	return out
}

// ClampRefinedOutput 截断改写结果。
//
// 对应 `refined[: max(MAX_INPUT_CHARS, len(text) * 4)]`。
//
// **上限随原文长度放宽**：原文 2000 字时允许输出 8000 字。
// 固定 4000 会把「本来就该详细」的长需求砍掉。
//
// 按字符截不是按字节截。
func ClampRefinedOutput(refined, original string) string {
	limit := PromptRefineMaxInputChars
	if scaled := len([]rune(original)) * 4; scaled > limit {
		limit = scaled
	}
	runes := []rune(refined)
	if len(runes) <= limit {
		return refined
	}
	return string(runes[:limit])
}

// BuildPromptRefineMessages 构造改写请求的消息。
//
// 对应 refine_prompt 里的 messages 构造。用户内容用
// `Clip` 截到 4000 字符——超长输入对改写没有额外价值。
func BuildPromptRefineMessages(raw string) []map[string]string {
	return []map[string]string{
		{"role": "system", "content": PromptRefineSystemPrompt},
		{"role": "user", "content": Clip(raw, PromptRefineMaxInputChars)},
	}
}

// FinalizePromptRefine 把模型输出收束成结果。
//
// 对应 refine_prompt 的后半段。**三道检查**：
//
//  1. 调用失败 → 透传错误
//  2. 输出为空（去掉空白后）→ 报错而不是返回空
//  3. 超长 → 按「原文长度 × 4」截断
//
// 第 2 条重要：返回一个空改写结果会让上游以为「改写成功但没变化」。
func FinalizePromptRefine(result BoundedResult, original string) PromptRefineResult {
	if !result.OK {
		return PromptRefineResult{OK: false, Error: result.Error}
	}

	refined := strings.TrimSpace(result.Text)
	if refined == "" {
		return PromptRefineResult{OK: false, Error: PromptRefineEmptyOutput}
	}

	return PromptRefineResult{
		Refined: ClampRefinedOutput(refined, original),
		OK:      true,
	}
}

// DescribePromptRefine 返回改写结果的一行描述。
func DescribePromptRefine(result PromptRefineResult) string {
	if !result.OK {
		return fmt.Sprintf("prompt refine failed: %s", result.Error)
	}
	return fmt.Sprintf("prompt refine: %d chars", len([]rune(result.Refined)))
}
