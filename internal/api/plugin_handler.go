package api

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/JulyZ0/chiron-desktop/config"
	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/engine"
	"github.com/JulyZ0/chiron-desktop/internal/execwin"
	"github.com/JulyZ0/chiron-desktop/internal/plugins"
)

type PluginHandler struct {
	cfg           *config.Config
	authenticator *auth.Authenticator
	dataDir       string
	mu            sync.Mutex
	python        *engine.UpstreamClient
}

type MCPPlugin struct {
	Name           string            `json:"name"`
	Transport      string            `json:"transport,omitempty"`
	Command        string            `json:"command"`
	Args           []string          `json:"args,omitempty"`
	Env            map[string]string `json:"env,omitempty"`
	URL            string            `json:"url,omitempty"`
	Description    string            `json:"description,omitempty"`
	Version        string            `json:"version,omitempty"`
	Status         string            `json:"status"`
	Source         string            `json:"source,omitempty"`
	Approved       bool              `json:"approved,omitempty"`
	ApprovalDigest string            `json:"approval_digest,omitempty"`
	ReadOnly       bool              `json:"read_only,omitempty"`
	OAuth          *PluginOAuth      `json:"oauth,omitempty"`
}

type pluginsFile struct {
	MCPServers      []MCPPlugin `json:"mcp_servers"`
	CommandsEnabled bool        `json:"commands_enabled,omitempty"`
}

func NewPluginHandler(cfg *config.Config, authenticator *auth.Authenticator, python ...*engine.UpstreamClient) *PluginHandler {
	dir := cfg.PluginDataDir
	if dir == "" {
		dir = filepath.Join(".", "data", "plugins")
	}
	h := &PluginHandler{cfg: cfg, authenticator: authenticator, dataDir: dir}
	if len(python) > 0 {
		h.python = python[0]
	}
	return h
}

func (h *PluginHandler) userPluginPath(userID string) string {
	safe := filepath.Clean(filepath.Base(userID))
	if safe == "." || safe == "" {
		safe = "unknown"
	}
	return filepath.Join(h.dataDir, safe, "plugins.json")
}

func (h *PluginHandler) resolveUser(r *http.Request) string {
	claims := auth.GetClaims(r.Context())
	if claims != nil {
		return claims.UserID
	}
	return ""
}

func (h *PluginHandler) Builtin(w http.ResponseWriter, r *http.Request) {
	// **Go 原生**——不再走 `upstreamClient.GetJSON("/v1/plugins/builtin")`。
	//
	// 对应 Python 的 `builtin_plugin_list`：8 个字段，其中 `available`
	// 是按「命令在 PATH 上」算出来的，不是配置里的值。
	//
	// `XERJ_URL` 环境变量优先（与 `plugins.XerjURLEv` 一致），空则
	// `XerjPlugins` 内部用 `XerjDefaultURL`。
	//
	// **一个已知差异**：Python 从 `settings.xerj_mcp_url`（应用配置）读
	// 地址，这里读环境变量。两者都空时结果相同（都用默认地址）；
	// 只有在配置文件里设了而环境变量没设时才不同。要完全对齐需要把那个
	// 配置项也迁过来，那是独立的一件事。
	all := plugins.BuiltinPlugins(os.Getenv(plugins.XerjURLEv))
	// **适配器**：`plugins.LookPath` 是 `func(string) (string, bool)`，
	// 而 `exec.LookPath` 是 `func(string) (string, error)`。两者语义相同，
	// 但 `plugins` 用 bool 表达「找不到」，所以不能直接转换。
	lookPath := plugins.LookPath(func(command string) (string, bool) {
		path, err := exec.LookPath(command)
		if err != nil {
			return "", false
		}
		return path, true
	})
	available, _ := plugins.AvailableBuiltinPlugins(all, lookPath)

	availableNames := make(map[string]struct{}, len(available))
	for _, plugin := range available {
		availableNames[plugin.Name] = struct{}{}
	}

	items := make([]map[string]any, 0, len(all))
	for _, plugin := range all {
		_, isAvailable := availableNames[plugin.Name]
		items = append(items, map[string]any{
			"name":    plugin.Name,
			"command": plugin.Command,
			// **复制一份**：`Args` 是切片，直接放进去会让调用方拿到内部数组
			"args":         append([]string{}, plugin.Args...),
			"description":  plugin.Description,
			"version":      plugin.Version,
			"read_only":    plugin.ReadOnly,
			"available":    isAvailable,
			"install_hint": plugin.InstallHint,
		})
	}
	OK(w, map[string]any{"plugins": items})
}

func (h *PluginHandler) List(w http.ResponseWriter, r *http.Request) {
	userID := h.resolveUser(r)
	if userID == "" {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	plugins, err := h.readPlugins(userID)
	if err != nil {
		if os.IsNotExist(err) {
			OK(w, []MCPPlugin{})
			return
		}
		slog.Error("plugin list: read plugins.json", "error", err)
		InternalError(w, "failed to read plugins config")
		return
	}

	for i := range plugins {
		if plugins[i].Status == "" {
			plugins[i].Status = "active"
		}
	}

	maskSensitiveEnv(plugins)
	OK(w, plugins)
}

func (h *PluginHandler) Install(w http.ResponseWriter, r *http.Request) {
	userID := h.resolveUser(r)
	if userID == "" {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	name := r.PathValue("name")
	if name == "" {
		BadRequest(w, "plugin name is required")
		return
	}
	if !validPluginName(name) {
		BadRequest(w, "invalid plugin name")
		return
	}

	var body struct {
		Transport   string            `json:"transport,omitempty"`
		Command     string            `json:"command"`
		Args        []string          `json:"args,omitempty"`
		Env         map[string]string `json:"env,omitempty"`
		URL         string            `json:"url,omitempty"`
		Description string            `json:"description"`
		Version     string            `json:"version"`
		ReadOnly    bool              `json:"read_only,omitempty"`
		OAuth       *PluginOAuth      `json:"oauth,omitempty"`
	}
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, ErrInvalidReq)
		return
	}
	if err := validatePluginOAuth(body.OAuth, body.Transport); err != nil {
		BadRequest(w, err.Error())
		return
	}
	candidate := MCPPlugin{
		Name: name, Transport: body.Transport, Command: body.Command,
		Args: body.Args, Env: body.Env, URL: body.URL,
		Description: body.Description, Version: body.Version,
		Status: "active", ReadOnly: body.ReadOnly, OAuth: normalizePluginOAuth(body.OAuth),
	}
	if err := validatePluginTransportShape(candidate); err != nil {
		BadRequest(w, err.Error())
		return
	}
	if transportOf(candidate) == TransportStdio {
		if err := checkOperatorAllowlist(body.Command, h.cfg); err != nil {
			Forbidden(w, "plugin command not allowed")
			return
		}
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	plugins, err := h.readPlugins(userID)
	if err != nil && !os.IsNotExist(err) {
		slog.Error("plugin install: read plugins.json", "error", err)
		InternalError(w, "failed to read plugins config")
		return
	}
	if plugins == nil {
		plugins = []MCPPlugin{}
	}

	for _, p := range plugins {
		if p.Name == name {
			BadRequest(w, "plugin already installed: "+name)
			return
		}
	}

	plugin := MCPPlugin{
		Name: name, Transport: candidate.Transport, Command: body.Command,
		Args: body.Args, Env: body.Env, URL: body.URL,
		Description: body.Description, Version: body.Version, Status: "active",
		ReadOnly: body.ReadOnly, OAuth: candidate.OAuth,
	}
	plugins = append(plugins, plugin)

	if err := h.writePlugins(userID, plugins); err != nil {
		slog.Error("plugin install: write plugins.json", "error", err)
		InternalError(w, "failed to save plugins config")
		return
	}

	slog.Info("plugin installed", "user", userID, "name", name, "command", body.Command)
	OK(w, plugin)
}

func (h *PluginHandler) Uninstall(w http.ResponseWriter, r *http.Request) {
	userID := h.resolveUser(r)
	if userID == "" {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	name := r.PathValue("name")
	if name == "" {
		BadRequest(w, "plugin name is required")
		return
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	plugins, err := h.readPlugins(userID)
	if err != nil {
		if os.IsNotExist(err) {
			NotFound(w, "plugin not found: "+name)
			return
		}
		slog.Error("plugin uninstall: read plugins.json", "error", err)
		InternalError(w, "failed to read plugins config")
		return
	}

	found := false
	updated := make([]MCPPlugin, 0, len(plugins))
	for _, p := range plugins {
		if p.Name == name {
			found = true
			continue
		}
		updated = append(updated, p)
	}
	if !found {
		NotFound(w, "plugin not found: "+name)
		return
	}

	if err := h.writePlugins(userID, updated); err != nil {
		slog.Error("plugin uninstall: write plugins.json", "error", err)
		InternalError(w, "failed to save plugins config")
		return
	}

	slog.Info("plugin uninstalled", "user", userID, "name", name)
	OK(w, map[string]string{"status": "deleted", "name": name})
}

func (h *PluginHandler) Update(w http.ResponseWriter, r *http.Request) {
	userID := h.resolveUser(r)
	if userID == "" {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	name := r.PathValue("name")
	if name == "" {
		BadRequest(w, "plugin name is required")
		return
	}
	var body struct {
		Transport   *string            `json:"transport,omitempty"`
		Command     *string            `json:"command"`
		Args        *[]string          `json:"args,omitempty"`
		Env         *map[string]string `json:"env,omitempty"`
		URL         *string            `json:"url,omitempty"`
		Description *string            `json:"description,omitempty"`
		Version     *string            `json:"version,omitempty"`
		Status      *string            `json:"status,omitempty"`
		ReadOnly    *bool              `json:"read_only,omitempty"`
		OAuth       json.RawMessage    `json:"oauth,omitempty"`
	}
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, ErrInvalidReq)
		return
	}
	var oauthProvided bool
	var oauthValue *PluginOAuth
	var oauthSecretProvided bool
	if len(body.OAuth) > 0 {
		oauthProvided = true
		if strings.TrimSpace(string(body.OAuth)) != "null" {
			if err := json.Unmarshal(body.OAuth, &oauthValue); err != nil {
				BadRequest(w, "invalid oauth config")
				return
			}
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(body.OAuth, &fields); err == nil {
				_, oauthSecretProvided = fields["client_secret"]
			}
		}
		oauthValue = normalizePluginOAuth(oauthValue)
	}
	if body.Status != nil && *body.Status != "active" && *body.Status != "inactive" {
		BadRequest(w, "status must be active or inactive")
		return
	}
	if body.Transport == nil && body.Command == nil && body.Args == nil && body.Env == nil &&
		body.URL == nil && body.Description == nil && body.Version == nil &&
		body.Status == nil && body.ReadOnly == nil && !oauthProvided {
		BadRequest(w, "nothing to update")
		return
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	plugins, err := h.readPlugins(userID)
	if err != nil {
		InternalError(w, "failed to read plugins config")
		return
	}
	updated := false
	for i := range plugins {
		if plugins[i].Name != name {
			continue
		}
		before := pluginApprovalInput(plugins[i])
		if body.Transport != nil {
			plugins[i].Transport = *body.Transport
		}
		if body.Command != nil {
			plugins[i].Command = *body.Command
		}
		if body.Args != nil {
			plugins[i].Args = *body.Args
		}
		if body.Env != nil {
			plugins[i].Env = *body.Env
		}
		if body.URL != nil {
			plugins[i].URL = *body.URL
		}
		if body.Description != nil {
			plugins[i].Description = *body.Description
		}
		if body.Version != nil {
			plugins[i].Version = *body.Version
		}
		if body.Status != nil {
			plugins[i].Status = *body.Status
		}
		if body.ReadOnly != nil {
			plugins[i].ReadOnly = *body.ReadOnly
		}
		if oauthProvided {
			if oauthValue != nil && !oauthSecretProvided && plugins[i].OAuth != nil {
				oauthValue.ClientSecret = plugins[i].OAuth.ClientSecret
			}
			plugins[i].OAuth = oauthValue
		}
		if err := validatePluginTransportShape(plugins[i]); err != nil {
			BadRequest(w, err.Error())
			return
		}
		if transportOf(plugins[i]) == TransportStdio {
			if err := checkOperatorAllowlist(plugins[i].Command, h.cfg); err != nil {
				Forbidden(w, "plugin command not allowed")
				return
			}
		}
		if err := validatePluginOAuth(plugins[i].OAuth, transportOf(plugins[i])); err != nil {
			BadRequest(w, err.Error())
			return
		}
		plugins[i].OAuth = normalizePluginOAuth(plugins[i].OAuth)
		approvalInputChanged := pluginApprovalInput(plugins[i]) != before
		if approvalInputChanged {
			plugins[i].Approved = false
			plugins[i].ApprovalDigest = ""
		}
		updated = true
		break
	}
	if !updated {
		NotFound(w, "plugin not found: "+name)
		return
	}
	if err := h.writePlugins(userID, plugins); err != nil {
		InternalError(w, "failed to save plugins config")
		return
	}
	for _, p := range plugins {
		if p.Name == name {
			view := []MCPPlugin{p}
			maskSensitiveEnv(view)
			OK(w, view[0])
			return
		}
	}
	OK(w, map[string]string{"name": name, "updated": "true"})
}

func (h *PluginHandler) Test(w http.ResponseWriter, r *http.Request) {
	userID := h.resolveUser(r)
	if userID == "" {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	name := r.PathValue("name")
	if name == "" {
		BadRequest(w, "plugin name is required")
		return
	}

	pf, err := h.readPluginsFile(userID)
	if err != nil {
		InternalError(w, "failed to read plugins config")
		return
	}
	plugins := pf.MCPServers
	var plugin *MCPPlugin
	for i := range plugins {
		if plugins[i].Name == name {
			plugin = &plugins[i]
			break
		}
	}
	if plugin == nil {
		NotFound(w, "plugin not found: "+name)
		return
	}

	start := time.Now()
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()

	if !pluginApprovedFor(*plugin) {
		Forbidden(w, "plugin is not approved for its current configuration")
		return
	}
	if err := checkPluginExecutionAllowed(*plugin, pf.CommandsEnabled, h.cfg); err != nil {
		resp := map[string]interface{}{
			"ok": false, "message": err.Error(),
			"duration_ms": time.Since(start).Milliseconds(),
		}
		var allowErr *pluginAllowlistError
		if errors.As(err, &allowErr) {
			resp["code"] = "plugin_command_not_allowed"
			resp["command"] = allowErr.Command
			resp["from_env"] = allowErr.FromEnv
		}
		OK(w, resp)
		return
	}
	if err := checkPluginArgsAllowed(plugin.Args); err != nil {
		OK(w, map[string]interface{}{
			"ok": false, "message": "plugin args rejected: " + err.Error(),
			"duration_ms": time.Since(start).Milliseconds(),
		})
		return
	}

	if transportOf(*plugin) == TransportHTTPSSE {
		ok, msg := probeMCPHTTPServer(ctx, *plugin)
		OK(w, map[string]interface{}{
			"ok": ok, "message": msg, "transport": TransportHTTPSSE,
			"duration_ms": time.Since(start).Milliseconds(),
		})
		return
	}

	cmd := execwin.Hide(exec.CommandContext(ctx, plugin.Command, plugin.Args...))
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + os.Getenv("HOME"),
		"LANG=" + os.Getenv("LANG"),
		"TERM=" + os.Getenv("TERM"),
	}
	if cmd.Env[0] == "PATH=" {
		cmd.Env[0] = "PATH=/usr/local/bin:/usr/bin:/bin"
	}
	for k, v := range plugin.Env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "stdin pipe failed")
		return
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "stdout pipe failed")
		return
	}
	if err := cmd.Start(); err != nil {
		OK(w, map[string]interface{}{
			"ok": false, "message": "plugin process start failed",
			"duration_ms": time.Since(start).Milliseconds(),
		})
		return
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()

	req := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"chiron","version":"1.0"}}}`
	if _, err := stdin.Write([]byte(req + "\n")); err != nil {
		OK(w, map[string]interface{}{
			"ok": false, "message": "write handshake request failed",
			"duration_ms": time.Since(start).Milliseconds(),
		})
		return
	}

	type respLine struct {
		line string
		err  error
	}
	ch := make(chan respLine, 1)
	go func() {
		line, err := bufio.NewReader(stdout).ReadString('\n')
		ch <- respLine{line: line, err: err}
	}()

	select {
	case resp := <-ch:
		ok := resp.err == nil && strings.Contains(resp.line, "jsonrpc")
		msg := "MCP 握手成功"
		if !ok {
			msg = "无有效 MCP initialize 响应" + strings.TrimSpace(resp.line)
			if resp.err != nil {
				msg = "read response failed"
			}
		}
		OK(w, map[string]interface{}{
			"ok": ok, "message": msg,
			"duration_ms": time.Since(start).Milliseconds(),
		})
	case <-ctx.Done():
		OK(w, map[string]interface{}{
			"ok": false, "message": "连接超时（无 MCP initialize 响应）",
			"duration_ms": time.Since(start).Milliseconds(),
		})
	}
}

func (h *PluginHandler) readPluginsFile(userID string) (pluginsFile, error) {
	data, err := os.ReadFile(h.userPluginPath(userID))
	if err != nil {
		return pluginsFile{}, err
	}
	var pf pluginsFile
	if err := json.Unmarshal(data, &pf); err != nil {
		return pluginsFile{}, err
	}
	if pf.MCPServers == nil {
		pf.MCPServers = []MCPPlugin{}
	}
	return pf, nil
}

func (h *PluginHandler) readPlugins(userID string) ([]MCPPlugin, error) {
	pf, err := h.readPluginsFile(userID)
	if err != nil {
		return nil, err
	}
	return pf.MCPServers, nil
}

func (h *PluginHandler) savePluginsFile(userID string, pf pluginsFile) error {
	if pf.MCPServers == nil {
		pf.MCPServers = []MCPPlugin{}
	}
	path := h.userPluginPath(userID)
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(pf, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "plugins.json.tmp*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() {
		_ = os.Remove(tmpName)
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		slog.Debug("plugin config: chmod failed", "error", err)
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

func (h *PluginHandler) writePlugins(userID string, plugins []MCPPlugin) error {
	pf, err := h.readPluginsFile(userID)
	if err != nil && !os.IsNotExist(err) {
		pf = pluginsFile{}
	}
	pf.MCPServers = plugins
	return h.savePluginsFile(userID, pf)
}

func (h *PluginHandler) GetAuthorization(w http.ResponseWriter, r *http.Request) {
	userID := h.resolveUser(r)
	if userID == "" {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	pf, err := h.readPluginsFile(userID)
	if err != nil && !os.IsNotExist(err) {
		InternalError(w, "failed to read plugins config")
		return
	}
	OK(w, map[string]bool{"commands_enabled": pf.CommandsEnabled})
}

func (h *PluginHandler) SetAuthorization(w http.ResponseWriter, r *http.Request) {
	userID := h.resolveUser(r)
	if userID == "" {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	var body struct {
		CommandsEnabled *bool `json:"commands_enabled"`
	}
	if err := DecodeJSON(w, r, &body); err != nil || body.CommandsEnabled == nil {
		BadRequest(w, "commands_enabled is required")
		return
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	pf, err := h.readPluginsFile(userID)
	if err != nil && !os.IsNotExist(err) {
		InternalError(w, "failed to read plugins config")
		return
	}
	pf.CommandsEnabled = *body.CommandsEnabled
	if err := h.savePluginsFile(userID, pf); err != nil {
		InternalError(w, "failed to save plugins config")
		return
	}
	slog.Info("plugin authorization updated", "user", userID, "commands_enabled", *body.CommandsEnabled)
	OK(w, map[string]bool{"commands_enabled": pf.CommandsEnabled})
}

func (h *PluginHandler) Approve(w http.ResponseWriter, r *http.Request) {
	userID := h.resolveUser(r)
	if userID == "" {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	name := r.PathValue("name")
	if name == "" {
		BadRequest(w, "plugin name is required")
		return
	}
	approved := true
	if r.ContentLength != 0 {
		var body struct {
			Approved *bool `json:"approved"`
		}
		if err := DecodeJSON(w, r, &body); err == nil && body.Approved != nil {
			approved = *body.Approved
		}
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	pf, err := h.readPluginsFile(userID)
	if err != nil {
		NotFound(w, "plugin not found: "+name)
		return
	}
	found := false
	for i := range pf.MCPServers {
		if pf.MCPServers[i].Name != name {
			continue
		}
		if approved {
			if err := validatePluginCommandShape(pf.MCPServers[i].Command); err != nil {
				BadRequest(w, err.Error())
				return
			}
		}
		pf.MCPServers[i].Approved = approved
		if approved {
			pf.MCPServers[i].ApprovalDigest = pluginApprovalDigest(pf.MCPServers[i])
		} else {
			pf.MCPServers[i].ApprovalDigest = ""
		}
		found = true
		break
	}
	if !found {
		NotFound(w, "plugin not found: "+name)
		return
	}
	if err := h.savePluginsFile(userID, pf); err != nil {
		InternalError(w, "failed to save plugins config")
		return
	}
	slog.Info("plugin authorization updated", "user", userID, "name", name, "approved", approved)
	OK(w, map[string]interface{}{"name": name, "approved": approved})
}

var validPluginName = func() func(string) bool {
	re := regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,64}$`)
	return re.MatchString
}()
