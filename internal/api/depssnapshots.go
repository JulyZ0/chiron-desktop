package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/jackc/pgx/v5"
)

// 这一层对应 `python-engine/app/api/deps.py` 的快照存储部分。
//
// **它是「双存储」的**：有 PostgreSQL 就写库（多实例共享、带租户隔离），
// 没有就写文件（单机也能用）。两边的失败都是**降级而不是报错**——
// 迁移没跑、连接断了、唯一键冲突，都退到文件。
//
// 这一条在 Python 侧写了四遍 `except Exception → logger.warning → 用文件`，
// 这里保持同样的宽：快照是「改环境之前的保险」，保险本身不能成为
// 装不了包的理由。

// DepsSnapshotDoc 是一个快照文档。
//
// 字段顺序与 Python 的 `build_snapshot_doc` 一致，JSON 键名逐字对齐。
type DepsSnapshotDoc struct {
	Schema       int            `json:"schema"`
	ID           string         `json:"id"`
	CreatedAt    float64        `json:"created_at"`
	CreatedAtISO string         `json:"created_at_iso"`
	Trigger      string         `json:"trigger"`
	Label        string         `json:"label"`
	Python       string         `json:"python"`
	Executable   string         `json:"executable"`
	Packages     []DepsPackage  `json:"packages"`
	PackageCount int            `json:"package_count"`
	Storage      string         `json:"storage,omitempty"`
	TenantID     int            `json:"tenant_id,omitempty"`
	UserID       string         `json:"user_id,omitempty"`
	Extra        map[string]any `json:"-"`
}

// DepsSnapshotRoot 返回快照目录。
func DepsSnapshotRoot(dataRoot string) string {
	return filepath.Join(dataRoot, DepsSnapshotDirname)
}

// BuildDepsSnapshotDoc 组装一个快照文档。
//
// 对应 `build_snapshot_doc`。**时间是 UTC**：`created_at` 存 epoch 秒，
// `created_at_iso` 是给人看的 UTC 字符串；ID 也是 UTC——三者必须同源，
// 否则「按 ID 排最新」与「按时间排最新」会给出两个答案。
func BuildDepsSnapshotDoc(
	packages []DepsPackage,
	trigger, label string,
	now time.Time,
	pythonVersion, executable, randomHex string,
) (DepsSnapshotDoc, error) {
	moment := now.UTC()
	snapshotID, err := NewDepsSnapshotID(float64(moment.UnixNano())/1e9, randomHex)
	if err != nil {
		return DepsSnapshotDoc{}, err
	}
	if packages == nil {
		packages = []DepsPackage{}
	}
	return DepsSnapshotDoc{
		Schema:       DepsSnapshotSchemaVersion,
		ID:           snapshotID,
		CreatedAt:    float64(moment.UnixNano()) / 1e9,
		CreatedAtISO: moment.Format("2006-01-02T15:04:05Z"),
		Trigger:      trigger,
		Label:        label,
		Python:       pythonVersion,
		Executable:   executable,
		Packages:     packages,
		PackageCount: len(packages),
	}, nil
}

// depsPersistSnapshotFile 把文档原子地写进快照目录。
//
// 对应 `persist_snapshot_file`。**先写 `.tmp` 再 rename**：
// 半截文件若被当成快照读进来，恢复时会有一份「少了几个包」的清单。
func depsPersistSnapshotFile(root string, doc DepsSnapshotDoc) (DepsSnapshotDoc, error) {
	doc.Storage = DepsSnapshotStorageFile
	if err := os.MkdirAll(root, 0o755); err != nil {
		return doc, err
	}
	target, err := DepsSnapshotPath(root, doc.ID)
	if err != nil {
		return doc, err
	}
	payload, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return doc, err
	}
	tmp := target + ".tmp"
	if err := os.WriteFile(tmp, payload, 0o644); err != nil {
		return doc, err
	}
	if err := os.Rename(tmp, target); err != nil {
		_ = os.Remove(tmp)
		return doc, err
	}
	depsPruneSnapshots(root, DepsMaxSnapshots)
	return doc, nil
}

// depsReadSnapshotFile 读一个快照文件。
//
// 对应 `read_snapshot`。**重新收集 packages**：文件可能是手改的，
// 缺 name/version 的条目直接丢掉，`package_count` 按过滤后的数量重算——
// 不能让「文档里写着 40 个包」与实际可恢复的 38 个对不上。
func depsReadSnapshotFile(root, snapshotID string) (DepsSnapshotDoc, error) {
	path, err := DepsSnapshotPath(root, snapshotID)
	if err != nil {
		return DepsSnapshotDoc{}, err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return DepsSnapshotDoc{}, err
	}
	var doc DepsSnapshotDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return DepsSnapshotDoc{}, fmt.Errorf("snapshot %s is not valid JSON: %v", snapshotID, err)
	}
	packages := make([]DepsPackage, 0, len(doc.Packages))
	for _, pkg := range doc.Packages {
		name := strings.TrimSpace(pkg.Name)
		version := strings.TrimSpace(pkg.Version)
		if name == "" || version == "" {
			continue
		}
		packages = append(packages, DepsPackage{Name: name, Version: version})
	}
	doc.Packages = packages
	doc.PackageCount = len(packages)
	if doc.ID == "" {
		doc.ID = snapshotID
	}
	return doc, nil
}

// depsListSnapshotDocs 列出快照元信息（按 ID 逆序）。
//
// 对应 `list_snapshot_docs`。**按 ID 逆序而不是按 mtime**：ID 里已经是
// UTC 时间，字典序等于时间序，而且不怕文件被复制后 mtime 变化。
func depsListSnapshotDocs(root string, limit int) []DepsSnapshotMeta {
	if !depsDirExists(root) {
		return []DepsSnapshotMeta{}
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return []DepsSnapshotMeta{}
	}
	ids := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasSuffix(name, ".json") {
			continue
		}
		stem := strings.TrimSuffix(name, ".json")
		if !DepsSnapshotIDPattern.MatchString(stem) {
			continue
		}
		ids = append(ids, stem)
	}
	sort.Sort(sort.Reverse(sort.StringSlice(ids)))
	if limit > 0 && len(ids) > limit {
		ids = ids[:limit]
	}

	metas := make([]DepsSnapshotMeta, 0, len(ids))
	for _, id := range ids {
		doc, readErr := depsReadSnapshotFile(root, id)
		if readErr != nil {
			slog.Warn("deps snapshot unreadable", "file", id, "error", readErr)
			continue
		}
		metas = append(metas, BuildDepsSnapshotMeta(depsDocToMap(doc)))
	}
	return metas
}

// depsPruneSnapshots 只保留最新的 keep 个快照。
//
// 对应 `prune_snapshots`。删失败只记日志：清理失败不该让「刚写好的
// 快照」看起来没写成。
func depsPruneSnapshots(root string, keep int) []string {
	if keep <= 0 || !depsDirExists(root) {
		return nil
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	ids := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		stem := strings.TrimSuffix(entry.Name(), ".json")
		if !DepsSnapshotIDPattern.MatchString(stem) {
			continue
		}
		ids = append(ids, stem)
	}
	sort.Sort(sort.Reverse(sort.StringSlice(ids)))
	if len(ids) <= keep {
		return nil
	}
	removed := make([]string, 0, len(ids)-keep)
	for _, id := range ids[keep:] {
		path := filepath.Join(root, id+".json")
		if err := os.Remove(path); err != nil {
			slog.Warn("deps snapshot prune failed", "file", id, "error", err)
			continue
		}
		removed = append(removed, id)
	}
	return removed
}

// depsDocToMap 把文档转成 `BuildDepsSnapshotMeta` 吃的那张 map。
//
// 纯结构体到 map 的搬运：那边的签名是「Python 的 doc dict」，
// 保持它不动，两侧的字段归一规则就只有一份。
func depsDocToMap(doc DepsSnapshotDoc) map[string]any {
	out := map[string]any{
		"id":             doc.ID,
		"created_at":     doc.CreatedAt,
		"created_at_iso": doc.CreatedAtISO,
		"trigger":        doc.Trigger,
		"label":          doc.Label,
		"package_count":  doc.PackageCount,
		"python":         doc.Python,
	}
	if doc.Storage != "" {
		out["storage"] = doc.Storage
	}
	return out
}

// ---------- PostgreSQL 存储 ----------

const (
	depsSnapshotListSQL = `SELECT id,
       tenant_id,
       user_id,
       EXTRACT(EPOCH FROM created_at) AS created_at,
       "trigger",
       label,
       python,
       jsonb_array_length(packages) AS package_count
  FROM deps_snapshots
 WHERE tenant_id = $1
 ORDER BY created_at DESC
 LIMIT $2`

	depsSnapshotSelectSQL = `SELECT id,
       tenant_id,
       user_id,
       EXTRACT(EPOCH FROM created_at) AS created_at,
       "trigger",
       label,
       python,
       packages
  FROM deps_snapshots
 WHERE id = $1 AND tenant_id = $2`

	depsSnapshotInsertSQL = `INSERT INTO deps_snapshots
        (id, tenant_id, user_id, created_at, "trigger", label, python, packages)
 VALUES ($1, $2, $3, to_timestamp($4::double precision), $5, $6, $7, $8::jsonb)`

	depsSnapshotPruneSQL = `DELETE FROM deps_snapshots
 WHERE tenant_id = $1
   AND id NOT IN (
       SELECT id FROM deps_snapshots
        WHERE tenant_id = $1
        ORDER BY created_at DESC
        LIMIT $2
   )`
)

// DepsSnapshotStore 是「列表快照」的结果。
//
// 对应 `list_stored_snapshots` 的返回：`snapshots` / `storage` / `directory`。
type DepsSnapshotStore struct {
	Snapshots []DepsSnapshotMeta
	Storage   string
	Directory string
}

// ListDepsSnapshots 列出快照，优先库、回退文件。
func ListDepsSnapshots(ctx context.Context, dataRoot string, limit int, tenantID int) DepsSnapshotStore {
	if pool := db.Pool; pool != nil {
		if metas, err := depsListSnapshotsPG(ctx, limit, tenantID); err == nil {
			return DepsSnapshotStore{
				Snapshots: metas,
				Storage:   DepsSnapshotStoragePG,
				Directory: "",
			}
		} else {
			slog.Warn("deps snapshots: PostgreSQL list failed; falling back to files", "error", err)
		}
	}
	return DepsSnapshotStore{
		Snapshots: depsListSnapshotDocs(DepsSnapshotRoot(dataRoot), limit),
		Storage:   DepsSnapshotStorageFile,
		Directory: DepsSnapshotRoot(dataRoot),
	}
}

func depsListSnapshotsPG(ctx context.Context, limit, tenantID int) ([]DepsSnapshotMeta, error) {
	rows, err := db.Pool.Query(ctx, depsSnapshotListSQL, tenantID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	metas := make([]DepsSnapshotMeta, 0, limit)
	for rows.Next() {
		var (
			id           string
			rowTenant    int
			userID       *string
			createdAt    float64
			trigger      string
			label        *string
			python       *string
			packageCount int
		)
		if err := rows.Scan(&id, &rowTenant, &userID, &createdAt, &trigger, &label, &python, &packageCount); err != nil {
			return nil, err
		}
		metas = append(metas, depsMetaFromRow(id, createdAt, trigger, depsDeref(label), depsDeref(python), packageCount))
	}
	return metas, rows.Err()
}

// LoadDepsSnapshot 读一个快照，优先库、回退文件。
//
// 对应 `load_snapshot_doc`。返回 `(nil, nil)` 表示两处都没有这个 ID。
func LoadDepsSnapshot(ctx context.Context, dataRoot, snapshotID string, tenantID int) (*DepsSnapshotDoc, error) {
	id := strings.TrimSpace(snapshotID)
	if !DepsSnapshotIDPattern.MatchString(id) {
		return nil, fmt.Errorf("invalid snapshot id")
	}

	if pool := db.Pool; pool != nil {
		if doc, err := depsLoadSnapshotPG(ctx, id, tenantID); err == nil {
			if doc != nil {
				return doc, nil
			}
		} else {
			slog.Warn("deps snapshots: PostgreSQL read failed; falling back to files", "error", err)
		}
	}

	root := DepsSnapshotRoot(dataRoot)
	path, pathErr := DepsSnapshotPath(root, id)
	if pathErr != nil {
		return nil, pathErr
	}
	if !depsFileExists(path) {
		return nil, nil
	}
	doc, err := depsReadSnapshotFile(root, id)
	if err != nil {
		return nil, err
	}
	doc.Storage = DepsSnapshotStorageFile
	return &doc, nil
}

func depsLoadSnapshotPG(ctx context.Context, snapshotID string, tenantID int) (*DepsSnapshotDoc, error) {
	var (
		id           string
		rowTenant    int
		userID       *string
		createdAt    float64
		trigger      string
		label        *string
		python       *string
		packagesJSON []byte
	)
	err := db.Pool.QueryRow(ctx, depsSnapshotSelectSQL, snapshotID, tenantID).Scan(
		&id, &rowTenant, &userID, &createdAt, &trigger, &label, &python, &packagesJSON,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}

	packages := make([]DepsPackage, 0)
	var decoded []DepsPackage
	if err := json.Unmarshal(packagesJSON, &decoded); err == nil {
		for _, pkg := range decoded {
			name := strings.TrimSpace(pkg.Name)
			version := strings.TrimSpace(pkg.Version)
			if name == "" || version == "" {
				continue
			}
			packages = append(packages, DepsPackage{Name: name, Version: version})
		}
	}

	doc := DepsSnapshotDoc{
		Schema:       DepsSnapshotSchemaVersion,
		ID:           id,
		CreatedAt:    createdAt,
		CreatedAtISO: depsISOTime(createdAt),
		Trigger:      trigger,
		Label:        depsDeref(label),
		Python:       depsDeref(python),
		Packages:     packages,
		PackageCount: len(packages),
		Storage:      DepsSnapshotStoragePG,
		TenantID:     rowTenant,
		UserID:       depsDeref(userID),
	}
	return &doc, nil
}

// SaveDepsSnapshot 存一个快照，优先库、回退文件。
//
// 对应 `save_snapshot`。**先按 PG 文档设置 storage**，写失败再改成
// `file` 重写文件——响应里的 `storage` 必须与实际落点一致，否则
// 管理员会去库里找一个只在磁盘上的快照。
func SaveDepsSnapshot(
	ctx context.Context,
	dataRoot string,
	packages []DepsPackage,
	trigger, label string,
	tenantID int,
	userID string,
	pythonVersion, executable, randomHex string,
	now time.Time,
) (DepsSnapshotDoc, error) {
	doc, err := BuildDepsSnapshotDoc(packages, trigger, label, now, pythonVersion, executable, randomHex)
	if err != nil {
		return DepsSnapshotDoc{}, err
	}
	doc.TenantID = tenantID
	doc.UserID = userID
	doc.Storage = DepsSnapshotStoragePG

	if pool := db.Pool; pool != nil {
		payload, marshalErr := json.Marshal(packages)
		if marshalErr == nil {
			var userArg *string
			if userID != "" {
				userArg = &userID
			}
			_, insertErr := db.Pool.Exec(ctx, depsSnapshotInsertSQL,
				doc.ID, tenantID, userArg, doc.CreatedAt, trigger, label, pythonVersion, string(payload))
			if insertErr == nil {
				if _, pruneErr := db.Pool.Exec(ctx, depsSnapshotPruneSQL, tenantID, DepsMaxSnapshots); pruneErr != nil {
					slog.Warn("deps snapshots: PostgreSQL prune failed", "error", pruneErr)
				}
				return doc, nil
			}
			slog.Warn("deps snapshots: PostgreSQL write failed; falling back to files", "error", insertErr)
		}
	}

	return depsPersistSnapshotFile(DepsSnapshotRoot(dataRoot), doc)
}

// depsMetaFromRow 把一行库记录转成元信息。
//
// 对应 `_snapshot_meta_from_row`：`created_at_iso` 由 epoch 反算，
// 库里没存这个字符串（存了会与 `created_at` 有两份真相）。
func depsMetaFromRow(
	id string, createdAt float64, trigger, label, python string, packageCount int,
) DepsSnapshotMeta {
	return DepsSnapshotMeta{
		ID:           id,
		CreatedAt:    createdAt,
		CreatedAtISO: depsISOTime(createdAt),
		Trigger:      trigger,
		Label:        label,
		PackageCount: packageCount,
		Python:       python,
		Storage:      DepsSnapshotStoragePG,
	}
}

// depsISOTime 把 epoch 秒格式化成 UTC ISO 字符串。
func depsISOTime(epoch float64) string {
	if epoch <= 0 {
		return ""
	}
	return time.Unix(int64(epoch), 0).UTC().Format("2006-01-02T15:04:05Z")
}

func depsDeref(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}
