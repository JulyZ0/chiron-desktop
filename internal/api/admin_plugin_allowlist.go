package api

import (
	"encoding/json"
	"net/http"
	"strings"
)

type AdminPluginAllowlist struct {
	Commands     []string `json:"commands"`
	FileCommands []string `json:"file_commands"`
	EnvCommands  []string `json:"env_commands"`
	Configured   bool     `json:"configured"`
}

func (h *AdminHandler) GetPluginAllowlist(w http.ResponseWriter, r *http.Request) {
	envList := envPluginCommandList()
	fileList := loadPluginAllowlistFile(h.cfg)
	if fileList == nil {
		fileList = []string{}
	}
	OK(w, AdminPluginAllowlist{
		Commands:     effectivePluginCommandList(h.cfg),
		FileCommands: fileList,
		EnvCommands:  envList,
		Configured:   len(envList) > 0 || len(fileList) > 0,
	})
}

func (h *AdminHandler) UpdatePluginAllowlist(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Commands []string `json:"commands"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&body); err != nil {
		BadRequest(w, "invalid json body")
		return
	}

	saved, err := savePluginAllowlistFile(h.cfg, body.Commands)
	if err != nil {
		BadRequest(w, "invalid allowlist entry: "+err.Error())
		return
	}
	if saved == nil {
		saved = []string{}
	}

	envList := envPluginCommandList()
	merged := effectivePluginCommandList(h.cfg)
	OK(w, AdminPluginAllowlist{
		Commands:     merged,
		FileCommands: saved,
		EnvCommands:  envList,
		Configured:   len(envList) > 0 || len(saved) > 0,
	})
}

func envPluginCommandList() []string {
	set := allowedPluginCommands()
	if set == nil {
		return []string{}
	}
	out := make([]string, 0, len(set))
	for name := range set {
		if strings.TrimSpace(name) == "" {
			continue
		}
		out = append(out, name)
	}
	return dedupeSortCommands(out)
}
