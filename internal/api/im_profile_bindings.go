package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/JulyZ0/chiron-desktop/config"
	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/im"
	"github.com/JulyZ0/chiron-desktop/internal/plugins"
	"github.com/JulyZ0/chiron-desktop/internal/skill"
)

type imProfileCatalog struct {
	providers       map[string]struct{}
	usableProviders map[string]struct{}
	models          map[string]map[string]struct{}
	tools           map[string]struct{}
	skills          map[string]struct{}
	plugins         map[string]struct{}
}

func (h *IMHandler) validateProfileBindingsForSave(w http.ResponseWriter, r *http.Request, claims *auth.Claims, p *im.Profile) bool {
	catalog, err := h.loadIMProfileCatalog(r.Context(), claims, p)
	if err != nil {
		ServiceUnavailable(w, "profile catalog unavailable: "+err.Error())
		return false
	}
	if err := validateProfileBindings(p, catalog); err != nil {
		BadRequest(w, err.Error())
		return false
	}
	return true
}

func (h *IMHandler) loadIMProfileCatalog(ctx context.Context, claims *auth.Claims, p *im.Profile) (*imProfileCatalog, error) {
	if claims == nil {
		return nil, fmt.Errorf("missing authenticated user")
	}
	if h.profileCatalogLoader != nil {
		return h.profileCatalogLoader(ctx, claims, p)
	}
	catalog := &imProfileCatalog{
		providers:       make(map[string]struct{}, len(llmProviderCatalog)),
		usableProviders: make(map[string]struct{}),
		models:          make(map[string]map[string]struct{}),
		tools:           make(map[string]struct{}),
		skills:          make(map[string]struct{}),
		plugins:         make(map[string]struct{}),
	}
	for _, preset := range llmProviderCatalog {
		catalog.providers[preset.ID] = struct{}{}
		if !preset.RequiresKey {
			catalog.usableProviders[preset.ID] = struct{}{}
		}
	}

	provider := strings.ToLower(strings.TrimSpace(p.Provider))
	model := strings.TrimSpace(p.Model)
	if provider != "" || model != "" {
		if db.Pool == nil {
			return nil, fmt.Errorf("database unavailable, cannot verify model/provider")
		}
		if err := loadModelCatalog(ctx, catalog); err != nil {
			return nil, err
		}
	}

	if toolNames, _ := profileToolNames(p.Tools); len(toolNames) > 0 {
		if h.python == nil {
			return nil, fmt.Errorf("python engine unavailable, cannot verify tools")
		}
		var out struct {
			Tools []struct {
				Name     string `json:"name"`
				Function struct {
					Name string `json:"name"`
				} `json:"function"`
			} `json:"tools"`
		}
		if err := h.python.GetJSON(ctx, "/v1/tools", &out); err != nil {
			return nil, fmt.Errorf("load tool catalog: %w", err)
		}
		for _, tool := range out.Tools {
			name := strings.TrimSpace(tool.Function.Name)
			if name == "" {
				name = strings.TrimSpace(tool.Name)
			}
			if name != "" {
				catalog.tools[name] = struct{}{}
			}
		}
	}

	if len(p.Skills) > 0 {
		// **Go 原生枚举**——不再走 `upstreamClient.GetJSON("/v1/skills")`。
		//
		// 与 Python 的 `SkillStore.list()` 等价：数据源都是文件系统，枚举
		// 规则也一致（单文件技能 + SKILL.md 目录两种形式），第 233 轮做过
		// 跨语言逐项对比（4 个技能的名字/形式/所在根/描述/去重优先级全一致）。
		//
		// **额外根来自 zcode 插件**，对应 Python `builtin_skill_roots()` 里
		// 的 `enabled_skill_roots()`。它要求显式传包目录，所以这里先
		// `ResolveZcodeRoot()` 定位（环境变量 → 可执行文件同级 → 工作目录）。
		//
		// **不再要求 Python 可用**：这是相对原实现的可用性提升。Python 挂掉
		// 时工具校验仍会失败（工具定义来自 Python），但技能校验能过。
		//
		// 共享技能根（`<数据目录>/skills`）排在最前：`/v1/skills/install` 与
		// 技能页都按这个根读写，枚举不带上它会让「页面里能看见的技能」在
		// IM 绑定校验时被判成 unknown。
		extraRoots := append([]string{skillDataRoot()}, plugins.AllEnabledZcodeSkillRoots()...)
		roots, err := skill.ResolveSkillRootsWith(
			"", int64(claims.TenantID), claims.UserID, "", extraRoots)
		if err != nil {
			return nil, fmt.Errorf("resolve skill roots: %w", err)
		}
		for _, entry := range roots.Search {
			rootDir := entry[0]
			// **形式一：单文件技能 `root/名字.skill.json`**
			for _, path := range skill.IterSkillSidecarFiles(rootDir) {
				def, loadErr := skill.LoadSkillSidecarFile(path)
				if loadErr != nil {
					// **与 Python 一致：坏文件跳过，不中断整次校验**
					continue
				}
				if name := strings.TrimSpace(def.Name); name != "" {
					catalog.skills[name] = struct{}{}
				}
			}
			// **形式二：`root/技能目录/SKILL.md`**
			for _, skillDir := range skill.IterSkillDirs(rootDir) {
				def, loadErr := skill.LoadSkillDir(skillDir)
				if loadErr != nil {
					continue
				}
				if name := strings.TrimSpace(def.Name); name != "" {
					catalog.skills[name] = struct{}{}
				}
			}
		}
	}

	if len(p.Plugins) > 0 {
		names, err := imPluginNamesForUser(claims.UserID)
		if err != nil {
			return nil, fmt.Errorf("load plugin catalog: %w", err)
		}
		catalog.plugins = names
	}
	return catalog, nil
}

func loadModelCatalog(ctx context.Context, catalog *imProfileCatalog) error {
	rows, err := db.Pool.Query(ctx, `SELECT COALESCE(provider,''), COALESCE(name,'') FROM llm_models WHERE enabled = true`)
	if err != nil {
		return fmt.Errorf("load models: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var provider, name string
		if rows.Scan(&provider, &name) != nil {
			continue
		}
		provider = strings.ToLower(strings.TrimSpace(provider))
		name = strings.TrimSpace(name)
		if provider == "" || name == "" {
			continue
		}
		if catalog.models[provider] == nil {
			catalog.models[provider] = make(map[string]struct{})
		}
		catalog.models[provider][name] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("load models: %w", err)
	}

	keyRows, err := db.Pool.Query(ctx, `SELECT DISTINCT provider FROM llm_provider_keys WHERE status = 'active'`)
	if err != nil {
		return fmt.Errorf("load provider keys: %w", err)
	}
	defer keyRows.Close()
	for keyRows.Next() {
		var provider string
		if keyRows.Scan(&provider) != nil {
			continue
		}
		if provider = strings.ToLower(strings.TrimSpace(provider)); provider != "" {
			catalog.usableProviders[provider] = struct{}{}
		}
	}
	return keyRows.Err()
}

func validateProfileBindings(p *im.Profile, catalog *imProfileCatalog) error {
	if p == nil || catalog == nil {
		return nil
	}
	provider := strings.ToLower(strings.TrimSpace(p.Provider))
	model := strings.TrimSpace(p.Model)
	if provider != "" {
		if _, ok := catalog.providers[provider]; !ok {
			return fmt.Errorf("provider %q is not in the provider catalog", p.Provider)
		}
		if _, ok := catalog.usableProviders[provider]; !ok {
			return fmt.Errorf("provider %q has no usable key", p.Provider)
		}
	}
	if model != "" {
		if provider != "" {
			if _, ok := catalog.models[provider][model]; !ok {
				return fmt.Errorf("model %q is not available for provider %q", model, p.Provider)
			}
		} else if !modelAvailable(catalog, model) {
			return fmt.Errorf("model %q is not available", model)
		}
	}

	toolNames, err := profileToolNames(p.Tools)
	if err != nil {
		return err
	}
	for _, name := range toolNames {
		if _, ok := catalog.tools[name]; !ok {
			return fmt.Errorf("tools: unknown tool %q", name)
		}
	}
	for _, name := range p.Skills {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		if _, ok := catalog.skills[name]; !ok {
			return fmt.Errorf("skills: unknown skill %q", name)
		}
	}
	for _, name := range p.Plugins {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		if _, ok := catalog.plugins[name]; !ok {
			return fmt.Errorf("plugins: unknown plugin %q", name)
		}
	}
	return nil
}

func modelAvailable(catalog *imProfileCatalog, model string) bool {
	for provider, models := range catalog.models {
		if _, ok := models[model]; !ok {
			continue
		}
		if _, ok := catalog.providers[provider]; !ok {
			continue
		}
		if _, ok := catalog.usableProviders[provider]; ok {
			return true
		}
	}
	return false
}

func profileToolNames(raw json.RawMessage) ([]string, error) {
	if len(raw) == 0 || strings.TrimSpace(string(raw)) == "" || string(raw) == "null" {
		return nil, nil
	}
	var items []any
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, fmt.Errorf("tools must be a JSON array")
	}
	names := make([]string, 0, len(items))
	for i, item := range items {
		switch v := item.(type) {
		case string:
			name := strings.TrimSpace(v)
			if name == "" {
				return nil, fmt.Errorf("tools[%d] is empty", i)
			}
			names = append(names, name)
		case map[string]any:
			name, _ := v["name"].(string)
			name = strings.TrimSpace(name)
			if name == "" {
				return nil, fmt.Errorf("tools[%d].name is required", i)
			}
			names = append(names, name)
		default:
			return nil, fmt.Errorf("tools[%d] must be a string or object", i)
		}
	}
	return names, nil
}

func imPluginNamesForUser(userID string) (map[string]struct{}, error) {
	root := strings.TrimSpace(os.Getenv("PLUGIN_DATA_DIR"))
	if root == "" {
		root = filepath.Join(config.GetDefaultDataDir(), "plugins")
	}
	safe := filepath.Clean(filepath.Base(userID))
	if safe == "." || safe == "" {
		safe = "unknown"
	}
	path := filepath.Join(root, safe, "plugins.json")
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]struct{}{}, nil
		}
		return nil, err
	}
	var doc struct {
		MCPServers []struct {
			Name string `json:"name"`
		} `json:"mcp_servers"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	out := make(map[string]struct{}, len(doc.MCPServers))
	for _, server := range doc.MCPServers {
		if name := strings.TrimSpace(server.Name); name != "" {
			out[name] = struct{}{}
		}
	}
	return out, nil
}
