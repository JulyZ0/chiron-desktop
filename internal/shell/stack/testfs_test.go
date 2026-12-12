package stack

import (
	"os"
	"path/filepath"
	"testing"
)

// writeFile 在测试里创建文件（含父目录）。
func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("创建目录 %s：%v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("写入 %s：%v", path, err)
	}
}

// helperExecutable 返回当前测试二进制路径，供子进程测试自举。
func helperExecutable(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("取测试二进制路径失败：%v", err)
	}
	return exe
}
