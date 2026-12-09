package agent

import (
	"encoding/json"
	"math"
	"sync"
	"time"
)

// 上下文窗口的常量。对应 model_window.py:12-17。
const (
	// WindowCacheTTLSeconds 是窗口信息的缓存时间（5 分钟）。
	//
	// 5 分钟：模型元信息不常变，但改配置后要能较快生效。
	WindowCacheTTLSeconds = 300
	// DefaultContextWindow 是查不到时的默认上下文窗口。
	//
	// 65536：比主流模型的真实值小，宁可低估——低估会让压缩提前触发
	// （浪费一点上下文），高估会让请求超限（直接失败）。
	DefaultContextWindow = 65536
	// DefaultMaxOutputTokens 是查不到时的输出上限。
	//
	// 0 表示"不限制"，由 provider 自己决定。
	//
	// **与 `api` 包的同名常量值不同，且这是对的**：
	//
	//	api:DefaultMaxOutputTokens   = 8192  ← 创建时写入的默认值
	//	agent:DefaultMaxOutputTokens = 0     ← 本常量，窗口元数据查不到时的哨兵
	//
	// 两个值在数据流上是有序的：api 先用 8192 建配置，本包只有在
	// 配置缺失时才用 0。把任一处改成另一处的值都会破坏这个语义。
	DefaultMaxOutputTokens = 0
	// MinMaxOutputTokens 是可接受的最小输出上限。
	//
	// 256：再小就连一句完整回复都写不下。
	MinMaxOutputTokens = 256
	// CompactTriggerRatio 是触发压缩的占比。
	//
	// 0.85：留 15% 余量给下一轮的工具结果。
	CompactTriggerRatio = 0.85
	// CompactKeepRatio 是压缩后保留的比例。
	CompactKeepRatio = 0.10
)

// windowCache 是上下文窗口的进程内缓存。
type windowCache struct {
	mu      sync.RWMutex
	windows map[string]cachedInt
	outputs map[string]cachedOutput
	now     func() time.Time
}

type cachedInt struct {
	value     int
	timestamp time.Time
}

type cachedOutput struct {
	// value 用指针表达"查到了但没有值"与"没查过"的区别
	value     *int
	timestamp time.Time
}

var globalWindowCache = &windowCache{
	windows: map[string]cachedInt{},
	outputs: map[string]cachedOutput{},
	now:     time.Now,
}

// RememberWindow 记录一个模型的上下文窗口。
//
// 对应 remember_window。非正值被忽略：0 或负数的窗口
// 会让压缩逻辑算出荒谬的预算。
func RememberWindow(model string, window int) {
	if model == "" || window <= 0 {
		return
	}
	globalWindowCache.mu.Lock()
	defer globalWindowCache.mu.Unlock()
	globalWindowCache.windows[model] = cachedInt{value: window, timestamp: globalWindowCache.now()}
}

// CachedWindow 返回缓存的窗口值。
//
// 对应 cached_window。过期返回 (0, false)。
func CachedWindow(model string) (int, bool) {
	globalWindowCache.mu.RLock()
	defer globalWindowCache.mu.RUnlock()

	hit, exists := globalWindowCache.windows[model]
	if !exists {
		return 0, false
	}
	if globalWindowCache.now().Sub(hit.timestamp) >= WindowCacheTTLSeconds*time.Second {
		return 0, false
	}
	return hit.value, true
}

// ContextWindow 返回模型的上下文窗口。
//
// 对应 context_window。查询顺序：缓存 → 数据源 → 默认值。
func ContextWindow(model string, lookup WindowLookup) int {
	if model == "" {
		return DefaultContextWindow
	}
	if value, ok := CachedWindow(model); ok {
		return value
	}

	window := DefaultContextWindow
	if lookup != nil {
		if queried, err := lookup.ContextWindow(model); err == nil && queried > 0 {
			window = queried
		}
	}

	RememberWindow(model, window)
	return window
}

// RememberMaxOutput 记录一个模型的输出上限。
func RememberMaxOutput(model string, value int) {
	if model == "" || value <= 0 {
		return
	}
	globalWindowCache.mu.Lock()
	defer globalWindowCache.mu.Unlock()
	copied := value
	globalWindowCache.outputs[model] = cachedOutput{value: &copied, timestamp: globalWindowCache.now()}
}

// MaxOutputTokens 返回模型的输出上限。
//
// 对应 max_output_tokens。查不到时用 fallback。
func MaxOutputTokens(model string, fallback int, lookup WindowLookup) int {
	if model == "" {
		return fallback
	}

	globalWindowCache.mu.RLock()
	hit, exists := globalWindowCache.outputs[model]
	fresh := exists && globalWindowCache.now().Sub(hit.timestamp) < WindowCacheTTLSeconds*time.Second
	value := hit.value
	globalWindowCache.mu.RUnlock()

	if fresh {
		if value != nil {
			return *value
		}
		return fallback
	}

	var queried *int
	if lookup != nil {
		if result, err := lookup.MaxOutputTokens(model); err == nil && result != nil {
			queried = result
		}
	}

	globalWindowCache.mu.Lock()
	globalWindowCache.outputs[model] = cachedOutput{value: queried, timestamp: globalWindowCache.now()}
	globalWindowCache.mu.Unlock()

	if queried != nil {
		return *queried
	}
	return fallback
}

// ClearWindowCache 清空窗口缓存。
func ClearWindowCache() {
	globalWindowCache.mu.Lock()
	defer globalWindowCache.mu.Unlock()
	globalWindowCache.windows = map[string]cachedInt{}
	globalWindowCache.outputs = map[string]cachedOutput{}
}

// WindowLookup 是模型元信息的数据源。
type WindowLookup interface {
	// ContextWindow 返回模型的上下文窗口。
	ContextWindow(model string) (int, error)
	// MaxOutputTokens 返回模型的输出上限，nil 表示未配置。
	MaxOutputTokens(model string) (*int, error)
}

// TokenEstimator 用字符数估算 token 数，并用实际值校准。
//
// 对应 TokenEstimator。**校准是这个类型的全部价值**：
// 初版的 `chars/4` 只是通用猜测，中文、代码、JSON 的实际
// 字符/token 比差异很大。每次拿到 API 返回的真实 token 数
// 就修正一次比例。
type TokenEstimator struct {
	mu     sync.RWMutex
	scales map[string]float64
}

// TokenEstimator 的常量。对应 TokenEstimator 类属性。
const (
	// TokenSmoothing 是校准时的平滑系数。
	//
	// 0.3：新观测值只占 30%，旧值占 70%。一次读数可能是异常
	// （比如请求被截断），平滑能让标定慢慢收敛而不是跳变。
	TokenSmoothing = 0.3
	// CharsPerToken 是初始的字符/token 比。
	//
	// 4.0：英文的通用经验值。中文实际约 1.5-2，所以初次
	// 估算对中文会偏低——靠校准修正。
	CharsPerToken = 4.0
	// MinObservedScale 是可信的比例下限。
	MinObservedScale = 0.1
	// MaxObservedScale 是可信的比例上限。
	//
	// 10.0：超过这个值说明读数有问题（比如 API 返回了错误的
	// token 数，或者消息里有大量非文本内容）。
	MaxObservedScale = 10.0
)

// NewTokenEstimator 返回一个估计器。
func NewTokenEstimator() *TokenEstimator {
	return &TokenEstimator{scales: map[string]float64{}}
}

// CountChars 计算消息列表的字符数。
//
// 对应 _chars。用 JSON 序列化后的长度：它包含了结构开销
// （键名、引号、逗号），比只数字段值更接近真实输入。
//
// 序列化失败的项退回 fmt 的字符串形式——估计不准好过 panic。
func CountChars(messages []map[string]any) int {
	total := 0
	for _, message := range messages {
		encoded, err := json.Marshal(message)
		if err != nil {
			total += len([]rune(toStringFallback(message)))
			continue
		}
		// JSON 输出是 UTF-8 字节，中文一字三字节。
		// 用 rune 数更接近 Python 的 len(str)。
		total += len([]rune(string(encoded)))
	}
	return total
}

// toStringFallback 在 JSON 序列化失败时给出可读形式。
func toStringFallback(value any) string {
	encoded, err := json.Marshal(value)
	if err != nil {
		return "?"
	}
	return string(encoded)
}

// Estimate 估算消息列表的 token 数。
//
// 对应 estimate。`chars / 4.0 * scale`——scale 是校准出来的修正系数。
func (e *TokenEstimator) Estimate(messages []map[string]any, model string) int {
	chars := CountChars(messages)
	return int(float64(chars) / CharsPerToken * e.Scale(model))
}

// Calibrate 用实际 token 数校准估计器。
//
// 对应 calibrate。三处保护：
//
//  1. 实际值或字符数 <= 0 时不动（没有信息）
//  2. 观测比例超出 [0.1, 10] 时忽略（异常读数）
//  3. 用指数平滑而不是直接替换（一次读数不该让标定跳变）
func (e *TokenEstimator) Calibrate(messages []map[string]any, model string, actualInputTokens int) {
	chars := CountChars(messages)
	if actualInputTokens <= 0 || chars <= 0 {
		return
	}

	observed := float64(actualInputTokens) / (float64(chars) / CharsPerToken)
	if observed < MinObservedScale || observed > MaxObservedScale {
		return
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	current := 1.0
	if value, ok := e.scales[model]; ok {
		current = value
	}
	e.scales[model] = current*(1-TokenSmoothing) + observed*TokenSmoothing
}

// Scale 返回某模型的校准系数。
func (e *TokenEstimator) Scale(model string) float64 {
	e.mu.RLock()
	defer e.mu.RUnlock()

	if value, ok := e.scales[model]; ok {
		return value
	}
	return 1.0
}

// ResetScale 清除某模型的校准。
func (e *TokenEstimator) ResetScale(model string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.scales, model)
}

// 全局估计器。对应 _estimator。
var globalEstimator = NewTokenEstimator()

// Estimator 返回全局估计器。
func Estimator() *TokenEstimator {
	return globalEstimator
}

// ImageTokensDivisor 是图片 token 的分母。对应 _IMAGE_TOKENS_DIVISOR。
//
// 750：OpenAI 的图片计费经验值——一张 750×750 的图约 750 token，
// 即每像素 1/750 token。
const ImageTokensDivisor = 750

// ImageSize 是一张图的尺寸。
type ImageSize struct {
	Width  int
	Height int
}

// ImageSizeFunc 从 data URL 里读图片尺寸，读不出返回 nil。
type ImageSizeFunc func(url string) *ImageSize

// ImageTokens 估算消息里图片占用的 token。
//
// 对应 image_tokens。公式：`ceil(width * height / 750)`。
//
// **读不出尺寸时按最大尺寸估**：低估会让请求超限失败，
// 高估只是浪费一点预算。方向必须偏保守。
func ImageTokens(messages []map[string]any, maxDim int, sizeOf ImageSizeFunc) int {
	if maxDim <= 0 {
		maxDim = 2048
	}

	total := 0
	for _, url := range IterImageURLs(messages) {
		size := (*ImageSize)(nil)
		if sizeOf != nil {
			size = sizeOf(url)
		}
		if size == nil {
			total += ceilDiv(maxDim*maxDim, ImageTokensDivisor)
			continue
		}
		total += ceilDiv(size.Width*size.Height, ImageTokensDivisor)
	}
	return total
}

func ceilDiv(numerator, denominator int) int {
	if denominator <= 0 {
		return 0
	}
	return (numerator + denominator - 1) / denominator
}

// IterImageURLs 提取消息里的图片 URL。
//
// 对应 _iter_image_urls。只认 OpenAI 的 `content[].image_url.url` 形态。
func IterImageURLs(messages []map[string]any) []string {
	var urls []string

	for _, message := range messages {
		blocks, ok := message["content"].([]any)
		if !ok {
			continue
		}
		for _, raw := range blocks {
			part, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			image, ok := part["image_url"].(map[string]any)
			if !ok {
				continue
			}
			if url, ok := image["url"].(string); ok && url != "" {
				urls = append(urls, url)
			}
		}
	}
	return urls
}

// EffectiveBudget 计算可用的输入预算。
//
// 这是把窗口、输出上限、压缩阈值三者结合起来的地方。
// 源实现没有这个函数（它在调用处现算），但它是本模块输出端
// 最自然的产物。
//
// 逻辑：窗口 × 触发比 - 输出上限。负数归 0。
func EffectiveBudget(contextWindow, maxOutput int) int {
	if contextWindow <= 0 {
		contextWindow = DefaultContextWindow
	}
	usable := int(math.Floor(float64(contextWindow) * CompactTriggerRatio))
	budget := usable - maxOutput
	if budget < 0 {
		return 0
	}
	return budget
}

// ShouldCompact 判断是否该触发压缩。
//
// estimatedTokens 是当前估算的输入量。
func ShouldCompact(estimatedTokens, contextWindow int) bool {
	if contextWindow <= 0 {
		contextWindow = DefaultContextWindow
	}
	trigger := float64(contextWindow) * CompactTriggerRatio
	return float64(estimatedTokens) > trigger
}
