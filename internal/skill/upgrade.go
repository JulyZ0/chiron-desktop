// Package skill 实现技能定义、版本升级与 SKILL.md 解析。
//
// 这是从 python-engine/app/skill/ 迁移过来的。当前含纯逻辑：
// 版本比较、升级判定、定义校验。存储与市场抓取需要真实文件系统
// 与网络，尚未迁移。
package skill

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// 升级失败的原因。对应 skill/upgrade.py:21-28。
const (
	// ReasonAlreadyLatest 表示已是最新版本。
	ReasonAlreadyLatest = "already_latest"
	// ReasonNotMarket 表示技能不来自市场。
	ReasonNotMarket = "not_market"
	// ReasonNoSource 表示没有升级来源。
	ReasonNoSource = "no_source"
	// ReasonBundled 表示技能随应用内置（不该被市场版本覆盖）。
	ReasonBundled = "bundled_with_app"
	// ReasonFetchFailed 表示抓取远端定义失败。
	ReasonFetchFailed = "fetch_failed"
	// ReasonInvalid 表示远端定义无效。
	ReasonInvalid = "invalid_definition"
	// ReasonNameMismatch 表示远端定义的名字与本地不符。
	ReasonNameMismatch = "name_mismatch"
	// ReasonWriteFailed 表示写入失败。
	ReasonWriteFailed = "write_failed"
)

// SkillDefaultVersion 是缺省版本号。
const SkillDefaultVersion = "0.1.0"

// skillVersionSeparators 匹配版本号里的分隔符。
var skillVersionSeparators = regexp.MustCompile(`[.+-]`)

// VersionKey 把版本号拆成（数字段, 文本段）。
//
// 对应 `version_key`。**五步**：
//
//  1. 去空白，**去掉 `v` / `V` 前缀**
//  2. 按 `.` `+` `-` 切分
//  3. **空段跳过**（`1..0` 与 `1.0` 等价）
//  4. 纯数字段 → 数字段列表
//  5. 其他段 → 文本段列表
//
// **一个必须记录的缺陷**：第 4 步不区分位置——`1.0.0-beta.1`
// 切出来是 `["1","0","0","beta","1"]`，其中 `beta` 进文本段，
// 而**尾部的 `1` 仍进数字段**。于是它的数字段是 `(1,0,0,1)`，
// 比正式版 `1.0.0` 的 `(1,0,0)` 更大——**预发布版被判为更新**。
//
// Go 版保持这个行为（见 `CompareVersions` 的注释），不做「修正」，
// 否则同一份数据在两侧会得到不同的升级结论。
func VersionKey(version string) ([]int, []string) {
	raw := strings.TrimSpace(version)
	if len(raw) > 0 && (raw[0] == 'v' || raw[0] == 'V') {
		raw = raw[1:]
	}

	core := make([]int, 0, 4)
	pre := make([]string, 0, 2)

	for _, part := range skillVersionSeparators.Split(raw, -1) {
		if part == "" {
			continue
		}
		if number, err := strconv.Atoi(part); err == nil && isAllDigits(part) {
			core = append(core, number)
			continue
		}
		pre = append(pre, part)
	}
	return core, pre
}

// isAllDigits 判断字符串是否全为 ASCII 数字。
//
// **不用 `strconv.Atoi` 单独判断**：它接受 `+1` 与 `-1`，而那些
// 含有符号的写法已经在上一步被分隔符切开了。这里要的是严格的
// 「全数字」判据。
func isAllDigits(text string) bool {
	if text == "" {
		return false
	}
	for _, char := range text {
		if char < '0' || char > '9' {
			return false
		}
	}
	return true
}

// CompareVersions 比较两个版本号。
//
// 对应 `compare_versions`。**三步**：
//
//  1. 逐段比数字段，**较短的一方补 0**（所以 `1.0` == `1.0.0`）
//  2. 数字段相同则以文本段决胜
//  3. **一方没有文本段时，它更新**——`1.0.0` > `1.0.0-beta`
//
// 第 3 步是语义发布版本（SemVer）的核心规则：预发布版**小于**
// 同号正式版。
//
// 但第 1 步的「补 0」与 `VersionKey` 的「所有数字段都进数字段」
// 结合后，那个规则在带数字的预发布后缀上失效了：
// `1.0.0-beta.1` 的数字段是 `(1,0,0,1)`，先在第 1 步就赢了
// `1.0.0` 的 `(1,0,0)`，永远走不到第 3 步。
//
// 返回值：a > b 为 1，a < b 为 -1，相等为 0。
func CompareVersions(a, b string) int {
	coreA, preA := VersionKey(a)
	coreB, preB := VersionKey(b)

	limit := len(coreA)
	if len(coreB) > limit {
		limit = len(coreB)
	}
	for index := 0; index < limit; index++ {
		x := 0
		if index < len(coreA) {
			x = coreA[index]
		}
		y := 0
		if index < len(coreB) {
			y = coreB[index]
		}
		if x != y {
			if x > y {
				return 1
			}
			return -1
		}
	}

	// **数字段相同，比文本段**
	if compareStringSlices(preA, preB) == 0 {
		return 0
	}
	// **没有文本段的一方更新**
	if len(preA) == 0 {
		return 1
	}
	if len(preB) == 0 {
		return -1
	}
	if compareStringSlices(preA, preB) > 0 {
		return 1
	}
	return -1
}

// compareStringSlices 按字典序比较两个字符串切片。
//
// 对应 Python 的元组比较：逐元素比，先到尽头的更小。
func compareStringSlices(a, b []string) int {
	limit := len(a)
	if len(b) < limit {
		limit = len(b)
	}
	for index := 0; index < limit; index++ {
		if a[index] == b[index] {
			continue
		}
		if a[index] > b[index] {
			return 1
		}
		return -1
	}
	// **较短的更小**
	switch {
	case len(a) < len(b):
		return -1
	case len(a) > len(b):
		return 1
	default:
		return 0
	}
}

// IsNewerVersion 判断 remote 是否比 current 新。
func IsNewerVersion(remote, current string) bool {
	return CompareVersions(remote, current) > 0
}

// ---------- 定义校验 ----------

// SkillDef 是一条技能定义。
type SkillDef struct {
	Name          string
	Description   string
	Version       string
	Author        string
	Tags          []string
	ExecType      string
	Source        string
	Parameters    []any
	InstalledAt   float64
	Enabled       bool
	License       string
	Compatibility string
	AllowedTools  []string
	Metadata      map[string]any
	// Attachments 是附件的相对路径列表。
	Attachments []string
	// SourceDir 是技能目录的绝对路径（仅内部使用，不入序列化）。
	SourceDir  string
	AutoInject bool
	Origin     string
	// Scope 是技能所在的层。
	Scope string
}

// UpgradeOutcome 是一次升级的结果。
type UpgradeOutcome struct {
	OK      bool
	Updated bool
	Reason  string
	Current string
	Latest  string
	Error   string
	Skill   *SkillDef
}

// Dict 转成对外字典。
func (o UpgradeOutcome) Dict() map[string]any {
	out := map[string]any{
		"ok":      o.OK,
		"updated": o.Updated,
		"reason":  o.Reason,
		"current": o.Current,
		"latest":  o.Latest,
	}
	if o.Error != "" {
		out["error"] = o.Error
	}
	if o.Skill != nil {
		out["skill"] = SkillDict(*o.Skill)
	}
	return out
}

// SkillDict 把技能定义转成对外字典。
func SkillDict(skill SkillDef) map[string]any {
	tags := make([]any, 0, len(skill.Tags))
	for _, tag := range skill.Tags {
		tags = append(tags, tag)
	}
	tools := make([]any, 0, len(skill.AllowedTools))
	for _, tool := range skill.AllowedTools {
		tools = append(tools, tool)
	}
	attachments := make([]any, 0, len(skill.Attachments))
	for _, item := range skill.Attachments {
		attachments = append(attachments, item)
	}
	// **`exec` 是嵌套对象，不是两个平铺键**
	//
	// 源实现的 `to_dict()` 返回 `{"exec": {"type":..., "source":...}}`。
	// 平铺成 `exec_type` + `source` 会让读 `payload["exec"]["type"]`
	// 的下游拿到 undefined。
	return map[string]any{
		"name":        skill.Name,
		"description": skill.Description,
		"version":     skill.Version,
		"author":      skill.Author,
		"tags":        tags,
		"exec": map[string]any{
			"type":   skill.ExecType,
			"source": skill.Source,
		},
		"parameters":    skill.Parameters,
		"installed_at":  skill.InstalledAt,
		"enabled":       skill.Enabled,
		"license":       skill.License,
		"compatibility": skill.Compatibility,
		"allowed_tools": tools,
		"metadata":      skill.Metadata,
		"attachments":   attachments,
		"auto_inject":   skill.AutoInject,
		"origin":        skill.Origin,
	}
}

// PickDefinition 从市场清单里挑出指定名字的定义。
//
// 对应 `pick_definition`。**三种输入**：
//
//	map  → 原样返回（单技能清单）
//	list → 找 `name` 匹配的项
//	其他 → nil
//
// 单技能清单直接返回而不检查名字：调用方已经指定了要哪个，
// 而清单里只有一个——检查名字只会让「清单里名字拼错」这种
// 情况变成静默失败（后面 `BuildUpgradedSkill` 会检查）。
func PickDefinition(manifest any, name string) map[string]any {
	switch typed := manifest.(type) {
	case map[string]any:
		return typed
	case []any:
		for _, item := range typed {
			dict, isDict := item.(map[string]any)
			if !isDict {
				continue
			}
			if skillText(dict["name"]) == name {
				return dict
			}
		}
		return nil
	default:
		return nil
	}
}

// skillText 把值转成字符串，nil 变空串。
func skillText(value any) string {
	if value == nil {
		return ""
	}
	if text, ok := value.(string); ok {
		return text
	}
	return fmt.Sprint(value)
}

// BuildUpgradedSkill 从远端定义构造一条升级后的技能。
//
// 对应 `build_upgraded_skill`。**八道校验，三处继承**：
//
//  1. 远端名字非空
//  2. **远端名字必须与本地一致**
//  3. `exec` 必须是对象
//  4. `version` 缺省 `0.1.0`
//  5. **`description` 必须是非空字符串**（纯空白也拒）
//  6. `tags` 全部字符串化
//  7. `parameters` 非列表则置空
//  8. **`metadata.source_url` 缺失时从 `previous` 继承**
//
// 第 2 道防的是「市场把另一个技能的内容塞进这个技能的名字下」。
//
// 第 5 道比 `name` 的处理更严：`name` 空只影响默认名，而
// description 空意味着**这个技能在界面上无法被理解**。
//
// 第 8 道的继承让升级后仍能追溯原始来源——否则每次升级都会
// 丢掉 `source_url`，从一个市场技能变成「来路不明」。
//
// 三处从 `previous` 继承的是**用户状态**：`enabled`、`auto_inject`、
// `origin`。升级不该重置用户的开关。
//
// 返回 `(skill, reason)`；reason 为空表示成功。
func BuildUpgradedSkill(data map[string]any, name string,
	previous SkillDef) (*SkillDef, string) {

	// **1. 远端名字非空**
	remoteName := strings.TrimSpace(skillText(data["name"]))
	if remoteName == "" {
		return nil, ReasonInvalid
	}
	// **2. 名字必须一致**
	if remoteName != name {
		return nil, ReasonNameMismatch
	}

	// **3. exec 必须是对象**
	execConfig := map[string]any{}
	if raw, exists := data["exec"]; exists && raw != nil {
		dict, isDict := raw.(map[string]any)
		if !isDict {
			return nil, ReasonInvalid
		}
		execConfig = dict
	}

	// **4. version 缺省**
	version := strings.TrimSpace(skillText(data["version"]))
	if version == "" {
		version = SkillDefaultVersion
	}

	// **5. description 必须是非空字符串**
	//
	// **类型检查在非空检查之前**：源实现是
	// `not isinstance(description, str) or not description.strip()`。
	// 一个 `description: 42` 不能被字符串化成 `"42"`
	// 后当作合法描述——那是一个类型错误，而不是缺少内容。
	description, isString := data["description"].(string)
	if !isString || strings.TrimSpace(description) == "" {
		return nil, ReasonInvalid
	}

	// **6. tags 字符串化**
	tags := skillStringList(data["tags"])

	// **7. parameters 非列表则空**
	parameters := []any{}
	if raw, exists := data["parameters"]; exists && raw != nil {
		if list, isList := raw.([]any); isList {
			parameters = list
		}
	}

	// **8. metadata.source_url 继承**
	metadata := map[string]any{}
	if raw, exists := data["metadata"]; exists && raw != nil {
		if dict, isDict := raw.(map[string]any); isDict {
			metadata = dict
		}
	}
	if strings.TrimSpace(skillText(metadata["source_url"])) == "" {
		inherited := ""
		if previous.Metadata != nil {
			inherited = strings.TrimSpace(skillText(previous.Metadata["source_url"]))
		}
		if inherited != "" {
			merged := make(map[string]any, len(metadata)+1)
			for key, value := range metadata {
				merged[key] = value
			}
			merged["source_url"] = inherited
			metadata = merged
		}
	}

	execType := strings.TrimSpace(skillText(execConfig["type"]))
	if execType == "" {
		execType = "prompt"
	}

	return &SkillDef{
		Name:          name,
		Description:   strings.TrimSpace(description),
		Version:       version,
		Author:        skillText(data["author"]),
		Tags:          tags,
		ExecType:      execType,
		Source:        skillText(execConfig["source"]),
		Parameters:    parameters,
		Enabled:       previous.Enabled,
		License:       skillText(data["license"]),
		Compatibility: skillText(data["compatibility"]),
		AllowedTools:  skillStringList(data["allowed_tools"]),
		Metadata:      metadata,
		AutoInject:    previous.AutoInject,
		Origin:        previous.Origin,
	}, ""
}

// skillStringList 把值转成字符串列表。
func skillStringList(value any) []string {
	list, isList := value.([]any)
	if !isList {
		return []string{}
	}
	out := make([]string, 0, len(list))
	for _, item := range list {
		out = append(out, skillText(item))
	}
	return out
}

// ---------- 描述 ----------

// DescribeVersionCompare 返回版本比较的一行描述。
func DescribeVersionCompare(a, b string) string {
	result := CompareVersions(a, b)
	relation := "="
	if result > 0 {
		relation = ">"
	} else if result < 0 {
		relation = "<"
	}
	return fmt.Sprintf("version compare: %s %s %s", a, relation, b)
}

// DescribeUpgradeOutcome 返回升级结果的一行描述。
func DescribeUpgradeOutcome(outcome UpgradeOutcome) string {
	if !outcome.OK {
		return "skill upgrade: failed (" + outcome.Reason + ")"
	}
	if !outcome.Updated {
		return fmt.Sprintf("skill upgrade: %s (current %s, latest %s)",
			outcome.Reason, outcome.Current, outcome.Latest)
	}
	return fmt.Sprintf("skill upgrade: %s → %s", outcome.Current, outcome.Latest)
}
