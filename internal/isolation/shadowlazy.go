package isolation

import (
	"os"
	"path/filepath"
	"strings"
)

// 影子模式的元数据键。对应 shadow/lazy.py 与 shadow/read_through.py。
const (
	// ShadowMetaModeKey 是模式键。
	ShadowMetaModeKey = "mode"
	// ShadowMetaRealRootKey 是真实根目录键。
	ShadowMetaRealRootKey = "real_root"
)

// ShadowLazyShellDenial 是懒拷贝模式下的命令拒绝话术。
//
// 对应 `shell_denial` 的返回值。**三处要点**：
//
//  1. 说明**为什么**会假失败：未物化的文件对外部命令看起来不存在
//  2. 给出**具体动作**：点「物化全部文件」，并说了耗时（6–9 s）
//  3. 给出**替代方案**：改用文件工具读写
//
// 只说「此操作被拒绝」会让用户不知道下一步做什么。而「6–9 s」
// 这个具体数字让用户能判断值不值得等。
const ShadowLazyShellDenial = "shadow_lazy_shell: " +
	"这个影子是懒拷贝模式（文件按需读取，未物化到磁盘），" +
	"外部命令会把未物化的文件当成不存在，跑构建/测试会得到假失败。" +
	"请先在影子工具栏点「物化全部文件」（6–9 s），或改用文件工具读写。"

// ShadowTryIsLazy 判断一份影子元数据是否是懒拷贝模式。
//
// 对应 `is_lazy`：`str((meta or {}).get("mode") or MODE_FULL) == MODE_LAZY`。
//
// **三处细节**：
//
//  1. `meta` 为 nil 时当作空表
//  2. **`mode` 缺失或为假值（`""`、`0`）时回落到 `full`**——
//     缺省模式是「已物化」
//  3. **大小写敏感**：`"LAZY"` 不等于 `"lazy"`，会被当成非懒模式
//
// 第 3 条不是疏忽：模式名是内部约定的字面量，不做大小写归一
// 能及早暴露拼写错误（否则 `"Lazy"` 会静默生效，而写错成
// `"lazzy"` 时又不生效，两种错误要求不同的排查方向）。
func ShadowTryIsLazy(meta map[string]any) bool {
	if meta == nil {
		return false
	}
	mode := shadowModeText(meta[ShadowMetaModeKey])
	if mode == "" {
		mode = ShadowLazyModeFull
	}
	return mode == ShadowLazyModeLazy
}

// shadowModeText 把模式值转成字符串。
//
// 复刻 Python 的 `str(value)`，但**对 nil 与假值返回空串**，
// 让调用方走「回落 full」的分支。
func shadowModeText(value any) string {
	switch typed := value.(type) {
	case nil:
		return ""
	case string:
		return typed
	case bool:
		if typed {
			return "true"
		}
		return "false"
	case int:
		if typed == 0 {
			// **`0 or "full"` 在 Python 里是 "full"**
			return ""
		}
		return shadowIntText(typed)
	case int64:
		if typed == 0 {
			return ""
		}
		return shadowIntText(int(typed))
	case float64:
		if typed == 0 {
			return ""
		}
		return "float"
	default:
		return ""
	}
}

// shadowIntText 把整数转成字符串。
func shadowIntText(value int) string {
	if value == 0 {
		return "0"
	}
	negative := value < 0
	if negative {
		value = -value
	}
	digits := make([]byte, 0, 8)
	for value > 0 {
		digits = append([]byte{byte('0' + value%10)}, digits...)
		value /= 10
	}
	if negative {
		return "-" + string(digits)
	}
	return string(digits)
}

// ShadowIsMaterialized 判断影子是否已物化。
//
// 对应 `materialized`：`not is_lazy(meta)`。
//
// 注意语义：**「不是懒模式」就等于「已物化」**。这个二元划分
// 是刻意的——影子只有这两种状态，不存在「部分物化」。
func ShadowIsMaterialized(meta map[string]any) bool {
	return !ShadowTryIsLazy(meta)
}

// ShadowRealOf 取出影子的真实根目录。
//
// 对应 `real_of`。返回 `("", false)` 表示没有真实根。
//
// `real_root` 做 `strip()`：元数据里的值可能带空白（从配置读到
// 的字符串常带尾随空格）。
func ShadowRealOf(meta map[string]any) (string, bool) {
	if meta == nil {
		return "", false
	}
	raw := shadowRawText(meta[ShadowMetaRealRootKey])
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false
	}
	return trimmed, true
}

// shadowRawText 把值转成字符串，nil 变空串。
func shadowRawText(value any) string {
	if value == nil {
		return ""
	}
	if text, ok := value.(string); ok {
		return text
	}
	return shadowIntOrText(value)
}

// shadowIntOrText 处理非字符串的文本转换。
func shadowIntOrText(value any) string {
	switch typed := value.(type) {
	case int:
		return shadowIntText(typed)
	case int64:
		return shadowIntText(int(typed))
	case float64:
		return "value"
	case bool:
		if typed {
			return "true"
		}
		return "false"
	default:
		return ""
	}
}

// ShadowFallbackFor 返回读穿透的回退根。
//
// 对应 `fallback_for`。**三支**：
//
//	非懒模式  → 无回退（文件都在 worktree 里）
//	懒模式有真实根 → 真实根
//	懒模式无真实根 → 无回退
//
// 非懒模式返回 nil 是核心：已物化的影子里每个文件都在 worktree
// 里有副本，穿透到真实根只会读到**未经影子修改的旧内容**。
func ShadowFallbackFor(meta map[string]any) (string, bool) {
	if !ShadowTryIsLazy(meta) {
		return "", false
	}
	return ShadowRealOf(meta)
}

// ---------- 命令拒绝 ----------

// ShouldDenyLazyShell 判断是否该拒绝一条外部命令。
//
// 对应 `shell_denial` 里的三段判定。**三道，全满足才拒**：
//
//  1. 当前有影子根（`shadow_root` 非空）
//  2. **有项目 ID**（否则加载不到元数据）
//  3. 该项目的影子是懒模式
//
// 第 2 道容易被忽略：没有项目 ID 时元数据无从查起，而「查不到
// 元数据」不等于「不是懒模式」——保守的选择是**不拒绝**，
// 因为误拒一条正常命令比放行一条会假失败的命令更糟。
//
// 返回 `("", false)` 表示不拒绝。
func ShouldDenyLazyShell(shadowRoot, projectID string,
	meta map[string]any, hasMeta bool) (string, bool) {

	if strings.TrimSpace(shadowRoot) == "" {
		return "", false
	}
	if strings.TrimSpace(projectID) == "" {
		return "", false
	}
	if !hasMeta || meta == nil {
		return "", false
	}
	if !ShadowTryIsLazy(meta) {
		return "", false
	}
	return ShadowLazyShellDenial, true
}

// ---------- 读穿透 ----------

// ShadowReadRoots 计算读操作该用哪些根。
//
// 对应 `read_roots`。**四支**：
//
//	无元数据 / 非懒模式   → (worktreeRoot, 无回退)
//	`real_root` 为空      → 同上
//	**真实根不是目录**    → 同上
//	否则                  → (worktreeRoot, 真实根)
//
// 第 3 道是必要的：元数据里记着一个已被删除的目录时，穿透过去
// 只会得到「路径不存在」。退回只读 worktree 至少还能读到已物化
// 的那部分。
func ShadowReadRoots(worktreeRoot string, meta map[string]any) (string, string, bool) {
	realRoot, hasReal := ShadowFallbackFor(meta)
	if !hasReal {
		return worktreeRoot, "", false
	}

	info, err := os.Stat(realRoot)
	if err != nil || !info.IsDir() {
		return worktreeRoot, "", false
	}
	return worktreeRoot, realRoot, true
}

// ResolveShadowRead 决定一个读路径该落到哪儿。
//
// 对应 `resolve_read`。**五个返回点，四处退回原路径**：
//
//  1. 无回退            → path
//  2. **path 存在**     → path（已物化的优先读 worktree）
//  3. 算不出相对路径    → path
//  4. **回退侧存在**    → 回退侧路径
//  5. 否则              → path
//
// 第 2 步是这个函数的核心：worktree 里**已物化**的文件优先。
// 它可能已被影子里的编辑改过，而真实根里是旧内容。
//
// 第 3 步的判据是「path 在 worktreeRoot 之下」。算不出就退回——
// 一个不在影子里的路径不该被穿透到别处。
//
// **所有异常都退回原路径**：那是**安全的缺省**。返回一个我们
// 确认不了的路径，比返回一个可能指向影子外的路径要安全。
func ResolveShadowRead(path, worktreeRoot, fallback string, hasFallback bool) string {
	if !hasFallback {
		return path
	}

	// **已物化的优先**
	if _, err := os.Stat(path); err == nil {
		return path
	}

	relative, ok := shadowRelativeTo(path, worktreeRoot)
	if !ok {
		return path
	}

	candidate := filepath.Join(fallback, relative)
	if _, err := os.Stat(candidate); err == nil {
		return candidate
	}
	return path
}

// shadowRelativeTo 算 path 相对 root 的路径。
//
// 对应 `path.resolve().relative_to(worktree_root.resolve())`。
// **两边都解析符号链接**——只在字符串层面算会让 `link/x` 与
// `real/x` 看起来不同。
//
// 返回 `("", false)` 表示 path 不在 root 之下（对应 Python 的
// `ValueError`）。
func shadowRelativeTo(path, root string) (string, bool) {
	resolvedPath, err := shadowResolve(path)
	if err != nil {
		return "", false
	}
	resolvedRoot, err := shadowResolve(root)
	if err != nil {
		return "", false
	}

	relative, err := filepath.Rel(resolvedRoot, resolvedPath)
	if err != nil {
		return "", false
	}
	if relative == ".." {
		return "", false
	}
	if strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return "", false
	}
	return relative, true
}

// shadowResolve 解析一个路径到绝对的真实路径。
//
// **必须处理「路径不存在」**——而那正是需要穿透的情形。
//
// `filepath.EvalSymlinks` 是全有或全无的：路径最末一段
// 不存在就整个失败。而 `Path.resolve()` 会解析已存在的部分。
//
// 我第一版直接返回错误，于是 `ResolveShadowRead` 在「文件尚未
// 物化」时走不到穿透分支——**而未物化正是穿透存在的唯一理由**。
//
// 修法是逐级向上找第一个存在的祖先，解析它，再把剩余部分
// 拼回去。这与 `internal/skill/store.go` 的 `resolveForContainment`
// 是**同一个修法的第二份实现**——如果出现第三份，该提取成
// 共享函数。
func shadowResolve(path string) (string, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(absolute); err == nil {
		return resolved, nil
	}

	// **逐级向上**
	remainder := make([]string, 0, 8)
	current := absolute
	for {
		parent := filepath.Dir(current)
		if parent == current {
			break
		}
		remainder = append([]string{filepath.Base(current)}, remainder...)
		current = parent

		resolved, err := filepath.EvalSymlinks(current)
		if err != nil {
			continue
		}
		parts := make([]string, 0, len(remainder)+1)
		parts = append(parts, resolved)
		parts = append(parts, remainder...)
		return filepath.Join(parts...), nil
	}

	return filepath.Clean(absolute), nil
}

// ResolveShadowListRoots 返回列目录时该看哪些根。
//
// 对应 `resolve_list_roots`。**三支**：
//
//	有回退  → [worktree, 回退]
//	无回退  → [worktree]
//
// **顺序有意义**：worktree 在前，回退在后。调用方按顺序列出，
// 同名条目在工作区（可能已修改）比在真实根（旧内容）更该被看到。
func ResolveShadowListRoots(worktreeRoot string, meta map[string]any) []string {
	_, fallback, hasFallback := ShadowReadRoots(worktreeRoot, meta)
	if !hasFallback {
		return []string{worktreeRoot}
	}
	return []string{worktreeRoot, fallback}
}

// ---------- 描述 ----------

// DescribeShadowReadMode 返回影子读模式的一行描述。
func DescribeShadowReadMode(meta map[string]any) string {
	if !ShadowTryIsLazy(meta) {
		return "shadow read: full (worktree only)"
	}
	_, hasReal := ShadowRealOf(meta)
	if !hasReal {
		return "shadow read: lazy (no real root, worktree only)"
	}
	return "shadow read: lazy (worktree + real root)"
}

// DescribeShadowReadResolution 返回一次读解析的一行描述。
//
// **不含路径内容**：只报落到了哪一侧。
func DescribeShadowReadResolution(originalPath, resolvedPath string) string {
	if originalPath == resolvedPath {
		return "shadow read: worktree"
	}
	return "shadow read: through to real root"
}
