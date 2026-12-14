package capabilities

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

// Progress 是安装进度（推给前端的 SSE 帧就按这个形状走）。
type Progress struct {
	Name  string `json:"name"`
	Phase string `json:"phase"`
	Bytes int64  `json:"bytes"`
	Total int64  `json:"total"`
	Error string `json:"error,omitempty"`
}

// 安装阶段名。
const (
	PhaseResolve  = "resolve"
	PhaseDownload = "download"
	PhaseVerify   = "verify"
	PhaseExtract  = "extract"
	PhaseDone     = "done"
	PhaseFailed   = "failed"
)

// State 是一个能力的当前状态。
type State struct {
	Name            string   `json:"name"`
	Version         string   `json:"version"`
	Installed       bool     `json:"installed"`
	Bundled         bool     `json:"bundled"`
	Root            string   `json:"root,omitempty"`
	Binary          string   `json:"binary,omitempty"`
	Installable     bool     `json:"installable"`
	Hint            string   `json:"hint,omitempty"`
	MissingRequires []string `json:"missing_requires,omitempty"`
}

// Installer 负责按清单安装能力。
//
// 设计约束：**先校验再落盘**——下载到临时文件、校验 sha256、解包到临时目录，
// 最后原子改名成最终目录。半成品不能出现在安装目录里，否则下次启动会把它当成
// 已安装（那正是"依赖缺一半但 UI 说可用"的来源）。
type Installer struct {
	Root string
	// BundleRoot 是随包资源目录（安装目录下的 resources）。
	// 内置能力（ripgrep / cua-driver）由安装包提供，不在 Root 下，
	// 判定"是否真的内置"必须看这里——否则面板会声称"随包内置"却实际不可用。
	BundleRoot string
	Client     *http.Client
}

func NewInstaller(root string) *Installer {
	// 根目录可能还不存在（首次使用）：先建出来。
	// os.MkdirTemp(root, ...) 要求父目录存在，否则首次安装会直接失败——
	// 而"首次安装"正是这个功能存在的意义。
	_ = os.MkdirAll(root, 0o755)
	return &Installer{
		Root:   root,
		Client: &http.Client{Timeout: 30 * time.Minute},
	}
}

// SetBundleRoot 设置随包资源目录。
func (i *Installer) SetBundleRoot(root string) { i.BundleRoot = root }

// bundledPath 返回内置件在随包资源里的实际路径；不存在时返回空串。
func (i *Installer) bundledPath(capability Capability) string {
	if strings.TrimSpace(i.BundleRoot) == "" || strings.TrimSpace(capability.Binary) == "" {
		return ""
	}
	candidate := filepath.Join(i.BundleRoot, filepath.FromSlash(capability.Binary))
	if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
		return candidate
	}
	return ""
}

func (i *Installer) client() *http.Client {
	if i.Client != nil {
		return i.Client
	}
	return &http.Client{Timeout: 30 * time.Minute}
}

// State 计算能力的当前状态。
func (i *Installer) State(manifest *Manifest, name string) State {
	capability, ok := manifest.Find(name)
	if !ok {
		return State{Name: name}
	}
	state := State{
		Name:        capability.Name,
		Version:     capability.Version,
		Bundled:     capability.Bundled,
		Binary:      capability.Binary,
		Hint:        capability.Hint,
		Installable: len(capability.URLs) > 0 || capability.Release != nil,
	}
	dir := InstallDir(i.Root, capability.Name, capability.Version)
	if _, err := os.Stat(filepath.Join(dir, installedMarker)); err == nil {
		state.Installed = true
		state.Root = dir
	}
	// 内置能力不看安装根：它在随包资源里，必须实际探测到才算"可用"。
	if capability.Bundled {
		if path := i.bundledPath(capability); path != "" {
			state.Installed = true
			state.Binary = path
			state.Root = filepath.Dir(path)
		} else {
			state.Installed = false
		}
	}
	for _, require := range capability.Requires {
		if !i.State(manifest, require).Installed {
			state.MissingRequires = append(state.MissingRequires, require)
		}
	}
	return state
}

// Install 安装一个能力，report 可用来推送进度（可为 nil）。
func (i *Installer) Install(ctx context.Context, manifest *Manifest, name string,
	report func(Progress)) (State, error) {

	emit := func(phase string, bytes, total int64) {
		if report != nil {
			report(Progress{Name: name, Phase: phase, Bytes: bytes, Total: total})
		}
	}
	fail := func(err error) (State, error) {
		if report != nil {
			report(Progress{Name: name, Phase: PhaseFailed, Error: err.Error()})
		}
		return State{Name: name}, err
	}

	capability, ok := manifest.Find(name)
	if !ok {
		return fail(fmt.Errorf("capabilities: 未知名能力 %s", name))
	}
	if capability.Bundled {
		return fail(fmt.Errorf("capabilities: %s 随安装包内置，无需安装", name))
	}
	if err := capability.Validate(); err != nil {
		return fail(err)
	}
	for _, require := range capability.Requires {
		if !i.State(manifest, require).Installed {
			return fail(fmt.Errorf("capabilities: %s 依赖 %s，请先安装它", name, require))
		}
	}

	emit(PhaseResolve, 0, capability.SizeBytes)

	// 下载源优先级：显式 URLs > release 附件。
	// 后者在安装时查"最新稳定版"，所以清单里不需要写死 tag。
	if len(capability.URLs) == 0 && capability.Release != nil {
		url, tag, resolveErr := ResolveReleaseAsset(ctx, i.client(), *capability.Release)
		if resolveErr != nil {
			return fail(resolveErr)
		}
		emit(PhaseResolve, 0, capability.SizeBytes)
		if report != nil {
			report(Progress{Name: name, Phase: PhaseResolve, Bytes: 0, Total: 0})
		}
		capability.URLs = []string{url}
		_ = tag
	}

	tempDir, err := os.MkdirTemp(i.Root, ".install-"+capability.Name+"-*")
	if err != nil {
		return fail(fmt.Errorf("capabilities: 无法创建临时目录：%w", err))
	}
	defer func() { _ = os.RemoveAll(tempDir) }()

	archive := filepath.Join(tempDir, "payload")
	if err := i.download(ctx, capability, archive, emit); err != nil {
		return fail(err)
	}
	if err := verifySHA256(archive, capability.SHA256); err != nil {
		return fail(err)
	}
	emit(PhaseVerify, 0, 0)

	staged := filepath.Join(tempDir, "staged")
	if err := os.MkdirAll(staged, 0o755); err != nil {
		return fail(fmt.Errorf("capabilities: 解包目录创建失败：%w", err))
	}
	emit(PhaseExtract, 0, 0)
	if err := extractArchive(archive, staged); err != nil {
		return fail(err)
	}

	if err := writeMarker(staged, capability); err != nil {
		return fail(err)
	}

	target := InstallDir(i.Root, capability.Name, capability.Version)
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return fail(fmt.Errorf("capabilities: 安装目录创建失败：%w", err))
	}
	_ = os.RemoveAll(target)
	if err := os.Rename(staged, target); err != nil {
		return fail(fmt.Errorf("capabilities: 落盘失败：%w", err))
	}
	emit(PhaseDone, 0, 0)
	return i.State(manifest, name), nil
}

func (i *Installer) download(ctx context.Context, capability Capability, dest string,
	emit func(string, int64, int64)) error {

	var lastErr error
	for _, url := range capability.URLs {
		if strings.HasPrefix(url, "file://") {
			if err := copyLocal(strings.TrimPrefix(url, "file://"), dest); err == nil {
				return nil
			} else {
				lastErr = err
				continue
			}
		}
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			lastErr = err
			continue
		}
		response, err := i.client().Do(request)
		if err != nil {
			lastErr = err
			continue
		}
		if response.StatusCode != http.StatusOK {
			lastErr = fmt.Errorf("capabilities: %s 返回 HTTP %d", url, response.StatusCode)
			_ = response.Body.Close()
			continue
		}
		total := response.ContentLength
		if total <= 0 {
			total = capability.SizeBytes
		}
		err = writeWithProgress(dest, response.Body, total, func(written int64) {
			emit(PhaseDownload, written, total)
		})
		_ = response.Body.Close()
		if err != nil {
			lastErr = err
			continue
		}
		return nil
	}
	if lastErr == nil {
		lastErr = errors.New("capabilities: 没有可用的下载源")
	}
	return fmt.Errorf("capabilities: 下载失败：%w", lastErr)
}

func writeWithProgress(dest string, src io.Reader, total int64, onProgress func(int64)) error {
	file, err := os.Create(dest)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()

	buf := make([]byte, 128<<10)
	var written int64
	lastEmit := time.Now()
	for {
		n, readErr := src.Read(buf)
		if n > 0 {
			if _, err := file.Write(buf[:n]); err != nil {
				return err
			}
			written += int64(n)
			// 限流推送：每 200ms 一次足够，避免刷爆事件队列。
			if onProgress != nil && time.Since(lastEmit) > 200*time.Millisecond {
				onProgress(written)
				lastEmit = time.Now()
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return readErr
		}
	}
	if onProgress != nil {
		onProgress(written)
	}
	_ = total
	return nil
}

func copyLocal(src, dest string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.Create(dest)
	if err != nil {
		return err
	}
	defer func() { _ = out.Close() }()
	_, err = io.Copy(out, in)
	return err
}

// verifySHA256 校验摘要；清单没给摘要时只记录警告不做校验。
func verifySHA256(path, want string) error {
	want = strings.ToLower(strings.TrimSpace(want))
	if want == "" {
		return nil
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	digest := sha256.New()
	if _, err := io.Copy(digest, file); err != nil {
		return err
	}
	got := hex.EncodeToString(digest.Sum(nil))
	if got != want {
		return fmt.Errorf("capabilities: 校验失败（期望 %s，实际 %s）", want, got)
	}
	return nil
}

// extractArchive 支持 zip 与裸文件（裸文件直接落到 staged/payload.bin）。
func extractArchive(archive, staged string) error {
	reader, err := zip.OpenReader(archive)
	if err != nil {
		// 不是 zip：当成单文件能力。
		return copyLocal(archive, filepath.Join(staged, "payload.bin"))
	}
	defer func() { _ = reader.Close() }()

	for _, entry := range reader.File {
		target := filepath.Join(staged, filepath.Clean(entry.Name))
		if !strings.HasPrefix(target, filepath.Clean(staged)+string(os.PathSeparator)) {
			return fmt.Errorf("capabilities: 压缩包路径越界：%s", entry.Name)
		}
		if entry.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		source, err := entry.Open()
		if err != nil {
			return err
		}
		if err := writePlain(target, source); err != nil {
			_ = source.Close()
			return err
		}
		_ = source.Close()
	}
	return nil
}

func writePlain(dest string, src io.Reader) error {
	file, err := os.Create(dest)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	_, err = io.Copy(file, src)
	return err
}

func writeMarker(dir string, capability Capability) error {
	payload, err := json.Marshal(map[string]any{
		"name":         capability.Name,
		"version":      capability.Version,
		"sha256":       capability.SHA256,
		"installed_at": time.Now().UTC().Format(time.RFC3339),
	})
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, installedMarker), payload, 0o644)
}
