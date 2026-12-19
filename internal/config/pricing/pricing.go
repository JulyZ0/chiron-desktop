// Package pricing 从数据文件加载模型价格源清单。
//
// 为什么搬出 Go：价格源是**外部数据源**，会增删或换地址（镜像、代理）。
// 硬编码意味着每次调整都要发版。
//
// 顺序语义：交叉验证时靠前的源优先采信，因此加载结果**必须保持文件里的出现顺序**，
// 不能用 map 直接遍历。
//
// 本包只依赖标准库与仓库内 TOML 子集解析器。
package pricing

import (
	_ "embed"
	"fmt"
	"net/url"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/config/toml"
)

//go:embed pricing.toml
var defaultData []byte

// 允许的解析器。
var allowedParsers = map[string]bool{
	"portkey":    true,
	"llmrates":   true,
	"pricetoken": true,
}

// Source 是一个价格源。
type Source struct {
	Parser   string
	URL      string
	Provider string
}

// Load 解析内嵌的价格源清单。
func Load() ([]Source, error) { return Parse(defaultData) }

// Parse 解析给定内容（便于测试与外部覆盖）。
func Parse(data []byte) ([]Source, error) {
	root, err := toml.Parse(data)
	if err != nil {
		return nil, fmt.Errorf("pricing: 解析失败：%w", err)
	}
	table, ok := root["sources"].(map[string]any)
	if !ok || len(table) == 0 {
		return nil, fmt.Errorf("pricing: 数据里没有 [sources.<id>] 段")
	}
	order, err := sectionOrder(data)
	if err != nil {
		return nil, err
	}

	sources := make([]Source, 0, len(order))
	for _, id := range order {
		raw, ok := table[id].(map[string]any)
		if !ok {
			return nil, fmt.Errorf("pricing: %s 不是表", id)
		}
		source, buildErr := build(id, raw)
		if buildErr != nil {
			return nil, buildErr
		}
		sources = append(sources, source)
	}
	return sources, nil
}

// sectionOrder 按出现顺序取出 `[sources.<id>]` 的 id。
func sectionOrder(data []byte) ([]string, error) {
	var order []string
	seen := map[string]bool{}
	for _, line := range strings.Split(strings.TrimPrefix(string(data), "\uFEFF"), "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "[sources.") || !strings.HasSuffix(trimmed, "]") {
			continue
		}
		id := strings.TrimSuffix(strings.TrimPrefix(trimmed, "[sources."), "]")
		if id == "" {
			continue
		}
		if seen[id] {
			return nil, fmt.Errorf("pricing: %s 重复定义", id)
		}
		seen[id] = true
		order = append(order, id)
	}
	if len(order) == 0 {
		return nil, fmt.Errorf("pricing: 数据里没有价格源")
	}
	return order, nil
}

func build(id string, raw map[string]any) (Source, error) {
	source := Source{
		Parser:   stringField(raw, "parser"),
		URL:      stringField(raw, "url"),
		Provider: stringField(raw, "provider"),
	}
	if !allowedParsers[source.Parser] {
		return Source{}, fmt.Errorf("pricing: %s 的 parser 非法：%s", id, source.Parser)
	}
	parsed, err := url.Parse(source.URL)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return Source{}, fmt.Errorf("pricing: %s 的 url 不是绝对地址：%s", id, source.URL)
	}
	return source, nil
}

func stringField(raw map[string]any, key string) string {
	value, _ := raw[key].(string)
	return strings.TrimSpace(value)
}
