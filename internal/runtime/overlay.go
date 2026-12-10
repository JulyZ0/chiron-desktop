package runtime

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
)

// 环境注入（R1–R7，见 docs/plans.md §5.6.1）。
//
// **不碰白名单**：`tools.SandboxedEnv` 的 envAllowlist 只决定"从宿主继承什么"，
// 它是安全边界，一个字段都不放宽。本文件做的是另一件事——
// 在**已经过滤好的 env 之上**叠加"我们自己生成的受信值"。
// 两者的区别很关键：白名单放宽会让宿主任意变量漏进沙箱；
// overlay 只添加我们来路明确、且路径已经过 R1 校验的值。

// RuntimeLocation 是一个已解析、已安装的运行时。
type RuntimeLocation struct {
	Kind     Kind
	Version  string
	RootDir  string   // 运行时根（含 Root 那一层）
	Entry    string   // 入口可执行文件绝对路径
	PathDirs []string // 需要前置到 PATH 的绝对目录
	// Env 是该运行时要求的变量（值里可以含 `{root}` 占位）。
	Env map[string]string
}

// EnvLocation 是一个派生环境（venv / npm-global）。
type EnvLocation struct {
	Kind Kind
	// Dir 是环境根目录（venv 的父目录或 venv 本身）。
	Dir string
	// BinDirs 是需要前置到 PATH 的目录（`Scripts` / `bin`）。
	BinDirs []string
	// Variables 是该环境要求的变量（VIRTUAL_ENV 等，值可含 `{env}`）。
	Variables map[string]string
}

// ShadowEntry 记录"同名可执行文件被前者遮蔽"。
//
// 为什么要记录：混合语言项目里若两个 kind 都提供 `python`，
// agent 只会看到 PATH 里第一个。不告诉它"后面还有一个"，
// 它会把"版本不对"误判成"装错了"。
type ShadowEntry struct {
	Name     string
	Winner   string
	Shadowed string
}

// Overlay 是叠加到沙箱 env 上的一组值。
type Overlay struct {
	// Env 是要写入的变量（已展开占位）。
	Env map[string]string
	// PathDirs 要**前置**到 PATH 的目录（顺序即优先级）。
	PathDirs []string
	// Shadowed 是同名冲突记录。
	Shadowed []ShadowEntry
	// Cleared 是明确要清掉的变量（破坏可复现性的那些）。
	Cleared []string
}

// IsEmpty 判断是否为空 overlay（用于"未绑定 profile"的恒等路径）。
func (o Overlay) IsEmpty() bool {
	return len(o.Env) == 0 && len(o.PathDirs) == 0 && len(o.Cleared) == 0
}

// OverlayOptions 是构造 overlay 的输入。
type OverlayOptions struct {
	// Runtimes 按**声明顺序**排列，决定 PATH 优先级。
	Runtimes []RuntimeLocation
	// Envs 是派生环境（venv 等）。
	Envs []EnvLocation
	// RuntimesRoot、EnvsRoot 是受信根：overlay 里任何路径必须落在其中之一（R1）。
	RuntimesRoot string
	EnvsRoot     string
	// WritableDir 是可写目录（工作区或 env 目录），用于重定向缓存（R3）。
	WritableDir string
	// ExtraEnv 是调用方额外想加的变量（仍会做路径校验）。
	ExtraEnv map[string]string
}

// 会被**主动清掉**的变量。
//
// 这些变量能劫持子进程的模块/插件加载路径（PYTHONPATH 之类），
// 保留它们等于把沙箱边界打穿。当前 `tools.SandboxedEnv` 已经在剥离，
// overlay **不把它们加回来**——这里列出来是为了让"我们不重新引入"这件事可测。
var clearedByOverlay = []string{
	"PYTHONPATH", "PYTHONHOME", "PYTHONSTARTUP",
	"NODE_PATH", "NODE_OPTIONS",
	"JAVA_TOOL_OPTIONS", "_JAVA_OPTIONS", "CLASSPATH",
}

// BuildOverlay 构造 overlay，并做 R1 校验。
//
// 校验失败**整体拒绝**（fail-closed）：一个越界路径就说明调用方给了错的输入，
// 此时"部分注入"会让命令跑在半个环境里，比直接失败更难查。
func BuildOverlay(opt OverlayOptions) (Overlay, error) {
	overlay := Overlay{Env: map[string]string{}, Cleared: append([]string(nil), clearedByOverlay...)}

	trusted := func(path string) bool {
		return IsWithin(opt.RuntimesRoot, path) || IsWithin(opt.EnvsRoot, path)
	}
	checkDir := func(label, path string) error {
		if strings.TrimSpace(path) == "" {
			return fmt.Errorf("%s 路径为空", label)
		}
		if !trusted(path) {
			return fmt.Errorf("%s 路径不在受信根内（要求 ∈ %s 或 %s）：%s",
				label, opt.RuntimesRoot, opt.EnvsRoot, path)
		}
		if !dirExists(path) {
			return fmt.Errorf("%s 目录不存在：%s", label, path)
		}
		return nil
	}

	// 1) 运行时：PATH 目录 + 它们声明的变量
	for _, location := range opt.Runtimes {
		if _, err := ParseKind(string(location.Kind)); err != nil {
			return Overlay{}, err
		}
		if strings.TrimSpace(location.Entry) != "" {
			if !trusted(location.Entry) {
				return Overlay{}, fmt.Errorf("%s %s 的入口不在受信根内：%s",
					location.Kind, location.Version, location.Entry)
			}
			if !fileExists(location.Entry) {
				return Overlay{}, fmt.Errorf("%s %s 的入口不存在：%s",
					location.Kind, location.Version, location.Entry)
			}
		}
		for _, dir := range location.PathDirs {
			if err := checkDir(fmt.Sprintf("%s %s 的 PATH 目录", location.Kind, location.Version), dir); err != nil {
				return Overlay{}, err
			}
			overlay.PathDirs = append(overlay.PathDirs, dir)
		}
		keys := make([]string, 0, len(location.Env))
		for key := range location.Env {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			value := expandPlaceholders(location.Env[key], map[string]string{
				"root":  location.RootDir,
				"entry": location.Entry,
			})
			overlay.Env[key] = value
		}
	}

	// 2) 派生环境：bin 目录 + 变量
	for _, env := range opt.Envs {
		for _, dir := range env.BinDirs {
			if err := checkDir(fmt.Sprintf("%s 环境的 bin 目录", env.Kind), dir); err != nil {
				return Overlay{}, err
			}
			overlay.PathDirs = append(overlay.PathDirs, dir)
		}
		keys := make([]string, 0, len(env.Variables))
		for key := range env.Variables {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			overlay.Env[key] = expandPlaceholders(env.Variables[key], map[string]string{
				"env": env.Dir,
			})
		}
	}

	// 3) 写入重定向（R3）：包管理器默认会往 runtime 目录或用户主目录写，
	//    两者都不该发生在共享/受限环境里。
	if strings.TrimSpace(opt.WritableDir) != "" {
		if !IsWithin(opt.EnvsRoot, opt.WritableDir) && !IsWithin(opt.RuntimesRoot, opt.WritableDir) {
			// WritableDir 通常是工作区，不在两个根下也允许——但必须是绝对路径。
			if !filepath.IsAbs(opt.WritableDir) {
				return Overlay{}, fmt.Errorf("可写目录必须是绝对路径：%s", opt.WritableDir)
			}
		}
		for _, key := range []string{
			"NPM_CONFIG_PREFIX", "NPM_CONFIG_CACHE",
			"PIP_CACHE_DIR", "UV_CACHE_DIR", "UV_PYTHON_INSTALL_DIR",
		} {
			if _, exists := overlay.Env[key]; exists {
				continue
			}
			overlay.Env[key] = filepath.Join(opt.WritableDir, envCacheDirName(key))
		}
	}

	// 4) 调用方额外变量（同样做路径校验：凡看起来像路径的都必须在受信根内）
	for key, value := range opt.ExtraEnv {
		if looksLikePath(value) && !trusted(value) {
			return Overlay{}, fmt.Errorf("额外变量 %s 的值不在受信根内：%s", key, value)
		}
		overlay.Env[key] = value
	}

	// 5) 同名冲突检测（S5）：PATH 目录里的可执行文件名重名要可见。
	overlay.Shadowed = detectShadowed(overlay.PathDirs)

	return overlay, nil
}

// Apply 把 overlay 叠加到基础 env 上，返回新 map（不改动入参）。
//
// 语义要点：
//
//	PATH **前置**（不是追加）：运行时必须优先于宿主 PATH，否则"装了却用系统的"
//	其余变量覆盖基础值：我们生成的受信值优先于继承值
//	Cleared 里的变量被删除：即使基础 env 里有，也不让它活下去
func Apply(base map[string]string, overlay Overlay) map[string]string {
	out := make(map[string]string, len(base)+len(overlay.Env)+1)
	for key, value := range base {
		out[key] = value
	}
	for _, key := range overlay.Cleared {
		delete(out, key)
	}
	for key, value := range overlay.Env {
		out[key] = value
	}
	if len(overlay.PathDirs) > 0 {
		existing := strings.TrimSpace(out["PATH"])
		parts := make([]string, 0, len(overlay.PathDirs)+1)
		parts = append(parts, overlay.PathDirs...)
		if existing != "" {
			parts = append(parts, existing)
		}
		out["PATH"] = strings.Join(parts, string(filepath.ListSeparator))
	}
	// overlay 显式添加的变量不该被 Cleared 再删一遍（顺序已保证，这里只防御）
	return out
}

// expandPlaceholders 展开 `{root}` / `{env}` 这类占位。
//
// 不用 text/template：只有两三个固定占位，模板引擎会让人误以为支持表达式。
func expandPlaceholders(value string, replacements map[string]string) string {
	out := value
	for key, replacement := range replacements {
		out = strings.ReplaceAll(out, "{"+key+"}", replacement)
	}
	return out
}

// envCacheDirName 把变量名映射成目录名（`NPM_CONFIG_PREFIX` → `npm-prefix`）。
func envCacheDirName(key string) string {
	trimmed := strings.ToLower(strings.TrimSuffix(key, "_DIR"))
	trimmed = strings.TrimSuffix(trimmed, "_PREFIX")
	trimmed = strings.ReplaceAll(trimmed, "_config_", "-")
	trimmed = strings.ReplaceAll(trimmed, "_", "-")
	return strings.Trim(trimmed, "-")
}

// looksLikePath 粗判一个值是否像路径（用于 ExtraEnv 的校验）。
func looksLikePath(value string) bool {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return false
	}
	if filepath.IsAbs(trimmed) {
		return true
	}
	return strings.Contains(trimmed, "\\") || strings.Contains(trimmed, "/")
}

// detectShadowed 检查 PATH 目录里是否有同名可执行文件。
//
// 只看 `.exe` 与无扩展名的（Windows 上 `python` / `python.exe` 都算）。
// 目录不可读时跳过：这里是为了**提示**冲突，不是安全校验。
func detectShadowed(dirs []string) []ShadowEntry {
	seen := map[string]string{}
	var shadowed []ShadowEntry
	for _, dir := range dirs {
		entries, err := osReadDirNames(dir)
		if err != nil {
			continue
		}
		for _, name := range entries {
			base := strings.ToLower(name)
			if !strings.HasSuffix(base, ".exe") && strings.Contains(base, ".") {
				continue
			}
			if winner, ok := seen[base]; ok {
				if winner == dir {
					continue
				}
				shadowed = append(shadowed, ShadowEntry{
					Name: base, Winner: winner, Shadowed: dir,
				})
				continue
			}
			seen[base] = dir
		}
	}
	sort.Slice(shadowed, func(a, b int) bool { return shadowed[a].Name < shadowed[b].Name })
	return shadowed
}
