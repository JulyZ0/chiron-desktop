// Package scoop 从数据文件加载 Scoop bucket 白名单。
//
// 为什么搬出 Go：bucket 地址是会变的（镜像、私有 bucket、迁移到 GitLab），
// 而"只接受白名单里的 bucket"是一条安全约束（见 internal/scoop）。
// 两者都不应该写死在函数体里。
//
// 本包只依赖标准库与仓库内 TOML 子集解析器。
package scoop

import (
	_ "embed"
	"fmt"
	"net/url"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/config/toml"
)

//go:embed buckets.toml
var defaultData []byte

// Bucket 是一个允许使用的 bucket。
type Bucket struct {
	Name string
	URL  string
}

// Load 解析内嵌的 bucket 白名单。
func Load() ([]Bucket, error) { return Parse(defaultData) }

// Parse 解析给定内容（便于测试与外部覆盖）。
//
// 顺序保持文件里的出现顺序——UI 按此展示，排序会改变用户看到的排列。
func Parse(data []byte) ([]Bucket, error) {
	root, err := toml.Parse(data)
	if err != nil {
		return nil, fmt.Errorf("scoop: 解析失败：%w", err)
	}
	table, ok := root["buckets"].(map[string]any)
	if !ok || len(table) == 0 {
		return nil, fmt.Errorf("scoop: 数据里没有 [buckets.<name>] 段")
	}
	order, err := sectionOrder(data)
	if err != nil {
		return nil, err
	}

	buckets := make([]Bucket, 0, len(order))
	for _, name := range order {
		raw, ok := table[name].(map[string]any)
		if !ok {
			return nil, fmt.Errorf("scoop: %s 不是表", name)
		}
		rawURL, _ := raw["url"].(string)
		rawURL = strings.TrimSpace(rawURL)
		parsed, err := url.Parse(rawURL)
		if err != nil || parsed.Scheme == "" || parsed.Host == "" {
			return nil, fmt.Errorf("scoop: %s 的 url 不是绝对地址：%s", name, rawURL)
		}
		buckets = append(buckets, Bucket{Name: name, URL: rawURL})
	}
	return buckets, nil
}

// sectionOrder 按出现顺序取出 `[buckets.<name>]` 的 name。
func sectionOrder(data []byte) ([]string, error) {
	var order []string
	seen := map[string]bool{}
	for _, line := range strings.Split(strings.TrimPrefix(string(data), "\uFEFF"), "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "[buckets.") || !strings.HasSuffix(trimmed, "]") {
			continue
		}
		name := strings.TrimSuffix(strings.TrimPrefix(trimmed, "[buckets."), "]")
		if name == "" {
			continue
		}
		if seen[name] {
			return nil, fmt.Errorf("scoop: %s 重复定义", name)
		}
		seen[name] = true
		order = append(order, name)
	}
	if len(order) == 0 {
		return nil, fmt.Errorf("scoop: 数据里没有 bucket")
	}
	return order, nil
}
