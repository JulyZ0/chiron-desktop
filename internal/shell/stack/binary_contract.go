package stack

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// BinaryLockName 是随包二进制契约的文件名，位于 resources 根目录。
const BinaryLockName = "binaries.lock.json"

// ErrBinaryLockMissing 表示没有契约文件。
//
// 开发态直接从源码目录跑时常见；发布包必须包含它。
var ErrBinaryLockMissing = errors.New("binary contract: " + BinaryLockName + " missing")

// BinaryLock 是随包二进制的契约。
type BinaryLock struct {
	Version int                       `json:"version"`
	Files   map[string]BinaryLockFile `json:"files"`
}

// BinaryLockFile 是单个文件的期望值。
type BinaryLockFile struct {
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

// VerifyBinaryContract 校验 resources 下随包 PG/Redis 二进制的 SHA256 与大小。
//
// 只校验 lock 里列出的文件；lock 缺失返回 ErrBinaryLockMissing，由调用方
// 决定是开发态跳过还是发布态失败。
func VerifyBinaryContract(resourcesDir string) error {
	root := strings.TrimSpace(resourcesDir)
	if root == "" {
		return stackError(CodeMissingBinaries, "binary-contract", errors.New("resources 目录为空"))
	}

	raw, err := os.ReadFile(filepath.Join(root, BinaryLockName))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ErrBinaryLockMissing
		}
		return stackError(CodeBinaryContractMismatch, "read-lock", err)
	}
	raw = bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})

	var lock BinaryLock
	if err := json.Unmarshal(raw, &lock); err != nil {
		return stackError(CodeBinaryContractMismatch, "parse-lock", err)
	}
	if lock.Version != 1 {
		return stackError(CodeBinaryContractMismatch, "lock-version",
			fmt.Errorf("unsupported lock version %d", lock.Version))
	}
	if len(lock.Files) == 0 {
		return stackError(CodeBinaryContractMismatch, "lock-files",
			errors.New("lock lists no files"))
	}

	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return stackError(CodeBinaryContractMismatch, "resolve-root", err)
	}
	for rel, want := range lock.Files {
		path, err := safeJoin(rootAbs, rel)
		if err != nil {
			return stackError(CodeBinaryContractMismatch, "unsafe-path", err)
		}
		size, digest, err := hashFile(path)
		if err != nil {
			return stackError(CodeBinaryContractMismatch, rel, err)
		}
		if want.Size > 0 && size != want.Size {
			return stackError(CodeBinaryContractMismatch, rel,
				fmt.Errorf("size %d != %d", size, want.Size))
		}
		if !strings.EqualFold(digest, want.SHA256) {
			return stackError(CodeBinaryContractMismatch, rel,
				fmt.Errorf("sha256 %s != %s", digest, want.SHA256))
		}
	}
	return nil
}

// safeJoin 解析 lock 里的相对路径，拒绝绝对路径与 .. 逃逸。
func safeJoin(root, rel string) (string, error) {
	clean := filepath.Clean(filepath.FromSlash(rel))
	if clean == "." || filepath.IsAbs(clean) || clean == ".." ||
		strings.HasPrefix(clean, ".."+string(os.PathSeparator)) {
		return "", fmt.Errorf("path escapes resources: %q", rel)
	}
	joined := filepath.Join(root, clean)
	if joined != root && !strings.HasPrefix(joined, root+string(os.PathSeparator)) {
		return "", fmt.Errorf("path escapes resources: %q", rel)
	}
	return joined, nil
}

func hashFile(path string) (int64, string, error) {
	file, err := os.Open(path)
	if err != nil {
		return 0, "", err
	}
	defer func() { _ = file.Close() }()

	hash := sha256.New()
	size, err := io.Copy(hash, file)
	if err != nil {
		return 0, "", err
	}
	return size, hex.EncodeToString(hash.Sum(nil)), nil
}
