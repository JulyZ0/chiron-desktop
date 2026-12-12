package api

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
)

const (
	mirrorManifestName = "manifest.json"
	mirrorMaxWriteFile = 4 << 20
)

var (
	mirrorLocksMu sync.Mutex
	mirrorLocks   = map[string]*sync.Mutex{}
)

func mirrorLock(projectID string) *sync.Mutex {
	mirrorLocksMu.Lock()
	defer mirrorLocksMu.Unlock()
	l := mirrorLocks[projectID]
	if l == nil {
		l = &sync.Mutex{}
		mirrorLocks[projectID] = l
	}
	return l
}

func mirrorBaseDir() string {
	if v := strings.TrimSpace(os.Getenv("CHIRON_MIRROR_ROOT")); v != "" {
		return v
	}
	return filepath.Join(os.TempDir(), "chiron-mirror")
}

func mirrorPaths(projectID string) (root, manifest string) {
	base := mirrorBaseDir()
	root = filepath.Join(base, projectID)
	manifest = filepath.Join(base, projectID+".manifest.json")
	return root, manifest
}

func mirrorMetaPath(projectID string) string {
	return filepath.Join(mirrorBaseDir(), projectID+".meta.json")
}

type mirrorMeta struct {
	MtimeNS int64 `json:"mtime_ns,omitempty"`
	Mode    int   `json:"mode,omitempty"`
}

func loadMirrorMeta(path string) (map[string]mirrorMeta, error) {
	out := map[string]mirrorMeta{}
	raw, err := os.ReadFile(path)
	if err != nil {
		return out, err
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return map[string]mirrorMeta{}, nil
	}
	return out, nil
}

func saveMirrorMeta(path string, m map[string]mirrorMeta) error {
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func loadMirrorManifest(path string) (map[string]string, error) {
	out := map[string]string{}
	raw, err := os.ReadFile(path)
	if err != nil {
		return out, err
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return map[string]string{}, nil
	}
	return out, nil
}

func saveMirrorManifest(path string, m map[string]string) error {
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func safeMirrorRel(rel string) (string, bool) {
	rel = strings.TrimSpace(strings.ReplaceAll(rel, `\`, "/"))
	if rel == "" {
		return "", false
	}
	for _, seg := range strings.Split(rel, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "", false
		}
	}
	return rel, true
}

func mirrorHasGitMetadata(rel string) bool {
	rel = strings.TrimSpace(strings.ReplaceAll(rel, `\`, "/"))
	for _, seg := range strings.Split(rel, "/") {
		if seg == ".git" {
			return true
		}
	}
	return false
}

func mirrorHasSensitiveFile(rel string) bool {
	normalized := strings.ReplaceAll(rel, `\`, "/")
	for _, seg := range strings.Split(normalized, "/") {
		if strings.EqualFold(seg, ".ssh") || strings.EqualFold(seg, ".aws") || strings.EqualFold(seg, ".gnupg") {
			return true
		}
	}
	base := strings.ToLower(normalized[strings.LastIndex(normalized, "/")+1:])
	if base == ".env" || strings.HasPrefix(base, ".env.") || base == ".npmrc" || base == ".netrc" ||
		strings.HasPrefix(base, "id_rsa") || strings.HasPrefix(base, "id_ed25519") ||
		strings.HasPrefix(base, "id_ecdsa") || strings.HasPrefix(base, "id_dsa") ||
		strings.HasPrefix(base, "credentials") {
		return true
	}
	for _, suffix := range []string{".pem", ".key", ".p12", ".pfx", ".keystore", ".jks", ".ppk", ".kdbx"} {
		if strings.HasSuffix(base, suffix) {
			return true
		}
	}
	return false
}

func checkpointLocatorFromRow(row map[string]interface{}) projectLocator {
	return projectLocator{
		ID:       stringOf(row["workspace_id"]),
		Provider: stringOf(row["provider"]),
		DeviceID: stringOf(row["device_id"]),
		RootPath: stringOf(row["root_path"]),
		RootKey:  stringOf(row["root_key"]),
	}
}

func checkpointRootForLocator(ctx context.Context, claims *auth.Claims, loc projectLocator) (string, error) {
	root, ok := projectRootFromLocator(claims, loc, loc.ID != "")
	if !ok {
		return "", errors.New("workspace has no usable root path")
	}
	if loc.Provider == smProviderClient {
		mirror, err := ensureProjectMirror(ctx, smTenant(claims), claims.UserID, loc)
		if err != nil {
			return "", fmt.Errorf("project mirror unavailable: %w", err)
		}
		return mirror, nil
	}
	return root, nil
}

func ensureProjectMirror(ctx context.Context, tenant, user string, loc projectLocator) (string, error) {
	if loc.Provider != smProviderClient {
		return "", errors.New("not a client project")
	}
	if loc.DeviceID == "" {
		return "", errors.New("client project has no device")
	}
	lock := mirrorLock(loc.ID)
	lock.Lock()
	defer lock.Unlock()

	root, manifestPath := mirrorPaths(loc.ID)
	if st, err := os.Stat(root); err == nil && st.IsDir() {
		if _, err := os.Stat(manifestPath); err == nil {
			return root, nil
		}
	}

	walkResp, err := deviceHubSingleton.Call(ctx, tenant, user, loc.DeviceID, deviceOpRequest{
		Op: "walk", Root: loc.RootPath, Path: loc.RootPath,
	})
	if err != nil {
		return "", fmt.Errorf("device walk failed: %w", err)
	}
	if walkResp.Truncated {
		return "", errors.New("project is too large to mirror; upload the needed files as attachments")
	}
	_ = os.RemoveAll(root)
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", err
	}
	manifest := make(map[string]string, len(walkResp.Entries))
	meta := make(map[string]mirrorMeta, len(walkResp.Entries))
	skipped := 0
	for _, ent := range walkResp.Entries {
		rel, ok := safeMirrorRel(ent.Name)
		if !ok || ent.IsDir || mirrorHasGitMetadata(rel) || mirrorHasSensitiveFile(rel) {
			continue
		}
		abs := filepath.Join(loc.RootPath, filepath.FromSlash(rel))
		readResp, err := deviceHubSingleton.Call(ctx, tenant, user, loc.DeviceID, deviceOpRequest{
			Op: "read", Root: loc.RootPath, Path: abs, MaxBytes: 1 << 20,
		})
		if err != nil {
			return "", fmt.Errorf("device read %s: %w", rel, err)
		}
		if readResp.Truncated {
			skipped++
			continue
		}
		data, err := base64.StdEncoding.DecodeString(readResp.DataB64)
		if err != nil {
			return "", fmt.Errorf("decode %s: %w", rel, err)
		}
		target := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return "", err
		}
		if err := os.WriteFile(target, data, 0o600); err != nil {
			return "", err
		}
		if ent.Meta != nil && (ent.Meta.MtimeNS > 0 || ent.Meta.Mode > 0) {
			if ent.Meta.MtimeNS > 0 {
				ts := time.Unix(0, ent.Meta.MtimeNS)
				_ = os.Chtimes(target, ts, ts)
			}
			if ent.Meta.Mode > 0 {
				_ = os.Chmod(target, os.FileMode(ent.Meta.Mode))
			}
			meta[rel] = mirrorMeta{MtimeNS: ent.Meta.MtimeNS, Mode: ent.Meta.Mode}
		}
		sum := sha256.Sum256(data)
		manifest[rel] = hex.EncodeToString(sum[:])
	}
	if err := saveMirrorManifest(manifestPath, manifest); err != nil {
		return "", err
	}
	_ = saveMirrorMeta(mirrorMetaPath(loc.ID), meta)
	slog.Info("project mirror ready", "project", loc.ID, "files", len(manifest),
		"with_meta", len(meta), "skipped_large", skipped)
	return root, nil
}

func syncProjectMirrorBack(ctx context.Context, tenant, user string, loc projectLocator) error {
	if loc.Provider != smProviderClient || loc.DeviceID == "" {
		return nil
	}
	lock := mirrorLock(loc.ID)
	lock.Lock()
	defer lock.Unlock()

	root, manifestPath := mirrorPaths(loc.ID)
	manifest, err := loadMirrorManifest(manifestPath)
	if err != nil {
		return nil
	}
	var conflicts, failures []string
	changed := 0
	seen := map[string]bool{}
	curMeta := map[string]mirrorMeta{}
	walkErr := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			name := d.Name()
			if name == ".git" || name == "node_modules" || name == "target" || name == "__pycache__" {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if !safeMirrorRelOk(rel) || mirrorHasGitMetadata(rel) {
			return nil
		}
		seen[rel] = true
		st, err := os.Stat(path)
		if err != nil {
			return nil
		}
		curMeta[rel] = mirrorMeta{MtimeNS: st.ModTime().UnixNano(), Mode: int(st.Mode().Perm())}
		sum, err := fileSHA256(path)
		if err != nil {
			return nil
		}
		base, existed := manifest[rel]
		if existed && base == sum {
			return nil
		}
		if st.Size() > mirrorMaxWriteFile {
			failures = append(failures, fmt.Sprintf("%s: exceeds %d bytes write-back limit", rel, mirrorMaxWriteFile))
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			failures = append(failures, rel+": "+err.Error())
			return nil
		}
		abs := filepath.Join(loc.RootPath, filepath.FromSlash(rel))
		if !existed {
			pre, preErr := deviceHubSingleton.Call(ctx, tenant, user, loc.DeviceID, deviceOpRequest{
				Op: "hash", Root: loc.RootPath, Path: abs,
			})
			if preErr == nil && pre.Hash != "" {
				conflicts = append(conflicts, rel)
				return nil
			}
		}
		resp, err := deviceHubSingleton.Call(ctx, tenant, user, loc.DeviceID, deviceOpRequest{
			Op: "write", Root: loc.RootPath, Path: abs,
			DataB64: base64.StdEncoding.EncodeToString(data), ExpectedHash: base,
		})
		if err != nil {
			if strings.Contains(err.Error(), "conflict") {
				conflicts = append(conflicts, rel)
			} else {
				slog.Warn("mirror write back failed", "project", loc.ID, "path", rel, "error", err)
				failures = append(failures, rel+": "+err.Error())
			}
			return nil
		}
		manifest[rel] = resp.Hash
		if manifest[rel] == "" {
			manifest[rel] = sum
		}
		changed++
		return nil
	})
	for rel, base := range manifest {
		if seen[rel] || mirrorHasGitMetadata(rel) {
			continue
		}
		abs := filepath.Join(loc.RootPath, filepath.FromSlash(rel))
		hashResp, hashErr := deviceHubSingleton.Call(ctx, tenant, user, loc.DeviceID, deviceOpRequest{
			Op: "hash", Root: loc.RootPath, Path: abs,
		})
		if hashErr != nil {
			if !strings.Contains(strings.ToLower(hashErr.Error()), "not found") {
				slog.Warn("mirror delete check failed", "project", loc.ID, "path", rel, "error", hashErr)
				failures = append(failures, rel+": "+hashErr.Error())
			}
			continue
		}
		if base != "" && hashResp.Hash != "" && hashResp.Hash != base {
			conflicts = append(conflicts, rel)
			continue
		}
		if _, delErr := deviceHubSingleton.Call(ctx, tenant, user, loc.DeviceID, deviceOpRequest{
			Op: "remove", Root: loc.RootPath, Path: abs, ExpectedHash: base,
		}); delErr != nil {
			if strings.Contains(delErr.Error(), "conflict") {
				conflicts = append(conflicts, rel)
			} else {
				slog.Warn("mirror delete failed", "project", loc.ID, "path", rel, "error", delErr)
				failures = append(failures, rel+": "+delErr.Error())
			}
			continue
		}
		delete(manifest, rel)
		changed++
	}
	_ = saveMirrorManifest(manifestPath, manifest)

	metaPath := mirrorMetaPath(loc.ID)
	baselineMeta, _ := loadMirrorMeta(metaPath)
	if len(baselineMeta) > 0 {
		metaSynced, metaFailed := 0, 0
		for rel, cur := range curMeta {
			base, ok := baselineMeta[rel]
			if ok && base == cur {
				continue
			}
			abs := filepath.Join(loc.RootPath, filepath.FromSlash(rel))
			resp, callErr := deviceHubSingleton.Call(ctx, tenant, user, loc.DeviceID, deviceOpRequest{
				Op:   "setmeta",
				Root: loc.RootPath,
				Path: abs,
				Meta: &deviceMeta{MtimeNS: cur.MtimeNS, Mode: cur.Mode},
			})
			if callErr != nil || !resp.OK {
				metaFailed++
				if metaFailed == 1 {
					slog.Debug("device setmeta unsupported or failed",
						"project", loc.ID, "path", rel, "error", callErr)
				}
				continue
			}
			baselineMeta[rel] = cur
			metaSynced++
		}
		_ = saveMirrorMeta(metaPath, baselineMeta)
		if metaSynced > 0 {
			slog.Info("project mirror metadata synced", "project", loc.ID, "files", metaSynced)
		}
	}

	if walkErr != nil {
		slog.Warn("mirror scan failed", "project", loc.ID, "error", walkErr)
	}
	if changed > 0 {
		slog.Info("project mirror synced", "project", loc.ID, "files", changed)
	}
	if changed > 0 || len(conflicts) > 0 {
		db.AuditLog(ctx, user, parseTenantID(tenant), "device_write_synced",
			"/v1/session-map/projects/"+loc.ID+"/device-write",
			fmt.Sprintf("files=%d conflicts=%d", changed, len(conflicts)), "", nil)
	}
	if len(failures) > 0 {
		return fmt.Errorf("project_mirror_sync_failed: %s", strings.Join(failures, "; "))
	}
	if len(conflicts) > 0 {
		return fmt.Errorf("project_mirror_conflict: %s", strings.Join(conflicts, ", "))
	}
	return nil
}

func safeMirrorRelOk(rel string) bool {
	_, ok := safeMirrorRel(rel)
	return ok
}

func syncProjectMirrorForSession(ctx context.Context, sessionID string) {
	claims := auth.GetClaims(ctx)
	if claims == nil {
		return
	}
	loc, ok := projectLocatorForSession(ctx, sessionID)
	if !ok || loc.Provider != smProviderClient {
		return
	}
	if !deviceWriteAllowed(ctx, loc.ID) {
		return
	}
	tctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	if err := syncProjectMirrorBack(tctx, smTenant(claims), claims.UserID, loc); err != nil {
		slog.Warn("mirror sync failed", "session", sessionID, "error", err)
	}
}
