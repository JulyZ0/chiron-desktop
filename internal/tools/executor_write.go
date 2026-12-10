package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
)

// write_file：写入或追加文本。
//
// 与 Python `core.write_file` 的对齐点：
//
//	结果形状   {path, bytes}；追加时多一个 "appended": true
//	冲突检测   写之前用 FSGuard 比对「上次读到的指纹」，文件被别人改过就拒绝
//	错误形状   {error: "..."}（不抛 Go 错误）
//
// **尚未对齐的一处**：Python 在写之前会调 `undo_stack.snapshot_before_write`
// 并在快照失败时返回 `undo_warning`。Go 侧还没有 undo 栈，所以这个字段
// 暂时不出现——不是忘了，是 P7-2 后续要补的能力（写类工具的撤销）。

// writeFile 写入（或追加）一个文件。
func (e *Executor) writeFile(rel, content string, appendMode bool) (map[string]any, error) {
	target, err := e.Resolve(rel)
	if err != nil {
		if err == ErrPathEscapes {
			return map[string]any{"error": ErrPathEscapes.Error()}, nil
		}
		return nil, err
	}

	if conflict := e.guard.CheckBeforeWrite(target); conflict != "" {
		return map[string]any{"error": conflict}, nil
	}

	// 拍快照：失败不阻断写入，只回一条 undo_warning（与 Python 一致）。
	undoWarning := ""
	if e.undo != nil {
		undoWarning = e.undo.SnapshotBeforeWrite(context.Background(), e.sessionID, target, "write_file")
	}

	if mkErr := os.MkdirAll(filepath.Dir(target), 0o755); mkErr != nil {
		return map[string]any{"error": mkErr.Error()}, nil
	}

	payload := []byte(content)
	if appendMode {
		file, openErr := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if openErr != nil {
			return map[string]any{"error": openErr.Error()}, nil
		}
		written, writeErr := file.WriteString(content)
		closeErr := file.Close()
		if writeErr != nil {
			return map[string]any{"error": writeErr.Error()}, nil
		}
		if closeErr != nil {
			return map[string]any{"error": closeErr.Error()}, nil
		}
		e.guard.Forget(target)
		result := map[string]any{
			"path":     filepathSlash(rel),
			"bytes":    written,
			"appended": true,
		}
		if undoWarning != "" {
			result["undo_warning"] = undoWarning
		}
		return result, nil
	}

	if writeErr := os.WriteFile(target, payload, 0o644); writeErr != nil {
		return map[string]any{"error": writeErr.Error()}, nil
	}
	// 内容已经变了，旧指纹不再有效。
	e.guard.Forget(target)
	result := map[string]any{
		"path":  filepathSlash(rel),
		"bytes": len(payload),
	}
	if undoWarning != "" {
		result["undo_warning"] = undoWarning
	}
	return result, nil
}

// writeToolAllowed 判断参数里是否要求追加。
//
// 兼容两种写法：`append: true` 与 `mode: "append"`（不同客户端各有习惯）。
func writeToolAllowed(args map[string]any) bool {
	if args == nil {
		return false
	}
	if flag, ok := args["append"].(bool); ok && flag {
		return true
	}
	if mode, ok := args["mode"].(string); ok && strings.EqualFold(strings.TrimSpace(mode), "append") {
		return true
	}
	return false
}

// stringContent 取文本参数（缺失按空串处理）。
func stringContent(args map[string]any, key string) string {
	if args == nil {
		return ""
	}
	if text, ok := args[key].(string); ok {
		return text
	}
	return ""
}
