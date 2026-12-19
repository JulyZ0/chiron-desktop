package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/execwin"
)

// 插件安装的限制。安装是不可信输入进入本机文件系统，
// 所有限制都是 fail-closed：宁可拒绝，也不装一个半成品。
const (
	pluginMaxFiles      = 10000
	pluginMaxFileBytes  = 20 << 20
	pluginMaxTotalBytes = 200 << 20
	pluginCloneTimeout  = 5 * time.Minute
)

var (
	// ErrGitMissing 表示系统里没有可用的 git。
	ErrGitMissing = errors.New("git is not installed")
	// ErrPluginExists 表示目标目录已存在，安装器不覆盖。
	ErrPluginExists = errors.New("plugin already installed")
	// ErrInvalidPluginSource 表示来源或插件目录不合法。
	ErrInvalidPluginSource = errors.New("invalid plugin source")
)

// InstallRequest 是一次插件安装请求。
type InstallRequest struct {
	// Source 是 git URL 或本地目录。
	Source string
	// Name 是安装目录名；为空时从来源推导。
	Name string
	// Root 是插件根；为空时用 UserZcodeRoot()。
	Root string
}

// InstallResult 是安装结果。
type InstallResult struct {
	Name    string
	Path    string
	SHA256  string
	Package ZcodePackage
}

// InstallPlugin 从 git URL 或本地目录安装一个 zcode 插件包。
//
// 流程：先落到 root 下的临时目录 → 拒绝符号链接/超大包 →
// 校验至少有一个插件入口 → 计算树哈希 → 原子改名到 root/<name>
// → 更新 root/manifest.json 单清单。任何一步失败都不会留下半装状态。
func InstallPlugin(ctx context.Context, request InstallRequest) (InstallResult, error) {
	source := strings.TrimSpace(request.Source)
	if source == "" {
		return InstallResult{}, fmt.Errorf("%w: source is required", ErrInvalidPluginSource)
	}
	name := strings.TrimSpace(request.Name)
	if name == "" {
		name = nameFromSource(source)
	}
	if !validPluginName(name) {
		return InstallResult{}, fmt.Errorf("%w: invalid plugin name %q", ErrInvalidPluginSource, name)
	}

	root := strings.TrimSpace(request.Root)
	if root == "" {
		root = UserZcodeRoot()
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return InstallResult{}, fmt.Errorf("create plugin root: %w", err)
	}
	target := filepath.Join(root, name)
	if _, err := os.Stat(target); err == nil {
		return InstallResult{}, fmt.Errorf("%w: %s", ErrPluginExists, target)
	} else if !errors.Is(err, os.ErrNotExist) {
		return InstallResult{}, err
	}

	staging, err := os.MkdirTemp(root, ".staging-"+name+"-")
	if err != nil {
		return InstallResult{}, err
	}
	defer func() { _ = os.RemoveAll(staging) }()
	workDir := filepath.Join(staging, name)

	if isGitSource(source) {
		if err := cloneGitSource(ctx, source, workDir); err != nil {
			return InstallResult{}, err
		}
	} else if err := copyPluginTree(source, workDir); err != nil {
		return InstallResult{}, err
	}

	meta, err := inspectPluginTree(workDir)
	if err != nil {
		return InstallResult{}, err
	}
	hash, err := ZcodeTreeHash(workDir)
	if err != nil {
		return InstallResult{}, fmt.Errorf("hash plugin: %w", err)
	}

	if err := os.Rename(workDir, target); err != nil {
		return InstallResult{}, fmt.Errorf("move plugin into place: %w", err)
	}
	if err := upsertZcodeManifest(root, name, hash, meta); err != nil {
		_ = os.RemoveAll(target)
		return InstallResult{}, err
	}
	ResetZcodeCache()

	pkg := ZcodePackage{
		Name:          name,
		Version:       meta.Version,
		License:       meta.License,
		LicenseStatus: ZcodeLicenseOK,
		Tier:          ZcodeDefaultTier,
		Path:          target,
		Skills:        meta.Skills,
		Commands:      meta.Commands,
		MCP:           meta.MCP,
		UI:            meta.UI,
		SHA256:        hash,
		RelativePath:  name,
	}
	return InstallResult{Name: name, Path: target, SHA256: hash, Package: pkg}, nil
}

type pluginMeta struct {
	Version  string
	License  string
	Skills   string
	Commands string
	MCP      map[string]any
	UI       map[string]any
}

// isGitSource 判断来源是不是 git URL。
//
// **http(s) 一律按 git 处理**：用户要的是「git 直装」，
// 不带 .git 后缀的仓库地址也必须能用。file:// 明确拒绝，
// 本地目录走 copyPluginTree。
func isGitSource(source string) bool {
	lower := strings.ToLower(source)
	if strings.HasPrefix(lower, "file://") {
		return true
	}
	if strings.HasPrefix(lower, "git@") || strings.HasPrefix(lower, "ssh://") {
		return true
	}
	return strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "http://")
}

func cloneGitSource(ctx context.Context, source, target string) error {
	if strings.HasPrefix(strings.ToLower(source), "file://") {
		return fmt.Errorf("%w: file:// sources are not allowed", ErrInvalidPluginSource)
	}
	if _, err := exec.LookPath("git"); err != nil {
		return ErrGitMissing
	}
	cloneCtx, cancel := context.WithTimeout(ctx, pluginCloneTimeout)
	defer cancel()
	command := execwin.Hide(exec.CommandContext(cloneCtx, "git", "clone", "--depth", "1", "--", source, target))
	// 不允许 git 在后台交互式要凭据；私有仓库失败就失败。
	command.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	output, err := command.CombinedOutput()
	if err != nil {
		return fmt.Errorf("git clone failed: %w: %s", err, strings.TrimSpace(string(output)))
	}
	_ = os.RemoveAll(filepath.Join(target, ".git"))
	return nil
}

// copyPluginTree 复制本地插件目录。
//
// 拒绝符号链接与特殊文件：安装目录随后会被加载为可执行/可读内容，
// 一个指向仓库外的链接等于把任意文件带进来。
func copyPluginTree(source, target string) error {
	info, err := os.Stat(source)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidPluginSource, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("%w: source is not a directory", ErrInvalidPluginSource)
	}

	files := 0
	total := int64(0)
	return filepath.WalkDir(source, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		relative, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		if relative == "." {
			return os.MkdirAll(target, 0o755)
		}
		if entry.IsDir() {
			if entry.Name() == ".git" {
				return filepath.SkipDir
			}
			return os.MkdirAll(filepath.Join(target, relative), 0o755)
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: symlink %s is not allowed", ErrInvalidPluginSource, relative)
		}
		if !entry.Type().IsRegular() {
			return fmt.Errorf("%w: special file %s is not allowed", ErrInvalidPluginSource, relative)
		}

		files++
		if files > pluginMaxFiles {
			return fmt.Errorf("%w: too many files", ErrInvalidPluginSource)
		}
		fileInfo, err := entry.Info()
		if err != nil {
			return err
		}
		if fileInfo.Size() > pluginMaxFileBytes {
			return fmt.Errorf("%w: file %s is too large", ErrInvalidPluginSource, relative)
		}
		total += fileInfo.Size()
		if total > pluginMaxTotalBytes {
			return fmt.Errorf("%w: plugin is too large", ErrInvalidPluginSource)
		}
		return copyPluginFile(path, filepath.Join(target, relative), fileInfo.Mode().Perm())
	})
}

func copyPluginFile(source, target string, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()

	out, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

// inspectPluginTree 校验插件入口并读取可选元数据。
func inspectPluginTree(directory string) (pluginMeta, error) {
	meta := pluginMeta{}
	found := false

	for _, name := range []string{"plugin.json", "zcode.json"} {
		payload, err := os.ReadFile(filepath.Join(directory, name))
		if err != nil {
			continue
		}
		var object map[string]any
		if json.Unmarshal(payload, &object) != nil {
			continue
		}
		found = true
		if text := pluginStringField(object, "version"); text != "" {
			meta.Version = text
		}
		if text := pluginStringField(object, "license"); text != "" {
			meta.License = text
		}
		if text := pluginStringField(object, "skills"); text != "" {
			meta.Skills = text
		}
		if text := pluginStringField(object, "commands"); text != "" {
			meta.Commands = text
		}
		if nested, ok := object["mcp"].(map[string]any); ok {
			meta.MCP = nested
		}
		if nested, ok := object["ui"].(map[string]any); ok {
			meta.UI = nested
		}
	}

	if info, err := os.Stat(filepath.Join(directory, "skills")); err == nil && info.IsDir() {
		found = true
		if meta.Skills == "" {
			meta.Skills = "skills"
		}
	}
	if info, err := os.Stat(filepath.Join(directory, "commands")); err == nil && info.IsDir() {
		found = true
		if meta.Commands == "" {
			meta.Commands = "commands"
		}
	}
	if info, err := os.Stat(filepath.Join(directory, ZcodeManifestName)); err == nil && !info.IsDir() {
		found = true
	}
	if meta.MCP != nil || meta.UI != nil {
		found = true
	}
	if !found {
		return pluginMeta{}, fmt.Errorf(
			"%w: no skills/, commands/, plugin.json or manifest.json", ErrInvalidPluginSource)
	}
	if meta.Version == "" {
		meta.Version = "0.0.0"
	}
	if meta.License == "" {
		meta.License = "unknown"
	}
	return meta, nil
}

func pluginStringField(object map[string]any, key string) string {
	text, _ := object[key].(string)
	return strings.TrimSpace(text)
}

// upsertZcodeManifest 维护 root/manifest.json 单清单。
//
// 同名条目替换而不是追加：重复安装同名插件（例如本地目录改名）
// 会让 LoadZcodePackages 返回两份同名包。
func upsertZcodeManifest(root, name, hash string, meta pluginMeta) error {
	path := filepath.Join(root, ZcodeManifestName)
	document := map[string]any{"schema_version": ZcodeSchemaVersion, "plugins": []any{}}
	if payload, err := os.ReadFile(path); err == nil {
		var parsed map[string]any
		if json.Unmarshal(payload, &parsed) == nil && parsed != nil {
			document = parsed
		}
	}
	document["schema_version"] = ZcodeSchemaVersion

	entries, _ := document["plugins"].([]any)
	entry := map[string]any{
		"name":           name,
		"version":        meta.Version,
		"license":        meta.License,
		"license_status": ZcodeLicenseOK,
		"path":           name,
		"sha256":         hash,
	}
	if meta.Skills != "" {
		entry["skills"] = meta.Skills
	}
	if meta.Commands != "" {
		entry["commands"] = meta.Commands
	}
	if meta.MCP != nil {
		entry["mcp"] = meta.MCP
	}
	if meta.UI != nil {
		entry["ui"] = meta.UI
	}

	replaced := false
	for index, raw := range entries {
		object, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if existing, _ := object["name"].(string); existing == name {
			entries[index] = entry
			replaced = true
			break
		}
	}
	if !replaced {
		entries = append(entries, entry)
	}
	document["plugins"] = entries

	payload, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		return err
	}
	temp, err := os.CreateTemp(root, ".manifest-*.json")
	if err != nil {
		return err
	}
	tempName := temp.Name()
	if _, err := temp.Write(payload); err != nil {
		_ = temp.Close()
		_ = os.Remove(tempName)
		return err
	}
	if err := temp.Close(); err != nil {
		_ = os.Remove(tempName)
		return err
	}
	if err := os.Rename(tempName, path); err != nil {
		_ = os.Remove(tempName)
		return err
	}
	return nil
}

func validPluginName(name string) bool {
	if len(name) == 0 || len(name) > 64 {
		return false
	}
	for index, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9',
			r == '-', r == '_', r == '.':
		default:
			return false
		}
		if index == 0 && (r == '.' || r == '-') {
			return false
		}
	}
	return name != "." && name != ".."
}

func nameFromSource(source string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(source), "/\\")
	if index := strings.LastIndexAny(trimmed, "/\\:"); index >= 0 {
		trimmed = trimmed[index+1:]
	}
	return strings.TrimSuffix(trimmed, ".git")
}
