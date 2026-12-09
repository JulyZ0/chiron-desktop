package api


import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strings"
)

func pluginApprovalDigest(p MCPPlugin) string {
	transport := transportOf(p)
	oauthPayload := map[string]string{"client_id": "", "client_secret": "", "scopes": "", "redirect_uri": ""}
	if p.OAuth != nil {
		oauthPayload["client_id"] = strings.TrimSpace(p.OAuth.ClientID)
		oauthPayload["client_secret"] = p.OAuth.ClientSecret
		oauthPayload["scopes"] = normalizeScopes(p.OAuth.Scopes)
		oauthPayload["redirect_uri"] = strings.TrimSpace(p.OAuth.RedirectURI)
	}
	payload := map[string]interface{}{
		"version":   3,
		"name":      p.Name,
		"transport": transport,
		"command":   strings.TrimSpace(p.Command),
		"args":      append([]string{}, p.Args...),
		"env":       sortedEnvPairs(p.Env),
		"url":       strings.TrimSpace(p.URL),
		"read_only": p.ReadOnly,
		"oauth":     oauthPayload,
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:16])
}

func pluginApprovalInput(p MCPPlugin) string {
	return pluginApprovalDigest(p)
}

func normalizeScopes(raw string) string {
	fields := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ' ' || r == '\t' || r == '\n' || r == '\r'
	})
	if len(fields) == 0 {
		return ""
	}
	seen := make(map[string]struct{}, len(fields))
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		if _, dup := seen[f]; dup {
			continue
		}
		seen[f] = struct{}{}
		out = append(out, f)
	}
	sort.Strings(out)
	return strings.Join(out, ",")
}

func sortedEnvPairs(env map[string]string) []string {
	if len(env) == 0 {
		return []string{}
	}
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+env[k])
	}
	return out
}

func pluginApprovedFor(p MCPPlugin) bool {
	if !p.Approved {
		return false
	}
	if strings.TrimSpace(p.ApprovalDigest) == "" {
		return false
	}
	return p.ApprovalDigest == pluginApprovalDigest(p)
}
