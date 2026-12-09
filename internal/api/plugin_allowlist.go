package api


import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/JulyZ0/chiron-desktop/config"
)

const pluginAllowlistFileName = "command_allowlist.json"

type pluginAllowlistDoc struct {
	Commands []string `json:"commands"`
}

func pluginAllowlistPath(cfg *config.Config) string {
	dir := ""
	if cfg != nil {
		dir = strings.TrimSpace(cfg.PluginDataDir)
	}
	if dir == "" {
		dir = filepath.Join(".", "data", "plugins")
	}
	return filepath.Join(dir, pluginAllowlistFileName)
}

func normalizePluginCommandName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", errors.New("command name is empty")
	}
	if strings.ContainsAny(name, `/\`) || name == "." || name == ".." {
		return "", fmt.Errorf("command %q must be a bare executable name (no path separators)", raw)
	}
	if strings.ContainsAny(name, "\x00\r\n") {
		return "", fmt.Errorf("command %q contains control characters", raw)
	}
	return name, nil
}

func loadPluginAllowlistFile(cfg *config.Config) []string {
	data, err := os.ReadFile(pluginAllowlistPath(cfg))
	if err != nil {
		return nil
	}
	var doc pluginAllowlistDoc
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil
	}
	out := make([]string, 0, len(doc.Commands))
	for _, c := range doc.Commands {
		if name, err := normalizePluginCommandName(c); err == nil {
			out = append(out, name)
		}
	}
	return dedupeSortCommands(out)
}

func savePluginAllowlistFile(cfg *config.Config, commands []string) ([]string, error) {
	normalized := make([]string, 0, len(commands))
	for _, c := range commands {
		name, err := normalizePluginCommandName(c)
		if err != nil {
			return nil, err
		}
		normalized = append(normalized, name)
	}
	normalized = dedupeSortCommands(normalized)

	path := pluginAllowlistPath(cfg)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	data, err := json.MarshalIndent(pluginAllowlistDoc{Commands: normalized}, "", "  ")
	if err != nil {
		return nil, err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return nil, err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return nil, err
	}
	return normalized, nil
}

func effectivePluginCommands(cfg *config.Config) map[string]bool {
	allowed := allowedPluginCommands()
	file := loadPluginAllowlistFile(cfg)
	if allowed == nil && len(file) == 0 {
		return nil
	}
	if allowed == nil {
		allowed = make(map[string]bool, len(file))
	}
	for _, name := range file {
		allowed[name] = true
	}
	return allowed
}

func effectivePluginCommandList(cfg *config.Config) []string {
	set := effectivePluginCommands(cfg)
	if set == nil {
		return []string{}
	}
	out := make([]string, 0, len(set))
	for name := range set {
		out = append(out, name)
	}
	return dedupeSortCommands(out)
}

func dedupeSortCommands(in []string) []string {
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, c := range in {
		if c == "" || seen[c] {
			continue
		}
		seen[c] = true
		out = append(out, c)
	}
	sort.Strings(out)
	return out
}
