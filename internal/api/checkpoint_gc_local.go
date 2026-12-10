package api

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/agent"
	"github.com/JulyZ0/chiron-desktop/internal/db"
)

// 检查点 GC 的 Go 实现（P7-3）。
//
// 决策与文件操作**早就在** `internal/agent/checkpointgc.go`
// （`ExecuteCheckpointGc` / `GcCheckpointPatches` / `ClampRetentionDays`），
// 本轮补的是「谁过期了」这件事——只有数据库知道。
//
// 一条硬规则：**读不到引用集就拒绝删除**。引用集是「哪些 sha 还被
// checkpoint 引着」，读不到就删等于按天随机清库。Python 侧同样是 503。
const (
	// checkpointGcMaxRoots 与 Python 的 MAX_GC_ROOTS 一致。
	checkpointGcMaxRoots = 200
	// checkpointGcStateDirEnv 覆盖状态目录（与 Python 同名）。
	checkpointGcStateDirEnv = "CHIRON_CHECKPOINT_STATE_DIR"
)

// checkpointStateDir 返回检查点状态目录。
//
// 解析顺序与 Python `checkpoint_state_dir()` 一致：环境变量 →
// LOCALAPPDATA/chiron/checkpoints → XDG_STATE_HOME → HOME/.local/state →
// 临时目录。**必须与 Python 解析到同一个目录**，否则迁移期两边各删各的。
func checkpointStateDir() string {
	if env := strings.TrimSpace(os.Getenv(checkpointGcStateDirEnv)); env != "" {
		return env
	}
	if local := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); local != "" {
		return filepath.Join(local, "chiron", "checkpoints")
	}
	if xdg := strings.TrimSpace(os.Getenv("XDG_STATE_HOME")); xdg != "" {
		return filepath.Join(xdg, "chiron", "checkpoints")
	}
	if runtime.GOOS != "windows" {
		if home := strings.TrimSpace(os.Getenv("HOME")); home != "" {
			return filepath.Join(home, ".local", "state", "chiron", "checkpoints")
		}
	}
	return filepath.Join(os.TempDir(), "chiron-checkpoints")
}

// checkpointGcRequest 对应 Python 的 GcRequest。
type checkpointGcRequest struct {
	Root          string   `json:"root"`
	Roots         []string `json:"roots"`
	RetentionDays any      `json:"retention_days"`
	DryRun        *bool    `json:"dry_run"`
	PruneRefs     bool     `json:"prune_refs"`
}

// checkpointReferenceSets 读「还活着的 sha」与「库里出现过的 sha」。
//
// 两条 SQL 与 Python `_reference_sets` 一致：live 是 join 过 checkpoint 的，
// every 是所有登记过的。前者决定能不能删，后者判断是不是孤儿。
func checkpointReferenceSets(ctx context.Context) (map[string]bool, map[string]bool, error) {
	if db.GlobalDBManager == nil {
		return nil, nil, errCheckpointDBUnavailable
	}
	liveRows, err := db.GlobalDBManager.FetchAll(ctx, `SELECT DISTINCT u.sha256 AS sha256
	         FROM checkpoint_untracked u
	         JOIN project_checkpoints c ON c.id = u.checkpoint_id
	       UNION
	       SELECT DISTINCT r.sha256 AS sha256
	         FROM checkpoint_raw_files r
	         JOIN project_checkpoints c ON c.id = r.checkpoint_id`)
	if err != nil {
		return nil, nil, err
	}
	everyRows, err := db.GlobalDBManager.FetchAll(ctx, `SELECT DISTINCT sha256 FROM checkpoint_untracked
	       UNION
	       SELECT DISTINCT sha256 FROM checkpoint_raw_files`)
	if err != nil {
		return nil, nil, err
	}

	live := map[string]bool{}
	for _, row := range liveRows {
		if sha := strings.TrimSpace(gcStringField(row, "sha256")); sha != "" {
			live[sha] = true
		}
	}
	every := map[string]bool{}
	for _, row := range everyRows {
		if sha := strings.TrimSpace(gcStringField(row, "sha256")); sha != "" {
			every[sha] = true
		}
	}
	return live, every, nil
}

// CheckpointGcLocal 跑一次 GC 并返回对外形状。
//
// 返回值与 Python 的 `/v1/internal/checkpoints/gc` 对齐：
// report 的字段 + `retention_days` + `patches_scanned/deleted/freed_bytes`。
func CheckpointGcLocal(ctx context.Context, body checkpointGcRequest) (map[string]any, int, string) {
	rawRoots := make([]string, 0, len(body.Roots)+1)
	if strings.TrimSpace(body.Root) != "" {
		rawRoots = append(rawRoots, strings.TrimSpace(body.Root))
	}
	for _, raw := range body.Roots {
		if strings.TrimSpace(raw) != "" {
			rawRoots = append(rawRoots, strings.TrimSpace(raw))
		}
	}
	if len(rawRoots) > checkpointGcMaxRoots {
		return nil, http.StatusBadRequest, "too many roots"
	}
	roots := make([]string, 0, len(rawRoots))
	for _, raw := range rawRoots {
		if info, err := os.Stat(raw); err == nil && info.IsDir() {
			if abs, absErr := filepath.Abs(raw); absErr == nil {
				roots = append(roots, abs)
			}
		}
	}

	live, every, err := checkpointReferenceSets(ctx)
	if err != nil {
		// **读不到引用集就不许删**——这是本轮最要紧的一条。
		return nil, http.StatusServiceUnavailable,
			"database unavailable; gc aborted (refusing to delete without reference set)"
	}

	retention := agent.ClampRetentionDays(body.RetentionDays)
	dryRun := true
	if body.DryRun != nil {
		dryRun = *body.DryRun
	}
	stateDir := checkpointStateDir()

	report := agent.ExecuteCheckpointGc(agent.CheckpointGcExecuteInput{
		StoreRoot:       filepath.Join(stateDir, "untracked"),
		Referenced:      keysOf(live),
		ManifestDigests: keysOf(every),
		RetentionDays:   retention,
		DryRun:          dryRun,
	})

	out := report.AsDict()
	out["retention_days"] = retention

	patchReport := agent.GcCheckpointPatches(filepath.Join(stateDir, "patches"),
		retention, dryRun, 0)
	out["patches_scanned"] = patchReport.Scanned
	out["patches_deleted"] = patchReport.Deleted
	out["patches_freed_bytes"] = patchReport.FreedBytes

	if body.PruneRefs {
		// **本版不清理 ref**：需要遍历 git 仓库的 refs 并逐条删除，
		// 属于 git 层的能力，等影子仓库/引用清理一起做。
		// 显式回一个标记，而不是假装成功。
		out["refs_prune_error"] = "ref prune not implemented in Go yet"
	}
	return out, http.StatusOK, ""
}

// checkpointGcError 是「数据库不可用」的统一错误。
var errCheckpointDBUnavailable = &checkpointGcDBError{}

type checkpointGcDBError struct{}

func (e *checkpointGcDBError) Error() string { return "database unavailable" }

// keysOf 把集合转成排好序的切片（agent 侧要求确定性输入）。
func keysOf(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for key := range set {
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}

// gcStringField 从 DB 行里取字符串（兼容 []byte 与 nil）。
func gcStringField(row map[string]interface{}, key string) string {
	value, ok := row[key]
	if !ok || value == nil {
		return ""
	}
	switch typed := value.(type) {
	case string:
		return typed
	case []byte:
		return string(typed)
	default:
		return ""
	}
}
