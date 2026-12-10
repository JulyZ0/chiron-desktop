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
	"strings"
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
	if name := strings.TrimSpace(spec.Name); name != "" {
		// 子组件独立目录：同一 runtime 可共存多个版本的同一工具。
		targetDir = layout.ComponentDir(name, spec.Version)
	}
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
	staging, err := os.MkdirTemp(filepath.Dir(targetDir), ".staging-"+SanitizeComponent(spec.Version)+"-")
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

	// **目标目录存在但入口缺失**（半损坏/被删过部分文件）：
	// Windows 上 `rename` 到已存在的目录会直接 "Access is denied"，
	// 所以必须先把它挪开。这也是 repair 路径（§5.10 的 broken → 重装）唯一的可行顺序。
	//
	// 挪开而不是直接删：挪开是可回滚的，删掉就没了——万一后面的 rename 失败，
	// 我们还能把旧的挪回来。
	var quarantined string
	if dirExists(targetDir) {
		quarantined = fmt.Sprintf("%s.broken-%d", targetDir, time.Now().UnixNano())
		if err := os.Rename(targetDir, quarantined); err != nil {
			return InstallResult{}, fmt.Errorf(
				"目标目录已存在且无法挪开（可能有进程正在使用它）：%w", err)
		}
		logf("runtime %s %s 的旧目录已隔离到 %s", spec.Kind, spec.Version, quarantined)
	}

	if err := os.Rename(staging, targetDir); err != nil {
		// 失败时把隔离的旧目录放回去，尽量回到进入本函数前的状态。
		if quarantined != "" {
			_ = os.Rename(quarantined, targetDir)
		}
		// rename 失败但目标已有入口：说明另一进程刚建好，直接复用。
		if fileExists(entryPath) {
			logf("runtime %s %s 并发安装，复用已存在目录", spec.Kind, spec.Version)
			return InstallResult{Dir: targetDir, EntryPath: entryPath, Reused: true}, nil
		}
		return InstallResult{}, fmt.Errorf("落盘失败（staging → 目标）：%w", err)
	}
	if quarantined != "" {
		if removeErr := os.RemoveAll(quarantined); removeErr != nil {
			logf("清理隔离目录失败（不影响使用）：%v", removeErr)
		}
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

// dirExists 判断目录存在。
func dirExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}
