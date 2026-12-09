package config

import (
	"log/slog"
	"strconv"
	"strings"
)


func getIntAliases(def int, names ...string) int {
	for i, name := range names {
		raw := strings.TrimSpace(getEnv(name, ""))
		if raw == "" {
			continue
		}
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			continue
		}
		if i > 0 {
			slog.Warn("environment variable name is deprecated, use the canonical name",
				"deprecated", name, "canonical", names[0], "value", n)
		}
		return n
	}
	return def
}
