package api

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/core"
	"github.com/JulyZ0/chiron-desktop/internal/plugins"
)

const (
	// capabilitySearchDefaultLimit 是本地能力搜索的默认条数。
	capabilitySearchDefaultLimit = 20
	// capabilitySearchMaxLimit 是本地能力搜索的硬上限。
	capabilitySearchMaxLimit = 100
)

// localCommandCapabilities 把 zcode 命令转成能力目录。
//
// 命令是本地唯一稳定的能力载体：安装包自带 bundled/zcode-plugins，
// 不依赖引擎在线，也不需要额外的 capabilities 表。
func localCommandCapabilities(commands []plugins.ZcodeCommand) []core.Capability {
	out := make([]core.Capability, 0, len(commands))
	for _, command := range commands {
		description := strings.TrimSpace(command.Description)
		if description == "" {
			description = strings.TrimSpace(command.ArgumentHint)
		}
		capability := core.NewCapability(
			"zcode:"+command.Plugin+":"+command.Name,
			command.Name,
			description,
			core.WorkstationPlugin,
			core.CapabilityTypeTool,
		)
		capability.Tags = []string{command.Plugin, command.Source}
		out = append(out, capability)
	}
	return out
}

// localSkillCapabilities 扫描 zcode 技能目录（<skills>/<skill>/SKILL.md）。
//
// 只取 frontmatter 的 name/description；解析失败或文件缺失就跳过，
// 一个坏技能不该让整页搜索失败。
func localSkillCapabilities(skillRoots []string) []core.Capability {
	out := make([]core.Capability, 0, len(skillRoots))
	for _, root := range skillRoots {
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			raw, err := os.ReadFile(filepath.Join(root, entry.Name(), "SKILL.md"))
			if err != nil {
				continue
			}
			meta := plugins.ParseSkillMetadata(raw)
			name := strings.TrimSpace(meta.Name)
			if name == "" {
				name = entry.Name()
			}
			capability := core.NewCapability(
				"skill:"+name,
				name,
				strings.TrimSpace(meta.Description),
				core.WorkstationSkill,
				core.CapabilityTypeTemplate,
			)
			capability.Tags = []string{entry.Name()}
			out = append(out, capability)
		}
	}
	return out
}

// SearchCapabilitiesLocal 在本地 zcode 命令目录里检索能力。
//
// 与 `/v1/capabilities` 的代理端点并存：这里只读、不依赖引擎，
// 数据源是 bundled/zcode-plugins 下的命令文件。
func (h *SystemHandler) SearchCapabilitiesLocal(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Query           string `json:"query"`
		WorkstationType string `json:"workstation"`
		CapabilityType  string `json:"type"`
		Limit           int    `json:"limit"`
	}
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, ErrInvalidReq)
		return
	}
	query := strings.TrimSpace(body.Query)
	if query == "" {
		BadRequest(w, "query is required")
		return
	}

	limit := body.Limit
	if limit <= 0 {
		limit = capabilitySearchDefaultLimit
	}
	if limit > capabilitySearchMaxLimit {
		limit = capabilitySearchMaxLimit
	}

	root := plugins.ResolveZcodeRoot()
	capabilities := localCommandCapabilities(plugins.LoadZcodeCommands(root))
	capabilities = append(capabilities, localSkillCapabilities(plugins.EnabledZcodeSkillRoots(root))...)
	results := core.SearchCapabilities(capabilities, core.CapabilitySearchRequest{
		Query:           query,
		WorkstationType: strings.TrimSpace(body.WorkstationType),
		CapabilityType:  strings.TrimSpace(body.CapabilityType),
		Limit:           limit,
	})

	items := make([]map[string]any, 0, len(results))
	for _, capability := range results {
		items = append(items, map[string]any{
			"id":          capability.CapabilityID,
			"name":        capability.Name,
			"description": capability.Description,
			"workstation": capability.WorkstationType,
			"type":        capability.CapabilityType,
			"tags":        capability.Tags,
		})
	}

	OK(w, map[string]any{
		"query":   query,
		"count":   len(items),
		"results": items,
		"summary": core.DescribeCapabilitySearch(results),
	})
}
