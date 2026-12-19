package scoop

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// holdMarkerName 是 Scoop 记录「该版本已冻结」的标记文件名。
//
// 依据是 Scoop 自身的 hold 实现：在 apps\<app>\<version>\.hold 放一个文件，
// 更新时跳过带标记的版本。这里不自己维护 hold 状态，只读取该文件——
// 否则会出现"我们以为冻结了、scoop 照旧升级"的两套事实。
const holdMarkerName = ".hold"

// VersionCandidate 是一个可被 cleanup 回收的旧版本。
type VersionCandidate struct {
	App     string `json:"app"`
	Version string `json:"version"`
	Size    int64  `json:"size_bytes"`
	// Current 表示这是当前版本。cleanup 用 -k 保留它，列出来只为对照。
	Current bool `json:"current"`
	// Held 表示该版本被 scoop hold 冻结，cleanup 不会删它。
	Held bool `json:"held,omitempty"`
	// Bound 是该版本仍被 workspace 绑定的数量。>0 时整个应用会被跳过。
	Bound int `json:"bound_scopes,omitempty"`
}

// CleanupPlan 是一次 cleanup 的规划结果（dry-run 与执行共用）。
type CleanupPlan struct {
	Candidates []VersionCandidate `json:"candidates"`
	// Skipped 记录「整应用跳过」的原因：应用名 → 原因。
	Skipped map[string]string `json:"skipped,omitempty"`
	// Kept 记录保留的旧版本：应用名@版本 → 原因。
	Kept       map[string]string `json:"kept,omitempty"`
	Notes      []string          `json:"notes,omitempty"`
	FreedBytes int64             `json:"freed_bytes"`
}

// CleanupPlan 扫描 apps 目录，算出可以回收的旧版本。
//
// 两条硬约束：
//  1. 当前版本永远保留（cleanup 走 -k）。
//  2. 被 workspace 绑定的旧版本不能删——`scoop cleanup` 无法按版本排除，
//     所以只要某应用有绑定中的旧版本，**整个应用**跳过并说明原因，
//     避免删掉别人正在用的工具链。
func (s *Service) CleanupPlan(ctx context.Context) (CleanupPlan, error) {
	_ = ctx
	plan := CleanupPlan{Candidates: nil, Skipped: map[string]string{}, Kept: map[string]string{}}
	entries, err := readDirNames(s.Config.AppsDir())
	if err != nil {
		if os.IsNotExist(err) {
			plan.Notes = append(plan.Notes, "还没有安装任何应用：先初始化并安装")
			return plan, nil
		}
		return plan, err
	}

	for _, name := range entries {
		if strings.HasPrefix(name, ".") {
			continue
		}
		versions, err := readDirNames(filepath.Join(s.Config.AppsDir(), name))
		if err != nil {
			continue
		}
		current, currentErr := s.currentVersion(name)
		var all []VersionCandidate
		for _, version := range versions {
			if strings.EqualFold(version, "current") || strings.HasPrefix(version, ".") {
				continue
			}
			root := filepath.Join(s.Config.AppsDir(), name, version)
			candidate := VersionCandidate{
				App:     name,
				Version: version,
				Size:    dirSize(root),
				Current: currentErr == nil && version == current,
				Held:    fileExists(filepath.Join(root, holdMarkerName)),
			}
			if s.Runtime != nil && !candidate.Current {
				if count, countErr := s.Runtime.BindingCount(ctx, name, version); countErr == nil {
					candidate.Bound = count
				}
			}
			all = append(all, candidate)
		}
		// 有绑定中的旧版本就整应用跳过：`scoop cleanup` 无法按版本排除，
		// 硬删会让绑定它的 workspace 直接失效。
		if reason := boundSkipReason(all); reason != "" {
			plan.Skipped[name] = reason
			continue
		}
		for _, candidate := range all {
			if !candidate.Current && candidate.Held {
				plan.Kept[candidate.App+"@"+candidate.Version] = "该版本被 scoop hold 冻结，cleanup 不会删除"
			}
			plan.Candidates = append(plan.Candidates, candidate)
		}
	}

	// 只有非当前、非冻结的版本会被真正删除，回收量按它们算。
	for _, candidate := range plan.Candidates {
		if !candidate.Current && !candidate.Held {
			plan.FreedBytes += candidate.Size
		}
	}
	if len(plan.Skipped) > 0 {
		plan.Notes = append(plan.Notes, "部分应用被跳过：删旧版本会让绑定它的 workspace 失效")
	}
	if len(plan.Kept) > 0 {
		plan.Notes = append(plan.Notes, "部分版本被 scoop hold 冻结，不在回收范围内")
	}
	return plan, nil
}

// boundSkipReason 判断一个应用是否必须整应用跳过（某个非当前版本仍被绑定）。
func boundSkipReason(candidates []VersionCandidate) string {
	for _, candidate := range candidates {
		if !candidate.Current && candidate.Bound > 0 {
			return fmt.Sprintf("%s@%s 仍被 %d 个 workspace 绑定，cleanup 无法只跳过单个版本",
				candidate.App, candidate.Version, candidate.Bound)
		}
	}
	return ""
}

// Cleanup 执行 scoop cleanup，返回实际被删除的版本。
//
// app 为空表示清理全部应用。执行前后各扫描一次磁盘，用差集报告"真删了什么"，
// 不拿命令输出当结论（scoop 的输出格式不稳定）。
func (s *Service) Cleanup(ctx context.Context, app string) ([]VersionCandidate, CleanupPlan, error) {
	if !fileExists(s.Config.ScoopPS1()) {
		return nil, CleanupPlan{}, fmt.Errorf("%w: 先调用 bootstrap", ErrNotBootstrapped)
	}
	if app != "" {
		if err := validateAppName(app); err != nil {
			return nil, CleanupPlan{}, err
		}
	}
	gitPath, err := findGit(s.Config)
	if err != nil {
		return nil, CleanupPlan{}, err
	}

	release, ok := s.Locks.TryLock(globalLockKey)
	if !ok {
		return nil, CleanupPlan{}, fmt.Errorf("%w: 另一个 scoop 操作正在进行", ErrLocked)
	}
	defer release()

	before, err := s.CleanupPlan(ctx)
	if err != nil {
		return nil, CleanupPlan{}, err
	}

	target := app
	if target == "" {
		target = "*"
	}
	// -k 保留当前版本：不加的话 scoop 会按"最近安装"判断，可能删掉正在用的那个。
	if _, err := s.Runner.Exec(ctx,
		scoopScript(s.Config.ScoopPS1(), "cleanup", target, "-k"), s.runnerEnv(gitPath)); err != nil {
		return nil, before, err
	}

	after, err := s.CleanupPlan(ctx)
	if err != nil {
		return nil, before, err
	}
	return diffRemoved(before.Candidates, after.Candidates, after.Skipped, app), after, nil
}

// diffRemoved 返回执行前存在、执行后消失的版本。
//
// skipped 是执行后新出现的"整应用跳过"集合：这些应用的版本目录仍在，
// 只是没进候选清单，不能算被删掉。
func diffRemoved(before, after []VersionCandidate, skipped map[string]string, app string) []VersionCandidate {
	alive := make(map[string]struct{}, len(after))
	for _, candidate := range after {
		alive[candidate.App+"@"+candidate.Version] = struct{}{}
	}
	var removed []VersionCandidate
	for _, candidate := range before {
		if candidate.Current || candidate.Held {
			continue
		}
		if app != "" && candidate.App != app {
			continue
		}
		if _, ok := skipped[candidate.App]; ok {
			continue
		}
		if _, ok := alive[candidate.App+"@"+candidate.Version]; ok {
			continue
		}
		removed = append(removed, candidate)
	}
	return removed
}

// HoldState 是 hold/unhold 的结果。
type HoldState struct {
	App    string   `json:"app"`
	Held   bool     `json:"held"`
	HeldIn []string `json:"held_versions"`
	// Verified 表示命令执行后确实读到了/读不到 hold 标记。
	// false 时说明 scoop 的标记位置与预期不符，需要人工确认。
	Verified bool     `json:"verified"`
	Notes    []string `json:"notes,omitempty"`
}

// SetHold 冻结或解冻一个应用。
//
// 只做一件事：跑 scoop hold/unhold，然后把磁盘上的真实标记读回来报告。
// 不把命令的成功退出码当作"冻结生效"的证据——标记没落盘就是没生效。
func (s *Service) SetHold(ctx context.Context, app string, held bool) (HoldState, error) {
	if !fileExists(s.Config.ScoopPS1()) {
		return HoldState{}, fmt.Errorf("%w: 先调用 bootstrap", ErrNotBootstrapped)
	}
	if err := validateAppName(app); err != nil {
		return HoldState{}, err
	}
	gitPath, err := findGit(s.Config)
	if err != nil {
		return HoldState{}, err
	}
	if _, err := os.Stat(filepath.Join(s.Config.AppsDir(), app)); err != nil {
		return HoldState{}, fmt.Errorf("%w: %s", ErrAppNotFound, app)
	}

	release, ok := s.Locks.TryLock(globalLockKey)
	if !ok {
		return HoldState{}, fmt.Errorf("%w: 另一个 scoop 操作正在进行", ErrLocked)
	}
	defer release()

	command := "hold"
	if !held {
		command = "unhold"
	}
	if _, err := s.Runner.Exec(ctx,
		scoopScript(s.Config.ScoopPS1(), command, app), s.runnerEnv(gitPath)); err != nil {
		return HoldState{}, err
	}

	heldVersions := s.heldVersions(app)
	state := HoldState{App: app, Held: len(heldVersions) > 0, HeldIn: heldVersions}
	switch {
	case held && state.Held:
		state.Verified = true
	case !held && !state.Held:
		state.Verified = true
	case held && !state.Held:
		state.Notes = append(state.Notes,
			"scoop hold 返回成功，但没找到 "+holdMarkerName+" 标记：可能该 Scoop 版本用别的方式记录冻结，请人工确认")
	default:
		state.Notes = append(state.Notes, "scoop unhold 返回成功，但仍有版本带 "+holdMarkerName+" 标记")
	}
	return state, nil
}

// heldVersions 返回某个应用下带 hold 标记的版本。
func (s *Service) heldVersions(app string) []string {
	versions, err := readDirNames(filepath.Join(s.Config.AppsDir(), app))
	if err != nil {
		return nil
	}
	var held []string
	for _, version := range versions {
		if strings.EqualFold(version, "current") || strings.HasPrefix(version, ".") {
			continue
		}
		if fileExists(filepath.Join(s.Config.AppsDir(), app, version, holdMarkerName)) {
			held = append(held, version)
		}
	}
	return held
}
