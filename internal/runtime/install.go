package runtime

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

// 安装相关的默认值。
const (
	// MaxDownloadBytes 是单包下载上限（512 MiB）。
	//
	// 它是**防呆**而不是策略：清单写坏 or 服务端返回了错误的大文件时，
	// 我们要在写满磁盘之前停下。
	MaxDownloadBytes int64 = 512 << 20
	// DefaultTimeout 是下载+解包的总超时。
	DefaultTimeout = 15 * time.Minute
	// LayoutRootName 是 runtime 根目录名（位于 <prefix> 之下）。
	LayoutRootName = "runtimes"
)

// Layout 描述运行时的磁盘布局。
//
//	<prefix>/runtimes/<kind>/<version>/
//
// prefix 通常是 <userData>，也可以指向机器级只读目录（团队模式预置）。
type Layout struct {
	Prefix string
}

// NewLayout 构造布局。
func NewLayout(prefix string) Layout { return Layout{Prefix: prefix} }

// Root 返回运行时根目录（<prefix>/runtimes）。
func (l Layout) Root() string { return filepath.Join(l.Prefix, LayoutRootName) }

// Dir 返回某 kind + version 的目录。
//
// 版本号里可能含 `+`（JDK 的 `21.0.5+11`），Windows 允许它但不适合当目录名，
// 统一替换成 `_`，并在读回时用清单里的版本（不反解目录名）。
func (l Layout) Dir(kind Kind, version string) string {
	return filepath.Join(l.Root(), string(kind), sanitizeVersion(version))
}

// sanitizeVersion 把版本号变成安全的目录名。
func sanitizeVersion(version string) string {
	replacer := []string{"+", "_", " ", ""}
	out := version
	for index := 0; index+1 < len(replacer); index += 2 {
		out = replaceAll(out, replacer[index], replacer[index+1])
	}
	return out
}

func replaceAll(text, old, new string) string {
	if old == "" {
		return text
	}
	result := make([]byte, 0, len(text))
	for index := 0; index < len(text); {
		if index+len(old) <= len(text) && text[index:index+len(old)] == old {
			result = append(result, new...)
			index += len(old)
			continue
		}
		result = append(result, text[index])
		index++
	}
	return string(result)
}

// InstallOptions 是一次安装需要的参数。
type InstallOptions struct {
	// Prefix 是 <userData>；空则必须给 Layout。
	Prefix string
	// Layout 覆盖默认布局（机器级只读层可指向自己的 prefix）。
	Layout *Layout
	// Client 覆盖 HTTP 客户端（测试与内网场景）。
	Client *http.Client
	// Progress 是下载进度回调（received, total）。
	Progress func(received, total int64)
	// Timeout 覆盖默认总超时。
	Timeout time.Duration
	// MaxBytes 覆盖单包上限。
	MaxBytes int64
	// Logf 是可选日志。
	Logf func(format string, args ...any)
}

// InstallResult 是安装结果。
type InstallResult struct {
	// Dir 是运行时根目录。
	Dir string
	// EntryPath 是入口可执行文件的绝对路径。
	EntryPath string
	// Reused 表示目录已存在、未重新下载。
	Reused bool
}

// Install 保证某个运行时可用：已存在则复用，否则下载、校验、原子落盘。
//
// 原子性：解包到同盘的 staging 目录，成功后 `rename` 到目标。
// rename 失败/目标已被别人建好时**复用已存在的那份**，而不是报错——
// 多实例/多用户同时安装是常态，谁先完成算谁的。
func Install(ctx context.Context, spec Spec, opt InstallOptions) (InstallResult, error) {
	if err := spec.Validate(); err != nil {
		return InstallResult{}, err
	}

	layout := Layout{Prefix: opt.Prefix}
	if opt.Layout != nil {
		layout = *opt.Layout
	}
	if layout.Prefix == "" {
		return InstallResult{}, errors.New("prefix 为空：不知道运行时装到哪")
	}
	targetDir := layout.Dir(spec.Kind, spec.Version)
	entryPath := filepath.Join(targetDir, spec.EntryPath())

	logf := opt.Logf
	if logf == nil {
		logf = func(string, ...any) {}
	}

	if fileExists(entryPath) {
		logf("runtime %s %s 已安装，复用：%s", spec.Kind, spec.Version, targetDir)
		return InstallResult{Dir: targetDir, EntryPath: entryPath, Reused: true}, nil
	}

	if err := os.MkdirAll(filepath.Dir(targetDir), 0o755); err != nil {
		return InstallResult{}, fmt.Errorf("建运行时目录失败：%w", err)
	}

	archive, err := download(ctx, spec, opt)
	if err != nil {
		return InstallResult{}, err
	}
	defer func() { _ = os.Remove(archive) }()

	// staging 必须与目标**同盘**，否则 rename 会退化成跨卷复制（非原子）。
	staging, err := os.MkdirTemp(filepath.Dir(targetDir), ".staging-"+sanitizeVersion(spec.Version)+"-")
	if err != nil {
		return InstallResult{}, fmt.Errorf("建 staging 失败：%w", err)
	}
	defer func() { _ = os.RemoveAll(staging) }()

	if err := ExtractZip(archive, staging); err != nil {
		return InstallResult{}, err
	}
	stagedEntry := filepath.Join(staging, spec.EntryPath())
	if !fileExists(stagedEntry) {
		return InstallResult{}, fmt.Errorf(
			"解包后找不到入口 %s（清单的 root/entry 写错了？）", spec.EntryPath())
	}

	if fileExists(entryPath) {
		logf("runtime %s %s 已由并发安装完成，复用", spec.Kind, spec.Version)
		return InstallResult{Dir: targetDir, EntryPath: entryPath, Reused: true}, nil
	}
	if err := os.Rename(staging, targetDir); err != nil {
		// rename 失败但目标已存在：说明另一进程/用户刚建好，直接复用。
		if fileExists(entryPath) {
			logf("runtime %s %s 并发安装，复用已存在目录", spec.Kind, spec.Version)
			return InstallResult{Dir: targetDir, EntryPath: entryPath, Reused: true}, nil
		}
		return InstallResult{}, fmt.Errorf("落盘失败（staging → 目标）：%w", err)
	}
	logf("runtime %s %s 安装完成：%s", spec.Kind, spec.Version, targetDir)
	return InstallResult{Dir: targetDir, EntryPath: entryPath}, nil
}

// download 下载并校验 sha256，返回临时文件路径。
func download(ctx context.Context, spec Spec, opt InstallOptions) (string, error) {
	client := opt.Client
	timeout := opt.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	if client == nil {
		client = &http.Client{Timeout: timeout}
	}
	maxBytes := opt.MaxBytes
	if maxBytes <= 0 {
		maxBytes = MaxDownloadBytes
	}
	if spec.SizeBytes > 0 && spec.SizeBytes > maxBytes {
		return "", fmt.Errorf("%s %s: 清单声明 %d 字节，超过单包上限 %d",
			spec.Kind, spec.Version, spec.SizeBytes, maxBytes)
	}

	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	request, err := http.NewRequestWithContext(runCtx, http.MethodGet, spec.URL, nil)
	if err != nil {
		return "", fmt.Errorf("构造下载请求失败：%w", err)
	}
	response, err := client.Do(request)
	if err != nil {
		return "", fmt.Errorf("下载失败：%w", err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf("下载失败：HTTP %d（%s %s）", response.StatusCode, spec.Kind, spec.Version)
	}
	if response.ContentLength > maxBytes {
		return "", fmt.Errorf("下载体积异常：%d 字节，拒绝下载（上限 %d）",
			response.ContentLength, maxBytes)
	}

	file, err := os.CreateTemp("", "chiron-runtime-*.zip")
	if err != nil {
		return "", fmt.Errorf("建临时文件失败：%w", err)
	}
	path := file.Name()
	success := false
	defer func() {
		if !success {
			_ = file.Close()
			_ = os.Remove(path)
		}
	}()

	total := response.ContentLength
	if total <= 0 && spec.SizeBytes > 0 {
		total = spec.SizeBytes
	}

	hasher := sha256.New()
	var written int64
	buffer := make([]byte, 1<<20)
	for {
		n, readErr := response.Body.Read(buffer)
		if n > 0 {
			if written+int64(n) > maxBytes {
				_ = file.Close()
				return "", fmt.Errorf("下载超过上限 %d 字节，已中止", maxBytes)
			}
			if _, writeErr := file.Write(buffer[:n]); writeErr != nil {
				_ = file.Close()
				return "", fmt.Errorf("写临时文件失败：%w", writeErr)
			}
			hasher.Write(buffer[:n])
			written += int64(n)
			if opt.Progress != nil {
				opt.Progress(written, total)
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			_ = file.Close()
			return "", fmt.Errorf("读响应失败：%w", readErr)
		}
	}
	if err := file.Close(); err != nil {
		return "", fmt.Errorf("关闭临时文件失败：%w", err)
	}
	if spec.SizeBytes > 0 && written != spec.SizeBytes {
		return "", fmt.Errorf("%s %s: 实际 %d 字节，清单声明 %d 字节",
			spec.Kind, spec.Version, written, spec.SizeBytes)
	}

	sum := hex.EncodeToString(hasher.Sum(nil))
	if sum != spec.SHA256 {
		return "", fmt.Errorf("%s %s: sha256 校验失败（实际 %s，清单 %s），已删除下载",
			spec.Kind, spec.Version, sum, spec.SHA256)
	}
	success = true
	return path, nil
}

// fileExists 判断文件存在。
func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// ThrottledProgress 把字节级进度压成每 10% 一行（供日志用）。
//
// 几十 MB 的包逐字节刷日志毫无价值，而且会把真正的错误挤出屏幕。
func ThrottledProgress(notice func(string)) func(received, total int64) {
	var lastTenth int64 = -1
	return func(received, total int64) {
		if notice == nil || total <= 0 {
			return
		}
		tenth := received * 10 / total
		// 0% 不报：刚开下载的那一瞬间没有信息量。
		if tenth == 0 && received < total {
			return
		}
		if tenth <= lastTenth {
			return
		}
		lastTenth = tenth
		notice(fmt.Sprintf("下载中 %d%%（%d/%d 字节）", tenth*10, received, total))
	}
}
