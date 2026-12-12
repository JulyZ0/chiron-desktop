package tools

import (
	"strings"
	"time"
)

// SearchConfig 是 web_search 的后端配置。
//
// BaseURL 为空表示未配置 SearXNG，直接用 DuckDuckGo HTML；
// 配置后优先走 SearXNG，失败时仍回退 DuckDuckGo（见 webSearch）。
type SearchConfig struct {
	BaseURL      string
	Language     string
	Timeout      time.Duration
	AllowPrivate bool
}

// DefaultSearchConfig 返回未配置时的默认值。
func DefaultSearchConfig() SearchConfig {
	return SearchConfig{Language: "auto", Timeout: SearchTimeout}
}

func (c SearchConfig) normalized() SearchConfig {
	c.BaseURL = strings.TrimRight(strings.TrimSpace(c.BaseURL), "/")
	c.Language = strings.TrimSpace(c.Language)
	if c.Language == "" {
		c.Language = "auto"
	}
	if c.Timeout <= 0 {
		c.Timeout = SearchTimeout
	}
	if c.Timeout > 60*time.Second {
		c.Timeout = 60 * time.Second
	}
	return c
}

// SetSearchConfig 由 API 层在每轮代理开始前注入管理员配置。
func (e *Executor) SetSearchConfig(cfg SearchConfig) {
	e.searchCfg = cfg
}

func (e *Executor) searchConfig() SearchConfig {
	return e.searchCfg.normalized()
}
