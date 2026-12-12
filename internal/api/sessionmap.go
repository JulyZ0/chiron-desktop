package api

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/engine"
	"github.com/JulyZ0/chiron-desktop/internal/id"
	"github.com/jackc/pgx/v5"
)

const (
	smCacheTTL    = 24 * time.Hour
	smFlushPeriod = 3 * time.Second
	smMaxNodes    = 2000

	smEdgeKindProject = "project"
)

type SessionMapNode struct {
	ID            string   `json:"id"`
	SessionID     string   `json:"session_id,omitempty"`
	ParentNodeID  string   `json:"parent_node_id,omitempty"`
	EdgeKind      string   `json:"edge_kind,omitempty"`
	X             int      `json:"x"`
	Y             int      `json:"y"`
	Title         string   `json:"title,omitempty"`
	Color         string   `json:"color,omitempty"`
	Collapsed     bool     `json:"collapsed,omitempty"`
	Hidden        bool     `json:"hidden,omitempty"`
	Pinned        bool     `json:"pinned,omitempty"`
	BranchFromSeq int      `json:"branch_from_seq,omitempty"`
	CreatedAt     string   `json:"created_at,omitempty"`
	UpdatedAt     string   `json:"updated_at,omitempty"`
	_             struct{} `json:"-"`
}

type SessionMapWorkspace struct {
	ID        string                 `json:"id"`
	Name      string                 `json:"name"`
	RootPath  string                 `json:"root_path"`
	SortIndex int                    `json:"sort_index"`
	Viewport  map[string]interface{} `json:"viewport"`
	Nodes     []SessionMapNode       `json:"nodes"`
	CreatedAt string                 `json:"created_at,omitempty"`
	UpdatedAt string                 `json:"updated_at,omitempty"`
	TenantID  string                 `json:"tenant_id,omitempty"`
	UserID    string                 `json:"user_id,omitempty"`
}

type SessionMapHandler struct {
	python *engine.UpstreamClient
}

func NewSessionMapHandler(python ...*engine.UpstreamClient) *SessionMapHandler {
	h := &SessionMapHandler{}
	if len(python) > 0 {
		h.python = python[0]
	}
	return h
}

func smCacheKey(workspaceID string) string { return db.RedisKey("sessionmap:ws:" + workspaceID) }
func smDirtyKey() string                   { return db.RedisKey("sessionmap:dirty") }

func smInflightKey() string { return db.RedisKey("sessionmap:inflight") }

const smClaimStaleSecs = 300

const smClaimLua = `
local stale = redis.call('ZRANGEBYSCORE', KEYS[2], 0, tonumber(ARGV[2]) - tonumber(ARGV[1]), 'LIMIT', 0, 50)
for _, id in ipairs(stale) do
  redis.call('SADD', KEYS[1], id)
  redis.call('ZREM', KEYS[2], id)
end
local id = redis.call('SPOP', KEYS[1])
if not id then
  return false
end
redis.call('ZADD', KEYS[2], ARGV[2], id)
return id
`

func smClaimDirty(ctx context.Context, now time.Time) (string, bool) {
	res := db.Redis.Eval(ctx, smClaimLua,
		[]string{smDirtyKey(), smInflightKey()},
		smClaimStaleSecs, now.Unix())
	if err := res.Err(); err != nil {
		return "", false
	}
	id, err := res.Text()
	if err != nil || id == "" {
		return "", false
	}
	return id, true
}

const smReleaseLua = `
if ARGV[2] == '1' then
  redis.call('SADD', KEYS[1], ARGV[1])
end
redis.call('ZREM', KEYS[2], ARGV[1])
return 1
`

func smReleaseClaim(ctx context.Context, workspaceID string, requeue bool) {
	if db.Redis == nil || workspaceID == "" {
		return
	}
	flag := "0"
	if requeue {
		flag = "1"
	}
	db.Redis.Eval(ctx, smReleaseLua, []string{smDirtyKey(), smInflightKey()}, workspaceID, flag)
}

func smTenant(claims *auth.Claims) string {
	if claims == nil {
		return ""
	}
	if claims.TenantID != 0 {
		return tenantStr(claims.TenantID)
	}
	return claims.UserID
}

func smTenantID(claims *auth.Claims) int16 {
	if claims == nil || claims.TenantID == 0 {
		return db.DefaultTenantID
	}
	return claims.TenantID
}

func smCacheGet(ctx context.Context, workspaceID string) (*SessionMapWorkspace, bool) {
	ws, ok, _ := smCacheGetChecked(ctx, workspaceID)
	return ws, ok
}

func smCacheGetChecked(ctx context.Context, workspaceID string) (*SessionMapWorkspace, bool, error) {
	if db.Redis == nil {
		return nil, false, nil
	}
	res := db.Redis.Do(ctx, "GET", smCacheKey(workspaceID))
	if err := res.Err(); err != nil {
		return nil, false, err
	}
	raw, _ := res.Text()
	if raw == "" {
		return nil, false, nil
	}
	var ws SessionMapWorkspace
	if err := json.Unmarshal([]byte(raw), &ws); err != nil {
		return nil, false, nil
	}
	return &ws, true, nil
}

func smCachePut(ctx context.Context, ws *SessionMapWorkspace) {
	if db.Redis == nil {
		return
	}
	payload, err := json.Marshal(ws)
	if err != nil {
		return
	}
	key := smCacheKey(ws.ID)
	if res := db.Redis.Do(ctx, "SET", key, payload, "EX", "86400"); res.Err() != nil {
		return
	}
	db.Redis.Do(ctx, "SADD", smDirtyKey(), ws.ID)
}

func smFlushOnce(ctx context.Context) int {
	if db.Redis == nil || db.GlobalDBManager == nil {
		return 0
	}
	handled := 0
	for i := 0; i < 20; i++ {
		raw, ok := smClaimDirty(ctx, time.Now())
		if !ok {
			break
		}
		ws, found, err := smCacheGetChecked(ctx, raw)
		if err != nil {
			slog.Warn("sessionmap flush: cache read failed, will retry", "workspace", raw, "error", err)
			smReleaseClaim(ctx, raw, true)
			continue
		}
		if !found {
			smReleaseClaim(ctx, raw, false)
			continue
		}
		if err := smPersist(ctx, ws); err != nil {
			slog.Warn("sessionmap flush failed, will retry", "workspace", raw, "error", err)
			smReleaseClaim(ctx, raw, true)
			continue
		}
		smReleaseClaim(ctx, raw, false)
		handled++
	}
	return handled
}

func FlushSessionMap(ctx context.Context) int {
	total := 0
	const maxPerShutdown = 200
	for total < maxPerShutdown {
		select {
		case <-ctx.Done():
			slog.Warn("sessionmap final flush incomplete", "workspaces", total)
			return total
		default:
		}
		n := smFlushOnce(ctx)
		if n == 0 {
			break
		}
		total += n
	}
	if total > 0 {
		slog.Info("sessionmap final flush complete", "workspaces", total)
	}
	return total
}

func StartSessionMapFlusher(ctx context.Context) {
	if db.Redis == nil {
		slog.Info("sessionmap flusher disabled: redis unavailable (writes go straight to PG)")
		return
	}
	go func() {
		ticker := time.NewTicker(smFlushPeriod)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				runBackgroundCycle("sessionmap-flush-final", func() {
					if n := smFlushOnce(context.WithoutCancel(ctx)); n > 0 {
						slog.Info("sessionmap flusher final pass", "workspaces", n)
					}
				})
				return
			case <-ticker.C:
				runBackgroundCycle("sessionmap-flush", func() { smFlushOnce(ctx) })
			}
		}
	}()
	slog.Info("sessionmap flusher started", "period", smFlushPeriod)
}

const sessionMapReconcilePeriod = 10 * time.Minute

func StartSessionMapReconciler(ctx context.Context) {
	if db.Redis == nil || db.GlobalDBManager == nil {
		slog.Info("sessionmap reconciler disabled: redis or db unavailable")
		return
	}
	go func() {
		ticker := time.NewTicker(sessionMapReconcilePeriod)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				runBackgroundCycle("sessionmap-reconcile", func() { smReconcileOnce(ctx) })
			}
		}
	}()
	slog.Info("sessionmap reconciler started", "period", sessionMapReconcilePeriod)
}

func smReconcileOnce(ctx context.Context) {
	tag, err := db.GlobalDBManager.Exec(ctx,
		`DELETE FROM session_map_nodes n
		  WHERE n.session_id IS NOT NULL AND n.session_id <> ''
		    AND NOT EXISTS (SELECT 1 FROM sessions s WHERE s.id = n.session_id)`)
	if err != nil {
		slog.Warn("sessionmap reconcile: prune failed", "error", err)
		return
	}
	removed := int(tag.RowsAffected())
	if removed == 0 {
		return
	}
	slog.Info("sessionmap reconcile: removed stale nodes", "count", removed)
	smInvalidateAllWorkspaceCaches(ctx)
}

func smInvalidateAllWorkspaceCaches(ctx context.Context) {
	if db.Redis == nil {
		return
	}
	rows, err := db.GlobalDBManager.FetchAll(ctx, `SELECT id FROM session_map_workspaces`)
	if err != nil {
		slog.Warn("sessionmap reconcile: list workspaces failed", "error", err)
		return
	}
	ids := make([]string, 0, len(rows))
	for _, r := range rows {
		if id := stringOf(r["id"]); id != "" {
			ids = append(ids, id)
		}
	}
	invalidateSessionMapWorkspaces(ctx, ids)
}

func smPersist(ctx context.Context, ws *SessionMapWorkspace) error {
	if db.GlobalDBManager == nil {
		ws = smPruneMissingSessions(ctx, ws)
		return nil
	}
	if ws.TenantID == "" || ws.UserID == "" {
		return fmt.Errorf("sessionmap: refuse to persist workspace %q without owner", ws.ID)
	}
	tenantID, err := strconv.ParseInt(ws.TenantID, 10, 16)
	if err != nil {
		return fmt.Errorf("sessionmap: invalid tenant %q: %w", ws.TenantID, err)
	}
	viewport, _ := json.Marshal(ws.Viewport)
	return db.GlobalDBManager.WithTransaction(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx,
			`UPDATE session_map_workspaces
			    SET name = $2, viewport = $3::jsonb, root_path = $4, sort_index = $5, updated_at = NOW()
			  WHERE id = $1 AND tenant_id = $6 AND user_id = $7`,
			ws.ID, ws.Name, string(viewport), ws.RootPath, ws.SortIndex, tenantID, ws.UserID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return fmt.Errorf("sessionmap: workspace %q is not owned by caller (tenant=%s user=%s)",
				ws.ID, ws.TenantID, ws.UserID)
		}
		if _, err := tx.Exec(ctx,
			`DELETE FROM session_map_nodes n
			  USING session_map_workspaces w
			  WHERE n.workspace_id = $1 AND n.edge_kind <> 'project'
			    AND w.id = n.workspace_id AND w.tenant_id = $2 AND w.user_id = $3`,
			ws.ID, tenantID, ws.UserID); err != nil {
			return err
		}
		for _, n := range ws.Nodes {
			if _, err := tx.Exec(ctx,
				`INSERT INTO session_map_nodes
				   (id, workspace_id, session_id, parent_node_id, edge_kind, x, y, title, color,
				    collapsed, hidden, pinned, branch_from_seq, created_at, updated_at)
				 VALUES ($1,$2,NULLIF($3,''),NULLIF($4,''),COALESCE(NULLIF($5,''),'manual'),$6,$7,
				         NULLIF($8,''),NULLIF($9,''),$10,$11,$12,NULLIF($13,0),NOW(),NOW())
				 ON CONFLICT (id) DO UPDATE SET
				   parent_node_id = EXCLUDED.parent_node_id, edge_kind = EXCLUDED.edge_kind,
				   x = EXCLUDED.x, y = EXCLUDED.y, title = EXCLUDED.title, color = EXCLUDED.color,
				   collapsed = EXCLUDED.collapsed, hidden = EXCLUDED.hidden, pinned = EXCLUDED.pinned,
				   branch_from_seq = EXCLUDED.branch_from_seq, updated_at = NOW()`,
				n.ID, ws.ID, n.SessionID, n.ParentNodeID, n.EdgeKind, n.X, n.Y, n.Title, n.Color,
				n.Collapsed, n.Hidden, n.Pinned, n.BranchFromSeq); err != nil {
				return err
			}
		}
		return nil
	})
}

type smWorkspaceOwner struct {
	Tenant string
	User   string
}

func smLoadWorkspaceOwner(ctx context.Context, workspaceID string) (smWorkspaceOwner, bool, error) {
	if db.GlobalDBManager == nil {
		return smWorkspaceOwner{}, false, fmt.Errorf("sessionmap: database unavailable")
	}
	row, err := db.GlobalDBManager.FetchOne(ctx,
		`SELECT tenant_id::text AS tenant_id, COALESCE(user_id,'') AS user_id
		   FROM session_map_workspaces WHERE id = $1`, workspaceID)
	if err != nil {
		return smWorkspaceOwner{}, false, err
	}
	if row == nil {
		return smWorkspaceOwner{}, false, nil
	}
	return smWorkspaceOwner{Tenant: stringOf(row["tenant_id"]), User: stringOf(row["user_id"])}, true, nil
}

func smLoadFromPG(ctx context.Context, workspaceID string, tenant int16, userID string) (*SessionMapWorkspace, error) {
	if db.GlobalDBManager == nil {
		return nil, nil
	}
	row, err := db.GlobalDBManager.FetchOne(ctx,
		`SELECT id, COALESCE(name,'') AS name, COALESCE(viewport, '{}'::jsonb)::text AS viewport,
		        COALESCE(root_path,'') AS root_path, COALESCE(sort_index,0) AS sort_index
		   FROM session_map_workspaces
		  WHERE id = $1 AND tenant_id = $2 AND user_id = $3`, workspaceID, tenant, userID)
	if err != nil || row == nil {
		return nil, err
	}
	ws := &SessionMapWorkspace{
		ID: stringOf(row["id"]), Name: stringOf(row["name"]), Nodes: []SessionMapNode{},
		RootPath: stringOf(row["root_path"]), SortIndex: intOf(row["sort_index"]),
		TenantID: tenantStr(tenant), UserID: userID,
	}
	_ = json.Unmarshal([]byte(stringOf(row["viewport"])), &ws.Viewport)
	if ws.Viewport == nil {
		ws.Viewport = map[string]interface{}{}
	}
	rows, err := db.GlobalDBManager.FetchAll(ctx,
		`SELECT n.id, COALESCE(n.session_id,'') AS session_id,
		        COALESCE(n.parent_node_id,'') AS parent_node_id,
		        COALESCE(n.edge_kind,'manual') AS edge_kind,
		        n.x, n.y, COALESCE(NULLIF(n.title, ''), s.title, '') AS title,
		        COALESCE(n.color, '') AS color, n.collapsed, n.hidden, n.pinned,
		        COALESCE(n.branch_from_seq, 0) AS branch_from_seq, n.created_at, n.updated_at
		   FROM session_map_nodes n LEFT JOIN sessions s ON s.id = n.session_id
		  WHERE n.workspace_id = $1 AND n.edge_kind <> 'project'
		  ORDER BY n.created_at`, workspaceID)
	if err != nil {
		return ws, nil
	}
	for _, r := range rows {
		ws.Nodes = append(ws.Nodes, SessionMapNode{
			ID: stringOf(r["id"]), SessionID: stringOf(r["session_id"]),
			ParentNodeID: stringOf(r["parent_node_id"]), EdgeKind: stringOf(r["edge_kind"]),
			X: intOf(r["x"]), Y: intOf(r["y"]), Title: stringOf(r["title"]), Color: stringOf(r["color"]),
			Collapsed: boolOf(r["collapsed"]), Hidden: boolOf(r["hidden"]), Pinned: boolOf(r["pinned"]),
			BranchFromSeq: intOf(r["branch_from_seq"]),
		})
	}
	return ws, nil
}

func sessionMapWorkspaceIDsForSession(ctx context.Context, sessionID string) []string {
	if db.GlobalDBManager == nil || sessionID == "" {
		return nil
	}
	rows, err := db.GlobalDBManager.FetchAll(ctx,
		`SELECT DISTINCT workspace_id FROM session_map_nodes WHERE session_id = $1`, sessionID)
	if err != nil {
		slog.Warn("sessionmap: lookup workspaces for session failed", "session", sessionID, "error", err)
		return nil
	}
	ids := make([]string, 0, len(rows))
	for _, r := range rows {
		if id := stringOf(r["workspace_id"]); id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

func invalidateSessionMapWorkspaces(ctx context.Context, workspaceIDs []string) {
	if db.Redis == nil {
		return
	}
	for _, id := range workspaceIDs {
		db.Redis.Do(ctx, "DEL", smCacheKey(id))
		db.Redis.Do(ctx, "SREM", smDirtyKey(), id)
		db.Redis.Do(ctx, "ZREM", smInflightKey(), id)
	}
	if len(workspaceIDs) > 0 {
		slog.Info("sessionmap: invalidated workspaces after session delete", "count", len(workspaceIDs))
	}
}

func smPruneMissingSessions(ctx context.Context, ws *SessionMapWorkspace) *SessionMapWorkspace {
	if ws == nil || len(ws.Nodes) == 0 || db.GlobalDBManager == nil {
		return ws
	}
	ids := make([]string, 0, len(ws.Nodes))
	for _, n := range ws.Nodes {
		if n.SessionID != "" {
			ids = append(ids, n.SessionID)
		}
	}
	if len(ids) == 0 {
		return ws
	}
	placeholders := make([]string, len(ids))
	args := make([]interface{}, len(ids))
	for i, id := range ids {
		placeholders[i] = fmt.Sprintf("$%d", i+1)
		args[i] = id
	}
	rows, err := db.GlobalDBManager.FetchAll(ctx,
		"SELECT id FROM sessions WHERE id IN ("+strings.Join(placeholders, ",")+")", args...)
	if err != nil {
		slog.Warn("sessionmap prune: session lookup failed, keeping nodes as-is", "error", err)
		return ws
	}
	alive := make(map[string]bool, len(rows))
	for _, r := range rows {
		alive[stringOf(r["id"])] = true
	}
	kept := make([]SessionMapNode, 0, len(ws.Nodes))
	removed := 0
	for _, n := range ws.Nodes {
		if n.SessionID != "" && !alive[n.SessionID] {
			removed++
			continue
		}
		kept = append(kept, n)
	}
	if removed > 0 {
		slog.Info("sessionmap prune: dropped nodes whose session is gone", "workspace", ws.ID, "removed", removed)
		ws.Nodes = kept
		smCachePut(ctx, ws)
	}
	return ws
}

func (h *SessionMapHandler) ListWorkspaces(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	out := []map[string]interface{}{}
	if db.GlobalDBManager != nil {
		rows, err := db.GlobalDBManager.FetchAll(r.Context(),
			`SELECT id, COALESCE(name,'') AS name, updated_at FROM session_map_workspaces
			  WHERE tenant_id = $1 AND user_id = $2 AND COALESCE(root_path,'') = ''
			  ORDER BY updated_at DESC LIMIT 50`,
			smTenantID(claims), claims.UserID)
		if err == nil {
			for _, row := range rows {
				out = append(out, map[string]interface{}{
					"id": stringOf(row["id"]), "name": stringOf(row["name"]),
				})
			}
		}
	}
	OK(w, map[string]interface{}{"workspaces": out})
}

func (h *SessionMapHandler) CreateWorkspace(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	if db.GlobalDBManager == nil {
		JSON(w, http.StatusServiceUnavailable, APIResponse{Success: false, Error: "database unavailable"})
		return
	}
	var body struct {
		Name string `json:"name"`
	}
	_ = DecodeJSON(w, r, &body)
	wsID, err := id.UUID()
	if err != nil {
		JSON(w, http.StatusInternalServerError, APIResponse{Success: false, Error: "cannot allocate id"})
		return
	}
	if _, err := db.GlobalDBManager.Exec(r.Context(),
		`INSERT INTO session_map_workspaces (id, tenant_id, user_id, name, viewport, created_at, updated_at)
		 VALUES ($1, $2, $3, $4, '{}'::jsonb, NOW(), NOW())`,
		wsID, smTenantID(claims), claims.UserID, strings.TrimSpace(body.Name)); err != nil {
		slog.Error("create sessionmap workspace failed", "error", err)
		JSON(w, http.StatusInternalServerError, APIResponse{Success: false, Error: "create failed"})
		return
	}
	ws := &SessionMapWorkspace{ID: wsID, Name: body.Name, Viewport: map[string]interface{}{}, Nodes: []SessionMapNode{},
		TenantID: tenantStr(smTenantID(claims)), UserID: claims.UserID}
	smCachePut(r.Context(), ws)
	JSON(w, http.StatusCreated, APIResponse{Success: true, Data: ws})
}

func (h *SessionMapHandler) GetWorkspace(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	wsID := strings.TrimSpace(r.PathValue("id"))
	if wsID == "" {
		BadRequest(w, "workspace id is required")
		return
	}
	if ws, ok := smCacheGet(r.Context(), wsID); ok {
		if ws.TenantID == tenantStr(smTenantID(claims)) && ws.UserID == claims.UserID {
			OK(w, smPruneMissingSessions(r.Context(), ws))
			return
		}
		JSON(w, http.StatusNotFound, APIResponse{Success: false, Error: "workspace not found"})
		return
	}
	ws, err := smLoadFromPG(r.Context(), wsID, smTenantID(claims), claims.UserID)
	if err != nil {
		JSON(w, http.StatusInternalServerError, APIResponse{Success: false, Error: "load failed"})
		return
	}
	if ws == nil {
		JSON(w, http.StatusNotFound, APIResponse{Success: false, Error: "workspace not found"})
		return
	}
	smCachePut(r.Context(), ws)
	OK(w, smPruneMissingSessions(r.Context(), ws))
}

func (h *SessionMapHandler) SaveWorkspace(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	wsID := strings.TrimSpace(r.PathValue("id"))
	if wsID == "" {
		BadRequest(w, "workspace id is required")
		return
	}
	var body SessionMapWorkspace
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, "invalid request")
		return
	}
	canvasNodes := 0
	for _, n := range body.Nodes {
		if n.EdgeKind != smEdgeKindProject {
			canvasNodes++
		}
	}
	if canvasNodes > smMaxNodes {
		BadRequest(w, "too many nodes")
		return
	}
	body.ID = wsID
	if body.Viewport == nil {
		body.Viewport = map[string]interface{}{}
	}
	owner, found, err := smLoadWorkspaceOwner(r.Context(), wsID)
	if err != nil {
		JSON(w, http.StatusInternalServerError, APIResponse{Success: false, Error: "save failed"})
		return
	}
	if !found || owner.Tenant != tenantStr(smTenantID(claims)) || owner.User != claims.UserID {
		JSON(w, http.StatusNotFound, APIResponse{Success: false, Error: "workspace not found"})
		return
	}
	body.TenantID = tenantStr(smTenantID(claims))
	body.UserID = claims.UserID
	if row, err := db.GlobalDBManager.FetchOne(r.Context(),
		`SELECT COALESCE(root_path,'') AS root_path, COALESCE(sort_index,0) AS sort_index
		   FROM session_map_workspaces
		  WHERE id = $1 AND tenant_id = $2 AND user_id = $3`,
		wsID, smTenantID(claims), claims.UserID); err == nil && row != nil {
		body.RootPath = stringOf(row["root_path"])
		body.SortIndex = intOf(row["sort_index"])
	}
	if db.Redis == nil {
		if err := smPersist(r.Context(), &body); err != nil {
			JSON(w, http.StatusInternalServerError, APIResponse{Success: false, Error: "save failed"})
			return
		}
		OK(w, map[string]interface{}{"saved": true, "degraded": true})
		return
	}
	smCachePut(r.Context(), &body)
	OK(w, map[string]interface{}{"saved": true, "nodes": len(body.Nodes)})
}

func (h *SessionMapHandler) DeleteWorkspace(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	wsID := strings.TrimSpace(r.PathValue("id"))
	if wsID == "" || db.GlobalDBManager == nil {
		BadRequest(w, "workspace id is required")
		return
	}
	if _, err := db.GlobalDBManager.Exec(r.Context(),
		`DELETE FROM session_map_workspaces WHERE id = $1 AND tenant_id = $2 AND user_id = $3`,
		wsID, smTenantID(claims), claims.UserID); err != nil {
		JSON(w, http.StatusInternalServerError, APIResponse{Success: false, Error: "delete failed"})
		return
	}
	if db.Redis != nil {
		db.Redis.Do(r.Context(), "DEL", smCacheKey(wsID))
		db.Redis.Do(r.Context(), "SREM", smDirtyKey(), wsID)
		db.Redis.Do(r.Context(), "ZREM", smInflightKey(), wsID)
	}
	OK(w, map[string]string{"status": "deleted", "id": wsID})
}

func (h *SessionMapHandler) ForkNode(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	wsID := strings.TrimSpace(r.PathValue("id"))
	if wsID == "" || db.GlobalDBManager == nil {
		BadRequest(w, "workspace id is required")
		return
	}
	var body struct {
		NodeID    string `json:"node_id"`
		FromIndex int    `json:"from_index"`
		Title     string `json:"title"`
	}
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, "invalid request")
		return
	}
	row, err := db.GlobalDBManager.FetchOne(r.Context(),
		`SELECT COALESCE(session_id,'') AS session_id, x, y FROM session_map_nodes
		  WHERE id = $1 AND workspace_id = $2`, strings.TrimSpace(body.NodeID), wsID)
	if err != nil || row == nil {
		JSON(w, http.StatusNotFound, APIResponse{Success: false, Error: "node not found"})
		return
	}
	srcSession := stringOf(row["session_id"])
	if srcSession == "" {
		BadRequest(w, "node has no session to fork")
		return
	}
	fromIndex := body.FromIndex
	var total int
	if err := db.GlobalDBManager.QueryRow(r.Context(),
		`SELECT count(*) FROM messages WHERE session_id = $1`, srcSession).Scan(&total); err == nil && total > 0 {
		fromIndex = total
	}
	if fromIndex <= 0 {
		fromIndex = 1
	}
	OK(w, map[string]interface{}{
		"fork_endpoint":  "/v1/conversations/" + srcSession + "/fork",
		"from_index":     fromIndex,
		"parent_node_id": body.NodeID,
		"hint":           "调用 fork 端点后，用 PUT 工作区把新节点接到 parent_node_id 上",
	})
}
