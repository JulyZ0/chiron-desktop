package tools

import (
	"context"
	"os"
)

// edit_file：按「精确字符串」或「行范围」替换文件内容，返回 unified diff。
//
// 参数与 Python `edit_file` 一致：`old_string`/`new_string`（字符串模式）或
// `start_line`/`end_line`/`new_content`（行范围模式，1 基、含首尾）。
//
// 纯编辑逻辑复用包里已有的 `ResolveEdit`（两种模式各自的校验）与
// `UnifiedDiff`（`--- a/<path>` / `+++ b/<path>` 头），所以这里只做
// 「沙箱 + 冲突检测 + 快照 + 落盘」四件事。
//
// **一处刻意的对齐**：结果里的 `path` 是**绝对路径**（Python 返回
// `str(target)`），而 `diff` 头里的路径用相对路径（Python 用入参 `path`）。
// 看着不一致，但这是 Python 的既有行为，切换时不能改——前端与提示词
// 都按这个形状解析。
func (e *Executor) editFile(rel string, args map[string]any) (map[string]any, error) {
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

	raw, readErr := os.ReadFile(target)
	if readErr != nil {
		return map[string]any{"error": readErr.Error()}, nil
	}
	original := string(raw)

	request := EditRequest{
		OldString:  stringPtrArg(args, "old_string"),
		NewString:  stringPtrArg(args, "new_string"),
		StartLine:  intPtrArg(args, "start_line"),
		EndLine:    intPtrArg(args, "end_line"),
		NewContent: stringPtrArg(args, "new_content"),
	}
	modified, resolveErr := ResolveEdit(original, request)
	if resolveErr != "" {
		return map[string]any{"error": resolveErr}, nil
	}

	undoWarning := ""
	if e.undo != nil {
		undoWarning = e.undo.SnapshotBeforeWrite(context.Background(), e.sessionID, target, "edit_file")
	}

	if writeErr := os.WriteFile(target, []byte(modified), 0o644); writeErr != nil {
		return map[string]any{"error": writeErr.Error()}, nil
	}
	e.guard.Forget(target)

	payload := map[string]any{
		"path":    target,
		"success": true,
		"diff":    UnifiedDiff(original, modified, filepathSlash(rel), DiffContextLines),
	}
	if undoWarning != "" {
		payload["undo_warning"] = undoWarning
	}
	return payload, nil
}

// stringPtrArg 取可选字符串参数：缺失或类型不对时返回 nil。
func stringPtrArg(args map[string]any, key string) *string {
	if args == nil {
		return nil
	}
	raw, ok := args[key]
	if !ok || raw == nil {
		return nil
	}
	text, ok := raw.(string)
	if !ok {
		return nil
	}
	return &text
}

// intPtrArg 取可选整数参数（JSON 解出来是 float64）。
func intPtrArg(args map[string]any, key string) *int {
	if args == nil {
		return nil
	}
	raw, ok := args[key]
	if !ok || raw == nil {
		return nil
	}
	switch typed := raw.(type) {
	case float64:
		value := int(typed)
		return &value
	case int:
		value := typed
		return &value
	case int64:
		value := int(typed)
		return &value
	}
	return nil
}
