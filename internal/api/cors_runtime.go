package api

import (
	"strings"
	"sync/atomic"
)

// corsAllowlist 是 SetCORSAllowOrigin 预解析后的结果。
// 每请求只做切片遍历，避免重复 Split/TrimSpace 的分配。
type corsAllowlist struct {
	raw     string
	origins []string
}

var corsAllowOrigin atomic.Value

func SetCORSAllowOrigin(origins string) {
	list := make([]string, 0, 4)
	for _, o := range strings.Split(origins, ",") {
		if o = strings.TrimSpace(o); o != "" {
			list = append(list, o)
		}
	}
	corsAllowOrigin.Store(corsAllowlist{raw: origins, origins: list})
}

func currentCORSAllowOrigin() string {
	v := corsAllowOrigin.Load()
	if v == nil {
		return ""
	}
	l, ok := v.(corsAllowlist)
	if !ok {
		return ""
	}
	return l.raw
}

func corsOriginAllowed(origin string) bool {
	if origin == "" {
		return true
	}
	v := corsAllowOrigin.Load()
	if v == nil {
		return false
	}
	l, ok := v.(corsAllowlist)
	if !ok {
		return false
	}
	if l.raw == "" || l.raw == "*" {
		return false
	}
	for _, o := range l.origins {
		if o == origin {
			return true
		}
	}
	return false
}
