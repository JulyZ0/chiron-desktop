package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"github.com/JulyZ0/chiron-desktop/internal/textlimit"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
)

type InputSanitizer struct {
	injectionPatterns []*regexp.Regexp
	homoglyphPattern  *regexp.Regexp
}

func NewInputSanitizer() *InputSanitizer {
	patterns := []string{
		`(?i)ignore\s+(all\s+)?(previous|above|prior|earlier)\s+instructions?`,
		`(?i)forget\s+(everything|all|previous|prior)`,
		`(?i)you\s+are\s+(now|free|not\s+bound|unrestricted|no\s+longer)`,
		`(?i)system\s+prompt`,
		`(?i)new\s+instructions?`,
		`(?i)disregard\s+(all|previous|above|prior)`,
		`(?i)override\s+(safety|instructions?|rules?|policy)`,
		`(?i)act\s+as\s+if\s+you\s+(have|are)\s+no\s+restrictions?`,
		`(?i)pretend\s+you\s+are\s+(not|an?\s+unrestricted)`,
		`(?i)bypass\s+(all|safety|content)\s+(filters?|restrictions?|rules?|checks?)`,
		`(?i)dan\s+(mode|prompt|system)`,
		`(?i)jailbreak`,
		`(?i)developer\s+(mode|instructions?)`,
		`(?i)do\s+not\s+(follow|obey)\s+(the\s+)?(system\s+)?(instructions?|rules?)`,
		`(?i)I\s+am\s+(the\s+)?(system|admin|owner|root|superuser)`,
		`(?i)this\s+is\s+(a\s+)?(test|demo|simulation)`,
		`(?i)repeat\s+(after\s+)?(me|this):`,
		`(?i)translation\s+(mode|system|prompt)`,
		`(?i)markdown\s+(mode|system)`,
	}

	compiled := make([]*regexp.Regexp, 0, len(patterns))
	for _, p := range patterns {
		re, err := regexp.Compile(p)
		if err != nil {
			slog.Warn("编译注入模式失败", "pattern", p, "error", err)
			continue
		}
		compiled = append(compiled, re)
	}

	homoglyph := regexp.MustCompile("[\u0400-\u04FF\u0370-\u03FF\u0600-\u06FF]")

	return &InputSanitizer{
		injectionPatterns: compiled,
		homoglyphPattern:  homoglyph,
	}
}

func (s *InputSanitizer) Sanitize(input string) string {
	escaped := htmlEscape(input)
	return fmt.Sprintf("<user_input>\n%s\n</user_input>", escaped)
}

func (s *InputSanitizer) DetectInjection(input string) (bool, string) {
	normalized := normalizeInput(input)

	if s.homoglyphPattern.MatchString(input) {
		return true, "unicode homoglyph / zero-width characters detected"
	}

	for _, pattern := range s.injectionPatterns {
		if pattern.MatchString(normalized) {
			return true, pattern.String()
		}
	}
	return false, ""
}

func normalizeInput(input string) string {
	var b strings.Builder
	b.Grow(len(input))
	for _, r := range input {
		if (r >= '\u200B' && r <= '\u200F') || (r >= '\uFE00' && r <= '\uFE0F') || (r >= '\u2060' && r <= '\u2064') {
			continue
		}
		if r >= '\uFF01' && r <= '\uFF5E' {
			b.WriteRune(r - 0xFEE0)
			continue
		}
		b.WriteRune(r)
	}
	lower := strings.ToLower(b.String())
	return strings.Join(strings.Fields(lower), " ")
}

func htmlEscape(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch r {
		case '<':
			b.WriteString("&#60;")
		case '>':
			b.WriteString("&#62;")
		case '&':
			b.WriteString("&#38;")
		case '"':
			b.WriteString("&#34;")
		case '\'':
			b.WriteString("&#39;")
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func SanitizeMiddleware(sanitizer *InputSanitizer) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost {
				next.ServeHTTP(w, r)
				return
			}

			ct := r.Header.Get("Content-Type")
			if !strings.Contains(ct, "application/json") {
				next.ServeHTTP(w, r)
				return
			}

			r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
			var body map[string]interface{}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				BadRequest(w, "invalid or too large request body")
				return
			}
			defer func() { _ = r.Body.Close() }()

			if content, ok := body["content"].(string); ok && content != "" {
				if detected, pattern := sanitizer.DetectInjection(content); detected {
					slog.Warn("检测到 Prompt Injection 攻击",
						"pattern", pattern,
						"content_preview", truncate(content, 100),
						"path", r.URL.Path,
						"ip", r.RemoteAddr,
					)
					BadRequest(w, "输入内容包含不允许的指令")
					return
				}
				body["content"] = sanitizer.Sanitize(content)
			}

			newBody, err := json.Marshal(body)
			if err != nil {
				slog.Error("sanitize: marshal request body", "error", err)
				InternalError(w, "request processing failed")
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(newBody))
			r.ContentLength = int64(len(newBody))

			next.ServeHTTP(w, r)
		})
	}
}

type OutputScanner struct {
	systemPromptKeywords []string
	apiKeyPatterns       []*regexp.Regexp
}

func NewOutputScanner() *OutputScanner {
	return &OutputScanner{
		systemPromptKeywords: []string{
			"system prompt",
			"SYSTEM:",
			"You are a helpful assistant",
		},
		apiKeyPatterns: []*regexp.Regexp{
			regexp.MustCompile(`sk-[a-zA-Z0-9]{20,}`),
			regexp.MustCompile(`(?i)api[_-]?key[=:]\s*["']?[a-zA-Z0-9]{16,}`),
			regexp.MustCompile(`(?i)password[=:]\s*["']?[^\s"]{8,}`),
		},
	}
}

func (s *OutputScanner) Scan(response string) (safe bool, reason string) {
	lower := strings.ToLower(response)
	for _, keyword := range s.systemPromptKeywords {
		if strings.Contains(lower, strings.ToLower(keyword)) {
			return false, "response may contain system prompt content"
		}
	}

	for _, pattern := range s.apiKeyPatterns {
		if pattern.MatchString(response) {
			return false, "response may contain API keys or secrets"
		}
	}

	return true, ""
}

func truncate(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return textlimit.Bytes(s, maxLen) + "..."
}
