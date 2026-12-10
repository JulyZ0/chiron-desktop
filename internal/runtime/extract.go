package runtime

import (
	"archive/zip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// 解包限制。它们是**防御性上限**，不是性能调优：
//
//	文件数    压缩炸弹最典型的形态是"几十万个小文件"
//	总字节    防"压缩比离谱"的包把磁盘写满
//	单文件    一个 entry 就能吃掉全部配额的情况要单独拦
const (
	// MaxExtractFiles 是解包文件数上限。
	MaxExtractFiles = 200_000
	// MaxExtractBytes 是解包后总字节上限（2 GiB）。
	MaxExtractBytes int64 = 2 << 30
	// MaxSingleFileBytes 是单个文件上限（1 GiB）。
	MaxSingleFileBytes int64 = 1 << 30
)

// ExtractZip 把 zip 解包到 targetDir。
//
// 安全要点（每一条都有对应测试）：
//
//	拒绝绝对路径与 `..` 上跳 —— zip-slip
//	拒绝符号链接 —— 解包后指向任意位置的软链可以绕过后续只读约束
//	前缀比较用 `filepath.Rel` 而不是 `strings.HasPrefix` ——
//	  `C:\a\b` 与 `C:\a\b-copy` 用字符串前缀会误判为"在内部"
func ExtractZip(archivePath, targetDir string) error {
	reader, err := zip.OpenReader(archivePath)
	if err != nil {
		return fmt.Errorf("打开压缩包失败：%w", err)
	}
	defer func() { _ = reader.Close() }()

	if len(reader.File) > MaxExtractFiles {
		return fmt.Errorf("压缩包文件数 %d 超过上限 %d", len(reader.File), MaxExtractFiles)
	}

	cleanTarget, err := filepath.Abs(filepath.Clean(targetDir))
	if err != nil {
		return fmt.Errorf("解析目标目录失败：%w", err)
	}

	var total int64
	for _, entry := range reader.File {
		name := filepath.FromSlash(entry.Name)

		// 1. 拒绝符号链接：解包后它可能在别处生效。
		if entry.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("压缩包含符号链接（拒绝）：%s", entry.Name)
		}
		// 2. 拒绝绝对路径与上跳。
		if filepath.IsAbs(name) || strings.HasPrefix(filepath.Clean(name), "..") {
			return fmt.Errorf("压缩包含越界路径：%s", entry.Name)
		}
		dest := filepath.Join(cleanTarget, filepath.Clean(name))
		// 3. 用 Rel 判断是否仍在目标内。
		rel, relErr := filepath.Rel(cleanTarget, dest)
		if relErr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return fmt.Errorf("压缩包条目逃出目标目录：%s", entry.Name)
		}

		if entry.FileInfo().IsDir() {
			if err := os.MkdirAll(dest, 0o755); err != nil {
				return fmt.Errorf("建目录失败：%w", err)
			}
			continue
		}
		// 4. 单文件与总量上限。
		if entry.UncompressedSize64 > uint64(MaxSingleFileBytes) {
			return fmt.Errorf("条目 %s 大小 %d 超过单文件上限", entry.Name, entry.UncompressedSize64)
		}
		if total+int64(entry.UncompressedSize64) > MaxExtractBytes {
			return fmt.Errorf("解包总量超过上限 %d 字节", MaxExtractBytes)
		}
		total += int64(entry.UncompressedSize64)

		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return fmt.Errorf("建目录失败：%w", err)
		}
		if err := extractOne(entry, dest); err != nil {
			return err
		}
	}
	return nil
}

// extractOne 解压单个条目，并**按实际写出的字节再核一次**上限。
//
// 为什么不用 entry.UncompressedSize64 就够：zip 头里的尺寸是声明值，
// 恶意包可以谎报。实际写入量才是真相。
func extractOne(entry *zip.File, dest string) error {
	src, err := entry.Open()
	if err != nil {
		return fmt.Errorf("打开条目失败：%s：%w", entry.Name, err)
	}
	defer func() { _ = src.Close() }()

	out, err := os.OpenFile(dest, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, entry.Mode().Perm())
	if err != nil {
		return fmt.Errorf("写文件失败：%s：%w", entry.Name, err)
	}
	written, copyErr := io.Copy(out, io.LimitReader(src, MaxSingleFileBytes+1))
	closeErr := out.Close()
	if copyErr != nil {
		return fmt.Errorf("解包失败：%s：%w", entry.Name, copyErr)
	}
	if closeErr != nil {
		return fmt.Errorf("关闭失败：%s：%w", entry.Name, closeErr)
	}
	if written > MaxSingleFileBytes {
		_ = os.Remove(dest)
		return fmt.Errorf("条目 %s 实际写出超过单文件上限", entry.Name)
	}
	return nil
}
