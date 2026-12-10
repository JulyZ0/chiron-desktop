package runtime

import (
	"errors"
	"fmt"
	"path/filepath"
)

// 位置不变量（L1–L3，见 docs/plans.md §3.2）。
//
// 这三条不是"风格要求"：L1 一旦破了，影子的 5 GiB 配额与 14 天 TTL 会把
// **共享运行时当工作区内容删掉**；L2 破了，原子替换退化成跨卷复制；
// L3 破了，影子回收会顺着目录树把运行时清掉。

// ValidateNoShadowOverlap 检查运行时根/环境根与影子根**互不为祖先**（L1）。
//
// 允许兄弟目录（同盘不同子树是常态）；禁止"运行时在影子工作区里面"。
func ValidateNoShadowOverlap(layout Layout, shadowRoot string) error {
	trimmed := shadowRoot
	if trimmed == "" {
		return nil
	}
	for _, root := range []struct {
		label string
		path  string
	}{
		{"runtimes", layout.Root()},
		{"envs", layout.EnvRoot()},
	} {
		if !Disjoint(root.path, trimmed) {
			return fmt.Errorf("%w：%s 根 %s 与影子根 %s 是祖先/后代关系"+
				"（影子回收会删掉共享运行时）。请把影子根移出该子树",
				ErrLayoutOverlap, root.label, root.path, trimmed)
		}
	}
	return nil
}

// ErrLayoutOverlap 表示运行时布局与影子根重叠。
var ErrLayoutOverlap = errors.New("runtime layout overlaps shadow root")

// IsProtectedFromReclaim 判断某个路径是否属于"GC 不该碰"的范围（L3）。
//
// 影子回收/配额统计在遍历前应当用它过滤：运行时与环境是**能力**，
// 不是某次任务的产物，跟着任务的 TTL 一起消失是灾难。
func IsProtectedFromReclaim(layout Layout, path string) bool {
	return IsWithin(layout.Root(), path) || IsWithin(layout.EnvRoot(), path)
}

// EnvDirUnderShadow 检查某个 env 目录是否意外落在影子根内（L1 的运行时检查）。
//
// 单独提供是因为 env 目录是按工作区动态算出来的，容易在拼接时出错。
func (l Layout) EnvDirUnderShadow(shadowRoot, kindRaw, workspaceID, profileKey string) error {
	kind, err := ParseKind(kindRaw)
	if err != nil {
		return err
	}
	dir := l.EnvDir(kind, workspaceID, profileKey)
	if !Disjoint(dir, shadowRoot) {
		return fmt.Errorf("%w：env 目录 %s 落在影子根 %s 内",
			ErrLayoutOverlap, dir, shadowRoot)
	}
	return nil
}

// StagingIsSameVolume 判断 staging 与目标是否同盘（L2）。
//
// Windows 上跨盘的 `rename` 会失败（或退化为复制，失去原子性）。
// 判据用卷名（`C:` / `D:`）比较；无法解析时按"同盘"处理，由 rename 自己报错。
func StagingIsSameVolume(stagingParent, target string) bool {
	stagingVolume := filepath.VolumeName(stagingParent)
	targetVolume := filepath.VolumeName(target)
	if stagingVolume == "" || targetVolume == "" {
		return true
	}
	return equalFoldASCII(stagingVolume, targetVolume)
}

// equalFoldASCII 比较两个 ASCII 字符串（Windows 卷名大小写不敏感）。
func equalFoldASCII(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for index := 0; index < len(a); index++ {
		left, right := a[index], b[index]
		if left >= 'A' && left <= 'Z' {
			left += 'a' - 'A'
		}
		if right >= 'A' && right <= 'Z' {
			right += 'a' - 'A'
		}
		if left != right {
			return false
		}
	}
	return true
}
