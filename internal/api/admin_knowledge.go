package api

import (
	"context"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/settings"
)

const settingsCategoryKnowledge = "knowledge"

const (
	knowledgeModeLocal  = "local"
	knowledgeModeRemote = "remote"
)

const (
	knowledgeKeyMode = "mode"
	knowledgeKeyURL  = "service_url"
)

type adminKnowledgeInfo struct {
	Saved           map[string]interface{} `json:"saved"`
	Runtime         map[string]interface{} `json:"runtime"`
	EngineAvailable bool                   `json:"engine_available"`
	PendingRestart  bool                   `json:"pending_restart"`
}

func (h *AdminHandler) GetKnowledgeInfo(w http.ResponseWriter, r *http.Request) {
	OK(w, h.buildKnowledgeInfo(r))
}

func (h *AdminHandler) buildKnowledgeInfo(r *http.Request) adminKnowledgeInfo {
	saved := map[string]interface{}{}
	if s := h.ensureSettingsStore(); s != nil {
		if m, err := s.LoadConfig(r.Context(), settingsCategoryKnowledge); err == nil && m != nil {
			saved = m
		}
	}

	info := adminKnowledgeInfo{Saved: saved}
	if runtime, ok := h.fetchKnowledgeRuntime(r.Context(), false, ""); ok {
		info.Runtime = runtime
		info.EngineAvailable = true
		info.PendingRestart = knowledgeDiverged(saved, runtime)
	}
	return info
}

func (h *AdminHandler) fetchKnowledgeRuntime(
	ctx context.Context, probe bool, serviceURL string,
) (map[string]interface{}, bool) {
	if h.upstreamClient == nil {
		return nil, false
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()

	path := "/v1/internal/knowledge-runtime?probe=false"
	if probe {
		path = "/v1/internal/knowledge-runtime?probe=true"
		if serviceURL != "" {
			path += "&url=" + url.QueryEscape(serviceURL)
		}
	}
	var out map[string]interface{}
	if err := h.upstreamClient.GetJSON(ctx, path, &out); err != nil {
		slog.Debug("knowledge runtime unavailable", "error", err)
		return nil, false
	}
	if out == nil {
		return nil, false
	}
	return out, true
}

func knowledgeDiverged(saved, runtime map[string]interface{}) bool {
	if len(saved) == 0 || len(runtime) == 0 {
		return false
	}
	savedMode := strings.TrimSpace(strFromValue(saved[knowledgeKeyMode]))
	if savedMode != "" {
		if runtimeMode := strings.TrimSpace(strFromValue(runtime["mode"])); runtimeMode != savedMode {
			return true
		}
	}
	savedURL := strings.TrimRight(strings.TrimSpace(strFromValue(saved[knowledgeKeyURL])), "/")
	if savedURL != "" {
		if runtimeURL := strings.TrimRight(strings.TrimSpace(strFromValue(runtime["service_url"])), "/"); runtimeURL != savedURL {
			return true
		}
	}
	return false
}

func (h *AdminHandler) SaveKnowledgeInfo(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Mode       *string `json:"mode"`
		ServiceURL *string `json:"service_url"`
	}
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, ErrInvalidReq)
		return
	}

	cfgMap := map[string]interface{}{}
	if body.Mode != nil {
		mode, err := normalizeKnowledgeMode(*body.Mode)
		if err != nil {
			BadRequest(w, err.Error())
			return
		}
		cfgMap[knowledgeKeyMode] = mode
	}
	if body.ServiceURL != nil {
		u, err := normalizeKnowledgeServiceURL(*body.ServiceURL)
		if err != nil {
			BadRequest(w, err.Error())
			return
		}
		cfgMap[knowledgeKeyURL] = u
	}
	if len(cfgMap) == 0 {
		BadRequest(w, "nothing to save: provide mode and/or service_url")
		return
	}

	if cfgMap[knowledgeKeyMode] == knowledgeModeRemote {
		if u, _ := cfgMap[knowledgeKeyURL].(string); u == "" {
			existing := ""
			if s := h.ensureSettingsStore(); s != nil {
				if m, err := s.LoadConfig(r.Context(), settingsCategoryKnowledge); err == nil {
					existing = strings.TrimSpace(strFromValue(m[knowledgeKeyURL]))
				}
			}
			if existing == "" {
				BadRequest(w, "service_url is required when mode is remote")
				return
			}
		}
	}

	s := h.ensureSettingsStore()
	if s == nil {
		InternalError(w, "settings store unavailable")
		return
	}
	userID := ""
	if claims := auth.GetClaims(r.Context()); claims != nil {
		userID = claims.ID
	}
	if err := s.SaveConfig(r.Context(), settingsCategoryKnowledge, cfgMap, userID); err != nil {
		if err == settings.ErrEncryptedKeyNotFound {
			InternalError(w, "APP_SECRET not configured; cannot encrypt sensitive settings")
			return
		}
		InternalError(w, "failed to save knowledge settings")
		return
	}

	if err := PublishSettingsChanged(r.Context(), settingsCategoryKnowledge, cfgMap); err != nil {
		slog.Warn("publish knowledge settings changed failed", "error", err)
	}
	slog.Info("knowledge settings saved", "keys", len(cfgMap))

	OK(w, h.buildKnowledgeInfo(r))
}

func (h *AdminHandler) TestKnowledgeService(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ServiceURL string `json:"service_url"`
	}
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, ErrInvalidReq)
		return
	}
	target := strings.TrimSpace(body.ServiceURL)
	if target != "" {
		u, err := normalizeKnowledgeServiceURL(target)
		if err != nil {
			BadRequest(w, err.Error())
			return
		}
		target = u
	}

	runtime, ok := h.fetchKnowledgeRuntime(r.Context(), true, target)
	if !ok {
		OK(w, map[string]interface{}{
			"ok":               false,
			"engine_available": false,
			"detail":           "引擎不可达，无法探测知识库服务",
		})
		return
	}
	probe, _ := runtime["probe"].(map[string]interface{})
	OK(w, map[string]interface{}{
		"ok":               probe != nil && probe["ok"] == true,
		"engine_available": true,
		"detail":           strFromValue(probe["detail"]),
		"status_code":      probe["status_code"],
		"target":           target,
		"runtime":          runtime,
	})
}

func normalizeKnowledgeMode(raw string) (string, error) {
	switch v := strings.ToLower(strings.TrimSpace(raw)); v {
	case knowledgeModeLocal, knowledgeModeRemote:
		return v, nil
	case "":
		return knowledgeModeLocal, nil
	default:
		return "", invalidInput("mode must be \"local\" or \"remote\"")
	}
}

func normalizeKnowledgeServiceURL(raw string) (string, error) {
	v := strings.TrimSpace(raw)
	if v == "" {
		return "", nil
	}
	u, err := url.Parse(v)
	if err != nil {
		return "", invalidInput("service_url is not a valid URL")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", invalidInput("service_url must start with http:// or https://")
	}
	if u.Host == "" {
		return "", invalidInput("service_url must include a host, e.g. http://127.0.0.1:8100")
	}
	return strings.TrimRight(u.String(), "/"), nil
}
