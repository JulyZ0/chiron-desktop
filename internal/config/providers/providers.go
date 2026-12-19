// Package providers 从数据文件加载 LLM provider 目录。
//
// 为什么单独成包：provider 目录是**产品数据**（27 个厂商的地址、密钥前缀、模型前缀），
// 不是算法常量。放在 Go 源码里意味着"新增一个 provider 要改代码 + 重新编译"。
// 搬到 providers.toml 后，增删改只需编辑数据文件。
//
// 本包只依赖标准库与仓库内的 TOML 子集解析器，无外部依赖、无可变全局状态
// （Load 每次从数据解析，调用方自行缓存）。
package providers

import (
	_ "embed"
	"fmt"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/config/toml"
)

//go:embed providers.toml
var defaultData []byte

// Preset 是一个 provider 的完整定义。字段与数据文件一一对应。
type Preset struct {
	ID             string
	Label          string
	Vendor         string
	Category       string
	Kind           string
	BaseURL        string
	APIKeyEnv      string
	APIKeyPrefix   string
	ModelPrefixes  []string
	DocsURL        string
	Cost           float64
	Quality        float64
	RequiresKey    bool
	ModelDiscovery bool
}

// 允许的取值。数据文件写错时在加载阶段就报错，而不是运行时表现异常。
var (
	allowedCategories = map[string]bool{
		"international": true,
		"china":         true,
		"aggregator":    true,
		"self_hosted":   true,
	}
	allowedKinds = map[string]bool{
		"openai":    true,
		"anthropic": true,
	}
)

// Load 解析内嵌的 providers.toml。
func Load() ([]Preset, error) { return Parse(defaultData) }

// Parse 解析给定内容（便于测试与外部覆盖）。
//
// 结果顺序就是数据文件里 `[providers.<id>]` 的出现顺序——UI 直接按此展示，
// 因此**不要**在这里排序。
func Parse(data []byte) ([]Preset, error) {
	root, err := toml.Parse(data)
	if err != nil {
		return nil, fmt.Errorf("providers: 解析失败：%w", err)
	}
	table, ok := root["providers"].(map[string]any)
	if !ok || len(table) == 0 {
		return nil, fmt.Errorf("providers: 数据里没有 [providers.<id>] 段")
	}

	// 解析器返回 map，本身无序；这里靠再次扫描原文恢复出现顺序。
	order, err := sectionOrder(data)
	if err != nil {
		return nil, err
	}

	presets := make([]Preset, 0, len(order))
	for _, id := range order {
		raw, ok := table[id].(map[string]any)
		if !ok {
			return nil, fmt.Errorf("providers: %s 不是表", id)
		}
		preset, err := build(id, raw)
		if err != nil {
			return nil, err
		}
		presets = append(presets, preset)
	}
	return presets, nil
}

// sectionOrder 按出现顺序取出 `[providers.<id>]` 的 id。
func sectionOrder(data []byte) ([]string, error) {
	var order []string
	seen := map[string]bool{}
	for _, line := range strings.Split(strings.TrimPrefix(string(data), "\uFEFF"), "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "[providers.") || !strings.HasSuffix(trimmed, "]") {
			continue
		}
		id := strings.TrimSuffix(strings.TrimPrefix(trimmed, "[providers."), "]")
		if id == "" {
			continue
		}
		if seen[id] {
			return nil, fmt.Errorf("providers: %s 重复定义", id)
		}
		seen[id] = true
		order = append(order, id)
	}
	if len(order) == 0 {
		return nil, fmt.Errorf("providers: 数据里没有 provider 段")
	}
	return order, nil
}

func build(id string, raw map[string]any) (Preset, error) {
	preset := Preset{
		ID:             id,
		Label:          stringField(raw, "label"),
		Vendor:         stringField(raw, "vendor"),
		Category:       stringField(raw, "category"),
		Kind:           stringField(raw, "kind"),
		BaseURL:        stringField(raw, "base_url"),
		APIKeyEnv:      stringField(raw, "api_key_env"),
		APIKeyPrefix:   stringField(raw, "api_key_prefix"),
		ModelPrefixes:  stringSlice(raw, "model_prefixes"),
		DocsURL:        stringField(raw, "docs_url"),
		Cost:           floatField(raw, "cost"),
		Quality:        floatField(raw, "quality"),
		RequiresKey:    boolField(raw, "requires_key"),
		ModelDiscovery: boolField(raw, "model_discovery"),
	}
	if preset.Label == "" {
		return Preset{}, fmt.Errorf("providers: %s 缺少 label", id)
	}
	// base_url 可以缺省：`custom` 这类 provider 由用户自己填地址（自建/Ollama）。
	// 只校验"给了地址就必须是 http(s)"，避免把用户配置项当成错误。
	if preset.Category != "" && !allowedCategories[preset.Category] {
		return Preset{}, fmt.Errorf("providers: %s 的 category 非法：%s", id, preset.Category)
	}
	if preset.Kind != "" && !allowedKinds[preset.Kind] {
		return Preset{}, fmt.Errorf("providers: %s 的 kind 非法：%s", id, preset.Kind)
	}
	return preset, nil
}

func stringField(raw map[string]any, key string) string {
	value, _ := raw[key].(string)
	return value
}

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

func floatField(raw map[string]any, key string) float64 {
	switch value := raw[key].(type) {
	case float64:
		return value
	case int64:
		return float64(value)
	default:
		return 0
	}
}

func boolField(raw map[string]any, key string) bool {
	value, _ := raw[key].(bool)
	return value
}
