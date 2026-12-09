package api

import (
	"log/slog"
	"runtime/debug"
)

func runBackgroundCycle(name string, fn func()) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("background cycle panicked; continuing with next cycle",
				"cycle", name, "panic", r, "stack", string(debug.Stack()))
		}
	}()
	fn()
}
