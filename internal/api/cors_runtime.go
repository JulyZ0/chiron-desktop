package api

import (
	"strings"
	"sync/atomic"
)


var corsAllowOrigin atomic.Value

func SetCORSAllowOrigin(origins string) {
	corsAllowOrigin.Store(origins)
}

func currentCORSAllowOrigin() string {
	v := corsAllowOrigin.Load()
	if v == nil {
		return ""
	}
	s, _ := v.(string)
	return s
}

func corsOriginAllowed(origin string) bool {
	if origin == "" {
		return true
	}
	allow := currentCORSAllowOrigin()
	if allow == "" || allow == "*" {
		return false
	}
	for _, o := range strings.Split(allow, ",") {
		if strings.TrimSpace(o) == origin {
			return true
		}
	}
	return false
}
