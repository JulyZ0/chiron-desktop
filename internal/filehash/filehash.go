// Package filehash 提供文件内容摘要。
//
// 抽出来的理由：api / runtime / shell-device / shell-stack 四处各有一份
// 逐字节相同的 SHA-256 实现（只有局部变量名不同），合并成一处。
package filehash

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
)

// SHA256File 流式计算文件的 SHA-256 摘要，返回小写十六进制。
//
// 流式读（io.Copy）而不是 os.ReadFile：调用方里有可能是大文件
// （安装包、工作区文件），不该为算摘要把整个文件读进内存。
func SHA256File(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = file.Close() }()

	hasher := sha256.New()
	if _, err := io.Copy(hasher, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(hasher.Sum(nil)), nil
}
