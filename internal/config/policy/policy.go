// Package policy 从数据文件加载浏览器策略（当前是验证码厂商的 CSP 白名单）。
//
// 为什么搬出 Go：这些是**外部来源清单**，随厂商域名变化而变
// （Cloudflare/Google/hCaptcha/腾讯都会调整 CDN 主机），
// 硬编码意味着每次变化都要发版。放进数据文件后只需改配置。
//
// 本包只依赖标准库与仓库内 TOML 子集解析器。
package policy

import (
	_ "embed"
	"fmt"
	"net/url"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/config/toml"
)

//go:embed captcha.toml
var captchaData []byte

// CaptchaSpec 是一个验证码厂商需要放行的来源，以及服务端校验端点。
type CaptchaSpec struct {
	Script  []string
	Frame   []string
	Connect []string
	// VerifyURL 是服务端校验票据的端点（可为空：有些厂商只用前端令牌）。
	VerifyURL string
}

// LoadCaptcha 解析内嵌的验证码白名单。
func LoadCaptcha() (map[string]CaptchaSpec, error) { return ParseCaptcha(captchaData) }

// ParseCaptcha 解析给定内容（便于测试与外部覆盖）。
func ParseCaptcha(data []byte) (map[string]CaptchaSpec, error) {
	root, err := toml.Parse(data)
	if err != nil {
		return nil, fmt.Errorf("policy: 解析 captcha 白名单失败：%w", err)
	}
	table, ok := root["providers"].(map[string]any)
	if !ok || len(table) == 0 {
		return nil, fmt.Errorf("policy: captcha 白名单里没有 [providers.<id>] 段")
	}

	specs := make(map[string]CaptchaSpec, len(table))
	for id, raw := range table {
		fields, ok := raw.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("policy: %s 不是表", id)
		}
		spec, err := buildSpec(id, fields)
		if err != nil {
			return nil, err
		}
		specs[id] = spec
	}
	return specs, nil
}

func buildSpec(id string, raw map[string]any) (CaptchaSpec, error) {
	spec := CaptchaSpec{
		Script:    stringSlice(raw, "script"),
		Frame:     stringSlice(raw, "frame"),
		Connect:   stringSlice(raw, "connect"),
		VerifyURL: stringField(raw, "verify_url"),
	}
	// 每条来源都必须是绝对地址：写错一个字符会让页面在浏览器里静默被拦，
	// 排查成本极高（表现为"验证码一直不出来"）。
	for _, group := range [][]string{spec.Script, spec.Frame, spec.Connect} {
		for _, value := range group {
			if !isAbsoluteURL(value) {
				return CaptchaSpec{}, fmt.Errorf("policy: %s 的来源不是绝对地址：%s", id, value)
			}
		}
	}
	if spec.VerifyURL != "" && !isAbsoluteURL(spec.VerifyURL) {
		return CaptchaSpec{}, fmt.Errorf("policy: %s 的 verify_url 不是绝对地址：%s", id, spec.VerifyURL)
	}
	if len(spec.Script)+len(spec.Frame)+len(spec.Connect) == 0 {
		return CaptchaSpec{}, fmt.Errorf("policy: %s 没有任何来源", id)
	}
	return spec, nil
}

func stringField(raw map[string]any, key string) string {
	value, _ := raw[key].(string)
	return strings.TrimSpace(value)
}

// isAbsoluteURL 判断是否为带 scheme 与 host 的绝对地址。
func isAbsoluteURL(value string) bool {
	parsed, err := url.Parse(value)
	return err == nil && parsed.Scheme != "" && parsed.Host != ""
}

// stringSlice 取出字符串数组字段。
func stringSlice(raw map[string]any, key string) []string {
	items, ok := raw[key].([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		if text, ok := item.(string); ok {
			out = append(out, text)
		}
	}
	return out
}
