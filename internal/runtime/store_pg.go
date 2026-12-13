package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/JulyZ0/chiron-desktop/internal/id"
)

// PGStore 是 Store 的 Postgres 实现。
type PGStore struct {
	Pool *pgxpool.Pool
}

func NewPGStore(pool *pgxpool.Pool) *PGStore {
	return &PGStore{Pool: pool}
}

const installSelectColumns = `id::text, kind, version, platform, root_path, entry_path, sha256,
	source_url, size_bytes, size_on_disk_bytes, status, error, installed_at, last_used_at, verified_at,
	backend, bucket, manifest_ref, bin_dirs`

func scanInstall(row pgx.Row) (Install, error) {
	var install Install
	var lastUsed, verified pgtype.Timestamptz
	var binDirs []byte
	err := row.Scan(
		&install.ID, &install.Kind, &install.Version, &install.Platform,
		&install.RootPath, &install.EntryPath, &install.SHA256, &install.SourceURL,
		&install.SizeBytes, &install.SizeOnDiskBytes, &install.Status, &install.Error,
		&install.InstalledAt, &lastUsed, &verified,
		&install.Backend, &install.Bucket, &install.ManifestRef, &binDirs,
	)
	if err != nil {
		return Install{}, err
	}
	if len(binDirs) > 0 {
		_ = json.Unmarshal(binDirs, &install.BinDirs)
	}
	if lastUsed.Valid {
		value := lastUsed.Time
		install.LastUsedAt = &value
	}
	if verified.Valid {
		value := verified.Time
		install.VerifiedAt = &value
	}
	if install.Backend == "" {
		install.Backend = "managed"
	}
	return install, nil
}

func (s *PGStore) Installs(ctx context.Context) ([]Install, error) {
	rows, err := s.Pool.Query(ctx,
		`SELECT `+installSelectColumns+` FROM runtime_installs ORDER BY kind, version DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Install
	for rows.Next() {
		install, err := scanInstall(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, install)
	}
	return out, rows.Err()
}

func (s *PGStore) InstallByKey(ctx context.Context, kind, version, platform string) (Install, bool, error) {
	install, err := scanInstall(s.Pool.QueryRow(ctx,
		`SELECT `+installSelectColumns+` FROM runtime_installs
		 WHERE kind=$1 AND version=$2 AND platform=$3`, kind, version, platform))
	if errors.Is(err, pgx.ErrNoRows) {
		return Install{}, false, nil
	}
	if err != nil {
		return Install{}, false, err
	}
	return install, true, nil
}

func (s *PGStore) InsertInstall(ctx context.Context, in Install) error {
	binDirs := in.BinDirs
	if binDirs == nil {
		binDirs = []string{}
	}
	binDirsJSON, err := json.Marshal(binDirs)
	if err != nil {
		return err
	}
	backend := in.Backend
	if backend == "" {
		backend = "managed"
	}
	_, err = s.Pool.Exec(ctx, `
		INSERT INTO runtime_installs
			(id, kind, version, platform, root_path, entry_path, sha256, source_url,
			 size_bytes, size_on_disk_bytes, status, error, installed_at, last_used_at, verified_at,
			 backend, bucket, manifest_ref, bin_dirs)
		VALUES ($1::uuid,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19::jsonb)
		ON CONFLICT (kind, version, platform) DO UPDATE SET
			root_path=EXCLUDED.root_path,
			entry_path=EXCLUDED.entry_path,
			sha256=EXCLUDED.sha256,
			source_url=EXCLUDED.source_url,
			size_bytes=EXCLUDED.size_bytes,
			size_on_disk_bytes=EXCLUDED.size_on_disk_bytes,
			status=EXCLUDED.status,
			error=EXCLUDED.error,
			installed_at=EXCLUDED.installed_at,
			last_used_at=COALESCE(EXCLUDED.last_used_at, runtime_installs.last_used_at),
			verified_at=COALESCE(EXCLUDED.verified_at, runtime_installs.verified_at),
			backend=EXCLUDED.backend,
			bucket=EXCLUDED.bucket,
			manifest_ref=EXCLUDED.manifest_ref,
			bin_dirs=EXCLUDED.bin_dirs`,
		in.ID, in.Kind, in.Version, in.Platform, in.RootPath, in.EntryPath, in.SHA256,
		in.SourceURL, in.SizeBytes, in.SizeOnDiskBytes, in.Status, in.Error,
		in.InstalledAt, in.LastUsedAt, in.VerifiedAt,
		backend, in.Bucket, in.ManifestRef, binDirsJSON)
	return err
}

func (s *PGStore) UpdateInstallStatus(ctx context.Context, installID, status, errText string) error {
	_, err := s.Pool.Exec(ctx,
		`UPDATE runtime_installs SET status=$2, error=$3 WHERE id=$1::uuid`,
		installID, status, errText)
	return err
}

func (s *PGStore) MarkVerified(ctx context.Context, installID string, at time.Time) error {
	_, err := s.Pool.Exec(ctx,
		`UPDATE runtime_installs SET status='verified', error='', verified_at=$2 WHERE id=$1::uuid`,
		installID, at)
	return err
}

func (s *PGStore) TouchInstall(ctx context.Context, installID string, at time.Time) error {
	_, err := s.Pool.Exec(ctx,
		`UPDATE runtime_installs SET last_used_at=$2 WHERE id=$1::uuid`, installID, at)
	return err
}

func (s *PGStore) DeleteInstall(ctx context.Context, installID string) error {
	_, err := s.Pool.Exec(ctx, `DELETE FROM runtime_installs WHERE id=$1::uuid`, installID)
	return err
}

func (s *PGStore) Bindings(ctx context.Context, scope Scope) ([]Binding, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT kind, version, position, components
		FROM runtime_bindings
		WHERE scope_kind=$1 AND scope_id=$2
		ORDER BY position ASC`, scope.Kind, scope.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Binding
	for rows.Next() {
		var binding Binding
		var payload []byte
		if err := rows.Scan(&binding.Kind, &binding.Version, &binding.Position, &payload); err != nil {
			return nil, err
		}
		if len(payload) > 0 {
			_ = json.Unmarshal(payload, &binding.Components)
		}
		out = append(out, binding)
	}
	return out, rows.Err()
}

func (s *PGStore) ReplaceBindings(ctx context.Context, scope Scope, bindings []Binding) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx,
		`DELETE FROM runtime_bindings WHERE scope_kind=$1 AND scope_id=$2`,
		scope.Kind, scope.ID); err != nil {
		return err
	}
	for _, binding := range bindings {
		components := binding.Components
		if components == nil {
			components = map[string]any{}
		}
		payload, err := json.Marshal(components)
		if err != nil {
			return err
		}
		rowID, err := id.UUID()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO runtime_bindings
				(id, scope_kind, scope_id, kind, version, components, position)
			VALUES ($1::uuid,$2,$3,$4,$5,$6::jsonb,$7)`,
			rowID, scope.Kind, scope.ID, binding.Kind, binding.Version, payload, binding.Position); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func (s *PGStore) BindingCount(ctx context.Context, kind, version string) (int, error) {
	var count int
	err := s.Pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM runtime_bindings WHERE kind=$1 AND version=$2`,
		kind, version).Scan(&count)
	return count, err
}

func (s *PGStore) BindingScopes(ctx context.Context, kind, version string) ([]Scope, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT scope_kind, scope_id FROM runtime_bindings
		WHERE kind=$1 AND version=$2
		ORDER BY scope_kind, scope_id`, kind, version)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Scope
	for rows.Next() {
		var scope Scope
		if err := rows.Scan(&scope.Kind, &scope.ID); err != nil {
			return nil, err
		}
		out = append(out, scope)
	}
	return out, rows.Err()
}

func (s *PGStore) PolicyState(ctx context.Context, tenantID, kind, version string) (string, error) {
	var state string
	err := s.Pool.QueryRow(ctx, `
		SELECT state FROM runtime_policy
		WHERE kind=$2 AND version=$3 AND (tenant_id=$1 OR tenant_id='')
		ORDER BY CASE WHEN tenant_id=$1 THEN 0 ELSE 1 END
		LIMIT 1`, tenantID, kind, version).Scan(&state)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return state, err
}

func (s *PGStore) ComponentByKey(ctx context.Context, kind, name, version string) (Component, bool, error) {
	var component Component
	err := s.Pool.QueryRow(ctx, `
		SELECT id::text, kind, name, version, root_path, entry_path, sha256, size_bytes, installed_at
		FROM runtime_components
		WHERE kind=$1 AND name=$2 AND version=$3`, kind, name, version).Scan(
		&component.ID, &component.Kind, &component.Name, &component.Version,
		&component.RootPath, &component.EntryPath, &component.SHA256,
		&component.SizeBytes, &component.InstalledAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Component{}, false, nil
	}
	if err != nil {
		return Component{}, false, err
	}
	return component, true, nil
}

func (s *PGStore) Components(ctx context.Context, kind, version string) ([]Component, error) {
	_ = version
	rows, err := s.Pool.Query(ctx, `
		SELECT id::text, kind, name, version, root_path, entry_path, sha256, size_bytes, installed_at
		FROM runtime_components
		WHERE kind=$1
		ORDER BY name, version DESC`, kind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Component
	for rows.Next() {
		var component Component
		if err := rows.Scan(&component.ID, &component.Kind, &component.Name, &component.Version,
			&component.RootPath, &component.EntryPath, &component.SHA256,
			&component.SizeBytes, &component.InstalledAt); err != nil {
			return nil, err
		}
		out = append(out, component)
	}
	return out, rows.Err()
}

func (s *PGStore) UpsertComponent(ctx context.Context, component Component) error {
	if component.ID == "" {
		rowID, err := id.UUID()
		if err != nil {
			return err
		}
		component.ID = rowID
	}
	_, err := s.Pool.Exec(ctx, `
		INSERT INTO runtime_components
			(id, kind, name, version, root_path, entry_path, sha256, size_bytes, installed_at)
		VALUES ($1::uuid,$2,$3,$4,$5,$6,$7,$8,$9)
		ON CONFLICT (kind, name, version) DO UPDATE SET
			root_path=EXCLUDED.root_path,
			entry_path=EXCLUDED.entry_path,
			sha256=EXCLUDED.sha256,
			size_bytes=EXCLUDED.size_bytes,
			installed_at=EXCLUDED.installed_at`,
		component.ID, component.Kind, component.Name, component.Version, component.RootPath,
		component.EntryPath, component.SHA256, component.SizeBytes, component.InstalledAt)
	return err
}

func (s *PGStore) Snapshots(ctx context.Context) ([]Snapshot, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT id::text, scope_kind, scope_id, manifest, manifest_hash, created_at
		FROM environment_manifests
		ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Snapshot
	for rows.Next() {
		var snapshot Snapshot
		var payload []byte
		if err := rows.Scan(&snapshot.ID, &snapshot.ScopeKind, &snapshot.ScopeID,
			&payload, &snapshot.Hash, &snapshot.CreatedAt); err != nil {
			return nil, err
		}
		if len(payload) > 0 {
			_ = json.Unmarshal(payload, &snapshot.Manifest)
		}
		out = append(out, snapshot)
	}
	return out, rows.Err()
}

func (s *PGStore) SaveSnapshot(ctx context.Context, snapshot Snapshot) error {
	if snapshot.ID == "" {
		rowID, err := id.UUID()
		if err != nil {
			return err
		}
		snapshot.ID = rowID
	}
	payload, err := json.Marshal(snapshot.Manifest)
	if err != nil {
		return err
	}
	_, err = s.Pool.Exec(ctx, `
		INSERT INTO environment_manifests
			(id, scope_kind, scope_id, manifest, manifest_hash, created_at)
		VALUES ($1::uuid,$2,$3,$4::jsonb,$5,$6)
		ON CONFLICT (scope_kind, scope_id) DO UPDATE SET
			manifest=EXCLUDED.manifest,
			manifest_hash=EXCLUDED.manifest_hash,
			created_at=EXCLUDED.created_at`,
		snapshot.ID, snapshot.ScopeKind, snapshot.ScopeID, payload, snapshot.Hash, snapshot.CreatedAt)
	return err
}

const venvSelectColumns = `id::text, scope_kind, scope_id, base_kind, base_version, venv_path, created_at`

func scanVenv(row pgx.Row) (Venv, error) {
	var venv Venv
	err := row.Scan(&venv.ID, &venv.ScopeKind, &venv.ScopeID, &venv.BaseKind,
		&venv.BaseVersion, &venv.VenvPath, &venv.CreatedAt)
	return venv, err
}

func (s *PGStore) VenvByScope(ctx context.Context, scope Scope) (Venv, bool, error) {
	venv, err := scanVenv(s.Pool.QueryRow(ctx,
		`SELECT `+venvSelectColumns+` FROM runtime_venvs WHERE scope_kind=$1 AND scope_id=$2`,
		scope.Kind, scope.ID))
	if errors.Is(err, pgx.ErrNoRows) {
		return Venv{}, false, nil
	}
	if err != nil {
		return Venv{}, false, err
	}
	return venv, true, nil
}

func (s *PGStore) VenvsByBase(ctx context.Context, kind, version string) ([]Venv, error) {
	query := `SELECT ` + venvSelectColumns + ` FROM runtime_venvs WHERE base_kind=$1`
	args := []any{kind}
	if version != "" {
		query += ` AND base_version=$2`
		args = append(args, version)
	}
	query += ` ORDER BY created_at DESC`
	rows, err := s.Pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Venv
	for rows.Next() {
		venv, err := scanVenv(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, venv)
	}
	return out, rows.Err()
}

func (s *PGStore) UpsertVenv(ctx context.Context, venv Venv) error {
	if venv.ID == "" {
		rowID, err := id.UUID()
		if err != nil {
			return err
		}
		venv.ID = rowID
	}
	_, err := s.Pool.Exec(ctx, `
		INSERT INTO runtime_venvs
			(id, scope_kind, scope_id, base_kind, base_version, venv_path, created_at)
		VALUES ($1::uuid,$2,$3,$4,$5,$6,$7)
		ON CONFLICT (scope_kind, scope_id) DO UPDATE SET
			base_kind=EXCLUDED.base_kind,
			base_version=EXCLUDED.base_version,
			venv_path=EXCLUDED.venv_path,
			created_at=EXCLUDED.created_at`,
		venv.ID, venv.ScopeKind, venv.ScopeID, venv.BaseKind, venv.BaseVersion,
		venv.VenvPath, venv.CreatedAt)
	return err
}

func (s *PGStore) DeleteVenv(ctx context.Context, scope Scope) error {
	_, err := s.Pool.Exec(ctx,
		`DELETE FROM runtime_venvs WHERE scope_kind=$1 AND scope_id=$2`,
		scope.Kind, scope.ID)
	return err
}
