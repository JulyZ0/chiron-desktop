package skill

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// 技能存储的常量。对应 skill/store.py:16-38。
const (
	// SkillSharedDirName 是共享层的目录名。
	SkillSharedDirName = "_shared"
	// SkillDefaultRoot 是缺省的技能根目录。
	SkillDefaultRoot = "./data/skills"
	// SkillMetaFileName 是技能元数据的文件名。
	SkillMetaFileName = ".skill.json"
	// SkillStorePathEnv 是覆盖存储根目录的环境变量。
	SkillStorePathEnv = "SKILL_STORE_PATH"
)

// 技能的存储层。对应 skill/store.py:27-31。
const (
	// SkillStoreScopeUser 是用户私有层。
	SkillStoreScopeUser = "user"
	// SkillStoreScopeTenant 是租户共享层。
	SkillStoreScopeTenant = "tenant"
	// SkillStoreScopeShared 是全局共享层。
	SkillStoreScopeShared = "shared"
	// SkillStoreScopeRoot 是显式指定的根。
	SkillStoreScopeRoot = "root"
	// SkillStoreScopeBuiltin 是内置层。
	SkillStoreScopeBuiltin = "builtin"
)

// 技能的来源。对应 skill/store.py:33-36。
const (
	// SkillOriginLocal 表示本地安装。
	SkillOriginLocal = "local"
	// SkillOriginGenerated 表示模型生成。
	SkillOriginGenerated = "generated"
	// SkillOriginBuiltin 表示内置。
	SkillOriginBuiltin = "builtin"
	// SkillOriginMarketPrefix 是市场来源的前缀。
	SkillOriginMarketPrefix = "market:"
)

// 两个身份正则。**注意它们的首字符规则不同**。
var (
	// skillIdentitySegmentPattern 匹配租户/用户 ID 段。
	//
	// `^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$` —— **必须以字母或
	// 数字开头**，最长 128。
	skillIdentitySegmentPattern = regexp.MustCompile(
		`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)
	// skillNamePattern 匹配技能名。
	//
	// `^[A-Za-z0-9_][A-Za-z0-9_.-]{0,63}$` —— **允许下划线开头**，
	// 最长 64。
	//
	// 与身份段的区别是刻意的：技能名是作者写的，`_draft` 之类
	// 的命名合理；而租户/用户 ID 是系统生成的，下划线开头会让
	// 「以此为前缀的目录」在排序时挤到最前。
	skillNamePattern = regexp.MustCompile(
		`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,63}$`)
)

// ValidateSkillName 校验一个技能名。
//
// 对应 `validate_skill_name`。**先判类型再判格式**：源实现是
// `not isinstance(name, str) or not _SKILL_NAME_RE.fullmatch(name)`。
//
// 判类型是必要的——`re.fullmatch` 对非字符串会抛 TypeError，
// 那会让一个「类型错误」表现成「500 而不是 400」。
func ValidateSkillName(name string) (string, error) {
	if !skillNamePattern.MatchString(name) {
		return "", fmt.Errorf("invalid skill name: %q", name)
	}
	return name, nil
}

// ValidateSkillIdentitySegment 校验一段租户/用户 ID。
//
// 对应 `_safe_segment`。**两处特别**：
//
//  1. **空值返回空串，不报错**——user_id 是可选的
//  2. 格式不对则报错
//
// 空值不报错是必须的：`resolve_skill_roots` 在「只有租户没有用户」
// 与「只有用户没有租户」两种情形下都会传空值进来。
func ValidateSkillIdentitySegment(value, label string) (string, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return "", nil
	}
	if !skillIdentitySegmentPattern.MatchString(trimmed) {
		return "", fmt.Errorf("invalid %s segment: %q", label, value)
	}
	return trimmed, nil
}

// ---------- 市场来源 ----------

// MarketOrigin 构造一个市场来源标记。
//
// 对应 `market_origin`。**两种形状**：
//
//	两者都空 → `"market:"`（只有前缀）
//	否则     → `"market:{source}/{marketID}"`
//
// 「两者都空」返回只有前缀的串是一个可解析的合法值——
// `ParseMarketOrigin` 会得到 `("", "")`，表示「来自市场但不知
// 具体来源」。
func MarketOrigin(source, marketID string) string {
	src := strings.TrimSpace(source)
	mid := strings.TrimSpace(marketID)
	if src == "" && mid == "" {
		return SkillOriginMarketPrefix
	}
	return SkillOriginMarketPrefix + src + "/" + mid
}

// ParseMarketOrigin 解析一个市场来源标记。
//
// 对应 `parse_market_origin`。**按第一个 `/` 切**：
//
//	`market:a/b/c` → ("a", "b/c")
//
// 只按第一个切是因为 `marketID` 本身可能含 `/`（多层命名空间），
// 而 `source` 是单段。
func ParseMarketOrigin(origin string) (string, string, bool) {
	raw := strings.TrimSpace(origin)
	if !strings.HasPrefix(raw, SkillOriginMarketPrefix) {
		return "", "", false
	}
	rest := raw[len(SkillOriginMarketPrefix):]
	// **只按第一个 `/` 切**
	slash := strings.Index(rest, "/")
	if slash < 0 {
		return strings.TrimSpace(rest), "", true
	}
	return strings.TrimSpace(rest[:slash]),
		strings.TrimSpace(rest[slash+1:]), true
}

// IsMarketOrigin 判断一个来源标记是否来自市场。
func IsMarketOrigin(origin string) bool {
	return strings.HasPrefix(strings.TrimSpace(origin), SkillOriginMarketPrefix)
}

// ---------- 路径包含 ----------

// SkillPathError 是一次路径检查的失败原因。
type SkillPathError struct {
	// Relative 是被检查的相对路径。
	Relative string
	// Message 是说明。
	Message string
}

// Error 实现 error。
func (e SkillPathError) Error() string { return e.Message }

// ContainedPath 把相对路径拼到根下，并确认没有逃出根。
//
// 对应 `_contained_path`。**这是整个存储层的安全边界**。
//
// 三步：
//
//  1. 根**解析符号链接**后取绝对路径
//  2. 候选路径同样解析
//  3. **用 `Rel` 确认候选在根内**
//
// 为什么必须解析符号链接：只在字符串层面判 `..` 是不够的——
// 一个已存在的符号链接 `link -> /etc` 让 `link/passwd` 在字符串
// 上「不含 `..`」但实际指向根外。
//
// 候选路径**可能不存在**（比如要新建的文件），此时
// `EvalSymlinks` 会失败——那就退回用清理后的绝对路径。没有
// 符号链接可跟随，路径本身是安全的。
func ContainedPath(root, relative string) (string, error) {
	resolvedRoot, err := resolveForContainment(root)
	if err != nil {
		return "", SkillPathError{
			Relative: relative,
			Message:  fmt.Sprintf("skill store root unresolvable: %v", err),
		}
	}

	candidate := filepath.Join(resolvedRoot, relative)
	resolvedCandidate, err := resolveForContainment(candidate)
	if err != nil {
		return "", SkillPathError{
			Relative: relative,
			Message:  fmt.Sprintf("skill path unresolvable: %v", err),
		}
	}

	if !isWithin(resolvedRoot, resolvedCandidate) {
		return "", SkillPathError{
			Relative: relative,
			Message:  fmt.Sprintf("skill path escapes store: %q", relative),
		}
	}
	return resolvedCandidate, nil
}

// ContainedInAny 确认路径落在给定的任一根下。
//
// 对应 `_contained_in_any`。用于「读」的场景：技能可能在多个
// 搜索层里（用户 / 租户 / 共享 / 内置），只要落在其中一层内
// 就是合法的。
func ContainedInAny(path string, roots []string) (string, error) {
	resolved, err := resolveForContainment(path)
	if err != nil {
		return "", SkillPathError{
			Relative: path,
			Message:  fmt.Sprintf("skill path unresolvable: %v", err),
		}
	}
	for _, root := range roots {
		resolvedRoot, err := resolveForContainment(root)
		if err != nil {
			continue
		}
		if isWithin(resolvedRoot, resolved) {
			return resolved, nil
		}
	}
	return "", SkillPathError{
		Relative: path,
		Message:  fmt.Sprintf("skill path escapes store: %q", path),
	}
}

// resolveForContainment 解析一个路径用于包含检查。
//
// **这里有一个必须处理的细节**：`filepath.EvalSymlinks` 是
// 全有或全无的——路径最末一段不存在就整个失败。
//
// 直接退回清理后的绝对路径是**错的**：
// `root/escape/file.txt` 里 `file.txt` 不存在，但 `escape` 是一个
// 指向根外的符号链接。字符串上它在根内，**实际上它在根外**。
//
// 所以逐级向上找**第一个存在的祖先**，解析它，再把
// 剩余部分拼回去。
func resolveForContainment(path string) (string, error) {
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
		// **拼回剩余部分**
		parts := make([]string, 0, len(remainder)+1)
		parts = append(parts, resolved)
		parts = append(parts, remainder...)
		return filepath.Join(parts...), nil
	}

	// **一直到根都不存在**：用清理后的绝对路径
	return filepath.Clean(absolute), nil
}

// isWithin 判断 candidate 是否在 root 之内（含等于）。
//
// 对应 `candidate.relative_to(resolved_root)` 不抛异常。
//
// **不能用 `strings.HasPrefix`**：`/a/bc` 以 `/a/b` 开头但不在
// 它之内。用 `Rel` 得到相对路径后判它不以 `..` 开头。
func isWithin(root, candidate string) bool {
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
	return !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

// ---------- 作用域应用 ----------

// ApplySkillScopeOrigin 给技能打上作用域与来源。
//
// 对应 `_apply_scope_origin`。**两件事**：
//
//	scope 总是被设置
//	**只在 origin 为空且 scope 是 builtin 时**才补 builtin
//
// 已有 origin 不覆盖：一个从市场装来的技能即使落在内置层，
// 它的来源仍是市场——那样升级时才知道该去哪个市场比对。
func ApplySkillScopeOrigin(skill *SkillDef, scope string) {
	if skill == nil {
		return
	}
	skill.Scope = scope
	if skill.Origin == "" && scope == SkillStoreScopeBuiltin {
		skill.Origin = SkillOriginBuiltin
	}
}

// ---------- 根目录解析 ----------

// SkillRoots 是一组技能目录。
type SkillRoots struct {
	// Write 是可写入的目录。
	Write string
	// Search 是 `(目录, 作用域)` 的有序搜索列表。
	Search [][2]string
	// WriteScope 是写入目录对应的作用域。
	WriteScope string
}

// ResolveSkillRoots 解析技能的搜索与写入目录。
//
// 对应 `resolve_skill_roots`。**四种情形**：
//
//  1. **显式 root** → 唯一搜索层，作用域 root
//  2. **无租户无用户** → 全局共享层
//  3. **scope 是 tenant 但无租户 ID** → 报错
//  4. 否则 → 用户层 + 租户共享 + 全局共享（**按优先级排序**）
//
// 搜索顺序就是**优先级**：第一个命中的技能定义胜出。所以用户
// 私有层在最前——用户自己的覆盖优先。
//
// 第 3 道是硬要求：`scope='tenant'` 没有租户 ID 时无法确定
// 写哪儿，猜一个等于写进别人的租户。
func ResolveSkillRoots(root string, tenantID int64, userID, scope string) (SkillRoots, error) {
	// **1. 显式 root**
	if trimmed := strings.TrimSpace(root); trimmed != "" {
		return SkillRoots{
			Write:      trimmed,
			Search:     [][2]string{{trimmed, SkillStoreScopeRoot}},
			WriteScope: SkillStoreScopeRoot,
		}, nil
	}

	base := strings.TrimSpace(os.Getenv(SkillStorePathEnv))
	if base == "" {
		base = SkillDefaultRoot
	}

	tenantSegment, err := ValidateSkillIdentitySegment(
		fmt.Sprint(tenantID), "tenant_id")
	if err != nil {
		return SkillRoots{}, err
	}
	userSegment, err := ValidateSkillIdentitySegment(userID, "user_id")
	if err != nil {
		return SkillRoots{}, err
	}

	globalShared := filepath.Join(base, SkillSharedDirName)

	// **2. 无租户无用户 → 全局共享层**
	if tenantSegment == "" && userSegment == "" {
		return SkillRoots{
			Write:      globalShared,
			Search:     [][2]string{{globalShared, SkillStoreScopeShared}},
			WriteScope: SkillStoreScopeShared,
		}, nil
	}

	// **3. tenant 作用域需要租户 ID**
	if scope == SkillStoreScopeTenant && tenantSegment == "" {
		return SkillRoots{}, fmt.Errorf("scope='tenant' requires a tenant_id")
	}

	tenantShared := filepath.Join(base, tenantSegment, SkillSharedDirName)

	// **4. 按优先级组装搜索层**
	search := make([][2]string, 0, 3)
	if userSegment != "" {
		search = append(search,
			[2]string{filepath.Join(base, tenantSegment, userSegment), SkillStoreScopeUser})
	}
	search = append(search, [2]string{tenantShared, SkillStoreScopeTenant})
	search = append(search, [2]string{globalShared, SkillStoreScopeShared})

	var write, writeScope string
	switch {
	case scope == SkillStoreScopeTenant:
		write, writeScope = tenantShared, SkillStoreScopeTenant
	case userSegment != "":
		write, writeScope = filepath.Join(base, tenantSegment, userSegment),
			SkillStoreScopeUser
	default:
		write, writeScope = tenantShared, SkillStoreScopeTenant
	}

	return SkillRoots{Write: write, Search: search, WriteScope: writeScope}, nil
}

// SkillFilePath 计算一个技能元数据文件的路径。
//
// 对应 `_path(name)`：`root / f"{name}.skill.json"`。
//
// **名字先过校验**：不做校验的话 `name = "../../etc/passwd"` 会
// 让 `filepath.Join` 逃出根。
func SkillFilePath(root, name string) (string, error) {
	validated, err := ValidateSkillName(name)
	if err != nil {
		return "", err
	}
	return ContainedPath(root, validated+SkillMetaFileName)
}

// SkillDirPath 计算一个技能目录的路径。
func SkillDirPath(root, name string) (string, error) {
	validated, err := ValidateSkillName(name)
	if err != nil {
		return "", err
	}
	return ContainedPath(root, validated)
}

// ---------- 描述 ----------

// DescribeSkillRoots 返回根目录配置的一行描述。
func DescribeSkillRoots(roots SkillRoots) string {
	return fmt.Sprintf("skill roots: write=%s (%s), %d search layer(s)",
		roots.Write, roots.WriteScope, len(roots.Search))
}

// DescribeMarketOrigin 返回一个来源标记的一行描述。
func DescribeMarketOrigin(origin string) string {
	source, marketID, isMarket := ParseMarketOrigin(origin)
	if !isMarket {
		return "skill origin: " + origin
	}
	if source == "" && marketID == "" {
		return "skill origin: market (unspecified)"
	}
	return fmt.Sprintf("skill origin: market %s/%s", source, marketID)
}
