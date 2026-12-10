package runtime

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"strings"
)

// 布局约定（见 docs/plans.md §3.1）：
//
//	<prefix>/runtimes/<kind>/<version>/     运行时本体（不可变）
//	<prefix>/runtimes/index.json            已安装清单（DB 的便携副本）
//	<prefix>/runtimes/state.json            状态机快照（P8-2b）
//	<prefix>/envs/<kind>/<workspace>/<key>/ 派生环境（可写、计配额）
//
// prefix 在桌面端是 `<userData>/local`——`local/` 本来就是"本地运行时相关"的既有
// 约定（`local/pg`、`local/redis` 都在这里），所以运行时也放进来，而不是另开
// 一个顶层目录。好处：**旧的 python 运行时布局天然被包含**（`local/runtimes/python`），
// 迁移不需要搬目录。
type Layout struct {
	Prefix string
}

// NewLayout 构造布局。
func NewLayout(prefix string) Layout { return Layout{Prefix: prefix} }

// Root 返回运行时根（`<prefix>/runtimes`）。
func (l Layout) Root() string { return filepath.Join(l.Prefix, LayoutRootName) }

// Dir 返回某 kind + version 的运行时目录。
func (l Layout) Dir(kind Kind, version string) string {
	return filepath.Join(l.Root(), string(kind), SanitizeComponent(version))
}

// ComponentDir 返回某子组件的目录（`<prefix>/runtimes/components/<name>/<version>`）。
func (l Layout) ComponentDir(name, version string) string {
	return filepath.Join(l.Root(), "components", SanitizeComponent(name), SanitizeComponent(version))
}

// ComponentsRoot 返回子组件根目录。
func (l Layout) ComponentsRoot() string { return filepath.Join(l.Root(), "components") }

// EnvRoot 返回派生环境根（`<prefix>/envs`）。
func (l Layout) EnvRoot() string { return filepath.Join(l.Prefix, "envs") }

// EnvDir 返回某作用域的派生环境目录。
//
// workspaceID 是应用层的工作区标识（团队模式下每个用户的工作区都不同）；
// profileKey 区分同一工作区里的多个根（multi-root）——**隔离靠这两个维度，
// 不靠 OS 用户**，因为团队模式里多个应用用户共用一个 OS 账户。
func (l Layout) EnvDir(kind Kind, workspaceID, profileKey string) string {
	workspace := SanitizeComponent(workspaceID)
	if strings.TrimSpace(workspace) == "" {
		workspace = GlobalScopeID
	}
	key := SanitizeComponent(profileKey)
	if strings.TrimSpace(key) == "" {
		key = DefaultProfileKey
	}
	return filepath.Join(l.EnvRoot(), string(kind), workspace, key)
}

// IndexPath 返回索引文件路径（便携副本）。
func (l Layout) IndexPath() string { return filepath.Join(l.Root(), IndexFileName) }

// StatePath 返回状态机快照路径。
func (l Layout) StatePath() string { return filepath.Join(l.Root(), StateFileName) }

// 文件名与占位常量。
const (
	// IndexFileName 是索引文件名。
	IndexFileName = "index.json"
	// StateFileName 是状态快照名。
	StateFileName = "state.json"
	// GlobalScopeID 是全局作用域的占位 id。
	GlobalScopeID = "_global"
	// DefaultProfileKey 是工作区默认 profile 的键。
	DefaultProfileKey = "default"
	// MaxComponentChars 是路径段长度上限（与影子工作区的同名限制对齐）。
	MaxComponentChars = 80
	// ComponentDigestChars 是截断后追加的摘要长度。
	ComponentDigestChars = 12
)

// SanitizeComponent 把任意字符串变成安全的路径段。
//
// 规则与 `internal/isolation` 的 shadow 组件一致：
// 保留 `[A-Za-z0-9._-]`，其余替换成 `_`；超长则截断并追加内容摘要，
// 避免"两个不同 id 截断后撞成同一个目录"。
func SanitizeComponent(value string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return ""
	}
	// **按 rune 处理，不按字节**：按字节会把一个汉字变成 3 个下划线
	// （UTF-8 三字节），路径段看起来像乱码，也浪费长度预算。
	runes := []rune(trimmed)
	cleaned := make([]rune, 0, len(runes))
	for _, ch := range runes {
		switch {
		case ch >= 'a' && ch <= 'z', ch >= 'A' && ch <= 'Z', ch >= '0' && ch <= '9',
			ch == '.', ch == '-', ch == '_':
			cleaned = append(cleaned, ch)
		default:
			cleaned = append(cleaned, '_')
		}
	}
	out := string(cleaned)
	if len(out) <= MaxComponentChars {
		return out
	}
	sum := sha256.Sum256([]byte(trimmed))
	digest := hex.EncodeToString(sum[:])[:ComponentDigestChars]
	// 保留可读前缀 + 摘要，截断点避开结尾的 `.`（Windows 不允许目录名以点结尾）
	limit := MaxComponentChars - ComponentDigestChars - 1
	prefixRunes := []rune(out)
	if len(prefixRunes) > limit {
		prefixRunes = prefixRunes[:limit]
	}
	prefix := strings.TrimRight(string(prefixRunes), ".")
	return fmt.Sprintf("%s-%s", prefix, digest)
}

// ProfileKey 由"作用域标识"算出稳定的 profile 键。
//
// 用内容哈希而不是可读路径：项目根可能是很长的绝对路径（还会含盘符冒号与空格），
// 直接当目录名既难看又容易超限；哈希后同一定义总是得到同一键。
func ProfileKey(scopeID string) string {
	trimmed := strings.TrimSpace(scopeID)
	if trimmed == "" {
		return DefaultProfileKey
	}
	sum := sha256.Sum256([]byte(strings.ToLower(filepath.Clean(trimmed))))
	return hex.EncodeToString(sum[:])[:16]
}

// Disjoint 判断两个目录是否**互不为祖先/后代**（L1 不变量）。
//
// 为什么必须是"不相交"：运行时根若落进影子工作区根，影子的 5 GiB 配额与 14 天
// TTL 会把共享运行时当工作区内容删掉。兄弟目录（同盘不同子树）是允许的。
//
// equal 返回 true 也算相交：路径完全相同等于"运行时就在工作区里"。
func Disjoint(first, second string) bool {
	a := normalizePath(first)
	b := normalizePath(second)
	if a == "" || b == "" {
		// 任一侧为空时无法判断，按"不相交"处理并交由调用方检查空值。
		return true
	}
	if a == b {
		return false
	}
	return !isParent(a, b) && !isParent(b, a)
}

// isParent 判断 parent 是否为 child 的祖先目录。
func isParent(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	if err != nil {
		return false
	}
	// Rel 在 child 位于 parent 之外时返回以 `..` 开头的相对路径
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// normalizePath 归一化路径用于比较（Windows 下大小写不敏感）。
func normalizePath(path string) string {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return ""
	}
	abs, err := filepath.Abs(trimmed)
	if err != nil {
		abs = filepath.Clean(trimmed)
	}
	return strings.ToLower(filepath.Clean(abs))
}

// IsWithin 判断候选路径是否在根目录内（用于 overlay 路径校验 R1）。
func IsWithin(root, candidate string) bool {
	normalizedRoot := normalizePath(root)
	normalizedCandidate := normalizePath(candidate)
	if normalizedRoot == "" || normalizedCandidate == "" {
		return false
	}
	if normalizedRoot == normalizedCandidate {
		return true
	}
	return isParent(normalizedRoot, normalizedCandidate)
}
