package plugins

import (
	"bytes"
	"strings"
)

// SkillMeta 是 SKILL.md frontmatter 的最小投影。
type SkillMeta struct {
	Name        string
	Description string
}

// ParseSkillMetadata 解析 SKILL.md 的 YAML frontmatter。
//
// 只取 name 与 description：能力搜索需要这两个字段，其余元数据留给
// 技能运行时。没有 frontmatter 时返回零值，调用方用目录名兜底。
func ParseSkillMetadata(raw []byte) SkillMeta {
	text := string(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}))
	lines := strings.Split(text, "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return SkillMeta{}
	}

	var meta SkillMeta
	inDescription := false
	var descriptionLines []string

	for _, line := range lines[1:] {
		trimmed := strings.TrimSpace(line)
		if trimmed == "---" {
			break
		}

		if inDescription {
			if line != "" && (strings.HasPrefix(line, "  ") || strings.HasPrefix(line, "\t")) {
				if trimmed != "" {
					descriptionLines = append(descriptionLines, trimmed)
				}
				continue
			}
			inDescription = false
		}

		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		key, value, ok := strings.Cut(trimmed, ":")
		if !ok {
			continue
		}
		switch strings.TrimSpace(key) {
		case "name":
			meta.Name = StripQuotes(strings.TrimSpace(value))
		case "description":
			value = strings.TrimSpace(value)
			switch value {
			case ">", "|", ">-", "|-":
				inDescription = true
			default:
				meta.Description = StripQuotes(value)
			}
		}
	}

	if meta.Description == "" && len(descriptionLines) > 0 {
		meta.Description = strings.Join(descriptionLines, " ")
	}
	return meta
}
