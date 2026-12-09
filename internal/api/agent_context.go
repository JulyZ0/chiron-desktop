package api

import (
	"context"
	"encoding/json"
	"log/slog"
	"strconv"
	"strings"
)

func trimSpace(s string) string { return strings.TrimSpace(s) }
func itoa(n int) string         { return strconv.Itoa(n) }

func jsonOrEmptyArray(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return "[]"
	}
	return string(raw)
}

func agentSkillNames(skills json.RawMessage) []string {
	if len(skills) == 0 {
		return nil
	}
	var names []string
	if err := json.Unmarshal(skills, &names); err != nil {
		return nil
	}
	return names
}

func agentContextPayload(a *Agent, sessionPrompt string) map[string]any {
	if a == nil {
		return nil
	}
	payload := map[string]any{}
	if a.ID != "" {
		payload["id"] = a.ID
	}
	if a.Name != "" {
		payload["name"] = a.Name
	}
	if prompt := composeAgentSystemPrompt(a.SystemPrompt, sessionPrompt); prompt != "" {
		payload["system_prompt"] = prompt
	}
	if a.MaxTurns > 0 {
		payload["max_turns"] = a.MaxTurns
	}
	if model := agentModel(a.LLMConfig); model != "" {
		payload["model"] = model
	}
	if temp := agentTemperature(a.LLMConfig); temp > 0 {
		payload["temperature"] = temp
	}
	if tools := decodeJSONArray(a.Tools); len(tools) > 0 {
		payload["tools"] = tools
	}
	if a.KbID != "" {
		payload["kb_id"] = a.KbID
	}
	if skills := agentSkillNames(a.Skills); len(skills) > 0 {
		payload["skills"] = skills
	}
	if plugins := agentPluginNames(a.Plugins); len(plugins) > 0 {
		payload["plugins"] = plugins
	}
	return payload
}

func agentPluginNames(plugins json.RawMessage) []string {
	return agentSkillNames(plugins)
}

func decodeJSONArray(raw json.RawMessage) []any {
	if len(raw) == 0 {
		return nil
	}
	var out []any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil
	}
	return out
}

func agentModel(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var cfg map[string]any
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return ""
	}
	return llmString(cfg, "model", "")
}

func agentTemperature(raw json.RawMessage) float64 {
	if len(raw) == 0 {
		return 0
	}
	var cfg map[string]any
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return 0
	}
	return llmFloat(cfg, "temperature", 0)
}

const (
	maxAgentBasePromptChars = 8000
	maxSessionPromptChars   = 4000
	sessionPromptSeparator  = "\n\n---\n\n## 本次会话的附加要求（优先于上面的通用人格）\n\n"
	truncationNote          = "\n\n[已截断：内容超出长度上限]"
)

func sessionSystemPrompt(wbCtx map[string]any) string {
	if wbCtx == nil {
		return ""
	}
	if s, ok := wbCtx["system_prompt"].(string); ok {
		return strings.TrimSpace(s)
	}
	return ""
}

func truncateChars(s string, limit int) (string, bool) {
	if limit <= 0 {
		return "", s != ""
	}
	runes := []rune(s)
	if len(runes) <= limit {
		return s, false
	}
	return string(runes[:limit]) + truncationNote, true
}

func composeAgentSystemPrompt(agentPrompt, sessionPrompt string) string {
	base := strings.TrimSpace(agentPrompt)
	extra := strings.TrimSpace(sessionPrompt)
	if base == "" && extra == "" {
		return ""
	}

	base, _ = truncateChars(base, maxAgentBasePromptChars)
	extra, _ = truncateChars(extra, maxSessionPromptChars)

	switch {
	case base == "":
		return extra
	case extra == "":
		return base
	default:
		return base + sessionPromptSeparator + extra
	}
}

func resolveAgentContext(ctx context.Context, wbCtx map[string]any, tenantID int16, userID string) {
	if wbCtx == nil {
		return
	}
	sessionPrompt := sessionSystemPrompt(wbCtx)
	if existing, ok := wbCtx["agent"].(map[string]any); ok && len(existing) > 0 {
		if sessionPrompt != "" {
			base, _ := existing["system_prompt"].(string)
			if composed := composeAgentSystemPrompt(base, sessionPrompt); composed != "" {
				existing["system_prompt"] = composed
			}
		}
		return
	}
	agentID, _ := wbCtx["agent_id"].(string)
	if strings.TrimSpace(agentID) == "" {
		return
	}
	agent, err := loadAgent(ctx, tenantID, userID, agentID)
	if err != nil {
		slog.Warn("workbench: agent context fallback failed", "agent_id", agentID, "error", err)
		return
	}
	if payload := agentContextPayload(agent, sessionPrompt); payload != nil {
		wbCtx["agent"] = payload
		applyAgentBindings(wbCtx, agent)
		if experts := loadExpertPayloads(ctx, wbCtx, tenantID, userID); len(experts) > 0 {
			payload["experts"] = experts
		}
	}
}

func applyAgentBindings(wbCtx map[string]any, agent *Agent) {
	if wbCtx == nil || agent == nil {
		return
	}
	if kb, _ := wbCtx["kb_id"].(string); strings.TrimSpace(kb) == "" && agent.KbID != "" {
		wbCtx["kb_id"] = agent.KbID
	}
	if _, hasSkills := wbCtx["skill_names"]; !hasSkills {
		if skills := agentSkillNames(agent.Skills); len(skills) > 0 {
			wbCtx["skill_names"] = skills
		}
	}
	if _, hasPlugins := wbCtx["plugin_names"]; !hasPlugins {
		if plugins := agentPluginNames(agent.Plugins); len(plugins) > 0 {
			wbCtx["plugin_names"] = plugins
		}
	}
}

func loadExpertPayloads(ctx context.Context, wbCtx map[string]any, tenantID int16, userID string) []map[string]any {
	ids := contextIDList(wbCtx, "agent")
	if len(ids) < 2 {
		return nil
	}
	experts := make([]map[string]any, 0, len(ids)-1)
	for _, id := range ids[1:] {
		agent, err := loadAgent(ctx, tenantID, userID, id)
		if err != nil || agent == nil {
			slog.Warn("workbench: expert agent not loadable", "agent_id", id, "error", err)
			continue
		}
		expert := map[string]any{"id": agent.ID}
		if agent.Name != "" {
			expert["name"] = agent.Name
		}
		if agent.Description != "" {
			expert["description"] = agent.Description
		}
		if agent.SystemPrompt != "" {
			expert["system_prompt"] = agent.SystemPrompt
		}
		experts = append(experts, expert)
	}
	return experts
}

func contextIDList(wbCtx map[string]any, name string) []string {
	if raw, ok := wbCtx[name+"_ids"]; ok {
		out := make([]string, 0, 4)
		switch v := raw.(type) {
		case []any:
			for _, item := range v {
				if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
					out = append(out, strings.TrimSpace(s))
				}
			}
		case []string:
			for _, s := range v {
				if strings.TrimSpace(s) != "" {
					out = append(out, strings.TrimSpace(s))
				}
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	if s, ok := wbCtx[name+"_id"].(string); ok && strings.TrimSpace(s) != "" {
		return []string{strings.TrimSpace(s)}
	}
	return nil
}
func joinComma(items []string) string { return strings.Join(items, ", ") }
func llmString(m map[string]any, key, fallback string) string {
	if v, ok := m[key].(string); ok && v != "" {
		return v
	}
	return fallback
}
func llmInt(m map[string]any, key string, fallback int) int {
	if v, ok := m[key].(float64); ok && v > 0 {
		return int(v)
	}
	return fallback
}
func llmFloat(m map[string]any, key string, fallback float64) float64 {
	if v, ok := m[key].(float64); ok && v > 0 {
		return v
	}
	return fallback
}
func boolOf(v any) bool {
	b, _ := v.(bool)
	return b
}
