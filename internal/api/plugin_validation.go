package api


import (
	"fmt"
	"net/url"
	"os"
	"strings"

	"github.com/JulyZ0/chiron-desktop/config"
)

func allowedPluginCommands() map[string]bool {
	raw := strings.TrimSpace(os.Getenv("PLUGIN_COMMAND_ALLOWLIST"))
	if raw == "" {
		return nil
	}
	allowed := make(map[string]bool)
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part != "" {
			allowed[part] = true
		}
	}
	return allowed
}

func pluginCommandPathAllowed(command string) bool {
	if strings.TrimSpace(command) == "" {
		return false
	}
	if strings.HasPrefix(command, `\\`) || strings.HasPrefix(command, "//") {
		return false
	}
	parts := strings.FieldsFunc(command, func(r rune) bool { return r == '/' || r == '\\' })
	if len(parts) <= 1 {
		return true
	}
	for _, p := range parts {
		if p == ".." {
			return false
		}
	}
	if strings.HasPrefix(command, "/") {
		return true
	}
	return len(command) >= 3 && command[1] == ':' &&
		(command[2] == '\\' || command[2] == '/') && isASCIILetter(command[0])
}
func isASCIILetter(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func validatePluginCommandShape(command string) error {
	if strings.TrimSpace(command) == "" {
		return fmt.Errorf("command is required")
	}
	if !pluginCommandPathAllowed(command) {
		return fmt.Errorf("plugin command %q must be a bare basename or an absolute path "+
			"(relative paths, '..' and UNC are rejected)", command)
	}
	return nil
}

type pluginAllowlistError struct {
	Command string
	FromEnv bool
}

func (e *pluginAllowlistError) Error() string {
	if e.FromEnv {
		return fmt.Sprintf("plugin command %q is not allowed: it is restricted by the operator "+
			"allowlist in this deployment (PLUGIN_COMMAND_ALLOWLIST), ask an administrator to add it",
			e.Command)
	}
	return fmt.Sprintf("plugin command %q is not allowed: add it to the plugin command allowlist "+
		"in admin settings, then retry", e.Command)
}

func checkOperatorAllowlist(command string, cfg *config.Config) error {
	allowed := effectivePluginCommands(cfg)
	if allowed == nil {
		return nil
	}
	base := command
	if i := strings.LastIndexAny(command, `/\`); i >= 0 {
		base = command[i+1:]
	}
	if !allowed[base] {
		return &pluginAllowlistError{Command: base}
	}
	return nil
}

func checkPluginExecutionAllowed(plugin MCPPlugin, commandsEnabled bool, cfg *config.Config) error {
	if transportOf(plugin) == TransportHTTPSSE {
		if err := validatePluginURL(plugin.URL); err != nil {
			return err
		}
	} else {
		if err := validatePluginCommandShape(plugin.Command); err != nil {
			return err
		}
		if err := checkOperatorAllowlist(plugin.Command, cfg); err != nil {
			return err
		}
	}
	if !commandsEnabled {
		return fmt.Errorf("plugin command execution is disabled for this user: " +
			"turn on \"allow plugin commands\" on the plugins page first")
	}
	if !plugin.Approved {
		return fmt.Errorf("plugin %q is not authorized yet: "+
			"click \"authorize\" on its card before testing", plugin.Name)
	}
	return nil
}

func checkPluginArgsAllowed(args []string) error {
	for i, a := range args {
		if strings.ContainsAny(a, "\x00\r\n") {
			return fmt.Errorf("plugin arg #%d contains control characters", i)
		}
		if a == ".." || strings.HasPrefix(a, "../") || strings.HasSuffix(a, "/..") ||
			strings.Contains(a, "/../") {
			return fmt.Errorf("plugin arg #%d contains path traversal", i)
		}
	}
	return nil
}


const (
	TransportStdio   = "stdio"
	TransportHTTPSSE = "http_sse"
)

func pluginTransport(p MCPPlugin) (string, error) {
	switch strings.TrimSpace(p.Transport) {
	case "", TransportStdio:
		return TransportStdio, nil
	case TransportHTTPSSE:
		return TransportHTTPSSE, nil
	default:
		return "", fmt.Errorf("unsupported plugin transport %q (want %q or %q)",
			p.Transport, TransportStdio, TransportHTTPSSE)
	}
}

func transportOf(p MCPPlugin) string {
	t, err := pluginTransport(p)
	if err != nil {
		return TransportStdio
	}
	return t
}

func validatePluginTransportShape(p MCPPlugin) error {
	transport, err := pluginTransport(p)
	if err != nil {
		return err
	}
	if transport == TransportHTTPSSE {
		if strings.TrimSpace(p.URL) == "" {
			return fmt.Errorf("url is required for %s transport", TransportHTTPSSE)
		}
		if err := validatePluginURL(p.URL); err != nil {
			return err
		}
		if strings.TrimSpace(p.Command) != "" {
			return fmt.Errorf("command must be empty for %s transport", TransportHTTPSSE)
		}
		return nil
	}
	if strings.TrimSpace(p.URL) != "" {
		return fmt.Errorf("url is only valid for %s transport", TransportHTTPSSE)
	}
	return validatePluginCommandShape(p.Command)
}

func validatePluginURL(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return fmt.Errorf("invalid url: %v", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("url scheme must be http or https, got %q", u.Scheme)
	}
	if strings.TrimSpace(u.Host) == "" {
		return fmt.Errorf("url must include a host")
	}
	return nil
}

var pluginSensitiveKeyMarkers = []string{"key", "secret", "token", "password", "api_key", "apikey"}

func maskSensitiveEnv(plugins []MCPPlugin) {
	for i := range plugins {
		for k, v := range plugins[i].Env {
			if len(v) <= 4 {
				continue
			}
			for _, sk := range pluginSensitiveKeyMarkers {
				if strings.Contains(strings.ToLower(k), sk) {
					plugins[i].Env[k] = v[:2] + "***" + v[len(v)-2:]
					break
				}
			}
		}
		plugins[i].URL = maskPluginURL(plugins[i].URL)
		if o := plugins[i].OAuth; o != nil && o.ClientSecret != "" {
			o.ClientSecret = "redacted"
		}
	}
}

func maskPluginURL(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "[redacted]"
	}
	if u.User != nil {
		if _, hasPassword := u.User.Password(); hasPassword {
			u.User = url.UserPassword(u.User.Username(), "redacted")
		}
	}
	if q := u.Query(); len(q) > 0 {
		changed := false
		for k, vals := range q {
			lk := strings.ToLower(k)
			for _, sk := range pluginSensitiveKeyMarkers {
				if strings.Contains(lk, sk) {
					for j := range vals {
						vals[j] = "redacted"
					}
					changed = true
					break
				}
			}
		}
		if changed {
			u.RawQuery = q.Encode()
		}
	}
	return u.String()
}
