package skill

import (
	"encoding/json"
	"fmt"
	"github.com/JulyZ0/chiron-desktop/internal/pathresolve"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// SkillMdFileName 是技能定义的文件名。
const SkillMdFileName = "SKILL.md"

// CollectSkillAttachments 收集一个技能目录里的附件。
//
// 对应 `_collect_attachments`。**四步**：
//
//  1. **递归**遍历，**排序**（让结果稳定）
//  2. 只收文件
//  3. **排除 `SKILL.md` 与 `.skill.json`**——它们是定义本身
//  4. **单个文件超过 10 MiB 报错**
//
// 路径用 `/` 分隔（源实现的 `as_posix()`）：技能包在 Windows
// 上创建、在 Linux 上使用是常见情形，反斜杠会让下游拼接出错。
func CollectSkillAttachments(skillDir string) ([]string, error) {
	attachments := make([]string, 0, 8)

	type entry struct {
		fullPath string
		relative string
	}
	entries := make([]entry, 0, 16)

	walkErr := filepath.Walk(skillDir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		// **排除定义文件**
		if info.Name() == SkillMdFileName || info.Name() == SkillMetaFileName {
			return nil
		}
		relative, relErr := filepath.Rel(skillDir, path)
		if relErr != nil {
			return relErr
		}
		entries = append(entries, entry{
			fullPath: path,
			// **统一成正斜杠**
			relative: filepath.ToSlash(relative),
		})
		return nil
	})
	if walkErr != nil {
		return nil, SkillMdError{
			Message: fmt.Sprintf("skill attachments unreadable: %v", walkErr),
		}
	}

	// **排序**（源实现用 `sorted(rglob(...))`）
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].relative < entries[j].relative
	})

	for _, item := range entries {
		info, err := os.Stat(item.fullPath)
		if err != nil {
			return nil, SkillMdError{
				Message: fmt.Sprintf("skill attachment unreadable: %v", err),
			}
		}
		if info.Size() > SkillMdMaxFileBytes {
			return nil, SkillMdError{
				Message: fmt.Sprintf("attachment %s exceeds %d bytes",
					item.relative, SkillMdMaxFileBytes),
			}
		}
		attachments = append(attachments, item.relative)
	}
	return attachments, nil
}

// IterSkillDirs 列出根目录下的技能目录。
//
// 对应 `iter_skill_dirs`。**三道**：
//
//  1. 根不是目录 → 空列表（**不报错**）
//  2. 只收目录
//  3. **只收里面有 `SKILL.md` 的**
//
// 第 1 步不报错是刻意的：一个还没创建技能根的新部署不该让
// 「列出技能」这个操作失败。
//
// 第 3 步用「存在 SKILL.md」而不是「目录名合法」做判据：
// 目录里可能有 README 或其他杂物，而 SKILL.md 的存在是这个
// 目录确实是一个技能的唯一可靠标志。
func IterSkillDirs(root string) []string {
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return []string{}
	}

	entries, err := os.ReadDir(root)
	if err != nil {
		return []string{}
	}

	// **排序**（源实现用 `sorted(root.iterdir())`）
	names := make([]string, 0, len(entries))
	for _, item := range entries {
		names = append(names, item.Name())
	}
	sort.Strings(names)

	out := make([]string, 0, len(names))
	for _, name := range names {
		dir := filepath.Join(root, name)
		dirInfo, err := os.Stat(dir)
		if err != nil || !dirInfo.IsDir() {
			continue
		}
		mdPath := filepath.Join(dir, SkillMdFileName)
		mdInfo, err := os.Stat(mdPath)
		if err != nil || mdInfo.IsDir() {
			continue
		}
		out = append(out, dir)
	}
	return out
}

// SkillSidecarOverrides 是从 sidecar 读出的覆盖项。
type SkillSidecarOverrides struct {
	AutoInject    bool
	HasAutoInject bool
	// Enabled 是「是否启用」的覆盖值。**必须有 HasEnabled 陪跑**：
	// `false` 是一个有意义的、必须被尊重的值（技能已安装但被停用），
	// 用零值判空会让「停用」退化成「启用」。
	Enabled    bool
	HasEnabled bool
	Origin     string
	Version    string
}

// ReadSkillSidecar 读一个技能目录的 `.skill.json` 覆盖。
//
// 对应 `load_skill_dir` 里读 sidecar 的那一段。**三处条件覆盖**：
//
//	auto_inject → 有该键才覆盖（**`false` 也是有效值**）
//	origin      → **必须是字符串**
//	version     → 必须是**非空**字符串
//
// 第 1 步用 `HasAutoInject` 区分「没有该键」与「键值是 false」。
// 源实现是 `if "auto_inject" in meta`——用 `in` 而不是取值判空，
// 正是因为 `false` 是一个有意义的、必须被尊重的值。
//
// 坏 JSON 不报错：源实现记一条 warning 后当作空对象。
func ReadSkillSidecar(skillDir string) SkillSidecarOverrides {
	out := SkillSidecarOverrides{}

	sidecar := filepath.Join(skillDir, SkillMetaFileName)
	info, err := os.Stat(sidecar)
	if err != nil || info.IsDir() {
		return out
	}

	raw, err := os.ReadFile(sidecar)
	if err != nil {
		return out
	}

	var decoded any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return out
	}
	meta, isDict := decoded.(map[string]any)
	if !isDict {
		return out
	}

	if value, exists := meta["auto_inject"]; exists {
		out.HasAutoInject = true
		out.AutoInject = skillTruthy(value)
	}
	// `enabled` 与 `auto_inject` 同样用「有该键才覆盖」：停用的技能
	// 仍是一个已安装的技能，列表必须能列出它（只是状态是「未启用」）。
	if value, exists := meta["enabled"]; exists {
		out.HasEnabled = true
		out.Enabled = skillTruthy(value)
	}
	if origin, isString := meta["origin"].(string); isString {
		out.Origin = origin
	}
	if version, isString := meta["version"].(string); isString {
		if trimmed := strings.TrimSpace(version); trimmed != "" {
			out.Version = trimmed
		}
	}
	return out
}

// skillTruthy 复刻 Python 的真值判断。
func skillTruthy(value any) bool {
	switch typed := value.(type) {
	case nil:
		return false
	case bool:
		return typed
	case int:
		return typed != 0
	case int64:
		return typed != 0
	case float64:
		return typed != 0
	case string:
		return typed != ""
	case []any:
		return len(typed) > 0
	case map[string]any:
		return len(typed) > 0
	default:
		return true
	}
}

// LoadSkillDir 从一个目录加载技能定义。
//
// 对应 `load_skill_dir`。**九道校验，两处覆盖**：
//
//  1. `SKILL.md` 必须存在
//  2. **它必须 ≤ 10 MiB**
//  3. frontmatter 解析
//  4. `name` 必须是非空字符串
//  5. **`name` 必须等于目录名**
//  6. `description` 必须是非空字符串
//  7. **`description` ≤ 1024 字符**
//  8. `compatibility` 转字符串且 ≤ 500 字符
//  9. `metadata` 非映射则包装
//
// 第 5 道是**安全边界**：目录名与定义名不一致意味着「用 A 的
// 目录装 B 的定义」。那会让按名字查找与按目录遍历得到不同的
// 结果，而两者都自称是这个技能。
//
// 第 7 道与第 6 道的区别：空描述是「缺失」，超长描述是
// 「不合规」——两者都拒，但消息不同。
//
// sidecar 覆盖三处：`auto_inject`、`origin`、`version`。
// SkillSidecarSuffix 是单文件技能的后缀。
//
// **与 SkillMetaFileName 不是同一个东西**：
//
//	SkillSidecarSuffix = ".skill.json"   → `root/名字.skill.json` 是一个完整技能
//	SkillMetaFileName  = ".skill.json"   → `root/技能目录/.skill.json` 是元数据覆盖
//
// 名字差一个前导点，语义完全不同。对应 Python
// `skill/store.py` 里 `_iter_search` 的 `d.glob("*.skill.json")`
// 那一个来源。
const SkillSidecarSuffix = ".skill.json"

// IterSkillSidecarFiles 枚举一个根目录下的单文件技能。
//
// 对应 Python 的 `sorted(d.glob("*.skill.json"))`。**只看直接子文件**，
// 不递归；返回按文件名排序的完整路径。
//
// 根目录不存在或不是目录时返回空切片（不报错）——与
// `IterSkillDirs` 一致：一个还没建的技能根不是错误。
func IterSkillSidecarFiles(root string) []string {
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return []string{}
	}

	entries, err := os.ReadDir(root)
	if err != nil {
		return []string{}
	}

	out := make([]string, 0, len(entries))
	for _, item := range entries {
		if item.IsDir() {
			continue
		}
		name := item.Name()
		if !strings.HasSuffix(name, SkillSidecarSuffix) {
			continue
		}
		// **名字就是 `.skill.json` 本身时跳过**：那是目录级侧车的
		// 标志文件名，不是一个技能（它没有前缀）。
		if name == SkillSidecarSuffix {
			continue
		}
		out = append(out, filepath.Join(root, name))
	}
	sort.Strings(out)
	return out
}

// LoadSkillSidecarFile 解析一个单文件技能。
//
// 对应 Python `SkillStore._load(p)`。**16 个字段**：
//
//	name（必需）/ description / version / author / tags
//	exec.type → ExecType / exec.source → Source
//	parameters / installed_at / enabled / license / compatibility
//	allowed_tools / metadata / attachments / source_dir / auto_inject / origin
//
// 三个细节：
//
//  1. `exec` 是**嵌套对象**，`ExecType` 与 `Source` 从它里取；
//     缺省 `exec_type` 是 `"prompt"`
//  2. `enabled` 缺省 **true**，`auto_inject` 缺省 **true**
//  3. `ScopedDir`——不是，`SourceDir` 取 JSON 里的 `source_dir`，
//     **不从文件路径推断**（源实现如此）
//
// `Scope` 不在这里设：它由调用方按「这个文件来自哪个根」
// 赋值，与 Python 的 `_iter_search` 在 yield 时带出 scope 一致。
func LoadSkillSidecarFile(path string) (*SkillDef, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, SkillMdError{
			Message: fmt.Sprintf("skill json unreadable: %v", err),
		}
	}

	var data map[string]any
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil, SkillMdError{
			Message: fmt.Sprintf("skill json is not valid JSON: %v", err),
		}
	}

	nameValue, isString := data["name"].(string)
	if !isString || strings.TrimSpace(nameValue) == "" {
		return nil, SkillMdError{
			Message: "skill json 'name' is required and must be a non-empty string",
		}
	}

	// **exec 是嵌套对象**
	execType := "prompt"
	source := ""
	if execRaw, exists := data["exec"]; exists {
		if execCfg, isDict := execRaw.(map[string]any); isDict {
			if text, isString := execCfg["type"].(string); isString && text != "" {
				execType = text
			}
			source = skillText(execCfg["source"])
		}
	}

	def := &SkillDef{
		Name:          nameValue,
		Description:   skillText(data["description"]),
		Version:       skillText(data["version"]),
		Author:        skillText(data["author"]),
		Tags:          skillStringList(data["tags"]),
		ExecType:      execType,
		Source:        source,
		License:       skillText(data["license"]),
		Compatibility: skillText(data["compatibility"]),
		AllowedTools:  skillStringList(data["allowed_tools"]),
		Metadata:      map[string]any{},
		Attachments:   skillStringList(data["attachments"]),
		SourceDir:     skillText(data["source_dir"]),
		Origin:        skillText(data["origin"]),
	}

	if def.Version == "" {
		def.Version = SkillDefaultVersion
	}

	if params, exists := data["parameters"]; exists {
		if list, isList := params.([]any); isList {
			def.Parameters = list
		}
	}
	if meta, exists := data["metadata"]; exists {
		if dict, isDict := meta.(map[string]any); isDict {
			def.Metadata = dict
		}
	}

	// **两个默认 true 的布尔**
	if enabled, exists := data["enabled"]; exists {
		def.Enabled = skillTruthy(enabled)
	} else {
		def.Enabled = true
	}
	if autoInject, exists := data["auto_inject"]; exists {
		def.AutoInject = skillTruthy(autoInject)
	} else {
		def.AutoInject = true
	}

	// **installed_at 是浮点时间戳**。JSON 解码后数字一律是
	// float64，所以只需要这一个分支；传字符串时保持 0（宁可丢失也
	// 不猜）。
	if installed, exists := data["installed_at"]; exists {
		if value, isNumber := installed.(float64); isNumber {
			def.InstalledAt = value
		}
	}

	return def, nil
}

func LoadSkillDir(skillDir string) (*SkillDef, error) {
	mdPath := filepath.Join(skillDir, SkillMdFileName)

	info, err := os.Stat(mdPath)
	if err != nil || info.IsDir() {
		return nil, SkillMdError{
			Message: fmt.Sprintf("SKILL.md not found in %s", skillDir),
		}
	}
	// **1. 大小上限**
	if info.Size() > SkillMdMaxFileBytes {
		return nil, SkillMdError{
			Message: fmt.Sprintf("SKILL.md exceeds %d bytes (%d)",
				SkillMdMaxFileBytes, info.Size()),
		}
	}

	raw, err := os.ReadFile(mdPath)
	if err != nil {
		return nil, SkillMdError{
			Message: fmt.Sprintf("SKILL.md unreadable: %v", err),
		}
	}

	// **2. 解析**
	frontmatter, body, err := ParseFrontmatter(string(raw))
	if err != nil {
		return nil, err
	}

	// **3. name**
	nameValue, isString := frontmatter["name"].(string)
	if !isString || nameValue == "" {
		return nil, SkillMdError{
			Message: "frontmatter 'name' is required and must be a string",
		}
	}
	// **4. 必须等于目录名**
	dirName := filepath.Base(filepath.Clean(skillDir))
	if nameValue != dirName {
		return nil, SkillMdError{
			Message: fmt.Sprintf(
				"frontmatter name %q must equal directory name %q",
				nameValue, dirName),
		}
	}

	// **5. description**
	description, isString := frontmatter["description"].(string)
	if !isString || description == "" {
		return nil, SkillMdError{
			Message: "frontmatter 'description' is required and must be a string",
		}
	}
	// **6. 长度**
	if len([]rune(description)) > SkillMdMaxDescriptionChars {
		return nil, SkillMdError{
			Message: fmt.Sprintf("description exceeds %d chars (%d)",
				SkillMdMaxDescriptionChars, len([]rune(description))),
		}
	}

	// **7. compatibility**
	compatibility := ""
	if raw, exists := frontmatter["compatibility"]; exists && raw != nil {
		if text, isString := raw.(string); isString {
			compatibility = text
		} else {
			compatibility = skillText(raw)
		}
	}
	if len([]rune(compatibility)) > SkillMdMaxCompatibilityChars {
		return nil, SkillMdError{
			Message: fmt.Sprintf("compatibility exceeds %d chars (%d)",
				SkillMdMaxCompatibilityChars, len([]rune(compatibility))),
		}
	}

	// **8. metadata：非映射则包装**
	metadata := map[string]any{}
	if raw, exists := frontmatter["metadata"]; exists {
		if dict, isDict := raw.(map[string]any); isDict {
			metadata = dict
		} else if raw != nil {
			// **包装而不是丢弃**
			metadata = map[string]any{"value": raw}
		}
	}

	// **9. license**
	license := ""
	if raw, exists := frontmatter["license"]; exists && raw != nil {
		license = skillText(raw)
	}

	// **version**
	version := strings.TrimSpace(skillText(frontmatter["version"]))
	if version == "" {
		version = SkillDefaultVersion
	}

	// **sidecar 覆盖**
	autoInject := true
	enabled := true
	origin := ""
	sidecar := ReadSkillSidecar(skillDir)
	if sidecar.HasAutoInject {
		autoInject = sidecar.AutoInject
	}
	// **停用的技能仍然加载**：它只是 enabled=false，而不是从列表里消失。
	if sidecar.HasEnabled {
		enabled = sidecar.Enabled
	}
	if sidecar.Origin != "" {
		origin = sidecar.Origin
	}
	if sidecar.Version != "" {
		version = sidecar.Version
	}

	attachments, err := CollectSkillAttachments(skillDir)
	if err != nil {
		return nil, err
	}

	return &SkillDef{
		Name:          nameValue,
		Description:   description,
		Version:       version,
		ExecType:      SkillTypePrompt,
		Source:        body,
		License:       license,
		Compatibility: compatibility,
		AllowedTools:  NormalizeAllowedTools(frontmatter["allowed-tools"]),
		Metadata:      metadata,
		Tags:          []string{},
		Parameters:    []any{},
		Attachments:   attachments,
		SourceDir:     skillDir,
		AutoInject:    autoInject,
		Origin:        origin,
		Enabled:       enabled,
		Scope:         SkillStoreScopeUser,
	}, nil
}

// ---------- 内置技能根 ----------

// BuiltinSkillsRoot 返回内置技能的根目录。
//
// 对应 `builtin_skills_root`。**两处来源**：
//
//	环境变量 `CHIRON_BUILTIN_SKILLS_PATH` → 显式，缺失时记警告
//	`<repo>/market/skills`               → 隐式，缺失时记警告
//
// 返回 `("", false)` 表示没有可用的内置根。**不报错**：内置
// 技能缺失不该让整个技能系统不可用。
//
// 第二个参数区分「显式指定但不存在」与「默认位置不存在」——
// 前者需要运维注意，后者是正常情形。
func BuiltinSkillsRoot() (string, bool, bool) {
	override := strings.TrimSpace(os.Getenv(SkillMdBuiltinEnv))
	if override != "" {
		info, err := os.Stat(override)
		if err == nil && info.IsDir() {
			return override, true, true
		}
		return "", false, true
	}

	// **默认位置**：相对当前工作目录找 `market/skills`
	candidate := filepath.Join("market", "skills")
	info, err := os.Stat(candidate)
	if err == nil && info.IsDir() {
		return candidate, true, false
	}
	return "", false, false
}

// DedupeSkillRoots 去重一组根目录。
//
// 对应 `builtin_skill_roots` 末尾的去重：**按解析后的绝对路径**
// 判重，保留首次出现的顺序。
//
// 按绝对值而不是原始字符串：`./market/skills` 与
// `market/skills` 是同一个目录，字符串比较会当成两个。
func DedupeSkillRoots(roots []string) []string {
	out := make([]string, 0, len(roots))
	seen := make(map[string]struct{}, len(roots))

	for _, root := range roots {
		key := root
		if resolved, err := pathresolve.Resolve(root); err == nil {
			key = resolved
		}
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, root)
	}
	return out
}

// ---------- 描述 ----------

// DescribeSkillDirLoad 返回加载结果的一行描述。
//
// **不含正文**：那是技能的实际内容。
func DescribeSkillDirLoad(skill *SkillDef) string {
	if skill == nil {
		return "skill dir: not loaded"
	}
	return fmt.Sprintf("skill dir: %s v%s, %d attachment(s), %d tool(s)",
		skill.Name, skill.Version, len(skill.Attachments), len(skill.AllowedTools))
}

// DescribeAttachments 返回附件列表的一行描述。
func DescribeAttachments(attachments []string) string {
	return fmt.Sprintf("skill attachments: %d file(s)", len(attachments))
}
