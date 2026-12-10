package runtime

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// 版本约束（见 docs/plans.md §5.5）。
//
// 刻意不引 semver 库：
//
//	我们要的语义比 semver 窄得多（没有 prerelease 排序、没有 range 集合运算）；
//	而"运行时版本"本身就不是标准 semver（JDK 是 `21.0.5+11`，Node 是 `22.11.0`）。
//	引一个库来解析另一种版本格式，只会让"为什么没解出这个版本"更难查。
//
// 支持写法：
//
//	3.12 / 3.12.9     前缀或精确匹配（3.12 → 最高的 3.12.x）
//	^3.12             兼容范围（>=3.12 <4）
//	>=20 / <21        比较
//	lts               仅 Node：取清单里标记 lts 的最高版本
//	*                 任意（取最高）
type Constraint struct {
	// raw 是原始写法（错误信息里要回显给用户）。
	raw string
	// op 是操作符："" | "^" | ">=" | "<" | "lts" | "*"
	op string
	// target 是版本号（lts / * 时为空）。
	target string
	// parts 是 target 的数字段。
	parts []int
	// build 是 target 里 `+` 之后的部分（JDK）。
	build string
}

// Raw 返回原始写法。
func (c Constraint) Raw() string { return c.raw }

// ParseConstraint 解析版本约束。
func ParseConstraint(raw string) (Constraint, error) {
	text := strings.TrimSpace(raw)
	if text == "" {
		return Constraint{}, fmt.Errorf("版本约束为空")
	}
	constraint := Constraint{raw: text}

	switch {
	case text == "*":
		constraint.op = "*"
		return constraint, nil
	case strings.EqualFold(text, "lts"):
		constraint.op = "lts"
		return constraint, nil
	case strings.HasPrefix(text, "^"):
		constraint.op = "^"
		text = strings.TrimSpace(strings.TrimPrefix(text, "^"))
	case strings.HasPrefix(text, ">="):
		constraint.op = ">="
		text = strings.TrimSpace(strings.TrimPrefix(text, ">="))
	case strings.HasPrefix(text, "<="):
		// `<=` 不是我们需要的写法（升级语义用 >=，锁文件用精确值），
		// 明确拒绝而不是猜成 `<`。
		return Constraint{}, fmt.Errorf("不支持的比较符 %q（请用 >= / < / ^ 或精确版本）", "<=")
	case strings.HasPrefix(text, "<"):
		constraint.op = "<"
		text = strings.TrimSpace(strings.TrimPrefix(text, "<"))
	}

	parts, build, err := parseVersionParts(text)
	if err != nil {
		return Constraint{}, err
	}
	constraint.target = text
	constraint.parts = parts
	constraint.build = build
	return constraint, nil
}

// parseVersionParts 把 `3.12.9` / `21.0.5+11` 拆成数字段与 build。
func parseVersionParts(text string) ([]int, string, error) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return nil, "", fmt.Errorf("版本号为空")
	}
	core := trimmed
	build := ""
	if index := strings.Index(core, "+"); index >= 0 {
		build = core[index+1:]
		core = core[:index]
	}
	segments := strings.Split(core, ".")
	parts := make([]int, 0, len(segments))
	for _, segment := range segments {
		if segment == "" {
			return nil, "", fmt.Errorf("版本号 %q 含空段", trimmed)
		}
		number, err := strconv.Atoi(segment)
		if err != nil {
			return nil, "", fmt.Errorf("版本号 %q 的段 %q 不是数字", trimmed, segment)
		}
		parts = append(parts, number)
	}
	return parts, build, nil
}

// Match 判断某个具体版本是否满足约束。
func (c Constraint) Match(version string) bool {
	switch c.op {
	case "*":
		return true
	case "lts":
		// lts 的判定需要清单元数据，由 Resolve 负责；这里不做判断。
		return false
	}
	parts, _, err := parseVersionParts(version)
	if err != nil {
		return false
	}
	switch c.op {
	case "":
		// 前缀匹配：3.12 匹配 3.12.x；3.12.9 只匹配 3.12.9
		if len(c.parts) > len(parts) {
			return false
		}
		for index := range c.parts {
			if parts[index] != c.parts[index] {
				return false
			}
		}
		return true
	case "^":
		// 兼容范围：>=target 且 <下一主版本
		if compareParts(parts, c.parts) < 0 {
			return false
		}
		if len(c.parts) == 0 {
			return true
		}
		return parts[0] == c.parts[0]
	case ">=":
		return compareParts(parts, c.parts) >= 0
	case "<":
		return compareParts(parts, c.parts) < 0
	}
	return false
}

// compareParts 按段比较；缺段视为 0（3.12 == 3.12.0）。
func compareParts(a, b []int) int {
	length := len(a)
	if len(b) > length {
		length = len(b)
	}
	for index := 0; index < length; index++ {
		left := 0
		if index < len(a) {
			left = a[index]
		}
		right := 0
		if index < len(b) {
			right = b[index]
		}
		if left < right {
			return -1
		}
		if left > right {
			return 1
		}
	}
	return 0
}

// CompareVersions 比较两个具体版本（-1 / 0 / 1）。
//
// 无法解析的版本按"更小"处理：这样排序时它们沉底，不会冒充"最新"。
func CompareVersions(a, b string) int {
	partsA, buildA, errA := parseVersionParts(a)
	partsB, buildB, errB := parseVersionParts(b)
	if errA != nil && errB != nil {
		return strings.Compare(a, b)
	}
	if errA != nil {
		return -1
	}
	if errB != nil {
		return 1
	}
	if result := compareParts(partsA, partsB); result != 0 {
		return result
	}
	// 核心版本相同再看 build（JDK 的 21.0.5+11 vs +9）。
	// **按数值比，不按字符串**：字符串比较会得到 "+11" < "+9"，
	// 于是"更新的构建"被判成更旧。
	return compareBuild(buildA, buildB)
}

// Resolve 在可用版本里挑出满足约束的最高版本。
//
// lts 约束需要 `ltsVersions`（清单里标记 lts 的版本集合）。若该集合为空，
// 明确报错而不是偷偷退化成"最高版本"——那会让"我要 LTS"变成"你要最新"。
func Resolve(constraint Constraint, available []string, ltsVersions []string) (string, error) {
	if len(available) == 0 {
		return "", fmt.Errorf("没有任何可用版本（约束 %q）", constraint.Raw())
	}
	candidates := make([]string, 0, len(available))
	if constraint.op == "lts" {
		if len(ltsVersions) == 0 {
			return "", fmt.Errorf("约束 %q 需要 LTS 元数据，但清单里没有任何 LTS 标记", constraint.Raw())
		}
		allowed := make(map[string]struct{}, len(ltsVersions))
		for _, version := range ltsVersions {
			allowed[version] = struct{}{}
		}
		for _, version := range available {
			if _, ok := allowed[version]; ok {
				candidates = append(candidates, version)
			}
		}
	} else {
		for _, version := range available {
			if constraint.Match(version) {
				candidates = append(candidates, version)
			}
		}
	}
	if len(candidates) == 0 {
		return "", fmt.Errorf("没有版本满足约束 %q（可用：%s）",
			constraint.Raw(), strings.Join(sortedVersions(available), " / "))
	}
	sort.Slice(candidates, func(i, j int) bool {
		return CompareVersions(candidates[i], candidates[j]) > 0
	})
	return candidates[0], nil
}

// sortedVersions 返回升序排列的版本（错误信息里用）。
func sortedVersions(versions []string) []string {
	out := append([]string(nil), versions...)
	sort.Slice(out, func(i, j int) bool { return CompareVersions(out[i], out[j]) < 0 })
	return out
}

// compareBuild 比较版本号的 build 段。
//
// JDK 的 build 是数字（`+11`），但其它生态也可能是字母（`+sha.abc`）。
// 两边都是纯数字时按数值比，否则退回字符串比——不要假定只有一种格式。
func compareBuild(a, b string) int {
	if a == b {
		return 0
	}
	numberA, errA := strconv.Atoi(a)
	numberB, errB := strconv.Atoi(b)
	if errA == nil && errB == nil {
		if numberA < numberB {
			return -1
		}
		if numberA > numberB {
			return 1
		}
		return 0
	}
	return strings.Compare(a, b)
}
