package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/agent"
	"github.com/JulyZ0/chiron-desktop/internal/skill"
)

// skillToolStore 是 skill_discover/list/install/run/generate 的数据面。
//
// 目录优先级：**安装根 → 项目层（`<workspace>/.chiron/skills`）→ 用户/租户/
// 共享/内置层**（后者复用 internal/skill 的 ResolveSkillRoots）。
//
// 安装根（`shared`）是「这台机器上的技能」那一层，桌面版固定为
// `<数据目录>/skills`，与技能页 `/v1/skills` 扫的是同一个目录。**这一条
// 是这类 bug 的根**：安装写 A 目录、列表扫 B 目录时，装成功的技能在页面
// 上永远看不见。所以写入只用 installRoot() 一处，读取用它 + 其余层。
type skillToolStore struct {
	root   string
	shared string
	tenant string
	userID string
	chat   func(ctx context.Context, system, user string) (string, error)
	runner agent.ToolRunner
	client *http.Client
}

func (s *skillToolStore) tenantID() int64 {
	if parsed, err := strconv.ParseInt(strings.TrimSpace(s.tenant), 10, 64); err == nil {
		return parsed
	}
	return 0
}

func (s *skillToolStore) projectRoot() string {
	if strings.TrimSpace(s.root) != "" {
		return filepath.Join(s.root, ".chiron", "skills")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".chiron", "skills")
	}
	return filepath.Join(home, ".chiron", "skills")
}

// installRoot 返回技能**安装写入**的唯一目录。
//
// 未注入 `shared` 时退回项目层（工具在无共享根的场合仍按项目装），
// 但只要调用方给了共享根，写入就与技能页 `/v1/skills` 的扫描根一致。
func (s *skillToolStore) installRoot() string {
	if trimmed := strings.TrimSpace(s.shared); trimmed != "" {
		return trimmed
	}
	return s.projectRoot()
}

func (s *skillToolStore) httpClient() *http.Client {
	if s.client != nil {
		return s.client
	}
	return &http.Client{Timeout: 15 * time.Second}
}

// searchRoots 返回按优先级排序的技能目录（安装根在最前）。
func (s *skillToolStore) searchRoots() [][2]string {
	install := s.installRoot()
	// 没有共享根时安装根就是工作区的项目层，作用域按「显式 root」报，
	// 否则工具侧的清单会把项目技能说成用户级技能。
	installScope := skill.SkillStoreScopeUser
	if strings.TrimSpace(s.shared) == "" {
		installScope = skill.SkillStoreScopeRoot
	}
	search := [][2]string{{install, installScope}}
	add := func(dir, scope string) {
		for _, existing := range search {
			if existing[0] == dir {
				return
			}
		}
		search = append(search, [2]string{dir, scope})
	}
	// **项目层**：工作区里跟着仓库走的技能（只读层，安装不写这里）。
	add(s.projectRoot(), skill.SkillStoreScopeRoot)
	resolved, err := skill.ResolveSkillRoots("", s.tenantID(), s.userID, "")
	if err != nil {
		return search
	}
	for _, entry := range resolved.Search {
		add(entry[0], entry[1])
	}
	return search
}

func (s *skillToolStore) List(ctx context.Context) (map[string]any, error) {
	skills := make([]map[string]any, 0)
	seen := map[string]bool{}
	warnings := make([]string, 0)
	roots := make([]string, 0)
	var localRoot string
	for _, entry := range s.searchRoots() {
		root, scope := entry[0], entry[1]
		roots = append(roots, root)
		if len(roots) == 1 {
			localRoot = root
		}
		for _, dir := range skill.IterSkillDirs(root) {
			def, err := skill.LoadSkillDir(dir)
			if err != nil {
				warnings = append(warnings, fmt.Sprintf("%s: %v", dir, err))
				continue
			}
			if seen[def.Name] {
				continue
			}
			seen[def.Name] = true
			skill.ApplySkillScopeOrigin(def, scope)
			item := skill.SkillDict(*def)
			item["scope"] = scope
			// `source` 是 `scope` 的别名（与 SkillPayload 一致）：前端按
			// `source` 分组，只给 scope 会让所有条目都落进「自定义」。
			item["source"] = scope
			skills = append(skills, item)
		}
	}
	payload := map[string]any{
		"skills": skills,
		"count":  len(skills),
		"roots":  roots,
	}
	if localRoot != "" {
		payload["root"] = localRoot
	}
	if len(warnings) > 0 {
		payload["warnings"] = warnings
	}
	return payload, nil
}

func (s *skillToolStore) Discover(ctx context.Context, rawURL string) (map[string]any, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		listed, _ := s.List(ctx)
		listed["ok"] = true
		listed["source"] = "local"
		return listed, nil
	}
	text, err := s.fetch(ctx, rawURL)
	if err != nil {
		return map[string]any{"ok": false, "error": err.Error()}, nil
	}
	frontmatter, body, err := skill.ParseFrontmatter(text)
	if err != nil {
		return map[string]any{"ok": false, "error": err.Error()}, nil
	}
	name, _ := frontmatter["name"].(string)
	description, _ := frontmatter["description"].(string)
	version, _ := frontmatter["version"].(string)
	return map[string]any{
		"ok":          true,
		"source":      "remote",
		"url":         rawURL,
		"name":        name,
		"description": description,
		"version":     version,
		"bytes":       len([]byte(text)),
		"body_bytes":  len([]byte(body)),
	}, nil
}

func (s *skillToolStore) Install(ctx context.Context, rawURL, inline, file string) (map[string]any, error) {
	text := ""
	source := ""
	switch {
	case strings.TrimSpace(inline) != "":
		text = inline
		source = "inline"
	case strings.TrimSpace(file) != "":
		path := strings.TrimSpace(file)
		if _, err := skill.ContainedInAny(path, []string{s.root}); err != nil {
			return map[string]any{"ok": false, "error": err.Error()}, nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return map[string]any{"ok": false, "error": err.Error()}, nil
		}
		if len(data) > skill.SkillMdMaxFileBytes {
			return map[string]any{"ok": false, "error": "skill file is too large"}, nil
		}
		text = string(data)
		source = "file"
	case strings.TrimSpace(rawURL) != "":
		fetched, err := s.fetch(ctx, rawURL)
		if err != nil {
			return map[string]any{"ok": false, "error": err.Error()}, nil
		}
		text = fetched
		source = "url"
	default:
		return map[string]any{"ok": false, "error": "one of url, file, inline is required"}, nil
	}

	markdown, name, err := normalizeSkillInstallText(text)
	if err != nil {
		return map[string]any{"ok": false, "error": err.Error()}, nil
	}
	dir := filepath.Join(s.installRoot(), name)
	target := filepath.Join(dir, skill.SkillMdFileName)
	if existing, readErr := os.ReadFile(target); readErr == nil {
		if string(existing) == markdown {
			return map[string]any{"ok": true, "name": name, "path": target,
				"scope": skill.SkillStoreScopeUser, "root": s.installRoot(), "already_installed": true}, nil
		}
		return map[string]any{"ok": false, "error": fmt.Sprintf("skill %q is already installed with different content", name)}, nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return map[string]any{"ok": false, "error": err.Error()}, nil
	}
	if err := os.WriteFile(target, []byte(markdown), 0o644); err != nil {
		return map[string]any{"ok": false, "error": err.Error()}, nil
	}
	return map[string]any{"ok": true, "name": name, "path": target,
		"scope": skill.SkillStoreScopeUser, "root": s.installRoot(),
		"source": source, "bytes": len([]byte(markdown))}, nil
}

func (s *skillToolStore) Run(ctx context.Context, name string, params map[string]any) (map[string]any, error) {
	def, err := s.findSkill(name)
	if err != nil {
		return map[string]any{"ok": false, "error": err.Error()}, nil
	}

	if exec, ok := def.Metadata["exec"].(map[string]any); ok {
		if template, ok := exec["command"].(string); ok && strings.TrimSpace(template) != "" {
			if s.runner == nil {
				return map[string]any{"ok": false, "error": "skill shell execution unavailable: runtime is not attached"}, nil
			}
			stringParams, err := skill.ValidateSkillShellParams(params)
			if err != nil {
				return map[string]any{"ok": false, "error": err.Error()}, nil
			}
			command, err := skill.RenderSkillShellCommand(template, stringParams)
			if err != nil {
				return map[string]any{"ok": false, "error": err.Error()}, nil
			}
			output, runErr := s.runner.Run(ctx, "execute_command", map[string]any{"command": command})
			payload := map[string]any{
				"ok":      runErr == nil,
				"mode":    "shell",
				"name":    def.Name,
				"command": command,
				"output":  output,
			}
			if runErr != nil {
				payload["error"] = runErr.Error()
			}
			return payload, nil
		}
	}

	prompt := skill.RenderSkillPromptTemplate(def.Source, params)
	return map[string]any{
		"ok":            true,
		"mode":          "prompt",
		"name":          def.Name,
		"description":   def.Description,
		"prompt":        prompt,
		"allowed_tools": def.AllowedTools,
		"attachments":   def.Attachments,
	}, nil
}

func (s *skillToolStore) Generate(ctx context.Context, description, name string, install bool) (map[string]any, error) {
	description = strings.TrimSpace(description)
	if description == "" {
		return map[string]any{"ok": false, "error": "description is required"}, nil
	}
	if s.chat == nil {
		return map[string]any{"ok": false, "error": "skill generation unavailable: model is not attached"}, nil
	}
	reply, err := s.chat(ctx, skillGenerateSystemPrompt, description)
	if err != nil {
		return map[string]any{"ok": false, "error": err.Error()}, nil
	}
	markdown := skill.ExtractSkillMarkdown(reply)
	frontmatter, _, err := skill.ParseFrontmatter(markdown)
	if err != nil {
		return map[string]any{"ok": false, "error": "generated skill is invalid: " + err.Error()}, nil
	}
	generatedName, _ := frontmatter["name"].(string)
	if strings.TrimSpace(name) != "" && strings.TrimSpace(name) != generatedName {
		return map[string]any{
			"ok":    false,
			"error": fmt.Sprintf("requested name %q does not match generated frontmatter name %q", name, generatedName),
		}, nil
	}
	validName, err := skill.ValidateGeneratedSkillName(generatedName)
	if err != nil {
		return map[string]any{"ok": false, "error": "generated skill name is invalid: " + err.Error()}, nil
	}

	outcome := skill.SkillGenerateOutcome{
		OK:   true,
		Name: validName,
		Text: markdown,
	}
	if install {
		dir := filepath.Join(s.installRoot(), validName)
		target := filepath.Join(dir, skill.SkillMdFileName)
		if _, statErr := os.Stat(target); statErr == nil {
			return map[string]any{"ok": false, "error": fmt.Sprintf("skill %q is already installed", validName)}, nil
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return map[string]any{"ok": false, "error": err.Error()}, nil
		}
		if err := os.WriteFile(target, []byte(markdown), 0o644); err != nil {
			return map[string]any{"ok": false, "error": err.Error()}, nil
		}
		outcome.Path = target
		if def, loadErr := skill.LoadSkillDir(dir); loadErr == nil {
			outcome.Skill = def
		}
	}
	return outcome.Dict(), nil
}

func (s *skillToolStore) findSkill(name string) (*skill.SkillDef, error) {
	validName, err := skill.ValidateSkillName(name)
	if err != nil {
		return nil, err
	}
	for _, entry := range s.searchRoots() {
		dir := filepath.Join(entry[0], validName)
		if _, statErr := os.Stat(filepath.Join(dir, skill.SkillMdFileName)); statErr == nil {
			return skill.LoadSkillDir(dir)
		}
	}
	return nil, fmt.Errorf("skill %q is not installed", validName)
}

func (s *skillToolStore) fetch(ctx context.Context, rawURL string) (string, error) {
	parsed, err := url.Parse(rawURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return "", errors.New("skill url must be http(s)")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", err
	}
	response, err := s.httpClient().Do(request)
	if err != nil {
		return "", err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return "", fmt.Errorf("skill fetch failed: HTTP %d", response.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, skill.SkillMdMaxFileBytes+1))
	if err != nil {
		return "", err
	}
	if len(data) > skill.SkillMdMaxFileBytes {
		return "", errors.New("skill file is too large")
	}
	return string(data), nil
}

// normalizeSkillInstallText 接受 SKILL.md 或 inline JSON，返回规范化的
// SKILL.md 与技能名。
func normalizeSkillInstallText(text string) (string, string, error) {
	trimmed := strings.TrimSpace(text)
	if strings.HasPrefix(trimmed, "---") {
		frontmatter, _, err := skill.ParseFrontmatter(trimmed)
		if err != nil {
			return "", "", err
		}
		name, _ := frontmatter["name"].(string)
		validName, err := skill.ValidateSkillName(name)
		if err != nil {
			return "", "", err
		}
		return trimmed, validName, nil
	}

	var inline struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Version     string `json:"version"`
		Prompt      string `json:"prompt"`
		Content     string `json:"content"`
	}
	if err := json.Unmarshal([]byte(trimmed), &inline); err != nil {
		return "", "", fmt.Errorf("inline skill must be SKILL.md or a JSON object: %w", err)
	}
	if strings.TrimSpace(inline.Description) == "" {
		return "", "", errors.New("inline skill requires description")
	}
	name := strings.TrimSpace(inline.Name)
	if name == "" {
		name = skill.SlugifySkillName(inline.Description)
	}
	validName, err := skill.ValidateSkillName(name)
	if err != nil {
		return "", "", err
	}
	body := inline.Prompt
	if strings.TrimSpace(body) == "" {
		body = inline.Content
	}
	version := strings.TrimSpace(inline.Version)
	if version == "" {
		version = "0.1.0"
	}
	markdown := fmt.Sprintf("---\nname: %q\ndescription: %q\nversion: %q\n---\n\n%s\n",
		validName, strings.ReplaceAll(inline.Description, "\n", " "), version, strings.TrimSpace(body))
	return markdown, validName, nil
}

const skillGenerateSystemPrompt = `You generate a portable SKILL.md file.

Return ONLY the markdown document. It must start with a YAML frontmatter block:

---
name: kebab-case-name
description: one line describing when to use this skill
version: 0.1.0
---

Then write the instructions the agent should follow. Use $param placeholders for
parameters when useful. Do not wrap the document in code fences.`
