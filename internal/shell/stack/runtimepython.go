package stack

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// 按需下载「runtime-python」。
//
// 背景（docs/plans.md §1.1）：`pageindex-service` 仍用 Python 实现，
// 但安装包不再携带 Python 运行时。所以：**首次真正用到知识库时**才下载
// 一个精简 Python 运行时到用户目录，之后一直复用。
//
// 设计要点：
//
//	清单驱动：URL / SHA256 / 解包后入口由清单给出，代码里没有硬编码地址
//	先校验后落地：下载完先验 sha256，不匹配就删临时文件、绝不改名
//	原子替换：解包到同级临时目录，成功后 rename，失败不留半个运行时
//	可复用：目标目录里已有入口就直接返回，不再联网
//
// 与 `runtime-*` 插件化的关系：这个函数就是将来 `runtime-python` 的雏形，
// nodejs / jdk 只需要换清单（入口文件名与解包校验逻辑相同）。

const (
	// RuntimePythonManifestName 是清单文件名。
	RuntimePythonManifestName = "runtime-python.json"
	// RuntimePythonMaxDownload 是下载体积上限（防止清单写错把磁盘写满）。
	RuntimePythonMaxDownload = 2 << 30
	// RuntimePythonTimeout 是整次下载的超时。
	RuntimePythonTimeout = 15 * time.Minute
)

// RuntimePythonManifest 是运行时清单。
type RuntimePythonManifest struct {
	Version   string `json:"version"`
	Platform  string `json:"platform"`
	URL       string `json:"url"`
	SHA256    string `json:"sha256"`
	SizeBytes int64  `json:"size_bytes,omitempty"`
	// Entry 是解包后的解释器相对路径，例如
	// `cpython-3.14.4-windows-x86_64-none/python.exe`。
	Entry string `json:"entry"`
}

// ParseRuntimePythonManifest 解析并校验清单。
func ParseRuntimePythonManifest(raw []byte) (RuntimePythonManifest, error) {
	var manifest RuntimePythonManifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return RuntimePythonManifest{}, fmt.Errorf("清单不是合法 JSON：%w", err)
	}
	manifest.Version = strings.TrimSpace(manifest.Version)
	manifest.URL = strings.TrimSpace(manifest.URL)
	manifest.SHA256 = strings.ToLower(strings.TrimSpace(manifest.SHA256))
	manifest.Entry = strings.TrimSpace(manifest.Entry)
	switch {
	case manifest.Version == "":
		return RuntimePythonManifest{}, errors.New("清单缺 version")
	case manifest.URL == "":
		return RuntimePythonManifest{}, errors.New("清单缺 url")
	case len(manifest.SHA256) != sha256.Size*2:
		return RuntimePythonManifest{}, errors.New("清单 sha256 长度不对")
	case manifest.Entry == "":
		return RuntimePythonManifest{}, errors.New("清单缺 entry")
	}
	return manifest, nil
}

// RuntimePythonRoot 返回运行时的根目录：`<userData>/local/runtimes/python`。
func RuntimePythonRoot(userDataDir string) string {
	return filepath.Join(userDataDir, "local", "runtimes", "python")
}

// RuntimePythonDir 返回某个版本的目标目录。
func RuntimePythonDir(userDataDir, version string) string {
	return filepath.Join(RuntimePythonRoot(userDataDir), version)
}

// RuntimePythonExe 返回目标目录里的解释器路径（可能不存在）。
func RuntimePythonExe(userDataDir string, manifest RuntimePythonManifest) string {
	return filepath.Join(RuntimePythonDir(userDataDir, manifest.Version), filepath.FromSlash(manifest.Entry))
}

// EnsureRuntimePythonOptions 是下载参数。
type EnsureRuntimePythonOptions struct {
	UserDataDir string
	Manifest    RuntimePythonManifest
	// HTTPClient 可为空（默认 15 分钟超时）。
	HTTPClient *http.Client
	// OnProgress 收到已下载/总字节数（总数为 0 表示未知）。
	OnProgress func(received, total int64)
}

// EnsureRuntimePython 保证运行时可用，返回解释器路径。
func EnsureRuntimePython(ctx context.Context, opt EnsureRuntimePythonOptions) (string, error) {
	if strings.TrimSpace(opt.UserDataDir) == "" {
		return "", errors.New("userDataDir 为空")
	}
	target := RuntimePythonDir(opt.UserDataDir, opt.Manifest.Version)
	exe := RuntimePythonExe(opt.UserDataDir, opt.Manifest)
	if fileExists(exe) {
		return exe, nil
	}

	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return "", fmt.Errorf("建运行时目录失败：%w", err)
	}
	archive, err := downloadToTemp(ctx, opt)
	if err != nil {
		return "", err
	}
	defer func() { _ = os.Remove(archive) }()

	staging, err := os.MkdirTemp(filepath.Dir(target), ".staging-"+opt.Manifest.Version+"-")
	if err != nil {
		return "", fmt.Errorf("建临时解包目录失败：%w", err)
	}
	defer func() { _ = os.RemoveAll(staging) }()

	if err := extractZip(archive, staging); err != nil {
		return "", err
	}
	stagedExe := filepath.Join(staging, filepath.FromSlash(opt.Manifest.Entry))
	if !fileExists(stagedExe) {
		return "", fmt.Errorf("解包后找不到入口 %s（清单 entry 写错了？）", opt.Manifest.Entry)
	}

	// 目标已存在（并发下载先到一步）：直接复用，不覆盖。
	if fileExists(exe) {
		return exe, nil
	}
	if err := os.Rename(staging, target); err != nil {
		if fileExists(exe) {
			return exe, nil
		}
		return "", fmt.Errorf("落盘运行时失败：%w", err)
	}
	return exe, nil
}

// downloadToTemp 下载并校验 sha256，返回临时文件路径。
func downloadToTemp(ctx context.Context, opt EnsureRuntimePythonOptions) (string, error) {
	client := opt.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: RuntimePythonTimeout}
	}
	runCtx, cancel := context.WithTimeout(ctx, RuntimePythonTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(runCtx, http.MethodGet, opt.Manifest.URL, nil)
	if err != nil {
		return "", fmt.Errorf("构造下载请求失败：%w", err)
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("下载运行时失败：%w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("下载运行时失败：HTTP %d", resp.StatusCode)
	}
	if resp.ContentLength > RuntimePythonMaxDownload {
		return "", fmt.Errorf("运行时体积异常（%d 字节），拒绝下载", resp.ContentLength)
	}

	file, err := os.CreateTemp("", "runtime-python-*.zip")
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

	hasher := sha256.New()
	written := int64(0)
	buf := make([]byte, 1<<20)
	total := resp.ContentLength
	if total <= 0 && opt.Manifest.SizeBytes > 0 {
		total = opt.Manifest.SizeBytes
	}
	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			if written+int64(n) > RuntimePythonMaxDownload {
				_ = file.Close()
				return "", errors.New("运行时超过体积上限，已中止")
			}
			if _, werr := file.Write(buf[:n]); werr != nil {
				_ = file.Close()
				return "", fmt.Errorf("写临时文件失败：%w", werr)
			}
			hasher.Write(buf[:n])
			written += int64(n)
			if opt.OnProgress != nil {
				opt.OnProgress(written, total)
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

	sum := hex.EncodeToString(hasher.Sum(nil))
	if sum != opt.Manifest.SHA256 {
		return "", fmt.Errorf("运行时校验失败：sha256 %s ≠ 清单 %s", sum, opt.Manifest.SHA256)
	}
	success = true
	return path, nil
}

// extractZip 解包到目标目录，拒绝穿越路径。
func extractZip(archivePath, targetDir string) error {
	reader, err := zip.OpenReader(archivePath)
	if err != nil {
		return fmt.Errorf("打开运行时压缩包失败：%w", err)
	}
	defer func() { _ = reader.Close() }()

	cleanTarget := filepath.Clean(targetDir)
	for _, entry := range reader.File {
		name := filepath.Clean(filepath.FromSlash(entry.Name))
		if strings.HasPrefix(name, "..") || filepath.IsAbs(name) {
			return fmt.Errorf("压缩包里有越界路径：%s", entry.Name)
		}
		dest := filepath.Join(cleanTarget, name)
		if !strings.HasPrefix(dest, cleanTarget) {
			return fmt.Errorf("压缩包条目逃出目标目录：%s", entry.Name)
		}
		if entry.FileInfo().IsDir() {
			if err := os.MkdirAll(dest, 0o755); err != nil {
				return fmt.Errorf("建目录失败：%w", err)
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return fmt.Errorf("建目录失败：%w", err)
		}
		src, err := entry.Open()
		if err != nil {
			return fmt.Errorf("打开条目失败（%s）：%w", entry.Name, err)
		}
		out, err := os.OpenFile(dest, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, entry.Mode().Perm())
		if err != nil {
			_ = src.Close()
			return fmt.Errorf("写文件失败（%s）：%w", entry.Name, err)
		}
		if _, err := io.Copy(out, src); err != nil {
			_ = src.Close()
			_ = out.Close()
			return fmt.Errorf("复制失败（%s）：%w", entry.Name, err)
		}
		_ = src.Close()
		if err := out.Close(); err != nil {
			return fmt.Errorf("关闭失败（%s）：%w", entry.Name, err)
		}
	}
	return nil
}

// RuntimePythonManifestFor 从 resources 读按需下载清单。
//
// 位置固定为 `<resources>/runtime-python/runtime-python.json`。
// 没有清单表示「这个安装包不支持按需下载」——调用方据此给出
// 「要么随包带运行时、要么配清单」的明确错误，而不是静默失败。
func RuntimePythonManifestFor(resourcesDir string) (RuntimePythonManifest, bool) {
	root := strings.TrimSpace(resourcesDir)
	if root == "" {
		return RuntimePythonManifest{}, false
	}
	path := filepath.Join(root, "runtime-python", RuntimePythonManifestName)
	raw, err := os.ReadFile(path)
	if err != nil {
		return RuntimePythonManifest{}, false
	}
	manifest, err := ParseRuntimePythonManifest(raw)
	if err != nil {
		return RuntimePythonManifest{}, false
	}
	return manifest, true
}

// runtimePythonProgress 把下载进度折算成「每 10% 一行」的提示。
//
// 逐字节回调会刷屏：运行时压缩包有几十 MB。这里按 10% 节流，
// 既能看到进展，也不会把日志埋掉。
func runtimePythonProgress(notice func(string)) func(received, total int64) {
	var lastTenth int64 = -1
	return func(received, total int64) {
		if notice == nil || total <= 0 {
			return
		}
		tenth := received * 10 / total
		// 0% 不报：下载刚开始的一瞬间没有信息量，只会在日志里多一行。
		if tenth == 0 && received < total {
			return
		}
		if tenth <= lastTenth {
			return
		}
		lastTenth = tenth
		notice(fmt.Sprintf("下载运行时 %d%%（%d/%d 字节）", tenth*10, received, total))
	}
}
