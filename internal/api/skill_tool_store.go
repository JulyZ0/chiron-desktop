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
// 技能目录按项目层优先（`<workspace>/.chiron/skills`），其后是用户/租户/
// 共享/内置层（复用 internal/skill 的 ResolveSkillRoots）。安装只写项目层，
// 避免模型意外改到全局技能。
type skillToolStore struct {
	root   string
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

func (s *skillToolStore) httpClient() *http.Client {
	if s.client != nil {
		return s.client
	}
	return &http.Client{Timeout: 15 * time.Second}
}

// searchRoots 返回按优先级排序的技能目录（项目层在最前）。
func (s *skillToolStore) searchRoots() [][2]string {
	project := s.projectRoot()
	search := [][2]string{{project, skill.SkillStoreScopeRoot}}
	resolved, err := skill.ResolveSkillRoots("", s.tenantID(), s.userID, "")
	if err != nil {
		return search
	}
	for _, entry := range resolved.Search {
		duplicate := false
		for _, existing := range search {
			if existing[0] == entry[0] {
				duplicate = true
				break
			}
		}
		if !duplicate {
			search = append(search, entry)
		}
	}
	return search
}

func (s *skillToolStore) List(ctx context.Context) (map[string]any, error) {
	skills := make([]map[string]any, 0)
	seen := map[string]bool{}
	warnings := make([]string, 0)
	roots := make([]string, 0)
	for _, entry := range s.searchRoots() {
		root, scope := entry[0], entry[1]
		roots = append(roots, root)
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
			item := skill.SkillDict(*def)
			item["scope"] = scope
			skills = append(skills, item)
		}
	}
	payload := map[string]any{"skills": skills, "count": len(skills), "roots": roots}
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
	dir := filepath.Join(s.projectRoot(), name)
	target := filepath.Join(dir, skill.SkillMdFileName)
	if existing, readErr := os.ReadFile(target); readErr == nil {
		if string(existing) == markdown {
			return map[string]any{"ok": true, "name": name, "path": target, "scope": "root", "already_installed": true}, nil
		}
		return map[string]any{"ok": false, "error": fmt.Sprintf("skill %q is already installed with different content", name)}, nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return map[string]any{"ok": false, "error": err.Error()}, nil
	}
	if err := os.WriteFile(target, []byte(markdown), 0o644); err != nil {
		return map[string]any{"ok": false, "error": err.Error()}, nil
	}
	return map[string]any{"ok": true, "name": name, "path": target, "scope": "root", "source": source, "bytes": len([]byte(markdown))}, nil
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
		dir := filepath.Join(s.projectRoot(), validName)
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
