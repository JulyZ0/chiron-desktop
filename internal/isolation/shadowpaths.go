package isolation

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
)

// 影子工作区的路径常量。对应 shadow/paths.py。
const (
	// ShadowRootEnv 是覆盖影子根的环境变量。
	ShadowRootEnv = "CHIRON_SHADOW_ROOT"
	// ShadowSafeComponentMaxChars 是安全路径段的长度上限。
	ShadowSafeComponentMaxChars = 80
	// ShadowDefaultComponent 是空值的替代段。
	ShadowDefaultComponent = "default"
	// ShadowProbeName 是写权限探针文件名。
	ShadowProbeName = ".chiron-write-probe"
	// ShadowDigestChars 是安全段冲突时追加的摘要长度。
	ShadowDigestChars = 12
)

// Shadow根校验的错误消息。
const (
	// ShadowRootNotAbsolute 表示根不是绝对路径。
	ShadowRootNotAbsolute = "shadow root must be an absolute path"
	// ShadowRootInsideGit 表示根在项目的 .git 里。
	ShadowRootInsideGit = "shadow root must not be inside the project .git directory"
	// ShadowRootInsideProject 表示根在项目根里。
	ShadowRootInsideProject = "shadow root must not be inside the project root"
)

// unsafeComponentPattern 是安全段里不允许的字符。
//
// 对应 `[^A-Za-z0-9_.-]+`。**允许点号与连字符**：它们在
// 路径段里是合法字符；只挡路径分隔符、空白与通配符。
var unsafeComponentPattern = regexp.MustCompile(`[^A-Za-z0-9_.-]+`)

// shadowScope 承载影子根的作用域值。
//
// 对应两个 ContextVar（`_SCOPE_ROOT` 与 `_LAST_INVALID`）。
type shadowScope struct {
	mu      sync.RWMutex
	root    string
	invalid string
}

var shadowScopeState shadowScope

// SetShadowScopeRoot 设置作用域影子根。
//
// 对应 set_scope_root。**校验失败时清空根并记下原因**：
// 留下一个无效的根会让后续路径拼接产生一个不存在的位置。
//
// 返回归一后的路径（失败时为空串）。
func SetShadowScopeRoot(raw string, resolver ShadowPathResolver) string {
	value := strings.TrimSpace(raw)
	if value == "" {
		shadowScopeState.mu.Lock()
		shadowScopeState.root = ""
		shadowScopeState.mu.Unlock()
		return ""
	}

	problem := ValidateShadowRoot(value, "", resolver)
	if problem != "" {
		shadowScopeState.mu.Lock()
		shadowScopeState.root = ""
		shadowScopeState.invalid = problem
		shadowScopeState.mu.Unlock()
		return ""
	}

	resolved := expandUserPath(value, resolver)
	shadowScopeState.mu.Lock()
	shadowScopeState.root = resolved
	shadowScopeState.mu.Unlock()
	return resolved
}

// LastInvalidShadowRoot 返回上次校验失败的原因。
func LastInvalidShadowRoot() string {
	shadowScopeState.mu.RLock()
	defer shadowScopeState.mu.RUnlock()
	return shadowScopeState.invalid
}

// ShadowPathResolver 是路径解析的注入点。
//
// 注入而不是直接用 `filepath`：让「绝对路径判断」与
// 「符号链接解析」可以在测试里被替换。
type ShadowPathResolver struct {
	// IsAbs 判断路径是否绝对。
	IsAbs func(string) bool
	// EvalSymlinks 解析符号链接（失败时可回退到 Clean）。
	EvalSymlinks func(string) (string, error)
	// HomeDir 是展开 `~` 用的家目录。
	HomeDir string
}

// DefaultShadowPathResolver 返回基于当前工作目录的解析器。
func DefaultShadowPathResolver() ShadowPathResolver {
	home, _ := os.UserHomeDir()
	return ShadowPathResolver{
		IsAbs:        filepath.IsAbs,
		EvalSymlinks: filepath.EvalSymlinks,
		HomeDir:      home,
	}
}

// expandUserPath 展开 `~` 前缀。
func expandUserPath(raw string, resolver ShadowPathResolver) string {
	value := strings.TrimSpace(raw)
	if value == "" {
		return ""
	}
	if value == "~" || strings.HasPrefix(value, "~/") || strings.HasPrefix(value, `~\`) {
		if resolver.HomeDir == "" {
			return filepath.Clean(value)
		}
		value = filepath.Join(resolver.HomeDir, value[1:])
	}
	return filepath.Clean(value)
}

// resolveLoosePath 尽力解析路径，**不要求它存在**。
//
// 对应 Python 的 `Path.resolve()` —— 它默认 `strict=False`：
// 不存在的路径也能解析（尽量解析已存在的前缀）。
//
// 直接用 `filepath.EvalSymlinks` 会在路径不存在时报错，
// 那会让「尚未创建的影子根」被误判为不可解析。
func resolveLoosePath(target string, resolver ShadowPathResolver) (string, error) {
	cleaned := filepath.Clean(target)
	if resolver.EvalSymlinks == nil {
		return cleaned, nil
	}

	// 找到最长的已存在前缀
	remaining := make([]string, 0, 8)
	current := cleaned
	for {
		resolved, err := resolver.EvalSymlinks(current)
		if err == nil {
			for i := len(remaining) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, remaining[i])
			}
			return resolved, nil
		}

		parent := filepath.Dir(current)
		if parent == current {
			// 到了根还是解析不了 —— 这是真的不可解析
			return "", err
		}
		remaining = append(remaining, filepath.Base(current))
		current = parent
	}
}

// isPathInside 判断 child 是否在 parent 之内（含相等）。
//
// 对应 `resolved.relative_to(parent)` 的成功语义。
func isPathInside(child, parent string) bool {
	childClean := strings.ToLower(filepath.Clean(child))
	parentClean := strings.ToLower(filepath.Clean(parent))
	if childClean == parentClean {
		return true
	}
	return strings.HasPrefix(childClean, parentClean+string(filepath.Separator))
}

// ValidateShadowRoot 校验影子根。
//
// 对应 validate_shadow_root。**五道检查**：
//
//  1. 必须是绝对路径
//  2. 必须可解析（符号链接断链 → 报错）
//  3. **不能在项目的 `.git` 里**（会破坏真实仓库）
//  4. **不能在项目根里**（影子必须与真实项目物理分离）
//  5. 必须可创建且可写（探针文件写入）
//
// 第 3 条要先于第 4 条判断：`.git` 也在项目根里，先判 `.git`
// 能给出更精确的原因。
//
// 返回空串表示通过。
func ValidateShadowRoot(raw, projectRoot string, resolver ShadowPathResolver) string {
	value := strings.TrimSpace(raw)
	if value == "" {
		return ""
	}

	candidate := expandUserPath(value, resolver)
	if resolver.IsAbs != nil && !resolver.IsAbs(candidate) {
		return ShadowRootNotAbsolute
	}

	resolved, err := resolveLoosePath(candidate, resolver)
	if err != nil {
		return "shadow root is not resolvable: " + err.Error()
	}

	if strings.TrimSpace(projectRoot) != "" {
		project := expandUserPath(projectRoot, resolver)
		if evaluated, projectErr := resolveLoosePath(project, resolver); projectErr == nil {
			project = evaluated
		}
		// **先判 .git**
		if isPathInside(resolved, filepath.Join(project, ".git")) {
			return ShadowRootInsideGit
		}
		if isPathInside(resolved, project) {
			return ShadowRootInsideProject
		}
	}

	if err := os.MkdirAll(resolved, 0o755); err != nil {
		return "shadow root is not creatable: " + err.Error()
	}

	probe := filepath.Join(resolved, ShadowProbeName)
	if err := os.WriteFile(probe, []byte("ok"), 0o600); err != nil {
		return "shadow root is not writable: " + err.Error()
	}
	if err := os.Remove(probe); err != nil {
		// 删除失败不影响结论：已经证明可写
		_ = err
	}
	return ""
}

// ShadowRootDir 返回影子根目录。
//
// 对应 shadow_root。**三级优先**：作用域 → 环境变量 → 沙箱目录下
// 的 `shadows`。沙箱目录由调用方给出（`sandboxDir`），
// 因为这个包不该知道沙箱布局。
func ShadowRootDir(sandboxDir string, resolver ShadowPathResolver) string {
	shadowScopeState.mu.RLock()
	scoped := shadowScopeState.root
	shadowScopeState.mu.RUnlock()

	if scoped != "" {
		return scoped
	}

	if env := strings.TrimSpace(os.Getenv(ShadowRootEnv)); env != "" {
		return expandUserPath(env, resolver)
	}

	base := sandboxDir
	if base == "" {
		base = "."
	}
	return filepath.Join(base, "shadows")
}

// SafeComponent 归一一个安全的路径段。
//
// 对应 safe_component。**三步**：
//
//  1. 非法字符替换成下划线，截到 80 字符
//  2. 去首尾的 `._-`（避免隐藏文件与上跳）
//  3. **若有任何改动，追加原文摘要**
//
// 第 3 条是关键：`a/b` 与 `a_b` 都会被清洗成 `a_b`，
// 不追加摘要两个不同项目就会共用一个影子目录——
// 那是数据串号。
//
// 摘要用原文的 SHA-256 前 12 位：改动必然改变摘要，
// 未改动则保持原样（幂等）。
func SafeComponent(value string) string {
	raw := strings.TrimSpace(value)
	if raw == "" {
		raw = ShadowDefaultComponent
	}

	cleaned := unsafeComponentPattern.ReplaceAllString(raw, "_")
	runes := []rune(cleaned)
	if len(runes) > ShadowSafeComponentMaxChars {
		cleaned = string(runes[:ShadowSafeComponentMaxChars])
	}
	cleaned = strings.Trim(cleaned, "._-")
	if cleaned == "" {
		cleaned = ShadowDefaultComponent
	}

	if cleaned != raw {
		sum := sha256.Sum256([]byte(raw))
		digest := hex.EncodeToString(sum[:])[:ShadowDigestChars]
		cleaned = cleaned + "-" + digest
	}
	return cleaned
}

// ProjectShadowDir 返回项目的影子目录。
func ProjectShadowDir(shadowRoot, projectID string) string {
	return filepath.Join(shadowRoot, SafeComponent(projectID))
}

// ShadowWorktree 返回项目的影子工作树。
func ShadowWorktree(shadowRoot, projectID string) string {
	return filepath.Join(ProjectShadowDir(shadowRoot, projectID), "worktree")
}

// ShadowMetaPath 返回元数据文件路径。
func ShadowMetaPath(shadowRoot, projectID string) string {
	return filepath.Join(ProjectShadowDir(shadowRoot, projectID), "meta.json")
}

// ShadowManifestPath 返回清单文件路径。
func ShadowManifestPath(shadowRoot, projectID string) string {
	return filepath.Join(ProjectShadowDir(shadowRoot, projectID), "manifest.json")
}

// ShadowJournalDir 返回日志目录路径。
func ShadowJournalDir(shadowRoot, projectID string) string {
	return filepath.Join(ProjectShadowDir(shadowRoot, projectID), "journal")
}

// DescribeShadowRoot 返回影子根的一行描述。
func DescribeShadowRoot(root, projectID string) string {
	if projectID == "" {
		return fmt.Sprintf("shadow root: %s", root)
	}
	return fmt.Sprintf("shadow for %q: %s", projectID, ProjectShadowDir(root, projectID))
}
