// Package pathresolve 提供「解析符号链接、失败时解析已存在的前缀」的路径归一。
//
// 这个包存在的理由：`filepath.EvalSymlinks` 是**全有或全无**的——路径
// 最后一段不存在就整个失败。而安全判定需要的语义是「解析已存在的部分」：
// 一条不存在的 `base/link/newdir` 里 `link` 可能是指向根外的符号链接，
// 纯字符串的 `Abs` 会让包含检查误判为「在根内」。
//
// 这个修法在本仓曾有四份独立实现：
//
//	skill/store.go            resolveForContainment
//	isolation/shadowlazy.go   shadowResolve
//	subagent/scheduler.go     resolveExistingPrefix
//	shell/device/roots.go     resolveExistingDirPrefix
//
// 前三份是同一个逻辑的两个变体（接受相对路径 / 接受绝对路径），第四份
// 是第二个变体的复制。四份在语义上已经一致，提取是纯重构。
package pathresolve

import "path/filepath"

// Resolve 解析一个路径到它的真实绝对路径。
//
// 对应 `Path.resolve()` 在安全判定里需要的语义。**三步**：
//
//  1. 取绝对路径
//  2. **尝试 `EvalSymlinks`** —— 路径完整存在时这是最好的结果
//  3. 失败时**逐级向上找第一个能解析的祖先**，解析它，拼回剩余部分
//
// 第 3 步是这个包的全部价值。一条路径的符号链接风险全部集中在
// **已存在的那一段**——末几段不存在时它们还不可能是链接。
//
// `error` 只在 `filepath.Abs` 失败时返回（工作目录不可读之类的环境
// 问题）。跳到根都解析不了时返回**清理后的绝对路径**而不报错：那时
// 没有任何符号链接可解析，路径本身已经是最原始的形式。
func Resolve(path string) (string, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	return ResolveAbsolute(absolute), nil
}

// ResolveAbsolute 解析一个**已经是绝对路径**的路径。
//
// 与 `Resolve` 的区别只是不做 `Abs`、不返回 error——调用方已经做过
// `Abs` 时用它省一次转换。
//
// 三步中的后两步：
//
//	完整存在 → EvalSymlinks 的结果
//	不存在   → 解析已存在的前缀后拼回剩余部分
//	到根都不行 → 原样返回
func ResolveAbsolute(absolute string) string {
	if resolved, err := filepath.EvalSymlinks(absolute); err == nil {
		return resolved
	}

	// **逐级向上找第一个能解析的祖先**
	remaining := make([]string, 0, 8)
	current := absolute
	for {
		if resolved, err := filepath.EvalSymlinks(current); err == nil {
			// **反向拼回剩余部分**（从最浅一级开始）
			for index := len(remaining) - 1; index >= 0; index-- {
				resolved = filepath.Join(resolved, remaining[index])
			}
			return resolved
		}

		parent := filepath.Dir(current)
		if parent == current {
			// **一路到根都解析不了**：原样返回
			return absolute
		}
		remaining = append(remaining, filepath.Base(current))
		current = parent
	}
}

// ResolveWithin 解析路径并确认它仍在根内。
//
// 这是 `Resolve` 的常见组合用法：调用方几乎总要在解析之后立刻判包含。
// 返回 `(解析后的路径, 是否在根内, 错误)`。
//
// **root 也经过 Resolve**：只在字符串层面比对会让 `link/x` 与 `real/x`
// 看起来不同（两者可能是同一个目录）。
//
// 不解析成功时（`error` 非 nil）第二返回值无意义。
func ResolveWithin(root, target string) (string, bool, error) {
	resolvedRoot, err := Resolve(root)
	if err != nil {
		return "", false, err
	}
	resolvedTarget, err := Resolve(target)
	if err != nil {
		return "", false, err
	}
	return resolvedTarget, IsWithin(resolvedRoot, resolvedTarget), nil
}

// IsWithin 判断 candidate 是否在 root 之内（含相等）。
//
// **不能用 `strings.HasPrefix`**：`/a/bc` 以 `/a/b` 开头但不在它之内。
// 用 `filepath.Rel` 得到相对路径后判它不以 `..` 开头。
//
// 两边的路径**应当已经解析过**（`Resolve` 或 `ResolveAbsolute`）——
// 这个函数只做字符串层面的判定，不碰文件系统。
func IsWithin(root, candidate string) bool {
	if root == candidate {
		return true
	}
	relative, err := filepath.Rel(root, candidate)
	if err != nil {
		return false
	}
	if relative == ".." {
		return false
	}
	return len(relative) < 3 || relative[0] != '.' || relative[1] != '.' ||
		relative[2] != filepath.Separator
}
