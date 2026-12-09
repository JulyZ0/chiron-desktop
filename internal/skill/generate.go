package skill

import (
	"fmt"
	"strings"
)

// 技能生成的常量。对应 skill/generate.py:9-11。
const (
	// SkillGenerateMaxTokens 是生成 SKILL.md 的输出上限。
	SkillGenerateMaxTokens = 1200
	// SkillGenerateMaxNameChars 是生成名字的字符上限。
	SkillGenerateMaxNameChars = 64
	// SkillSlugMaxChars 是从描述派生的 slug 长度上限。
	SkillSlugMaxChars = 32
	// SkillSlugFallback 是派生失败时的兜底名字。
	SkillSlugFallback = "generated_skill"
)

// SlugifySkillName 从一个描述派生技能名。
//
// 对应 `slugify`。**六步**：
//
//  1. 去空白并小写
//  2. **ASCII 字母数字与 `-` / `_` 保留**
//  3. **空白（空格、制表、回车、换行）变成 `_`**
//  4. **其他字符直接丢弃**
//  5. 去掉首尾 `_`，**把连续的 `__` 折叠成一个**
//  6. 截断到 32 字符后**再去一次首尾 `_`**
//
// 第 4 步有一个必须注意的后果：**中文全部被丢弃**。
// `SlugifySkillName("中文技能")` 得到空串，然后落到兜底的
// `generated_skill`。
//
// 这是刻意保守的：技能名要当目录名用，而目录名在跨平台、
// 跨文件系统时对 Unicode 归一的处理不一致。用 ASCII 是唯一
// 安全的选择。
func SlugifySkillName(description string) string {
	raw := strings.ToLower(strings.TrimSpace(description))

	var builder strings.Builder
	builder.Grow(len(raw))
	for _, char := range raw {
		switch {
		case char < 128 && (isSlugAlnum(char) || char == '-' || char == '_'):
			builder.WriteRune(char)
		case char == ' ' || char == '\t' || char == '\r' || char == '\n':
			builder.WriteRune('_')
		default:
			// **丢弃**
		}
	}

	slug := strings.Trim(builder.String(), "_")
	// **循环折叠连续的 `__`**
	for strings.Contains(slug, "__") {
		slug = strings.ReplaceAll(slug, "__", "_")
	}

	// **截断后可能露出尾部的 `_`，再去一次**
	if len(slug) > SkillSlugMaxChars {
		slug = slug[:SkillSlugMaxChars]
	}
	slug = strings.Trim(slug, "_")

	if slug == "" {
		return SkillSlugFallback
	}
	return slug
}

// isSlugAlnum 判断是否是 ASCII 字母或数字。
func isSlugAlnum(char rune) bool {
	if char >= 'a' && char <= 'z' {
		return true
	}
	if char >= 'A' && char <= 'Z' {
		return true
	}
	return char >= '0' && char <= '9'
}

// IsSafeGeneratedSkillName 判断一个名字能否当技能名。
//
// 对应 `_name_is_safe`：转调 `validate_skill_name`，失败返回 false。
func IsSafeGeneratedSkillName(name string) bool {
	_, err := ValidateSkillName(name)
	return err == nil
}

// ExtractSkillMarkdown 从模型输出里提取 markdown 正文。
//
// 对应 `extract_markdown`。**四步**：
//
//  1. 去空白
//  2. **不以 ``` 开头 → 原样返回**
//  3. 去掉第一行（围栏行）
//  4. **最后一行 strip 后以 ``` 开头 → 去掉它**
//
// 第 4 步用 `startswith` 而不是相等：模型常写
// ` ```end ` 或 ` ```markdown ` 这样的收尾行。
//
// 没有收尾围栏时不报错——只是少了一步。模型经常忘记闭合。
func ExtractSkillMarkdown(text string) string {
	raw := strings.TrimSpace(text)
	if !strings.HasPrefix(raw, "```") {
		return raw
	}

	lines := strings.Split(raw, "\n")
	body := lines[1:]
	if len(body) > 0 {
		last := strings.TrimSpace(body[len(body)-1])
		if strings.HasPrefix(last, "```") {
			body = body[:len(body)-1]
		}
	}
	return strings.TrimSpace(strings.Join(body, "\n"))
}

// SkillGenerateOutcome 是一次技能生成的结果。
type SkillGenerateOutcome struct {
	OK    bool
	Name  string
	Text  string
	Skill *SkillDef
	Path  string
	Error string
}

// Dict 转成对外字典。
func (o SkillGenerateOutcome) Dict() map[string]any {
	out := map[string]any{
		"ok":   o.OK,
		"name": o.Name,
		"text": o.Text,
		"path": o.Path,
	}
	if o.Error != "" {
		out["error"] = o.Error
	}
	if o.Skill != nil {
		out["skill"] = SkillDict(*o.Skill)
	}
	return out
}

// ValidateGeneratedSkillName 校验一个生成的名字。
//
// 对应生成流程里对名字的两道检查：长度上限 64 与
// `validate_skill_name` 的格式。
//
// **长度检查在格式检查之前**：一个 200 字符的名字在格式上
// 也可能是合法的（`validate_skill_name` 的正则已含上限），
// 但先报「太长」比报「格式不对」对用户更有用。
func ValidateGeneratedSkillName(name string) (string, error) {
	trimmed := strings.TrimSpace(name)
	if len([]rune(trimmed)) > SkillGenerateMaxNameChars {
		return "", fmt.Errorf("skill name is too long (max %d characters)",
			SkillGenerateMaxNameChars)
	}
	return ValidateSkillName(trimmed)
}

// ---------- 描述 ----------

// DescribeSlugify 返回派生结果的一行描述。
func DescribeSlugify(description string) string {
	return fmt.Sprintf("skill slug: %s -> %s",
		truncateSkillText(description, 40), SlugifySkillName(description))
}

// truncateSkillText 按字符截断。
func truncateSkillText(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…"
}
