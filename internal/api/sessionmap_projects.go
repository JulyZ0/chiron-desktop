package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/id"
	"github.com/JulyZ0/chiron-desktop/internal/textlimit"
	"github.com/jackc/pgx/v5"
)

const (
	smProjectEdgeKind = "project"
	smMaxRootPathLen  = 1024
	smMaxRootKeyLen   = 2048
	smProviderServer  = "server"
	smProviderClient  = "client"
)

var smForbiddenRoots = []string{
	`c:/windows`,
	`c:/program files`,
	`c:/program files (x86)`,
	`c:/programdata/microsoft`,
}

var projectIsolationRoot string

func SetProjectIsolationRoot(root string) {
	projectIsolationRoot = strings.TrimSpace(root)
}

func projectPathSegment(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return "default"
	}
	var b strings.Builder
	for _, r := range v {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '_', r == '-':
			b.WriteRune(r)
		default:
			b.WriteRune('_')
		}
	}
	return b.String()
}

func userProjectBase(tenant, userID string) string {
	if projectIsolationRoot == "" || userID == "" {
		return ""
	}
	return filepath.Join(projectIsolationRoot, projectPathSegment(tenant), projectPathSegment(userID))
}

func projectDirSlug(name string) string {
	var b strings.Builder
	lastDash := false
	for _, r := range strings.TrimSpace(name) {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(r)
			lastDash = false
		default:
			if !lastDash && b.Len() > 0 {
				b.WriteByte('-')
				lastDash = true
			}
		}
		if b.Len() >= 40 {
			break
		}
	}
	slug := strings.Trim(b.String(), "-.")
	if slug == "" {
		slug = "project"
	}
	return slug
}

func createManagedProjectDir(claims *auth.Claims, name string) (string, error) {
	base := userProjectBase(smTenant(claims), claims.UserID)
	if base == "" {
		return "", errors.New("project workspace is unavailable")
	}
	slug := projectDirSlug(name)
	for i := 1; i <= 50; i++ {
		dirName := slug
		if i > 1 {
			dirName = fmt.Sprintf("%s-%d", slug, i)
		}
		candidate := filepath.Join(base, dirName)
		if _, err := os.Stat(candidate); err == nil {
			continue
		} else if !os.IsNotExist(err) {
			return "", err
		}
		if err := os.MkdirAll(candidate, 0o700); err != nil {
			return "", err
		}
		return candidate, nil
	}
	return "", errors.New("cannot allocate project directory")
}

func pathWithin(base, target string) bool {
	b, err := filepath.Abs(base)
	if err != nil {
		return false
	}
	t, err := filepath.Abs(target)
	if err != nil {
		return false
	}
	if rb, err := filepath.EvalSymlinks(b); err == nil {
		b = rb
	}
	if rt, err := filepath.EvalSymlinks(t); err == nil {
		t = rt
	}
	if runtime.GOOS == "windows" {
		b = strings.ToLower(b)
		t = strings.ToLower(t)
	}
	rel, err := filepath.Rel(b, t)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func projectRootAllowed(tenant, userID, role, root string) bool {
	if role == "owner" {
		return true
	}
	base := userProjectBase(tenant, userID)
	if base == "" {
		return true
	}
	return pathWithin(base, root)
}

type projectRootNotAllowedError struct {
	Base string
}

func (e *projectRootNotAllowedError) Error() string {
	return "root_path must be inside your own project directory: " + e.Base
}

func ensureUserProjectDir(claims *auth.Claims, raw string) error {
	if projectIsolationRoot == "" {
		return nil
	}
	if claims == nil {
		return fmt.Errorf("not authenticated")
	}
	if claims.Role == "owner" {
		return nil
	}
	base := userProjectBase(smTenant(claims), claims.UserID)
	if base == "" {
		return nil
	}
	p := filepath.Clean(strings.TrimSpace(raw))
	if p == "" || !filepath.IsAbs(p) {
		return fmt.Errorf("root_path must be an absolute path")
	}
	if !pathWithin(base, p) {
		return &projectRootNotAllowedError{Base: base}
	}
	if err := os.MkdirAll(base, 0o700); err != nil {
		return fmt.Errorf("cannot create project directory: %w", err)
	}
	if _, err := os.Stat(p); os.IsNotExist(err) {
		if err := os.MkdirAll(p, 0o700); err != nil {
			return fmt.Errorf("cannot create project directory: %w", err)
		}
	}
	return nil
}

func isWindowsAbsPath(p string) bool {
	if len(p) < 3 || p[1] != ':' {
		return false
	}
	c := p[0]
	if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z') {
		return false
	}
	return p[2] == '\\' || p[2] == '/'
}

func normalizePathSeparators(p string) string {
	return strings.ReplaceAll(p, `\`, "/")
}

func validateRootPath(raw string) (string, string) {
	p := strings.TrimSpace(raw)
	if p == "" {
		return "", "root_path is required"
	}
	if len(p) > smMaxRootPathLen {
		return "", "root_path is too long"
	}
	if !filepath.IsAbs(p) && !isWindowsAbsPath(p) {
		return "", "root_path must be an absolute path"
	}
	cleaned := filepath.Clean(p)
	policy := strings.ToLower(normalizePathSeparators(cleaned))
	if len(policy) == 3 && policy[1] == ':' && policy[2] == '/' {
		return "", "root_path cannot be a drive root"
	}
	for _, bad := range smForbiddenRoots {
		if policy == bad || strings.HasPrefix(policy, bad+"/") {
			return "", "root_path points to a protected system directory"
		}
	}
	info, err := os.Stat(cleaned)
	if err != nil {
		return "", "root_path does not exist or is not accessible"
	}
	if !info.IsDir() {
		return "", "root_path is not a directory"
	}
	return cleaned, ""
}

func lexicalRootKey(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	win := isWindowsAbsPath(p) || strings.HasPrefix(p, `\\`) || strings.HasPrefix(p, "//")
	if win {
		q := path.Clean(strings.ReplaceAll(p, `\`, "/"))
		if !strings.HasPrefix(q, "//") && (strings.HasPrefix(p, `\\`) || strings.HasPrefix(p, "//")) {
			q = "/" + q
		}
		return strings.ToLower(q)
	}
	q := filepath.ToSlash(filepath.Clean(p))
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		q = strings.ToLower(q)
	}
	return q
}

func stripWindowsVerbatim(p string) string {
	switch {
	case strings.HasPrefix(p, `\\?\UNC\`):
		return `\\` + p[len(`\\?\UNC\`):]
	case strings.HasPrefix(p, `\\?\`), strings.HasPrefix(p, `\\.\`):
		return p[4:]
	default:
		return p
	}
}

func serverRootKey(p string) string {
	raw := strings.TrimSpace(p)
	if raw == "" {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(raw); err == nil && resolved != "" {
		return lexicalRootKey(stripWindowsVerbatim(resolved))
	}
	return lexicalRootKey(raw)
}

func projectRootKeyOf(provider, deviceID, rootKey, rootPath string) string {
	if rootKey != "" {
		return rootKey
	}
	if strings.TrimSpace(rootPath) == "" {
		return ""
	}
	if strings.TrimSpace(provider) == "" {
		provider = smProviderServer
	}
	if provider != smProviderServer {
		return ""
	}
	return serverRootKey(rootPath)
}

func truncateRootKey(key string) string {
	if len(key) <= smMaxRootKeyLen {
		return key
	}
	return textlimit.Bytes(key, smMaxRootKeyLen)
}

func rootKeyHash(key string) string {
	if key == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

func projectLocatorTaken(ctx context.Context, tenant int16, userID, provider, deviceID, rootKey, excludeID string) (bool, error) {
	if db.GlobalDBManager == nil || rootKey == "" {
		return false, nil
	}
	if provider == "" {
		provider = smProviderServer
	}
	targetHash := rootKeyHash(rootKey)
	rows, err := db.GlobalDBManager.FetchAll(ctx,
		`SELECT id, COALESCE(provider,'server') AS provider,
		        COALESCE(device_id,'') AS device_id,
		        COALESCE(root_key,'') AS root_key,
		        COALESCE(root_key_hash,'') AS root_key_hash,
		        COALESCE(root_path,'') AS root_path
		   FROM session_map_workspaces
		  WHERE tenant_id = $1 AND user_id = $2 AND COALESCE(root_path,'') <> ''`,
		tenant, userID)
	if err != nil {
		return false, err
	}
	for _, row := range rows {
		id := stringOf(row["id"])
		rowProvider := stringOf(row["provider"])
		if rowProvider == "" {
			rowProvider = smProviderServer
		}
		rowKey := projectRootKeyOf(rowProvider, stringOf(row["device_id"]), stringOf(row["root_key"]), stringOf(row["root_path"]))
		rowHash := stringOf(row["root_key_hash"])
		if rowKey != "" && (rowHash == "" || stringOf(row["root_key"]) == "") {
			rowKey = truncateRootKey(rowKey)
			rowHash = rootKeyHash(rowKey)
			if _, err := db.GlobalDBManager.Exec(ctx,
				`UPDATE session_map_workspaces SET root_key = $1, root_key_hash = $2 WHERE id = $3`,
				rowKey, rowHash, id); err != nil {
				slog.Warn("backfill project root_key failed", "workspace_id", id, "error", err)
			}
		}
		if id == excludeID {
			continue
		}
		if rowProvider == provider && stringOf(row["device_id"]) == deviceID && rowHash != "" && rowHash == targetHash {
			return true, nil
		}
	}
	return false, nil
}

func sameRootPath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if ai, err := os.Stat(strings.TrimSpace(a)); err == nil {
		if bi, err := os.Stat(strings.TrimSpace(b)); err == nil && os.SameFile(ai, bi) {
			return true
		}
	}
	norm := func(p string) string {
		return filepath.Clean(normalizePathSeparators(strings.TrimSpace(p)))
	}
	return strings.EqualFold(norm(a), norm(b))
}

func smTimeOf(v interface{}) string {
	switch t := v.(type) {
	case nil:
		return ""
	case time.Time:
		return t.UTC().Format(time.RFC3339)
	case string:
		return t
	default:
		return fmt.Sprint(t)
	}
}

func (h *SessionMapHandler) ListProjects(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	out := []map[string]interface{}{}
	if db.GlobalDBManager != nil {
		rows, err := db.GlobalDBManager.FetchAll(r.Context(),
			`SELECT w.id, COALESCE(w.name,'') AS name, COALESCE(w.root_path,'') AS root_path,
			        COALESCE(w.provider,'server') AS provider, COALESCE(w.device_id,'') AS device_id,
			        COALESCE(w.sort_index,0) AS sort_index, w.updated_at,
			        (SELECT COUNT(DISTINCT n.session_id) FROM session_map_nodes n
			          WHERE n.workspace_id = w.id AND n.edge_kind = 'project'
			            AND n.session_id IS NOT NULL) AS session_count,
			        (SELECT MAX(s.updated_at) FROM session_map_nodes n
			           JOIN sessions s ON s.id = n.session_id
			          WHERE n.workspace_id = w.id AND n.edge_kind = 'project') AS last_active_at
			   FROM session_map_workspaces w
			  WHERE w.tenant_id = $1 AND w.user_id = $2 AND COALESCE(w.root_path,'') <> ''
			  ORDER BY COALESCE(w.sort_index,0), COALESCE(w.name,''), w.id`,
			smTenantID(claims), claims.UserID)
		if err != nil {
			slog.Error("list projects failed", "error", err)
		} else {
			for _, row := range rows {
				id := stringOf(row["id"])
				provider := stringOf(row["provider"])
				if provider == "" {
					provider = smProviderServer
				}
				allowed := false
				if provider == smProviderClient {
					allowed = deviceWriteAllowed(r.Context(), id)
				}
				out = append(out, map[string]interface{}{
					"id":             id,
					"name":           stringOf(row["name"]),
					"root_path":      stringOf(row["root_path"]),
					"provider":       provider,
					"device_id":      stringOf(row["device_id"]),
					"write_allowed":  allowed,
					"sort_index":     intOf(row["sort_index"]),
					"session_count":  intOf(row["session_count"]),
					"last_active_at": smTimeOf(row["last_active_at"]),
					"updated_at":     smTimeOf(row["updated_at"]),
				})
			}
		}
	}
	OK(w, map[string]interface{}{"projects": out})
}

func (h *SessionMapHandler) CreateProject(w http.ResponseWriter, r *http.Request) {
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
		Name     string `json:"name"`
		RootPath string `json:"root_path"`
		Provider string `json:"provider"`
		DeviceID string `json:"device_id"`
	}
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, "invalid request")
		return
	}
	provider := strings.TrimSpace(strings.ToLower(body.Provider))
	if provider == "" {
		provider = smProviderServer
	}
	deviceID := strings.TrimSpace(body.DeviceID)
	if provider != smProviderServer && provider != smProviderClient {
		BadRequest(w, "unsupported project provider")
		return
	}
	if provider == smProviderServer && strings.TrimSpace(body.RootPath) == "" {
		if projectIsolationRoot == "" {
			BadRequest(w, "root_path is required")
			return
		}
		managed, err := createManagedProjectDir(claims, body.Name)
		if err != nil {
			logAndRespond(w, err, http.StatusInternalServerError, "cannot create project directory")
			return
		}
		body.RootPath = managed
	}
	var rootPath, rootKey string
	if provider == smProviderClient {
		if deviceID == "" {
			BadRequest(w, "device_id is required for client projects")
			return
		}
		resp, err := deviceHubSingleton.Call(r.Context(), smTenant(claims), claims.UserID, deviceID, deviceOpRequest{
			Op:   "canonicalize",
			Path: strings.TrimSpace(body.RootPath),
		})
		if err != nil {
			if errors.Is(err, errDeviceOffline) {
				JSONWithCode(w, http.StatusConflict, "device_offline", nil,
					"the device running Chiron is offline; open the app on that computer and retry")
				return
			}
			JSON(w, http.StatusBadRequest, APIResponse{Success: false, Error: err.Error()})
			return
		}
		if !resp.Exists || !resp.IsDir {
			JSON(w, http.StatusBadRequest, APIResponse{Success: false, Error: "root_path does not exist or is not a directory on the device"})
			return
		}
		if resp.RootKey == "" {
			JSON(w, http.StatusBadRequest, APIResponse{Success: false, Error: "device did not return a project root key"})
			return
		}
		rootPath = strings.TrimSpace(resp.CleanPath)
		if rootPath == "" {
			rootPath = strings.TrimSpace(body.RootPath)
		}
		rootKey = truncateRootKey(resp.RootKey)
	} else {
		if err := ensureUserProjectDir(claims, body.RootPath); err != nil {
			var denied *projectRootNotAllowedError
			if errors.As(err, &denied) {
				JSONWithCode(w, http.StatusForbidden, "project_root_forbidden",
					map[string]interface{}{"base": denied.Base},
					"root_path must be inside your own project directory")
				return
			}
			Forbidden(w, err.Error())
			return
		}
		var why string
		rootPath, why = validateRootPath(body.RootPath)
		if why != "" {
			JSON(w, http.StatusBadRequest, APIResponse{Success: false, Error: why})
			return
		}
		rootKey = truncateRootKey(serverRootKey(rootPath))
	}
	taken, err := projectLocatorTaken(r.Context(), smTenantID(claims), claims.UserID, provider, deviceID, rootKey, "")
	if err != nil {
		slog.Error("check duplicate project root failed", "error", err)
		JSON(w, http.StatusInternalServerError, APIResponse{Success: false, Error: "create failed"})
		return
	}
	if taken {
		JSON(w, http.StatusConflict, APIResponse{
			Success: false, Error: "a project already uses this folder",
		})
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" {
		name = path.Base(strings.ReplaceAll(rootPath, `\`, "/"))
	}
	wsID, err := id.UUID()
	if err != nil {
		JSON(w, http.StatusInternalServerError, APIResponse{Success: false, Error: "cannot allocate id"})
		return
	}
	if _, err := db.GlobalDBManager.Exec(r.Context(),
		`INSERT INTO session_map_workspaces
		   (id, tenant_id, user_id, name, root_path, provider, device_id, root_key, root_key_hash, sort_index, viewport, created_at, updated_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, 0, '{}'::jsonb, NOW(), NOW())`,
		wsID, smTenantID(claims), claims.UserID, name, rootPath, provider, deviceID, rootKey, rootKeyHash(rootKey)); err != nil {
		if isUniqueViolation(err) {
			JSON(w, http.StatusConflict, APIResponse{
				Success: false, Error: "a project already uses this folder",
			})
			return
		}
		slog.Error("create project failed", "error", err)
		JSON(w, http.StatusInternalServerError, APIResponse{Success: false, Error: "create failed"})
		return
	}
	smCachePut(r.Context(), &SessionMapWorkspace{
		ID: wsID, Name: name, RootPath: rootPath, Viewport: map[string]interface{}{},
		Nodes: []SessionMapNode{}, TenantID: tenantStr(smTenantID(claims)), UserID: claims.UserID,
	})
	JSON(w, http.StatusCreated, APIResponse{Success: true, Data: map[string]interface{}{
		"id": wsID, "name": name, "root_path": rootPath, "sort_index": 0,
		"provider": provider, "device_id": deviceID,
	}})
}

func (h *SessionMapHandler) PatchProject(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	wsID := strings.TrimSpace(r.PathValue("id"))
	if wsID == "" {
		BadRequest(w, "project id is required")
		return
	}
	if db.GlobalDBManager == nil {
		JSON(w, http.StatusServiceUnavailable, APIResponse{Success: false, Error: "database unavailable"})
		return
	}
	var body struct {
		Name      *string `json:"name"`
		RootPath  *string `json:"root_path"`
		SortIndex *int    `json:"sort_index"`
	}
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, "invalid request")
		return
	}
	sets := []string{"updated_at = NOW()"}
	args := []interface{}{wsID, smTenantID(claims), claims.UserID}
	arg := func(v interface{}) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}
	if body.Name != nil {
		n := strings.TrimSpace(*body.Name)
		if n == "" {
			BadRequest(w, "name cannot be empty")
			return
		}
		sets = append(sets, "name = "+arg(n))
	}
	if body.RootPath != nil {
		var provider, deviceID string
		row, rowErr := db.GlobalDBManager.FetchOne(r.Context(),
			`SELECT COALESCE(provider,'server') AS provider, COALESCE(device_id,'') AS device_id
			   FROM session_map_workspaces
			  WHERE id = $1 AND tenant_id = $2 AND user_id = $3`,
			wsID, smTenantID(claims), claims.UserID)
		if rowErr != nil || row == nil {
			JSON(w, http.StatusNotFound, APIResponse{Success: false, Error: "project not found"})
			return
		}
		provider = stringOf(row["provider"])
		if provider == "" {
			provider = smProviderServer
		}
		deviceID = stringOf(row["device_id"])

		var rp, rootKey string
		if provider == smProviderClient {
			if deviceID == "" {
				BadRequest(w, "client project is missing device_id")
				return
			}
			resp, err := deviceHubSingleton.Call(r.Context(), smTenant(claims), claims.UserID, deviceID, deviceOpRequest{
				Op:   "canonicalize",
				Path: strings.TrimSpace(*body.RootPath),
			})
			if err != nil {
				if errors.Is(err, errDeviceOffline) {
					JSON(w, http.StatusConflict, APIResponse{Success: false, Error: "device_offline"})
					return
				}
				JSON(w, http.StatusBadRequest, APIResponse{Success: false, Error: err.Error()})
				return
			}
			if !resp.Exists || !resp.IsDir || resp.RootKey == "" {
				JSON(w, http.StatusBadRequest, APIResponse{Success: false, Error: "root_path does not exist or is not a directory on the device"})
				return
			}
			rp = strings.TrimSpace(resp.CleanPath)
			if rp == "" {
				rp = strings.TrimSpace(*body.RootPath)
			}
			rootKey = truncateRootKey(resp.RootKey)
		} else {
			if err := ensureUserProjectDir(claims, *body.RootPath); err != nil {
				Forbidden(w, err.Error())
				return
			}
			var why string
			rp, why = validateRootPath(*body.RootPath)
			if why != "" {
				JSON(w, http.StatusBadRequest, APIResponse{Success: false, Error: why})
				return
			}
			rootKey = truncateRootKey(serverRootKey(rp))
		}
		taken, err := projectLocatorTaken(r.Context(), smTenantID(claims), claims.UserID, provider, deviceID, rootKey, wsID)
		if err != nil {
			slog.Error("check duplicate project root failed", "error", err)
			JSON(w, http.StatusInternalServerError, APIResponse{Success: false, Error: "update failed"})
			return
		}
		if taken {
			JSON(w, http.StatusConflict, APIResponse{
				Success: false, Error: "a project already uses this folder",
			})
			return
		}
		sets = append(sets, "root_path = "+arg(rp))
		sets = append(sets, "root_key = "+arg(rootKey))
		sets = append(sets, "root_key_hash = "+arg(rootKeyHash(rootKey)))
	}
	if body.SortIndex != nil {
		sets = append(sets, "sort_index = "+arg(*body.SortIndex))
	}
	if len(sets) == 1 {
		BadRequest(w, "nothing to update")
		return
	}
	tag, err := db.GlobalDBManager.Exec(r.Context(),
		`UPDATE session_map_workspaces SET `+strings.Join(sets, ", ")+
			` WHERE id = $1 AND tenant_id = $2 AND user_id = $3`, args...)
	if err != nil {
		if isUniqueViolation(err) {
			JSON(w, http.StatusConflict, APIResponse{
				Success: false, Error: "a project already uses this folder",
			})
			return
		}
		slog.Error("patch project failed", "error", err)
		JSON(w, http.StatusInternalServerError, APIResponse{Success: false, Error: "update failed"})
		return
	}
	if tag.RowsAffected() == 0 {
		JSON(w, http.StatusNotFound, APIResponse{Success: false, Error: "project not found"})
		return
	}
	if db.Redis != nil {
		db.Redis.Do(r.Context(), "DEL", smCacheKey(wsID))
	}
	OK(w, map[string]interface{}{"id": wsID, "updated": true})
}

func (h *SessionMapHandler) ListProjectSessions(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	wsID := strings.TrimSpace(r.PathValue("id"))
	if wsID == "" || db.GlobalDBManager == nil {
		BadRequest(w, "project id is required")
		return
	}
	if !smOwnsWorkspace(r, wsID, claims) {
		JSON(w, http.StatusNotFound, APIResponse{Success: false, Error: "project not found"})
		return
	}
	out := []map[string]interface{}{}
	rows, err := db.GlobalDBManager.FetchAll(r.Context(),
		`SELECT s.id, COALESCE(NULLIF(s.title,''), '') AS title, COALESCE(s.status,'') AS status,
		        s.updated_at, COALESCE(s.pinned,false) AS pinned, n.created_at AS bound_at
		   FROM session_map_nodes n
		   JOIN sessions s ON s.id = n.session_id
		  WHERE n.workspace_id = $1 AND n.edge_kind = 'project'
		  ORDER BY COALESCE(s.pinned,false) DESC, s.updated_at DESC`, wsID)
	if err != nil {
		slog.Error("list project sessions failed", "error", err)
	}
	for _, row := range rows {
		out = append(out, map[string]interface{}{
			"id":         stringOf(row["id"]),
			"title":      stringOf(row["title"]),
			"status":     stringOf(row["status"]),
			"updated_at": smTimeOf(row["updated_at"]),
			"pinned":     boolOf(row["pinned"]),
			"bound_at":   smTimeOf(row["bound_at"]),
		})
	}
	OK(w, map[string]interface{}{"sessions": out})
}

func (h *SessionMapHandler) BindProjectSession(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	wsID := strings.TrimSpace(r.PathValue("id"))
	sessionID := strings.TrimSpace(r.PathValue("sid"))
	if wsID == "" || sessionID == "" || db.GlobalDBManager == nil {
		BadRequest(w, "project id and session id are required")
		return
	}
	if !smOwnsWorkspace(r, wsID, claims) {
		JSON(w, http.StatusNotFound, APIResponse{Success: false, Error: "project not found"})
		return
	}
	owned, err := smOwnsSession(r.Context(), sessionID, claims)
	if err != nil {
		slog.Error("bind project session: session ownership lookup failed",
			"session", sessionID, "error", err)
		InternalError(w, "session lookup failed")
		return
	}
	if !owned {
		JSON(w, http.StatusNotFound, APIResponse{Success: false, Error: "session not found"})
		return
	}
	force := r.URL.Query().Get("force") == "true"

	var existingWS string
	if row, err := db.GlobalDBManager.FetchOne(r.Context(),
		`SELECT n.workspace_id FROM session_map_nodes n
		  WHERE n.session_id = $1 AND n.edge_kind = 'project' LIMIT 1`, sessionID); err == nil && row != nil {
		existingWS = stringOf(row["workspace_id"])
	}
	if existingWS == wsID {
		OK(w, map[string]interface{}{"bound": true, "already": true})
		return
	}
	if existingWS != "" && !force {
		JSON(w, http.StatusConflict, APIResponse{
			Success: false,
			Error:   "session_already_bound",
			Data:    map[string]interface{}{"owner_project_id": existingWS},
		})
		return
	}

	nodeID, err := id.UUID()
	if err != nil {
		JSON(w, http.StatusInternalServerError, APIResponse{Success: false, Error: "cannot allocate id"})
		return
	}
	err = db.GlobalDBManager.WithTransaction(r.Context(), func(tx pgx.Tx) error {
		if _, err := tx.Exec(r.Context(),
			`DELETE FROM session_map_nodes n
			  USING session_map_workspaces w
			  WHERE n.session_id = $1 AND n.edge_kind = 'project' AND n.workspace_id <> $2
			    AND w.id = n.workspace_id AND w.tenant_id = $3 AND w.user_id = $4`,
			sessionID, wsID, smTenantID(claims), claims.UserID); err != nil {
			return err
		}
		_, err := tx.Exec(r.Context(),
			`INSERT INTO session_map_nodes
			   (id, workspace_id, session_id, parent_node_id, edge_kind, x, y, title, color,
			    collapsed, hidden, pinned, branch_from_seq, created_at, updated_at)
			 VALUES ($1, $2, $3, NULL, 'project', 0, 0, NULL, NULL, false, true, false, NULL, NOW(), NOW())
			 ON CONFLICT (id) DO NOTHING`,
			nodeID, wsID, sessionID)
		return err
	})
	if err != nil {
		slog.Error("bind project session failed", "error", err, "project", wsID, "session", sessionID)
		JSON(w, http.StatusInternalServerError, APIResponse{Success: false, Error: "bind failed"})
		return
	}
	OK(w, map[string]interface{}{"bound": true, "moved_from": existingWS})
}

func (h *SessionMapHandler) UnbindProjectSession(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	wsID := strings.TrimSpace(r.PathValue("id"))
	sessionID := strings.TrimSpace(r.PathValue("sid"))
	if wsID == "" || sessionID == "" || db.GlobalDBManager == nil {
		BadRequest(w, "project id and session id are required")
		return
	}
	if !smOwnsWorkspace(r, wsID, claims) {
		JSON(w, http.StatusNotFound, APIResponse{Success: false, Error: "project not found"})
		return
	}
	if _, err := db.GlobalDBManager.Exec(r.Context(),
		`DELETE FROM session_map_nodes
		  WHERE workspace_id = $1 AND session_id = $2 AND edge_kind = 'project'`,
		wsID, sessionID); err != nil {
		slog.Error("unbind project session failed", "error", err)
		JSON(w, http.StatusInternalServerError, APIResponse{Success: false, Error: "unbind failed"})
		return
	}
	OK(w, map[string]interface{}{"unbound": true})
}

func (h *SessionMapHandler) SessionProject(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	sessionID := strings.TrimSpace(r.PathValue("sid"))
	if sessionID == "" || db.GlobalDBManager == nil {
		BadRequest(w, "session id is required")
		return
	}
	row, err := db.GlobalDBManager.FetchOne(r.Context(),
		`SELECT w.id, COALESCE(w.name,'') AS name, COALESCE(w.root_path,'') AS root_path
		   FROM session_map_nodes n
		   JOIN session_map_workspaces w ON w.id = n.workspace_id
		  WHERE n.session_id = $1 AND n.edge_kind = 'project'
		    AND w.tenant_id = $2 AND w.user_id = $3
		  LIMIT 1`, sessionID, smTenantID(claims), claims.UserID)
	if err != nil {
		slog.Error("session project lookup failed", "error", err)
	}
	if row == nil {
		OK(w, map[string]interface{}{"project": nil})
		return
	}
	OK(w, map[string]interface{}{
		"project": map[string]interface{}{
			"id":        stringOf(row["id"]),
			"name":      stringOf(row["name"]),
			"root_path": stringOf(row["root_path"]),
		},
	})
}

func (h *SessionMapHandler) ListUnassignedSessions(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	out := []map[string]interface{}{}
	if db.GlobalDBManager != nil {
		rows, err := db.GlobalDBManager.FetchAll(r.Context(),
			`SELECT s.id, COALESCE(NULLIF(s.title,''),'') AS title, COALESCE(s.status,'') AS status,
			        s.updated_at, COALESCE(s.pinned,false) AS pinned
			   FROM sessions s
			  WHERE s.tenant_id = $1 AND s.user_id = $2
			    AND NOT EXISTS (
			          SELECT 1 FROM session_map_nodes n
			           WHERE n.session_id = s.id AND n.edge_kind = 'project')
			  ORDER BY COALESCE(s.pinned,false) DESC, s.updated_at DESC
			  LIMIT 200`,
			smTenantID(claims), claims.UserID)
		if err != nil {
			slog.Error("list unassigned sessions failed", "error", err)
		}
		for _, row := range rows {
			out = append(out, map[string]interface{}{
				"id":         stringOf(row["id"]),
				"title":      stringOf(row["title"]),
				"status":     stringOf(row["status"]),
				"updated_at": smTimeOf(row["updated_at"]),
				"pinned":     boolOf(row["pinned"]),
			})
		}
	}
	OK(w, map[string]interface{}{"sessions": out})
}

func smOwnsSession(ctx context.Context, sessionID string, claims *auth.Claims) (bool, error) {
	if db.GlobalDBManager == nil || sessionID == "" || claims == nil {
		return false, nil
	}
	row, err := db.GlobalDBManager.FetchOne(ctx,
		`SELECT 1 AS ok FROM sessions
		  WHERE id = $1 AND user_id = $2 AND tenant_id = $3`,
		sessionID, claims.UserID, smTenantID(claims))
	if err != nil {
		return false, err
	}
	return row != nil, nil
}

func smOwnsWorkspace(r *http.Request, wsID string, claims *auth.Claims) bool {
	if db.GlobalDBManager == nil {
		return false
	}
	row, err := db.GlobalDBManager.FetchOne(r.Context(),
		`SELECT 1 AS ok FROM session_map_workspaces
		  WHERE id = $1 AND tenant_id = $2 AND user_id = $3`, wsID, smTenantID(claims), claims.UserID)
	return err == nil && row != nil
}
