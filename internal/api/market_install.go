package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/JulyZ0/chiron-desktop/config"
	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/engine"
	"github.com/JulyZ0/chiron-desktop/internal/id"
	"github.com/JulyZ0/chiron-desktop/internal/market"
	"github.com/JulyZ0/chiron-desktop/internal/skill"
	"github.com/JulyZ0/chiron-desktop/internal/storage"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	errInstallNotImplemented = errors.New("market install not supported in this deployment")
	errInstallUpstream       = errors.New("market install upstream failed")
)

const (
	pluginStatusActive   = "active"
	pluginStatusInactive = "inactive"
)

type installResponse struct {
	Installed        bool           `json:"installed"`
	Source           string         `json:"source"`
	Kind             market.Kind    `json:"kind"`
	ID               string         `json:"id"`
	Ref              map[string]any `json:"ref"`
	AlreadyInstalled bool           `json:"already_installed,omitempty"`
	Updated          bool           `json:"updated,omitempty"`
	Enabled          bool           `json:"enabled"`
	RequiresApproval bool           `json:"requires_approval"`
}

type MarketInstallHandler struct {
	svc     *market.Service
	install *market.InstallService
	plugins *PluginHandler
}

func NewMarketInstallHandler(
	svc *market.Service,
	py *engine.UpstreamClient,
	plugins *PluginHandler,
	cfg *config.Config,
	blobStore *storage.AtomicStore,
) *MarketInstallHandler {
	store := newInstallStore()
	installers := map[market.Kind]market.Installer{
		market.KindAgent:     agentMarketInstaller{},
		market.KindMCP:       mcpMarketInstaller{plugins: plugins},
		market.KindSkill:     skillMarketInstaller{py: py},
		market.KindKnowledge: knowledgeMarketInstaller{store: blobStore},
	}
	opts := market.InstallOptions{}
	if cfg != nil {
		opts.AllowRemoteMCP = cfg.MarketAllowRemoteMCP
	}
	opts.Verifier = newMarketTrustVerifier(svc, py, cfg)
	opts.EnableCheck = newPluginEnableCheck(plugins, cfg)
	return &MarketInstallHandler{
		svc:     svc,
		install: market.NewInstallService(store, installers, opts),
		plugins: plugins,
	}
}

func newPluginEnableCheck(plugins *PluginHandler, cfg *config.Config) market.EnableCheck {
	if plugins == nil {
		return nil
	}
	return func(ctx context.Context, item market.Item, ref map[string]any) error {
		if item.Kind != market.KindMCP {
			return nil
		}
		claims := auth.GetClaims(ctx)
		if claims == nil || claims.UserID == "" {
			return fmt.Errorf("%w: missing identity", market.ErrBadRequest)
		}
		name := firstNonEmpty(refStringOf(ref, "name"), item.Name)
		if name == "" {
			return fmt.Errorf("%w: install record has no plugin name", market.ErrEnableDenied)
		}

		plugins.mu.Lock()
		defer plugins.mu.Unlock()
		pf, err := plugins.readPluginsFile(claims.UserID)
		if err != nil {
			if os.IsNotExist(err) {
				return fmt.Errorf("%w: plugin %q is not configured", market.ErrEnableDenied, name)
			}
			return fmt.Errorf("%w: read plugins.json: %v", errInstallUpstream, err)
		}
		for _, p := range pf.MCPServers {
			if p.Name != name {
				continue
			}
			if !p.Approved {
				return fmt.Errorf("%w: plugin %q must be approved on the plugins page first",
					market.ErrEnableDenied, name)
			}
			if !pf.CommandsEnabled {
				return fmt.Errorf("%w: plugin commands are disabled for this user (commands_enabled=false)",
					market.ErrEnableDenied)
			}
			if err := checkOperatorAllowlist(p.Command, cfg); err != nil {
				return fmt.Errorf("%w: %v", market.ErrEnableDenied, err)
			}
			return nil
		}
		return fmt.Errorf("%w: plugin %q is not configured", market.ErrEnableDenied, name)
	}
}

func newMarketTrustVerifier(svc *market.Service, py *engine.UpstreamClient, cfg *config.Config) market.Verifier {
	policy := market.TrustPolicy{RequireSignature: true}
	if svc != nil {
		mc := svc.Config()
		policy.ExternalEnabled = mc.RemoteEnabled
		policy.TrustedKeys = market.ParseTrustedKeys(mc.TrustedKeys)
	}
	if cfg != nil && len(policy.TrustedKeys) == 0 {
		policy.TrustedKeys = market.ParseTrustedKeys(cfg.MarketTrustedKeys)
	}
	var docs market.DocumentFetcher
	if py != nil {
		docs = engineDocumentFetcher{py: py}
	}
	return market.NewTrustVerifier(docs, policy)
}

func (h *MarketInstallHandler) RegisterRoutes(mux *http.ServeMux, authMW, rlMW routeMiddleware) {
	mux.Handle("POST /v1/market/install", authMW(rlMW(http.HandlerFunc(h.Install))))
	mux.Handle("DELETE /v1/market/install/{source}/{kind}/{id}", authMW(rlMW(http.HandlerFunc(h.Uninstall))))
	mux.Handle("GET /v1/market/install", authMW(rlMW(http.HandlerFunc(h.List))))
	mux.Handle("POST /v1/market/install/{source}/{kind}/{id}/enable", authMW(rlMW(http.HandlerFunc(h.Enable))))
	mux.Handle("POST /v1/market/install/{source}/{kind}/{id}/disable", authMW(rlMW(http.HandlerFunc(h.Disable))))
}

func (h *MarketInstallHandler) Enable(w http.ResponseWriter, r *http.Request) {
	h.setEnabled(w, r, true)
}

func (h *MarketInstallHandler) Disable(w http.ResponseWriter, r *http.Request) {
	h.setEnabled(w, r, false)
}

func (h *MarketInstallHandler) setEnabled(w http.ResponseWriter, r *http.Request, enabled bool) {
	tenantID, userID, ok := installIdentity(w, r)
	if !ok {
		return
	}
	source := strings.TrimSpace(r.PathValue("source"))
	id := strings.TrimSpace(r.PathValue("id"))
	if source == "" || id == "" {
		BadRequest(w, "source, kind and id are required")
		return
	}
	kind, err := market.ParseKind(strings.TrimSpace(r.PathValue("kind")))
	if err != nil {
		BadRequest(w, err.Error())
		return
	}

	item := market.Item{Kind: kind, ID: id, Source: source}
	if h.svc == nil {
		InternalError(w, "market service unavailable")
		return
	}
	if found, ok := market.Find(h.svc.LoadFor(r.Context(), marketUserID(r)).Items, source, id); ok && found.Kind == kind {
		item = found
	}

	res, err := h.install.SetEnabled(r.Context(), tenantID, userID, item, enabled)
	if err != nil {
		writeInstallError(w, err)
		return
	}
	OK(w, installResponse{
		Installed:        true,
		Source:           res.Source,
		Kind:             res.Kind,
		ID:               res.ID,
		Ref:              res.Ref,
		Enabled:          res.Enabled,
		RequiresApproval: res.RequiresApproval,
	})
}

func (h *MarketInstallHandler) Install(w http.ResponseWriter, r *http.Request) {
	tenantID, userID, ok := installIdentity(w, r)
	if !ok {
		return
	}
	var body struct {
		Source string            `json:"source"`
		Kind   string            `json:"kind"`
		ID     string            `json:"id"`
		Env    map[string]string `json:"env"`
	}
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, ErrInvalidReq)
		return
	}
	body.Source = strings.TrimSpace(body.Source)
	body.ID = strings.TrimSpace(body.ID)
	if body.Source == "" || body.ID == "" {
		BadRequest(w, "source, kind and id are required")
		return
	}
	kind, err := market.ParseKind(strings.TrimSpace(body.Kind))
	if err != nil {
		BadRequest(w, err.Error())
		return
	}

	item, found := market.Find(h.svc.Load(r.Context()).Items, body.Source, body.ID)
	if !found {
		NotFound(w, "market item not found: "+body.Source+"/"+body.ID)
		return
	}
	if item.Kind != kind {
		BadRequest(w, fmt.Sprintf("kind mismatch: item %q is %q", body.ID, item.Kind))
		return
	}

	res, err := h.install.Install(r.Context(), tenantID, userID, item, body.Env)
	if err != nil {
		writeInstallError(w, err)
		return
	}
	OK(w, installResponse{
		Installed:        true,
		Source:           res.Source,
		Kind:             res.Kind,
		ID:               res.ID,
		Ref:              res.Ref,
		AlreadyInstalled: res.AlreadyInstalled,
		Updated:          res.Updated,
		Enabled:          res.Enabled,
		RequiresApproval: res.RequiresApproval,
	})
}

func (h *MarketInstallHandler) Uninstall(w http.ResponseWriter, r *http.Request) {
	tenantID, userID, ok := installIdentity(w, r)
	if !ok {
		return
	}
	source := strings.TrimSpace(r.PathValue("source"))
	id := strings.TrimSpace(r.PathValue("id"))
	kindRaw := strings.TrimSpace(r.PathValue("kind"))
	if source == "" || id == "" {
		BadRequest(w, "source, kind and id are required")
		return
	}
	kind, err := market.ParseKind(kindRaw)
	if err != nil {
		BadRequest(w, err.Error())
		return
	}

	var item *market.Item
	if it, found := market.Find(h.svc.Load(r.Context()).Items, source, id); found {
		if it.Kind == kind {
			item = &it
		}
	}

	if err := h.install.Uninstall(r.Context(), tenantID, userID, source, kind, id, item); err != nil {
		writeInstallError(w, err)
		return
	}
	OK(w, map[string]bool{"uninstalled": true})
}

func (h *MarketInstallHandler) List(w http.ResponseWriter, r *http.Request) {
	tenantID, userID, ok := installIdentity(w, r)
	if !ok {
		return
	}
	var kind market.Kind
	if raw := strings.TrimSpace(r.URL.Query().Get("kind")); raw != "" {
		parsed, err := market.ParseKind(raw)
		if err != nil {
			BadRequest(w, err.Error())
			return
		}
		kind = parsed
	}
	recs, err := h.install.List(r.Context(), tenantID, userID, kind)
	if err != nil {
		writeInstallError(w, err)
		return
	}
	if recs == nil {
		recs = []market.InstalledRecord{}
	}
	OK(w, map[string]any{"items": recs})
}

func installIdentity(w http.ResponseWriter, r *http.Request) (tenantID, userID string, ok bool) {
	claims := auth.GetClaims(r.Context())
	if claims == nil || claims.UserID == "" {
		Unauthorized(w, ErrAuthRequired)
		return "", "", false
	}
	return tenantStr(claims.TenantID), claims.UserID, true
}

func writeInstallError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, market.ErrBadRequest):
		BadRequest(w, strings.TrimPrefix(err.Error(), market.ErrBadRequest.Error()+": "))
	case errors.Is(err, market.ErrRemoteMCPForbidden), errors.Is(err, market.ErrExternalSourceDisabled),
		errors.Is(err, market.ErrEnableDenied):
		Forbidden(w, err.Error())
	case errors.Is(err, market.ErrNotInstalled):
		NotFound(w, err.Error())
	case errors.Is(err, market.ErrUpdateUnavailable):
		JSON(w, http.StatusConflict, APIResponse{Success: false, Error: err.Error()})
	case errors.Is(err, market.ErrManifestFetchFailed):
		JSON(w, http.StatusBadGateway, APIResponse{Success: false, Error: "market install failed: " + err.Error()})
	case isTrustError(err):
		JSON(w, http.StatusUnprocessableEntity, APIResponse{Success: false, Error: err.Error()})
	case errors.Is(err, market.ErrInstallerUnavailable), errors.Is(err, errInstallNotImplemented):
		NotImplemented(w, err.Error())
	default:
		var up *upstreamError
		if errors.As(err, &up) {
			switch up.status {
			case http.StatusBadRequest, http.StatusUnprocessableEntity:
				BadRequest(w, up.detail)
			case http.StatusNotFound:
				NotFound(w, up.detail)
			case http.StatusForbidden:
				Forbidden(w, up.detail)
			default:
				ServiceUnavailable(w, up.detail)
			}
			return
		}
		slog.Error("market install failed", "error", err)
		JSON(w, http.StatusBadGateway, APIResponse{Success: false, Error: "market install failed: " + err.Error()})
	}
}

func isTrustError(err error) bool {
	for _, target := range []error{
		market.ErrManifestUnavailable,
		market.ErrManifestDigestMissing,
		market.ErrManifestDigestMismatch,
		market.ErrManifestUnsigned,
		market.ErrTrustRootMissing,
		market.ErrManifestSignatureInvalid,
	} {
		if errors.Is(err, target) {
			return true
		}
	}
	return false
}

type upstreamError struct {
	status int
	detail string
}

func (e *upstreamError) Error() string { return e.detail }

func classifyUpstream(prefix string, err error) error {
	msg := err.Error()
	for _, code := range []int{400, 403, 404, 409, 422} {
		if strings.Contains(msg, " returned "+strconv.Itoa(code)) {
			detail := msg
			if i := strings.Index(msg, ": "); i >= 0 {
				detail = msg[i+2:]
			}
			return &upstreamError{status: code, detail: prefix + ": " + strings.TrimSpace(detail)}
		}
	}
	return fmt.Errorf("%w: %s: %v", errInstallUpstream, prefix, err)
}

func newInstallStore() market.InstallStore {
	if db.Pool != nil {
		return &postgresInstallStore{pool: db.Pool}
	}
	slog.Warn("market install: database pool unavailable, using in-process install records " +
		"(records are lost on restart)")
	return newMemoryInstallStore()
}

type postgresInstallStore struct{ pool *pgxpool.Pool }

func installTenantID(s string) int16 {
	v, err := strconv.Atoi(s)
	if err != nil || v < 0 || v > 32767 {
		return 0
	}
	return int16(v)
}

func (s *postgresInstallStore) List(ctx context.Context, tenantID, userID string, kind market.Kind) ([]market.InstalledRecord, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT source, kind, market_id, ref, enabled, created_at
		   FROM market_installations
		  WHERE tenant_id = $1 AND user_id = $2 AND ($3 = '' OR kind = $3)
		  ORDER BY created_at DESC`,
		installTenantID(tenantID), userID, string(kind))
	if err != nil {
		return nil, fmt.Errorf("list market installs: %w", err)
	}
	defer rows.Close()

	out := make([]market.InstalledRecord, 0, 8)
	for rows.Next() {
		var rec market.InstalledRecord
		var raw []byte
		var kindStr string
		if err := rows.Scan(&rec.Source, &kindStr, &rec.MarketID, &raw, &rec.Enabled, &rec.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan market install: %w", err)
		}
		rec.Kind, rec.Ref = market.Kind(kindStr), decodeRef(raw)
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate market installs: %w", err)
	}
	return out, nil
}

func (s *postgresInstallStore) Get(ctx context.Context, tenantID, userID string, rec market.InstalledRecord) (market.InstalledRecord, bool, error) {
	var got market.InstalledRecord
	var raw []byte
	var kindStr string
	err := s.pool.QueryRow(ctx,
		`SELECT source, kind, market_id, ref, enabled, created_at
		   FROM market_installations
		  WHERE tenant_id = $1 AND user_id = $2 AND source = $3 AND kind = $4 AND market_id = $5`,
		installTenantID(tenantID), userID, rec.Source, string(rec.Kind), rec.MarketID).
		Scan(&got.Source, &got.Kind, &got.MarketID, &raw, &got.Enabled, &got.CreatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return market.InstalledRecord{}, false, nil
		}
		return market.InstalledRecord{}, false, fmt.Errorf("get market install: %w", err)
	}
	got.Kind, got.Ref = market.Kind(kindStr), decodeRef(raw)
	return got, true, nil
}

func (s *postgresInstallStore) Upsert(ctx context.Context, tenantID, userID string, rec market.InstalledRecord) error {
	newID, err := id.UUID()
	if err != nil {
		return fmt.Errorf("generate install id: %w", err)
	}
	refJSON, err := json.Marshal(nonNilMap(rec.Ref))
	if err != nil {
		return fmt.Errorf("marshal install ref: %w", err)
	}
	_, err = s.pool.Exec(ctx,
		`INSERT INTO market_installations
		     (id, tenant_id, user_id, source, kind, market_id, ref, enabled, created_at, updated_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, now(), now())
		 ON CONFLICT (tenant_id, user_id, source, kind, market_id)
		 DO UPDATE SET ref = EXCLUDED.ref, enabled = EXCLUDED.enabled, updated_at = now()`,
		newID, installTenantID(tenantID), userID, rec.Source, string(rec.Kind), rec.MarketID,
		string(refJSON), rec.Enabled)
	if err != nil {
		return fmt.Errorf("upsert market install: %w", err)
	}
	return nil
}

func (s *postgresInstallStore) Delete(ctx context.Context, tenantID, userID, source string, kind market.Kind, marketID string) error {
	if _, err := s.pool.Exec(ctx,
		`DELETE FROM market_installations
		  WHERE tenant_id = $1 AND user_id = $2 AND source = $3 AND kind = $4 AND market_id = $5`,
		installTenantID(tenantID), userID, source, string(kind), marketID); err != nil {
		return fmt.Errorf("delete market install: %w", err)
	}
	return nil
}

func decodeRef(raw []byte) map[string]any {
	out := map[string]any{}
	if len(raw) == 0 {
		return out
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		slog.Warn("market install: bad ref json, using empty object", "error", err)
		return map[string]any{}
	}
	return out
}

func nonNilMap(m map[string]any) map[string]any {
	if m == nil {
		return map[string]any{}
	}
	return m
}

type memoryInstallStore struct {
	mu   sync.Mutex
	rows map[installKey]market.InstalledRecord
}

type installKey struct {
	tenantID string
	userID   string
	source   string
	kind     market.Kind
	marketID string
}

func newMemoryInstallStore() *memoryInstallStore {
	return &memoryInstallStore{rows: map[installKey]market.InstalledRecord{}}
}

func memoryInstallKey(tenantID, userID string, source string, kind market.Kind, id string) installKey {
	return installKey{tenantID: tenantID, userID: userID, source: source, kind: kind, marketID: id}
}

func (s *memoryInstallStore) List(_ context.Context, tenantID, userID string, kind market.Kind) ([]market.InstalledRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]market.InstalledRecord, 0, len(s.rows))
	for k, r := range s.rows {
		if k.tenantID != tenantID || k.userID != userID {
			continue
		}
		if kind != "" && r.Kind != kind {
			continue
		}
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		if out[i].Source != out[j].Source {
			return out[i].Source < out[j].Source
		}
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		return out[i].MarketID < out[j].MarketID
	})
	return out, nil
}

func (s *memoryInstallStore) Get(_ context.Context, tenantID, userID string, rec market.InstalledRecord) (market.InstalledRecord, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	got, ok := s.rows[memoryInstallKey(tenantID, userID, rec.Source, rec.Kind, rec.MarketID)]
	return got, ok, nil
}

func (s *memoryInstallStore) Upsert(_ context.Context, tenantID, userID string, rec market.InstalledRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rows[memoryInstallKey(tenantID, userID, rec.Source, rec.Kind, rec.MarketID)] = rec
	return nil
}

func (s *memoryInstallStore) Delete(_ context.Context, tenantID, userID, source string, kind market.Kind, marketID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.rows, memoryInstallKey(tenantID, userID, source, kind, marketID))
	return nil
}

type agentMarketInstaller struct{}

type agentPayload struct {
	SystemPrompt   string          `json:"system_prompt"`
	Description    string          `json:"description"`
	Tools          json.RawMessage `json:"tools"`
	LLMConfig      json.RawMessage `json:"llm_config"`
	MaxTurns       int             `json:"max_turns"`
	TimeoutSeconds int             `json:"timeout_seconds"`
}

const agentInstallQuery = `
INSERT INTO agents (id, tenant_id, user_id, name, description, system_prompt, tools, llm_config,
                    max_turns, timeout_seconds, enabled, visibility, kind, kb_id, skills, plugins,
                    created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, 'private', 'chat', '', '[]'::json, '[]'::json,
        NOW(), NOW())`

func agentInstallArgs(claims *auth.Claims, agentID string, item market.Item, p agentPayload) []any {
	description := p.Description
	if description == "" {
		description = item.Description
	}
	toolsJSON := jsonOrEmptyArray(p.Tools)
	llmJSON := string(p.LLMConfig)
	if len(p.LLMConfig) == 0 || string(p.LLMConfig) == "null" {
		llmJSON = "{}"
	}
	maxTurns, timeout := p.MaxTurns, p.TimeoutSeconds
	if maxTurns <= 0 {
		maxTurns = 5
	}
	if timeout <= 0 {
		timeout = 120
	}
	return []any{
		agentID, claims.TenantID, claims.UserID, item.Name, description, p.SystemPrompt,
		toolsJSON, llmJSON, maxTurns, timeout, agentEnabledOnInstall(item),
	}
}

func agentEnabledOnInstall(item market.Item) bool {
	return item.Source == market.SourceBuiltin
}

func (agentMarketInstaller) Install(ctx context.Context, item market.Item, env map[string]string) (map[string]any, error) {
	claims := auth.GetClaims(ctx)
	if claims == nil || claims.UserID == "" {
		return nil, fmt.Errorf("%w: missing identity", market.ErrBadRequest)
	}
	if db.Pool == nil {
		return nil, fmt.Errorf("%w: agents require a database", errInstallNotImplemented)
	}

	var p agentPayload
	if len(item.Payload) > 0 {
		if err := json.Unmarshal(item.Payload, &p); err != nil {
			return nil, fmt.Errorf("%w: invalid agent payload: %v", market.ErrBadRequest, err)
		}
	}

	agentID, err := id.UUID()
	if err != nil {
		return nil, fmt.Errorf("generate agent id: %w", err)
	}
	if _, err := db.GlobalDBManager.Exec(ctx, agentInstallQuery,
		agentInstallArgs(claims, agentID, item, p)...); err != nil {
		return nil, fmt.Errorf("%w: create agent: %v", errInstallUpstream, err)
	}

	envKeys := make([]string, 0, len(env))
	for k := range env {
		envKeys = append(envKeys, k)
	}
	return map[string]any{
		"agent_id":      agentID,
		"name":          item.Name,
		"market_id":     item.ID,
		"env_keys":      envKeys,
		"approval_mode": "workbench",
	}, nil
}

func (agentMarketInstaller) Uninstall(ctx context.Context, item market.Item, ref map[string]any) error {
	claims := auth.GetClaims(ctx)
	if claims == nil || claims.UserID == "" {
		return fmt.Errorf("%w: missing identity", market.ErrBadRequest)
	}
	agentID := refStringOf(ref, "agent_id")
	if agentID == "" || db.Pool == nil {
		return nil
	}
	if _, err := db.GlobalDBManager.Exec(ctx,
		`DELETE FROM agents WHERE id = $1 AND tenant_id = $2 AND user_id = $3`,
		agentID, claims.TenantID, claims.UserID); err != nil {
		return fmt.Errorf("%w: delete agent: %v", errInstallUpstream, err)
	}
	return nil
}

const agentUpdateQuery = `
UPDATE agents
   SET name = $2, description = $3, system_prompt = $4, tools = $5, llm_config = $6,
       max_turns = $7, timeout_seconds = $8, updated_at = NOW()
 WHERE id = $1 AND tenant_id = $9 AND user_id = $10`

func (agentMarketInstaller) Update(ctx context.Context, item market.Item, ref map[string]any) (map[string]any, error) {
	claims := auth.GetClaims(ctx)
	if claims == nil || claims.UserID == "" {
		return nil, fmt.Errorf("%w: missing identity", market.ErrBadRequest)
	}
	if db.Pool == nil {
		return nil, fmt.Errorf("%w: agents require a database", errInstallNotImplemented)
	}
	agentID := refStringOf(ref, "agent_id")
	if agentID == "" {
		return nil, fmt.Errorf("%w: install record has no agent_id", market.ErrUpdateUnavailable)
	}

	var p agentPayload
	if len(item.Payload) > 0 {
		if err := json.Unmarshal(item.Payload, &p); err != nil {
			return nil, fmt.Errorf("%w: invalid agent payload: %v", market.ErrBadRequest, err)
		}
	}
	args := agentInstallArgs(claims, agentID, item, p)
	if _, err := db.GlobalDBManager.Exec(ctx, agentUpdateQuery,
		args[0], args[3], args[4], args[5], args[6], args[7], args[8], args[9],
		claims.TenantID, claims.UserID); err != nil {
		return nil, fmt.Errorf("%w: update agent: %v", errInstallUpstream, err)
	}
	return map[string]any{
		"agent_id":      agentID,
		"name":          item.Name,
		"market_id":     item.ID,
		"approval_mode": "workbench",
		"updated":       true,
	}, nil
}

func (agentMarketInstaller) SetEnabled(ctx context.Context, item market.Item, ref map[string]any, enabled bool) error {
	claims := auth.GetClaims(ctx)
	if claims == nil || claims.UserID == "" {
		return fmt.Errorf("%w: missing identity", market.ErrBadRequest)
	}
	agentID := refStringOf(ref, "agent_id")
	if agentID == "" {
		slog.Warn("market enable: install record has no agent_id, skipping agent update",
			"market_id", item.ID)
		return nil
	}
	if db.Pool == nil {
		return fmt.Errorf("%w: agents require a database", errInstallNotImplemented)
	}
	if _, err := db.GlobalDBManager.Exec(ctx,
		`UPDATE agents SET enabled = $4, updated_at = NOW()
		  WHERE id = $1 AND tenant_id = $2 AND user_id = $3`,
		agentID, claims.TenantID, claims.UserID, enabled); err != nil {
		return fmt.Errorf("%w: update agent enabled: %v", errInstallUpstream, err)
	}
	return nil
}

type mcpMarketInstaller struct{ plugins *PluginHandler }

type mcpPayload struct {
	Transport   string   `json:"transport,omitempty"`
	Command     string   `json:"command"`
	Args        []string `json:"args"`
	URL         string   `json:"url,omitempty"`
	Description string   `json:"description"`
	Version     string   `json:"version"`
	ReadOnly    bool     `json:"read_only"`
}

func (m mcpMarketInstaller) Install(ctx context.Context, item market.Item, env map[string]string) (map[string]any, error) {
	claims := auth.GetClaims(ctx)
	if claims == nil || claims.UserID == "" {
		return nil, fmt.Errorf("%w: missing identity", market.ErrBadRequest)
	}
	if m.plugins == nil {
		return nil, fmt.Errorf("%w: plugin store unavailable", errInstallNotImplemented)
	}
	name := strings.TrimSpace(item.Name)
	if name == "" {
		name = item.ID
	}
	if !validPluginName(name) {
		return nil, fmt.Errorf("%w: invalid plugin name %q", market.ErrBadRequest, name)
	}

	var p mcpPayload
	if len(item.Payload) > 0 {
		if err := json.Unmarshal(item.Payload, &p); err != nil {
			return nil, fmt.Errorf("%w: invalid mcp payload: %v", market.ErrBadRequest, err)
		}
	}
	candidate := MCPPlugin{
		Name: name, Transport: p.Transport, Command: p.Command,
		Args: p.Args, URL: p.URL, ReadOnly: p.ReadOnly,
	}
	if err := validatePluginTransportShape(candidate); err != nil {
		return nil, fmt.Errorf("%w: %v", market.ErrBadRequest, err)
	}
	if transportOf(candidate) == TransportStdio {
		if err := checkOperatorAllowlist(p.Command, m.plugins.cfg); err != nil {
			return nil, fmt.Errorf("%w: %v", market.ErrBadRequest, err)
		}
	}
	if err := checkPluginArgsAllowed(p.Args); err != nil {
		return nil, fmt.Errorf("%w: %v", market.ErrBadRequest, err)
	}

	m.plugins.mu.Lock()
	defer m.plugins.mu.Unlock()

	pf, err := m.plugins.readPluginsFile(claims.UserID)
	if err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("%w: read plugins.json: %v", errInstallUpstream, err)
	}
	for _, existing := range pf.MCPServers {
		if existing.Name == name {
			slog.Info("market install: plugin already configured, keeping existing entry",
				"user", claims.UserID, "name", name)
			return map[string]any{"name": name, "plugin": "existing", "market_id": item.ID}, nil
		}
	}

	status := pluginStatusActive
	if item.Source != market.SourceBuiltin {
		status = pluginStatusInactive
	}
	pf.MCPServers = append(pf.MCPServers, MCPPlugin{
		Name:        name,
		Transport:   p.Transport,
		Command:     p.Command,
		Args:        p.Args,
		Env:         env,
		URL:         p.URL,
		Description: firstNonEmpty(p.Description, item.Description),
		Version:     firstNonEmpty(p.Version, item.Version),
		Status:      status,
		Source:      "market",
		Approved:    false,
		ReadOnly:    p.ReadOnly,
	})
	if err := m.plugins.savePluginsFile(claims.UserID, pf); err != nil {
		return nil, fmt.Errorf("%w: save plugins.json: %v", errInstallUpstream, err)
	}
	return map[string]any{"name": name, "command": p.Command, "market_id": item.ID}, nil
}

func (m mcpMarketInstaller) Uninstall(ctx context.Context, item market.Item, ref map[string]any) error {
	claims := auth.GetClaims(ctx)
	if claims == nil || claims.UserID == "" {
		return fmt.Errorf("%w: missing identity", market.ErrBadRequest)
	}
	if m.plugins == nil {
		return nil
	}
	name := refStringOf(ref, "name")
	if name == "" {
		name = item.Name
	}
	if name == "" {
		return nil
	}

	m.plugins.mu.Lock()
	defer m.plugins.mu.Unlock()

	pf, err := m.plugins.readPluginsFile(claims.UserID)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("%w: read plugins.json: %v", errInstallUpstream, err)
	}
	kept := make([]MCPPlugin, 0, len(pf.MCPServers))
	for _, p := range pf.MCPServers {
		if p.Name == name {
			continue
		}
		kept = append(kept, p)
	}
	if len(kept) == len(pf.MCPServers) {
		return nil
	}
	pf.MCPServers = kept
	if err := m.plugins.savePluginsFile(claims.UserID, pf); err != nil {
		return fmt.Errorf("%w: save plugins.json: %v", errInstallUpstream, err)
	}
	return nil
}

func (m mcpMarketInstaller) Update(ctx context.Context, item market.Item, ref map[string]any) (map[string]any, error) {
	claims := auth.GetClaims(ctx)
	if claims == nil || claims.UserID == "" {
		return nil, fmt.Errorf("%w: missing identity", market.ErrBadRequest)
	}
	if m.plugins == nil {
		return nil, fmt.Errorf("%w: plugin store unavailable", errInstallNotImplemented)
	}
	name := refStringOf(ref, "name")
	if name == "" {
		name = item.Name
	}
	if name == "" {
		return nil, fmt.Errorf("%w: install record has no plugin name", market.ErrUpdateUnavailable)
	}

	var p mcpPayload
	if len(item.Payload) > 0 {
		if err := json.Unmarshal(item.Payload, &p); err != nil {
			return nil, fmt.Errorf("%w: invalid mcp payload: %v", market.ErrBadRequest, err)
		}
	}
	if p.Command == "" {
		return nil, fmt.Errorf("%w: mcp payload missing command", market.ErrBadRequest)
	}
	if err := validatePluginCommandShape(p.Command); err != nil {
		return nil, fmt.Errorf("%w: %v", market.ErrBadRequest, err)
	}
	if err := checkOperatorAllowlist(p.Command, m.plugins.cfg); err != nil {
		return nil, fmt.Errorf("%w: %v", market.ErrBadRequest, err)
	}
	if err := checkPluginArgsAllowed(p.Args); err != nil {
		return nil, fmt.Errorf("%w: %v", market.ErrBadRequest, err)
	}

	m.plugins.mu.Lock()
	defer m.plugins.mu.Unlock()

	pf, err := m.plugins.readPluginsFile(claims.UserID)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("%w: plugins.json is missing", market.ErrUpdateUnavailable)
		}
		return nil, fmt.Errorf("%w: read plugins.json: %v", errInstallUpstream, err)
	}

	for i := range pf.MCPServers {
		if pf.MCPServers[i].Name != name {
			continue
		}
		if pf.MCPServers[i].Source != "market" {
			return nil, fmt.Errorf("%w: plugin %q is locally configured", market.ErrUpdateUnavailable, name)
		}
		pf.MCPServers[i].Command = p.Command
		pf.MCPServers[i].Args = p.Args
		pf.MCPServers[i].Description = firstNonEmpty(p.Description, item.Description)
		pf.MCPServers[i].Version = firstNonEmpty(p.Version, item.Version)
		pf.MCPServers[i].ReadOnly = p.ReadOnly
		pf.MCPServers[i].Approved = false
		pf.MCPServers[i].Status = pluginStatusInactive
		if err := m.plugins.savePluginsFile(claims.UserID, pf); err != nil {
			return nil, fmt.Errorf("%w: save plugins.json: %v", errInstallUpstream, err)
		}
		return map[string]any{"name": name, "command": p.Command, "market_id": item.ID, "updated": true}, nil
	}
	return nil, fmt.Errorf("%w: plugin %q not found", market.ErrUpdateUnavailable, name)
}

func (m mcpMarketInstaller) SetEnabled(ctx context.Context, item market.Item, ref map[string]any, enabled bool) error {
	claims := auth.GetClaims(ctx)
	if claims == nil || claims.UserID == "" {
		return fmt.Errorf("%w: missing identity", market.ErrBadRequest)
	}
	if m.plugins == nil {
		return fmt.Errorf("%w: plugin store unavailable", errInstallNotImplemented)
	}
	name := refStringOf(ref, "name")
	if name == "" {
		name = item.Name
	}
	if name == "" {
		return nil
	}

	m.plugins.mu.Lock()
	defer m.plugins.mu.Unlock()

	pf, err := m.plugins.readPluginsFile(claims.UserID)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("%w: read plugins.json: %v", errInstallUpstream, err)
	}
	for i := range pf.MCPServers {
		if pf.MCPServers[i].Name != name {
			continue
		}
		if enabled {
			pf.MCPServers[i].Status = pluginStatusActive
		} else {
			pf.MCPServers[i].Status = pluginStatusInactive
			pf.MCPServers[i].Approved = false
		}
		if err := m.plugins.savePluginsFile(claims.UserID, pf); err != nil {
			return fmt.Errorf("%w: save plugins.json: %v", errInstallUpstream, err)
		}
		return nil
	}
	return nil
}

type skillMarketInstaller struct{ py *engine.UpstreamClient }

func (s skillMarketInstaller) Install(ctx context.Context, item market.Item, _ map[string]string) (map[string]any, error) {
	claims := auth.GetClaims(ctx)
	if claims == nil || claims.UserID == "" {
		return nil, fmt.Errorf("%w: missing identity", market.ErrBadRequest)
	}
	if len(item.Payload) == 0 {
		return nil, fmt.Errorf("%w: skill payload is empty", market.ErrBadRequest)
	}
	origin := "market:" + item.Source + "/" + item.ID
	// 桌面版没有 python 引擎（s.py 恒为 nil）：技能直接落到本地技能根，
	// 与技能页/agent 工具用同一个入口，装完立刻能在列表里看到。
	// 历史上这里直接回 501，于是"市场里装技能"永远是未实现。
	if s.py == nil {
		return installMarketSkillLocally(ctx, item, origin)
	}

	target := withQuery("/v1/skills/install", "scope=private&"+identityQuery(claims))
	var resp struct {
		Skill map[string]any `json:"skill"`
		Scope string         `json:"scope"`
	}
	body := map[string]any{"inline": string(item.Payload), "origin": origin}
	if src := strings.TrimSpace(item.ManifestURL); src != "" {
		body["source_url"] = src
	}
	if item.Source != market.SourceBuiltin {
		body["sha256"] = strings.ToLower(strings.TrimSpace(item.SHA256))
		body["integrity_required"] = true
		body["inert"] = true
	}
	if err := s.py.PostJSON(ctx, target, body, &resp); err != nil {
		return nil, classifyUpstream("install skill", err)
	}
	name := item.Name
	if v, ok := resp.Skill["name"].(string); ok && v != "" {
		name = v
	}
	return map[string]any{
		"name":      name,
		"scope":     firstNonEmpty(resp.Scope, "user"),
		"market_id": item.ID,
		"origin":    origin,
	}, nil
}

// installMarketSkillLocally 把市场里的技能包写进本地技能根（无引擎路径）。
//
// 与 SkillHandler.localInstall 共用 skillToolStore.Install + sidecar 语义：
// 写 origin 让页面能分组，写 enabled=true 让它装完就能用；已经装过时返回
// already_installed 而不是报错（市场按钮会显示"已安装"）。
func installMarketSkillLocally(_ context.Context, item market.Item, origin string) (map[string]any, error) {
	store := localSkillStore()
	if store == nil {
		return nil, fmt.Errorf("%w: skill store unavailable", market.ErrInstallerUnavailable)
	}
	result, err := store.Install(context.Background(), "", string(item.Payload), "")
	if err != nil {
		return nil, err
	}
	name, _ := result["name"].(string)
	if name == "" {
		name = item.Name
	}
	already, _ := result["already_installed"].(bool)
	if result["ok"] != true && !already {
		detail, _ := result["error"].(string)
		return nil, fmt.Errorf("%w: %s", market.ErrBadRequest, firstNonEmpty(detail, "skill install failed"))
	}
	if name != "" {
		if _, sidecarErr := skill.UpdateSkillSidecar(filepath.Join(store.installRoot(), name),
			map[string]any{"enabled": true, "origin": origin, "installed_at": float64(time.Now().Unix())}); sidecarErr != nil {
			slog.Warn("market skill sidecar write failed", "skill", name, "error", sidecarErr)
		}
	}
	ref := map[string]any{
		"name":      name,
		"scope":     skill.SkillStoreScopeUser,
		"market_id": item.ID,
		"origin":    origin,
		"enabled":   true,
	}
	if path, ok := result["path"].(string); ok && path != "" {
		ref["path"] = path
	}
	if already {
		ref["already_installed"] = true
	}
	return ref, nil
}

func (s skillMarketInstaller) Update(ctx context.Context, item market.Item, ref map[string]any) (map[string]any, error) {
	name := firstNonEmpty(refStringOf(ref, "name"), item.Name)
	newRef, err := s.Install(ctx, item, nil)
	if err != nil {
		return nil, err
	}
	if name != "" {
		newRef["previous_name"] = name
	}
	newRef["updated"] = true
	return newRef, nil
}

func (s skillMarketInstaller) SetEnabled(ctx context.Context, item market.Item, ref map[string]any, enabled bool) error {
	claims := auth.GetClaims(ctx)
	if claims == nil || claims.UserID == "" {
		return fmt.Errorf("%w: missing identity", market.ErrBadRequest)
	}
	if s.py == nil {
		return fmt.Errorf("%w: python engine unavailable for skill enable", errInstallNotImplemented)
	}
	name := firstNonEmpty(refStringOf(ref, "name"), item.Name)
	if name == "" {
		return nil
	}
	body := map[string]any{"enabled": enabled, "auto_inject": enabled}
	target := withQuery("/v1/skills/"+url.PathEscape(name), identityQuery(claims))
	if err := s.py.PutJSON(ctx, target, body, nil); err != nil {
		if isUpstreamNotFound(err) {
			slog.Warn("market enable: skill no longer exists in engine", "name", name)
			return nil
		}
		return classifyUpstream("toggle skill", err)
	}
	return nil
}

func (s skillMarketInstaller) Uninstall(ctx context.Context, item market.Item, ref map[string]any) error {
	claims := auth.GetClaims(ctx)
	if claims == nil || claims.UserID == "" {
		return fmt.Errorf("%w: missing identity", market.ErrBadRequest)
	}
	if s.py == nil {
		return nil
	}
	name := firstNonEmpty(refStringOf(ref, "name"), item.Name)
	if name == "" {
		return nil
	}
	target := withQuery("/v1/skills/"+url.PathEscape(name), identityQuery(claims))
	if err := s.py.DeleteJSON(ctx, target, nil); err != nil {
		if isUpstreamNotFound(err) {
			return nil
		}
		return classifyUpstream("uninstall skill", err)
	}
	return nil
}

type knowledgeMarketInstaller struct {
	// store 是知识库 blob 存储；为空时本地导入会明确失败（不静默降级）。
	store *storage.AtomicStore
}

type knowledgePayload struct {
	Description string              `json:"description"`
	Visibility  string              `json:"visibility"`
	Documents   []knowledgeDocument `json:"documents"`
}

type knowledgeDocument struct {
	Name     string `json:"name"`
	URL      string `json:"url"`
	FileType string `json:"file_type"`
}

const maxCollectionDocuments = 50

func normalizeCollectionDocuments(in []knowledgeDocument) ([]knowledgeDocument, error) {
	if len(in) > maxCollectionDocuments {
		return nil, fmt.Errorf("too many documents in collection (%d > %d)",
			len(in), maxCollectionDocuments)
	}
	out := make([]knowledgeDocument, 0, len(in))
	for i, d := range in {
		name := strings.TrimSpace(d.Name)
		if name == "" {
			return nil, fmt.Errorf("documents[%d]: name is required", i)
		}
		rawURL := strings.TrimSpace(d.URL)
		if rawURL == "" {
			return nil, fmt.Errorf("documents[%d] (%s): url is required", i, name)
		}
		u, err := url.Parse(rawURL)
		if err != nil || u.Scheme != "https" || u.Host == "" {
			return nil, fmt.Errorf("documents[%d] (%s): url must be an absolute https URL", i, name)
		}
		ft := strings.ToLower(strings.TrimSpace(d.FileType))
		if !hasExtension(name) {
			if ft == "" {
				return nil, fmt.Errorf("documents[%d] (%s): name needs a file extension or file_type", i, name)
			}
			name += "." + ft
		}
		out = append(out, knowledgeDocument{
			Name:     name,
			URL:      rawURL,
			FileType: ft,
		})
	}
	return out, nil
}

func hasExtension(name string) bool {
	i := strings.LastIndexByte(name, '.')
	return i > 0 && i < len(name)-1
}

func (k knowledgeMarketInstaller) Install(ctx context.Context, item market.Item, _ map[string]string) (map[string]any, error) {
	claims := auth.GetClaims(ctx)
	if claims == nil || claims.UserID == "" {
		return nil, fmt.Errorf("%w: missing identity", market.ErrBadRequest)
	}

	var p knowledgePayload
	if len(item.Payload) > 0 {
		if err := json.Unmarshal(item.Payload, &p); err != nil {
			return nil, fmt.Errorf("%w: invalid knowledge payload: %v", market.ErrBadRequest, err)
		}
	}
	docs, err := normalizeCollectionDocuments(p.Documents)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", market.ErrBadRequest, err)
	}
	visibility := p.Visibility
	if visibility == "" {
		visibility = "private"
	}
	// 创建知识库已本地化（Go 直接写 knowledge_bases），不再依赖 Python 引擎。
	created := CreateKnowledgeBaseLocal(ctx, KBCreateRequest{
		Name:        item.Name,
		Description: firstNonEmpty(p.Description, item.Description),
		Visibility:  visibility,
	}, claims.UserID, marketTenantID(claims))
	if created.Status != http.StatusOK {
		if created.Status == http.StatusBadRequest {
			return nil, fmt.Errorf("%w: %s", market.ErrBadRequest, created.Error)
		}
		if created.Status == http.StatusServiceUnavailable {
			return nil, fmt.Errorf("%w: %s", errInstallNotImplemented, created.Error)
		}
		return nil, fmt.Errorf("%w: create knowledge base: %s", errInstallUpstream, created.Error)
	}
	kbID := refStringOf(created.Item, "id")
	if kbID == "" {
		return nil, fmt.Errorf("%w: created knowledge base has no id", errInstallUpstream)
	}

	for _, doc := range docs {
		if err := k.importDocument(ctx, claims, kbID, doc); err != nil {
			k.rollback(ctx, claims, kbID, item.ID, err)
			return nil, err
		}
	}

	return map[string]any{
		"kb_id":     kbID,
		"name":      item.Name,
		"market_id": item.ID,
		"documents": len(docs),
	}, nil
}

type kbImportResponse struct {
	OK     bool   `json:"ok"`
	Error  string `json:"error"`
	Detail string `json:"detail"`
	Bytes  int    `json:"bytes"`
}

func (k knowledgeMarketInstaller) importDocument(
	ctx context.Context, claims *auth.Claims, kbID string, doc knowledgeDocument,
) error {
	// **本地导入**（P7-3）：抓取 + 落 blob + 写 knowledge_documents 都在 Go 侧，
	// 不再经过引擎的 `/v1/internal/market/kb-import`。
	result := ImportMarketDocumentToKB(ctx, MarketKBImportRequest{
		KBID:     kbID,
		UserID:   claims.UserID,
		Name:     doc.Name,
		FileType: doc.FileType,
		URL:      doc.URL,
	}, k.store, marketTenantID(claims))
	if result.OK {
		return nil
	}
	resp := kbImportResponse{OK: result.OK, Error: result.Error, Detail: result.Detail, Bytes: result.Bytes}

	code := firstNonEmpty(resp.Error, "kb_upload_failed")
	detail := strings.TrimSpace(resp.Detail)
	if detail == "" {
		detail = "engine rejected the document"
	}
	return fmt.Errorf("%w: import %q from %s: %s (%s)",
		errInstallUpstream, doc.Name, doc.URL, code, detail)
}

func (k knowledgeMarketInstaller) rollback(ctx context.Context, claims *auth.Claims, kbID, marketID string, cause error) {
	res := DeleteKnowledgeBaseLocal(ctx, kbID, claims.UserID, false, k.store)
	if res.Status != http.StatusOK && res.Status != http.StatusNotFound {
		slog.Warn("market install: rollback knowledge base failed",
			"kb_id", kbID, "market_id", marketID, "error", res.Error, "cause", cause)
		return
	}
	slog.Info("market install: rolled back knowledge base after failed document import",
		"kb_id", kbID, "market_id", marketID)
}

func (k knowledgeMarketInstaller) SetEnabled(_ context.Context, _ market.Item, _ map[string]any, _ bool) error {
	return nil
}

func (k knowledgeMarketInstaller) Uninstall(ctx context.Context, item market.Item, ref map[string]any) error {
	claims := auth.GetClaims(ctx)
	if claims == nil || claims.UserID == "" {
		return fmt.Errorf("%w: missing identity", market.ErrBadRequest)
	}
	kbID := refStringOf(ref, "kb_id")
	if kbID == "" {
		slog.Warn("market uninstall: knowledge record has no kb_id, skipping delete",
			"market_id", item.ID)
		return nil
	}
	// 删除已本地化（Go 直接删 knowledge_bases + blob），不再依赖 Python 引擎。
	res := DeleteKnowledgeBaseLocal(ctx, kbID, claims.UserID, false, k.store)
	switch res.Status {
	case http.StatusOK, http.StatusNotFound:
		return nil
	}
	return fmt.Errorf("%w: delete knowledge base: %s", errInstallUpstream, res.Error)
}

func identityQuery(claims *auth.Claims) string {
	return "user_id=" + url.QueryEscape(claims.UserID) +
		"&tenant_id=" + url.QueryEscape(tenantStr(claims.TenantID))
}

func refStringOf(ref map[string]any, key string) string {
	if ref == nil {
		return ""
	}
	if v, ok := ref[key].(string); ok {
		return v
	}
	return ""
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func isUpstreamNotFound(err error) bool {
	return err != nil && strings.Contains(err.Error(), " returned 404")
}

// marketTenantID 把 auth.Claims 的租户号转成 DB 查询用的字符串。
func marketTenantID(claims *auth.Claims) string {
	if claims == nil {
		return ""
	}
	return strconv.Itoa(int(claims.TenantID))
}
