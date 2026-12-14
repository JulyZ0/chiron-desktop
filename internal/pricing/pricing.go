// Package pricing 是 python-engine/app/pricing/sync.py 的 Go 对等实现。
//
// 它做的事很窄：从三家公开价格源（portkey / llmrates / pricetoken）解析出
// 「每 1k token 的美元价」，再交叉验证取可信值。全是纯计算，不碰网络与数据库——
// 抓取由调用方负责，这里只负责把 payload 变成 ModelPrice。
package pricing

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

// Unit 是价格单位。对应 sync.py:17。
const Unit = "USD/1k"

// DefaultTolerance 是交叉验证时两项价格的允许偏差。对应 sync.py:19。
const DefaultTolerance = 0.05

// DefaultIntervalSeconds 是价格同步的默认间隔（30 分钟）。对应 sync.py:21。
const DefaultIntervalSeconds = 1800

// ErrorMaxChars 是错误信息脱敏后的长度上限。对应 sync.py:42。
const ErrorMaxChars = 200

// ModelPrice 是一条模型价格。对应 sync.py:34。
type ModelPrice struct {
	Model       string  `json:"model"`
	Provider    string  `json:"provider"`
	InputPer1K  float64 `json:"input_per_1k"`
	OutputPer1K float64 `json:"output_per_1k"`
}

var (
	// authPattern 专门处理 `Authorization: Bearer <token>` 这种两段式。
	//
	// **偏离源实现**（sync.py:44 的 _SECRET_RE 用 `\S+` 只吃一个词）：
	// 源实现会把 `Authorization: Bearer abcd1234` 打码成 `Authorization=*** abcd1234`，
	// token 原样留在日志里。这是真实缺陷，不是等价性问题——Authorization 的值
	// 几乎总是 `Bearer <token>` 两段，只打第一段等于没打。
	authPattern = regexp.MustCompile(`(?i)\b(authorization)\b\s*[=:]\s*\S+(?:\s+\S+)?`)
	// secretPattern 匹配其余「key=value」式凭据。
	secretPattern = regexp.MustCompile(`(?i)\b(api[_-]?key|token|secret|password)\b\s*[=:]\s*\S+`)
	// urlPattern 匹配 URL。
	urlPattern = regexp.MustCompile(`https?://[^\s'"<>]+`)
)

// SanitizeReason 把错误信息脱敏后截断，可直接展示给用户。
//
// 对应 sync.py:48。三件事：
//   - URL 只保留 scheme + host + port（路径与查询串里常有签名与 token）
//   - 凭据类键值对打成 `key=***`
//   - 空白折叠、超长截断
func SanitizeReason(raw string, limit int) string {
	if limit <= 0 {
		limit = ErrorMaxChars
	}

	text := urlPattern.ReplaceAllStringFunc(raw, func(match string) string {
		parsed, err := url.Parse(match)
		if err != nil || parsed.Hostname() == "" {
			return "<url>"
		}
		host := parsed.Hostname()
		if parsed.Port() != "" {
			return fmt.Sprintf("%s://%s:%s", parsed.Scheme, host, parsed.Port())
		}
		return fmt.Sprintf("%s://%s", parsed.Scheme, host)
	})

	// 先处理 Authorization（可能带 Bearer 前缀），再处理其余凭据。
	text = authPattern.ReplaceAllStringFunc(text, func(match string) string {
		sub := authPattern.FindStringSubmatch(match)
		if len(sub) < 2 {
			return "***"
		}
		return sub[1] + "=***"
	})
	text = secretPattern.ReplaceAllStringFunc(text, func(match string) string {
		// 只保留键名，值一律打码。
		sub := secretPattern.FindStringSubmatch(match)
		if len(sub) < 2 {
			return "***"
		}
		return sub[1] + "=***"
	})

	text = strings.Join(strings.Fields(text), " ")
	if len([]rune(text)) > limit {
		runes := []rune(text)
		text = string(runes[:limit-1]) + "…"
	}
	return text
}

// NormalizeModel 把模型名归一化成可比对的键。
//
// 对应 sync.py:114。规则：
//   - 小写、去首尾空白
//   - `_` `空格` `.` `/` 统一成 `-`
//   - 去掉**末尾**的数字段（版本号），保留中间的数字
//
// 最后一条是关键：`gpt-4-0613` 与 `gpt-4` 要能配上，但 `gpt-4-turbo` 与
// `gpt-4o` 不能因为去掉数字就混成同一个。
func NormalizeModel(name string) string {
	trimmed := strings.TrimSpace(name)
	// 非 ASCII（含 Unicode 空白）走原实现：ToLower 是 Unicode 语义，
	// 这里的快路径只按字节折叠 ASCII，不能擅自替它做决定。
	if !isPureASCII(trimmed) {
		return normalizeModelUnicode(trimmed)
	}

	// 单趟：小写 + 分隔符归一 + 折叠连续分隔符。
	// 原来 4 次 ReplaceAll + Split + Join + 中间切片，5 次分配。
	var builder strings.Builder
	builder.Grow(len(trimmed))
	lastWasSeparator := true // 开头视作分隔符，前导分隔符自然被吞掉
	for index := 0; index < len(trimmed); index++ {
		ch := trimmed[index]
		if ch >= 'A' && ch <= 'Z' {
			ch += 'a' - 'A'
		}
		switch ch {
		case '_', ' ', '.', '/', '-':
			if lastWasSeparator {
				continue
			}
			lastWasSeparator = true
			builder.WriteByte('-')
			continue
		}
		lastWasSeparator = false
		builder.WriteByte(ch)
	}
	out := strings.TrimSuffix(builder.String(), "-")

	// 去掉**末尾**的数字段（版本号），中间的保留。
	for {
		separator := strings.LastIndexByte(out, '-')
		if separator < 0 {
			// 整串就是一个数字段：「0613」归一成空。
			if isAllDigits(out) {
				return ""
			}
			return out
		}
		if !isAllDigits(out[separator+1:]) {
			return out
		}
		out = out[:separator]
	}
}

// normalizeModelUnicode 是含非 ASCII 字符时的实现，语义与旧版逐条一致。
func normalizeModelUnicode(trimmed string) string {
	lowered := strings.ToLower(trimmed)
	for _, sep := range []string{"_", " ", ".", "/"} {
		lowered = strings.ReplaceAll(lowered, sep, "-")
	}

	parts := make([]string, 0, 8)
	for _, part := range strings.Split(lowered, "-") {
		if part != "" {
			parts = append(parts, part)
		}
	}
	for len(parts) > 0 && isAllDigits(parts[len(parts)-1]) {
		parts = parts[:len(parts)-1]
	}
	return strings.Join(parts, "-")
}

// isPureASCII 判断是否纯 ASCII。
func isPureASCII(text string) bool {
	for index := 0; index < len(text); index++ {
		if text[index] >= 0x80 {
			return false
		}
	}
	return true
}

func isAllDigits(text string) bool {
	if text == "" {
		return false
	}
	for _, r := range text {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// toFloat 把任意值转成正浮点数，非正数与非数字都算 0。
//
// 对应 sync.py:124。价格源经常给 "0"、null、"" 甚至字符串数字，
// 统一成「非正即无」比让调用方逐个判类型更稳。
func toFloat(raw any) float64 {
	var value float64
	switch typed := raw.(type) {
	case float64:
		value = typed
	case float32:
		value = float64(typed)
	case int:
		value = float64(typed)
	case int64:
		value = float64(typed)
	case json_Number:
		parsed, err := typed.Float64()
		if err != nil {
			return 0
		}
		value = parsed
	case string:
		var parsed float64
		if _, err := fmt.Sscanf(strings.TrimSpace(typed), "%f", &parsed); err != nil {
			return 0
		}
		value = parsed
	default:
		return 0
	}
	if value > 0 {
		return value
	}
	return 0
}

// json_Number 让 toFloat 能接受 json.Decoder 的 Number 类型而不引入依赖。
type json_Number interface {
	Float64() (float64, error)
}

// asMap 把值当对象读，不是对象就返回 nil。
func asMap(raw any) map[string]any {
	if m, ok := raw.(map[string]any); ok {
		return m
	}
	return nil
}

// asSlice 把值当数组读。
func asSlice(raw any) []any {
	if s, ok := raw.([]any); ok {
		return s
	}
	return nil
}
