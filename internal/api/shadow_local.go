package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/execwin"
	"github.com/JulyZ0/chiron-desktop/internal/isolation"
)

// 影子模式的本地实现。
//
// 这些操作原先转发到 Python 引擎的 `/v1/internal/shadow/*`。桌面端不再
// 带引擎进程，继续转发会让「影子模式」整块变成 503。这里只依赖
// `internal/isolation` 的策略函数与文件系统/git 命令，保证后台管理
// （列表、清理、根目录检查）和 workbench 顶栏（状态、差异、丢弃）在没有
// 引擎时仍然可用。

// shadowDiffByteLimit 是返回 diff 文本的上限（与 Python 侧一致）。
const shadowDiffByteLimit = 512 * 1024

func shadowLocalVolume(root, source string) isolation.ShadowVolumeInfo {
	return isolation.ProbeShadowVolume(root, source, isolation.ShadowProbeOptions{
		IsWindows: runtime.GOOS == "windows",
		PathExists: func(path string) bool {
			_, err := os.Stat(path)
			return err == nil
		},
	})
}

// shadowLocalMeta 读取项目影子的 meta.json。第二个返回值表示文件是否存在。
func shadowLocalMeta(shadowRoot, projectID string) (map[string]any, bool) {
	if strings.TrimSpace(shadowRoot) == "" || strings.TrimSpace(projectID) == "" {
		return nil, false
	}
	raw, err := os.ReadFile(filepath.Join(ShadowProjectDir(shadowRoot, projectID), shadowMetaFileName))
	if err != nil {
		return nil, false
	}
	var meta map[string]any
	if err := json.Unmarshal(raw, &meta); err != nil || meta == nil {
		return nil, false
	}
	return meta, true
}

func shadowMetaString(meta map[string]any, key string) string {
	if meta == nil {
		return ""
	}
	if value, ok := meta[key].(string); ok {
		return strings.TrimSpace(value)
	}
	return ""
}

func shadowMetaFloat(meta map[string]any, key string) float64 {
	if meta == nil {
		return 0
	}
	switch value := meta[key].(type) {
	case float64:
		return value
	case int64:
		return float64(value)
	case int:
		return float64(value)
	case json.Number:
		parsed, _ := value.Float64()
		return parsed
	}
	return 0
}

func shadowLocalWorktree(shadowRoot, projectID string) string {
	meta, ok := shadowLocalMeta(shadowRoot, projectID)
	if ok {
		if worktree := shadowMetaString(meta, "worktree"); worktree != "" {
			return worktree
		}
	}
	return ShadowWorktree(shadowRoot, projectID, nil)
}

// shadowGitCommand 造一条 git 子进程：Windows 上不弹控制台窗口。
//
// 桌面壳是 GUI 子系统进程、没有控制台，不隐藏的话每趟 git（状态扫描、
// worktree add/remove…）都会在屏幕上闪一个终端窗口。
// stdout/stderr 由各调用点用 .Output()/.CombinedOutput() 收走，不继承控制台。
func shadowGitCommand(ctx context.Context, exe string, args ...string) *exec.Cmd {
	return execwin.Hide(exec.CommandContext(ctx, exe, args...))
}

// shadowLocalChanges 用 git porcelain 扫描 worktree 的未提交改动。
func shadowLocalChanges(ctx context.Context, worktree string) []isolation.ShadowChange {
	if worktree == "" {
		return nil
	}
	if info, err := os.Stat(worktree); err != nil || !info.IsDir() {
		return nil
	}
	git, err := exec.LookPath("git")
	if err != nil {
		return nil
	}
	raw, err := shadowGitCommand(ctx, git, "-C", worktree, "status",
		"--porcelain=v1", "-z", "--untracked-files=all").Output()
	if err != nil {
		return nil
	}
	fields := strings.Split(string(raw), "\x00")
	changes := make([]isolation.ShadowChange, 0, len(fields))
	for index := 0; index < len(fields); index++ {
		entry := fields[index]
		if len(entry) < 4 {
			continue
		}
		code := entry[:2]
		path := strings.TrimSpace(entry[3:])
		if path == "" {
			continue
		}
		kind := isolation.ShadowChangeModified
		switch {
		case code == "??" || strings.Contains(code, "A"):
			kind = isolation.ShadowChangeAdded
		case strings.Contains(code, "D"):
			kind = isolation.ShadowChangeDeleted
		case strings.Contains(code, "R"):
			// rename 的第二个 NUL 段是旧路径，跳过。
			kind = isolation.ShadowChangeAdded
			index++
		}
		changes = append(changes, isolation.ShadowChange{Path: path, Kind: kind})
	}
	sort.Slice(changes, func(left, right int) bool {
		return changes[left].Path < changes[right].Path
	})
	return changes
}

func shadowChangesDict(changes []isolation.ShadowChange) []map[string]any {
	out := make([]map[string]any, 0, len(changes))
	for _, change := range changes {
		out = append(out, map[string]any{
			"path":      change.Path,
			"kind":      change.Kind,
			"tracked":   change.Tracked,
			"sensitive": change.Sensitive,
			"size":      change.Size,
		})
	}
	return out
}

// shadowLocalUsage 汇总影子根下所有项目的用量（对应 `list_shadows`）。
func shadowLocalUsage(ctx context.Context) map[string]any {
	cfg := loadGlobalIsolation(ctx)
	root := strings.TrimSpace(cfg.ShadowRoot)
	volume := shadowLocalVolume(root, "")
	quota := isolation.ShadowQuotaBytes(nil)
	globalQuota := isolation.ShadowGlobalQuotaBytes(nil)
	ttl := isolation.ShadowTTLSeconds(nil)

	entries := make([]isolation.ShadowListEntry, 0)
	for _, projectID := range isolation.ListShadowProjectIDs(root) {
		entry := isolation.ShadowListEntry{ProjectID: projectID}
		dir := ShadowProjectDir(root, projectID)
		entry.SizeBytes = isolation.ShadowDirBytes(dir)
		meta, hasMeta := shadowLocalMeta(root, projectID)
		if hasMeta {
			entry.Worktree = shadowMetaString(meta, "worktree")
			if entry.Worktree == "" {
				entry.Worktree = shadowLocalWorktree(root, projectID)
			}
			entry.RealRoot = shadowMetaString(meta, "root")
			entry.CreatedAt = shadowMetaFloat(meta, "created_at")
			entry.UpdatedAt = shadowMetaFloat(meta, "updated_at")
			worktreeExists := false
			if info, err := os.Stat(entry.Worktree); err == nil && info.IsDir() {
				worktreeExists = true
			}
			changeCount := 0
			scanOK := false
			if worktreeExists {
				changes := shadowLocalChanges(ctx, entry.Worktree)
				changeCount = len(changes)
				scanOK = changes != nil
			}
			entry.Changes = isolation.ResolveShadowChangeCount(scanOK, changeCount)
			entry.State = isolation.DecideShadowState(true, worktreeExists,
				shadowMetaString(meta, "state"), changeCount)
		} else {
			entry.State = isolation.ShadowStateMissing
			entry.Changes = isolation.ShadowUnknownChangeCount
		}
		entries = append(entries, entry)
	}

	summary := isolation.BuildShadowListSummary(root, volume, quota, globalQuota, ttl,
		isolation.BuildShadowList(entries))
	return summary.AsDict()
}

// shadowLocalSweep 回收过期影子（对应 `sweep_shadows`）。
func shadowLocalSweep(ctx context.Context) map[string]any {
	cfg := loadGlobalIsolation(ctx)
	root := strings.TrimSpace(cfg.ShadowRoot)
	ttl := isolation.ShadowTTLSeconds(nil)
	now := float64(time.Now().Unix())

	candidates := make([]isolation.ShadowSweepCandidate, 0)
	dirs := make(map[string]string)
	for _, projectID := range isolation.ListShadowProjectIDs(root) {
		meta, hasMeta := shadowLocalMeta(root, projectID)
		dir := ShadowProjectDir(root, projectID)
		dirs[projectID] = dir
		candidates = append(candidates, isolation.ShadowSweepCandidate{
			ProjectID: projectID,
			HasMeta:   hasMeta,
			State:     shadowMetaString(meta, "state"),
			CreatedAt: shadowMetaFloat(meta, "created_at"),
			UpdatedAt: shadowMetaFloat(meta, "updated_at"),
			SizeBytes: isolation.ShadowDirBytes(dir),
		})
	}

	failed := make(map[string]struct{})
	plan := isolation.PlanShadowSweep(candidates, now, ttl, nil)
	for _, removal := range plan.Removed {
		if err := os.RemoveAll(dirs[removal.ProjectID]); err != nil {
			failed[removal.ProjectID] = struct{}{}
		}
	}
	return isolation.PlanShadowSweep(candidates, now, ttl, failed).AsDict()
}

// shadowLocalConfigCheck 校验影子根并返回卷信息（对应 `shadow/config`）。
func shadowLocalConfigCheck(shadowRoot, projectRoot string) map[string]any {
	root := strings.TrimSpace(shadowRoot)
	if root == "" {
		return map[string]any{"ok": true, "shadow_root": ""}
	}
	problem := isolation.ValidateShadowRoot(root, strings.TrimSpace(projectRoot),
		isolation.DefaultShadowPathResolver())
	if problem != "" {
		return map[string]any{"ok": false, "error": problem}
	}
	clean := filepath.Clean(root)
	volume := shadowLocalVolume(clean, projectRoot)
	return map[string]any{
		"ok":          true,
		"shadow_root": clean,
		"volume":      volume.AsDict(),
	}
}

// shadowLocalStatus 组装一个项目的影子状态（对应 `shadow/status`）。
func shadowLocalStatus(ctx context.Context, loc projectLocator, cfg isolationConfig) map[string]any {
	root := strings.TrimSpace(cfg.ShadowRoot)
	meta, hasMeta := shadowLocalMeta(root, loc.ID)
	worktree := shadowLocalWorktree(root, loc.ID)
	worktreeExists := false
	if info, err := os.Stat(worktree); err == nil && info.IsDir() {
		worktreeExists = true
	}
	changes := []isolation.ShadowChange{}
	if worktreeExists {
		changes = shadowLocalChanges(ctx, worktree)
	}
	counts := isolation.CountShadowChanges(changes)
	sizeBytes := isolation.ShadowDirBytes(ShadowProjectDir(root, loc.ID))
	quota := isolation.ShadowQuotaBytes(nil)

	out := map[string]any{
		"state":             isolation.DecideShadowState(hasMeta, worktreeExists, shadowMetaString(meta, "state"), len(changes)),
		"project_id":        loc.ID,
		"real_root":         loc.RootPath,
		"shadow_root":       root,
		"changes":           counts.AsDict(),
		"change_list":       shadowChangesDict(changes),
		"conflicts":         []string{},
		"size_bytes":        sizeBytes,
		"disk_bytes":        sizeBytes,
		"quota_bytes":       quota,
		"over_quota":        quota > 0 && sizeBytes > quota,
		"volume":            shadowLocalVolume(root, loc.RootPath).AsDict(),
		"workspace_mode":    cfg.WorkspaceMode,
		"network_policy":    cfg.NetworkPolicy,
		"credential_policy": cfg.CredentialPolicy,
		"busy":              false,
	}
	if hasMeta {
		for _, key := range []string{
			"strategy", "base_commit", "base_head", "base_branch",
			"mode", "turn_owner", "created_at", "updated_at",
		} {
			if value, ok := meta[key]; ok {
				out[key] = value
			}
		}
	}
	return out
}

// shadowLocalDiff 返回 worktree 中单个路径的 diff。
func shadowLocalDiff(ctx context.Context, worktree, relative string) map[string]any {
	empty := map[string]any{
		"diff":      "",
		"size":      0,
		"limit":     shadowDiffByteLimit,
		"binary":    false,
		"too_large": false,
	}
	git, err := exec.LookPath("git")
	if err != nil || worktree == "" {
		return empty
	}
	args := []string{"-C", worktree, "diff", "--no-color", "--"}
	if relative != "" {
		args = append(args, relative)
	}
	raw, err := shadowGitCommand(ctx, git, args...).Output()
	if err != nil {
		return empty
	}
	if len(raw) > shadowDiffByteLimit {
		return map[string]any{
			"diff":      "",
			"size":      len(raw),
			"limit":     shadowDiffByteLimit,
			"binary":    false,
			"too_large": true,
		}
	}
	return map[string]any{
		"diff":      string(raw),
		"size":      len(raw),
		"limit":     shadowDiffByteLimit,
		"binary":    bytes.IndexByte(raw, 0) >= 0,
		"too_large": false,
	}
}

// shadowLocalDiscard 删除一个项目的影子目录。
func shadowLocalDiscard(ctx context.Context, loc projectLocator) error {
	root := strings.TrimSpace(loadGlobalIsolation(ctx).ShadowRoot)
	return os.RemoveAll(ShadowProjectDir(root, loc.ID))
}

// shadowLocalRebuild 丢弃旧影子并按当前 HEAD 重建一个 worktree。
//
// 对应 `shadow/rebuild`。影子不存在时这条路径也是创建入口：
// 没有它，workbench 的「重建」按钮会在无引擎时直接 503，影子
// 模式永远起不来。
func shadowLocalRebuild(ctx context.Context, loc projectLocator, shadowRoot string) (map[string]any, error) {
	root := strings.TrimSpace(shadowRoot)
	if root == "" {
		return nil, fmt.Errorf("shadow root is not configured")
	}
	git, err := exec.LookPath("git")
	if err != nil {
		return nil, fmt.Errorf("git is not available")
	}
	projectDir := ShadowProjectDir(root, loc.ID)
	worktree := shadowLocalWorktree(root, loc.ID)
	if worktree == "" {
		return nil, fmt.Errorf("shadow worktree path is empty")
	}

	// **先摘掉旧 worktree 再删目录**：git 的 worktree 记录留在真实仓库里，
	// 不摘掉的话后续 `worktree add` 会报“already registered”。
	_ = shadowGitCommand(ctx, git, "-C", loc.RootPath,
		"worktree", "remove", "--force", worktree).Run()
	_ = shadowGitCommand(ctx, git, "-C", loc.RootPath, "worktree", "prune").Run()
	if err := os.RemoveAll(projectDir); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(worktree), 0o755); err != nil {
		return nil, err
	}
	if output, err := shadowGitCommand(ctx, git, "-C", loc.RootPath,
		"worktree", "add", "--detach", worktree, "HEAD").CombinedOutput(); err != nil {
		return nil, fmt.Errorf("git worktree add: %v: %s", err, strings.TrimSpace(string(output)))
	}

	head := shadowGitOutput(ctx, loc.RootPath, "rev-parse", "HEAD")
	branch := shadowGitOutput(ctx, loc.RootPath, "rev-parse", "--abbrev-ref", "HEAD")
	now := float64(time.Now().Unix())
	meta := map[string]any{
		"project_id":  loc.ID,
		"root":        loc.RootPath,
		"worktree":    worktree,
		"strategy":    "worktree",
		"state":       isolation.ShadowStateReady,
		"mode":        "lazy",
		"base_head":   head,
		"base_commit": head,
		"base_branch": branch,
		"created_at":  now,
		"updated_at":  now,
	}
	raw, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(projectDir, 0o755); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(projectDir, shadowMetaFileName), raw, 0o644); err != nil {
		return nil, err
	}
	return map[string]any{
		"ok":          true,
		"worktree":    worktree,
		"state":       isolation.ShadowStateReady,
		"base_head":   head,
		"base_branch": branch,
	}, nil
}

func shadowGitOutput(ctx context.Context, dir string, args ...string) string {
	git, err := exec.LookPath("git")
	if err != nil {
		return ""
	}
	raw, err := shadowGitCommand(ctx, git, append([]string{"-C", dir}, args...)...).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

// shadowApplyRequest 是一次本地应用请求。
type shadowApplyRequest struct {
	AllowDelete      bool
	Paths            []string
	Force            bool
	CredentialPolicy string
}

// shadowLocalApply 把 worktree 的改动写回真实根。
//
// 对应 `shadow/apply`。决策仍走 `internal/isolation` 的
// `PartitionShadowChanges`：敏感文件按凭据策略跳过、删除需要显式允许、
// 真实文件被改过时算冲突（除非 force）。
//
// **冲突时一个字节都不写**：半应用的影子比不应用更难收拾。
func shadowLocalApply(ctx context.Context, loc projectLocator, shadowRoot string,
	req shadowApplyRequest) (map[string]any, error) {

	root := strings.TrimSpace(shadowRoot)
	if root == "" {
		return nil, fmt.Errorf("shadow root is not configured")
	}
	worktree := shadowLocalWorktree(root, loc.ID)
	changes := isolation.FilterShadowChangesByPaths(
		shadowLocalChanges(ctx, worktree), req.Paths)
	if len(changes) == 0 {
		out := isolation.NewShadowApplyResult().Dict()
		out["ok"] = true
		return out, nil
	}

	meta, _ := shadowLocalMeta(root, loc.ID)
	base := shadowMetaString(meta, "base_commit")
	if base == "" {
		base = shadowMetaString(meta, "base_head")
	}
	isolated := req.CredentialPolicy == CredentialPolicyIsolated

	inputs := make([]isolation.ShadowApplyInput, 0, len(changes))
	for _, change := range changes {
		change.Sensitive = isolation.IsSecretPath(change.Path)
		target, err := isolation.ShadowApplyTarget(loc.RootPath, change.Path)
		if err != nil {
			// 路径越界：按敏感处理，绝不写。
			change.Sensitive = true
			inputs = append(inputs, isolation.ShadowApplyInput{
				Change:             change,
				CredentialIsolated: true,
				AllowDelete:        req.AllowDelete,
				TargetExists:       true,
			})
			continue
		}
		_, statErr := os.Stat(target)
		targetExists := statErr == nil

		baseHas := false
		var matches *bool
		if base != "" {
			if baseline, err := shadowGitBytes(ctx, worktree, "show", base+":"+change.Path); err == nil {
				baseHas = true
				current, readErr := os.ReadFile(target)
				equal := readErr == nil && bytes.Equal(current, baseline)
				matches = &equal
			}
		}
		inputs = append(inputs, isolation.ShadowApplyInput{
			Change:             change,
			CredentialIsolated: isolated,
			AllowDelete:        req.AllowDelete,
			BaseHasEntry:       baseHas,
			TargetExists:       targetExists,
			EntryMatchesTarget: matches,
		})
	}

	result := isolation.PartitionShadowChanges(inputs)
	if req.Force && len(result.Conflicts) > 0 {
		result.Applied = append(result.Applied, result.Conflicts...)
		result.Conflicts = []string{}
	}
	if len(result.Conflicts) > 0 {
		out := result.Dict()
		out["ok"] = false
		out["error"] = "shadow has conflicts"
		return out, nil
	}

	applied := make(map[string]struct{}, len(result.Applied))
	for _, path := range result.Applied {
		applied[path] = struct{}{}
	}
	for _, change := range changes {
		if _, ok := applied[change.Path]; !ok {
			continue
		}
		target, err := isolation.ShadowApplyTarget(loc.RootPath, change.Path)
		if err != nil {
			result.Errors = append(result.Errors, change.Path+": "+err.Error())
			continue
		}
		if change.Kind == isolation.ShadowChangeDeleted {
			if err := os.Remove(target); err != nil && !os.IsNotExist(err) {
				result.Errors = append(result.Errors, change.Path+": "+err.Error())
			}
			continue
		}
		source := filepath.Join(worktree, filepath.FromSlash(change.Path))
		raw, err := os.ReadFile(source)
		if err != nil {
			result.Errors = append(result.Errors, change.Path+": "+err.Error())
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			result.Errors = append(result.Errors, change.Path+": "+err.Error())
			continue
		}
		if err := os.WriteFile(target, raw, 0o644); err != nil {
			result.Errors = append(result.Errors, change.Path+": "+err.Error())
		}
	}

	out := result.Dict()
	out["ok"] = len(result.Errors) == 0
	if len(result.Errors) > 0 {
		out["error"] = "shadow apply had errors"
	}
	return out, nil
}

func shadowGitBytes(ctx context.Context, dir string, args ...string) ([]byte, error) {
	git, err := exec.LookPath("git")
	if err != nil {
		return nil, err
	}
	return shadowGitCommand(ctx, git, append([]string{"-C", dir}, args...)...).Output()
}
