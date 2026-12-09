package context

import (
	"os"
	"path/filepath"
)

// statPath 是 `os.Stat` 的别名。
//
// 保留这个名字是为了让注入点集中：测试要替换文件系统的读行为时，
// 只需要换掉这三个小函数。
func statPath(path string) (os.FileInfo, error) {
	return os.Stat(path)
}

// resolvePath 解析一个路径到绝对的真实路径。
//
// 对应 Python 的 `Path.resolve()`。**两步，第二步入可能失败**：
//
//  1. 取绝对路径
//  2. **解析符号链接**
//
// 与 `internal/skill` 的 `resolveForContainment` 的区别：这里是
// 给「去重」用的，不需要处理「路径不存在」的逐级回退——一个不存在
// 的路径本来就不该有指令文件。解析失败时调用方退回原始值。
func resolvePath(path string) (string, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(absolute)
	if err != nil {
		return "", err
	}
	return resolved, nil
}

// readFileText 读一个文件的文本内容。
func readFileText(path string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}
