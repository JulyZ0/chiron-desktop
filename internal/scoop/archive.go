package scoop

import (
	"archive/zip"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// maxEntryBytes 是单个条目的解压上限。
//
// 归档来自网络下载，头部声明的未压缩大小不可信：一个几百 KB 的包可以
// 解出无限字节。限额按「运行时包里最大的单个文件（PostgreSQL 主程序）」
// 留足余量，超出即判为压缩炸弹。
const maxEntryBytes = 4 << 30

// extractZip 解包到 dest，拒绝 .. 与绝对路径（zip slip）。
func extractZip(archive, dest string) error {
	reader, err := zip.OpenReader(archive)
	if err != nil {
		return fmt.Errorf("打开 %s 失败：%w", archive, err)
	}
	defer func() { _ = reader.Close() }()
	root := filepath.Clean(dest)
	for _, file := range reader.File {
		target := filepath.Join(root, filepath.FromSlash(file.Name))
		relative, err := filepath.Rel(root, target)
		if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(os.PathSeparator)) {
			return fmt.Errorf("压缩包路径越界：%s", file.Name)
		}
		if file.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		source, err := file.Open()
		if err != nil {
			return err
		}
		output, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
		if err != nil {
			_ = source.Close()
			return err
		}
		written, copyErr := io.Copy(output, io.LimitReader(source, maxEntryBytes))
		_ = source.Close()
		closeErr := output.Close()
		if copyErr != nil {
			return copyErr
		}
		if written >= maxEntryBytes {
			_ = os.Remove(target)
			return fmt.Errorf("压缩包条目解压超过上限 %d 字节：%s", int64(maxEntryBytes), file.Name)
		}
		if closeErr != nil {
			return closeErr
		}
	}
	return nil
}

// copyTree 复制目录内容到 dest。
func copyTree(source, dest string) error {
	info, err := os.Stat(source)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s 不是目录", source)
	}
	return filepath.WalkDir(source, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		relative, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		if relative == "." {
			return os.MkdirAll(dest, 0o755)
		}
		target := filepath.Join(dest, relative)
		if entry.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
		if err != nil {
			_ = in.Close()
			return err
		}
		_, copyErr := io.Copy(out, in)
		_ = in.Close()
		closeErr := out.Close()
		if copyErr != nil {
			return copyErr
		}
		return closeErr
	})
}

// dirSize 统计目录占用字节数（跟随普通文件，跳过符号链接）。
func dirSize(root string) int64 {
	_, bytes := dirStats(root)
	return bytes
}

// dirStats 统计目录下的文件数与总字节；目录不存在或读取失败时返回零值。
func dirStats(root string) (files int, bytes int64) {
	_ = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return nil
		}
		files++
		if info, statErr := entry.Info(); statErr == nil {
			bytes += info.Size()
		}
		return nil
	})
	return files, bytes
}
