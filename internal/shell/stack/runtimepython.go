package stack

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/JulyZ0/chiron-desktop/internal/runtime"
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
	// **转调 internal/runtime**（P8-1）：下载/校验/原子落盘只有一份实现，
	// node/jdk/uv 共用同一条路径。这里保留旧签名，是为了让调用方与存量测试
	// 不受影响——行为与旧实现逐条对齐（含 2 GiB 上限、15 分钟超时）。
	//
	// 布局兼容：旧路径是 `<userData>/local/runtimes/python/<version>/`，
	// 所以 prefix 取 `<userData>/local`，新包算出的目标目录与旧的一模一样，
	// **已安装的 runtime 会直接命中并复用**，不会因为重构而重下一次。
	root, entry := runtime.SplitLegacyEntry(opt.Manifest.Entry)
	spec := runtime.Spec{
		Kind:      runtime.KindPython,
		Version:   opt.Manifest.Version,
		Platform:  opt.Manifest.Platform,
		URL:       opt.Manifest.URL,
		SHA256:    opt.Manifest.SHA256,
		SizeBytes: opt.Manifest.SizeBytes,
		Root:      root,
		Entry:     entry,
	}
	layout := runtime.NewLayout(filepath.Join(opt.UserDataDir, "local"))
	result, err := runtime.Install(ctx, spec, runtime.InstallOptions{
		Layout:   &layout,
		Client:   opt.HTTPClient,
		Progress: opt.OnProgress,
		Timeout:  RuntimePythonTimeout,
		MaxBytes: RuntimePythonMaxDownload,
		Logf: func(format string, args ...any) {
			// 旧实现没有日志回调，这里保持安静：只在必要时由调用方打印。
			_ = format
			_ = args
		},
	})
	if err != nil {
		return "", err
	}
	return result.EntryPath, nil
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
