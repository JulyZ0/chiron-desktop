package tools

import (
	"context"
	"os"
)

// delete_file：删除文件（不含目录）。
//
// 与 Python `fs_tools.delete_file` 的对齐点：
//
//	结果形状   {path, deleted, message, undo}
//	           message 只有两种取值："deleted" / "file did not exist"
//	           undo 是快照告警（空串表示确实可撤销）
//	错误形状   {error, deleted:false}
//	只删文件   Python 的描述里写明「Only removes files (not directories)」，
//	           这里同样拒绝目录——让模型看到明确的错误而不是删了一棵树。
func (e *Executor) deleteFile(rel string) (map[string]any, error) {
	target, err := e.Resolve(rel)
	if err != nil {
		if err == ErrPathEscapes {
			return map[string]any{"error": ErrPathEscapes.Error(), "deleted": false}, nil
		}
		return nil, err
	}

	if conflict := e.guard.CheckBeforeWrite(target); conflict != "" {
		return map[string]any{"error": conflict, "deleted": false}, nil
	}

	undoNote := ""
	if e.undo != nil {
		undoNote = e.undo.SnapshotBeforeWrite(context.Background(), e.sessionID, target, "delete_file")
	}

	info, statErr := os.Stat(target)
	if statErr != nil {
		if os.IsNotExist(statErr) {
			return map[string]any{
				"path":    filepathSlash(rel),
				"deleted": false,
				"message": "file did not exist",
				"undo":    undoNote,
			}, nil
		}
		return map[string]any{"error": statErr.Error(), "deleted": false}, nil
	}
	if info.IsDir() {
		return map[string]any{
			"error":   "path is a directory; delete_file only removes files",
			"deleted": false,
		}, nil
	}

	if removeErr := os.Remove(target); removeErr != nil {
		return map[string]any{"error": removeErr.Error(), "deleted": false}, nil
	}
	e.guard.Forget(target)
	return map[string]any{
		"path":    filepathSlash(rel),
		"deleted": true,
		"message": "deleted",
		"undo":    undoNote,
	}, nil
}
