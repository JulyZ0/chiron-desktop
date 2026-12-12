package stack

import (
	"os"
	"strings"
)

// fileExists 判断路径是否指向一个存在的文件（或目录）。
func fileExists(path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	_, err := os.Stat(path)
	return err == nil
}
