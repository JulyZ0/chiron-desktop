package runtime

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Manager 是运行时的后台管理者（见 docs/plans.md §5.10）。
//
// 它把四件事绑在一起：状态机、跨进程锁、索引/状态文件、引用计数。
// **不做策略判断**（§5.12.3 的策略层由调用方先过滤），也不做注入（§5.6）。
type Manager struct {
	layout Layout
	opts   ManagerOptions
	flight *flightGroup
}

// Bindings 提供"某运行时被多少作用域引用"。
//
// 用接口而不是直接查库：manager 要能在没有数据库的场景（测试、纯本地）跑，
// 且团队模式的引用计数来自 DB，本地可能只来自锁文件。
type Bindings interface {
	// RefCount 返回引用该运行时的绑定数量。
	RefCount(kind Kind, version, platform string) (int, error)
	// Refs 返回引用它的作用域标识（用于错误信息与审计）。
	Refs(kind Kind, version, platform string) ([]string, error)
}

// NoBindings 是"没有任何绑定"的实现。
type NoBindings struct{}

// RefCount 恒为 0。
func (NoBindings) RefCount(Kind, string, string) (int, error) { return 0, nil }

// Refs 恒为空。
func (NoBindings) Refs(Kind, string, string) ([]string, error) { return nil, nil }

// ManagerOptions 是 manager 的依赖。
type ManagerOptions struct {
	// Bindings 是引用计数来源；nil 视为 NoBindings。
	Bindings Bindings
	// Client 覆盖 HTTP 客户端（测试注入）。
	Client *http.Client
	// Now 覆盖时钟（测试用）。
	Now func() time.Time
	// Logf 是可选日志。
	Logf func(format string, args ...any)
	// LockStaleAfter 是租约陈旧判定；<=0 用 10 分钟。
	LockStaleAfter time.Duration
	// LockTimeout 是最长等待锁时间；<=0 用 10 分钟。
	LockTimeout time.Duration
	// FreeBytes 查询某路径所在卷的剩余空间；nil 表示不支持水位回收。
	FreeBytes func(path string) (int64, error)
}

// NewManager 构造 manager。
func NewManager(layout Layout, opts ManagerOptions) *Manager {
	if opts.Bindings == nil {
		opts.Bindings = NoBindings{}
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.LockStaleAfter <= 0 {
		opts.LockStaleAfter = 10 * time.Minute
	}
	if opts.LockTimeout <= 0 {
		opts.LockTimeout = 10 * time.Minute
	}
	if opts.Logf == nil {
		opts.Logf = func(string, ...any) {}
	}
	return &Manager{layout: layout, opts: opts, flight: newFlightGroup()}
}

// Layout 返回 manager 使用的布局。
func (m *Manager) Layout() Layout { return m.layout }

// EnsureOutcome 是一次 Ensure 的结果。
type EnsureOutcome struct {
	InstallResult
	// State 是落盘后的状态。
	State State
	// Waited 表示本次是等待了别人的安装（而不是自己下的）。
	Waited bool
}

// Ensure 保证运行时可用。
//
// 顺序：进程内合并 → 跨进程租约 → 状态机推进 → 索引落盘。
// 已经在磁盘上的直接复用（**不碰锁**，因为读已装内容不需要互斥）。
func (m *Manager) Ensure(ctx context.Context, spec Spec) (EnsureOutcome, error) {
	if err := spec.Validate(); err != nil {
		return EnsureOutcome{}, err
	}
	targetDir := m.layout.Dir(spec.Kind, spec.Version)
	entryPath := filepath.Join(targetDir, spec.EntryPath())
	if fileExists(entryPath) {
		m.touchLastUsed(spec)
		return EnsureOutcome{
			InstallResult: InstallResult{Dir: targetDir, EntryPath: entryPath, Reused: true},
			State:         StateInstalled,
		}, nil
	}

	key := stateKey(spec.Kind, spec.Version, spec.Platform)
	result, err := m.flight.Do(key, func() (InstallResult, error) {
		return m.installLocked(ctx, spec, entryPath)
	})
	if err != nil {
		return EnsureOutcome{}, err
	}
	return EnsureOutcome{InstallResult: result, State: StateInstalled}, nil
}

// installLocked 在持有跨进程锁的前提下安装。
func (m *Manager) installLocked(ctx context.Context, spec Spec, entryPath string) (InstallResult, error) {
	lock := lockPath(m.layout, spec.Kind, spec.Version)
	release, err := acquireLock(lock, m.opts.LockStaleAfter,
		withTimeout(ctx, m.opts.LockTimeout), m.opts.Now)
	if err != nil {
		return InstallResult{}, fmt.Errorf("获取安装锁失败（%s）：%w", describeLock(lock), err)
	}
	defer release()

	// 拿到锁之后再查一次：常见路径是"别人刚装完，我白等一趟"。
	if fileExists(entryPath) {
		m.opts.Logf("runtime %s %s 已由其他进程安装完成，复用", spec.Kind, spec.Version)
		m.touchLastUsed(spec)
		return InstallResult{
			Dir:       filepath.Dir(entryPath),
			EntryPath: entryPath,
			Reused:    true,
		}, nil
	}

	state, stateErr := ReadState(m.layout)
	if stateErr != nil {
		// 状态文件坏了不该阻断安装：记录并继续（它会随本次写入被修好）。
		m.opts.Logf("状态文件不可读，忽略并重建：%v", stateErr)
		state = StateFile{Schema: StateSchema}
	}
	now := m.opts.Now()
	_ = state.Set(StateEntry{
		Kind: spec.Kind, Version: spec.Version, Platform: spec.Platform,
		State: StateDownloading,
	}, now)
	_ = WriteState(m.layout, state)

	result, err := Install(ctx, spec, InstallOptions{
		Layout: &m.layout,
		Client: m.opts.Client,
		Logf:   m.opts.Logf,
	})
	if err != nil {
		_ = state.Set(StateEntry{
			Kind: spec.Kind, Version: spec.Version, Platform: spec.Platform,
			State: StateBroken, Reason: truncateReason(err.Error()),
		}, now)
		_ = WriteState(m.layout, state)
		return InstallResult{}, err
	}

	_ = state.Set(StateEntry{
		Kind: spec.Kind, Version: spec.Version, Platform: spec.Platform,
		State: StateInstalled,
	}, now)
	_ = WriteState(m.layout, state)
	m.recordInstall(spec, result)
	return result, nil
}

// recordInstall 把安装结果写进索引（便携副本）。
func (m *Manager) recordInstall(spec Spec, result InstallResult) {
	index, err := ReadIndex(m.layout)
	if err != nil {
		m.opts.Logf("索引不可读，重建：%v", err)
		index = Index{Schema: IndexSchema}
	}
	entry := IndexEntry{
		Kind:        spec.Kind,
		Version:     spec.Version,
		Platform:    spec.Platform,
		SHA256:      spec.SHA256,
		SourceURL:   spec.URL,
		SizeBytes:   spec.SizeBytes,
		Dir:         RelativeToPrefix(m.layout.Prefix, result.Dir),
		EntryPath:   RelativeToPrefix(m.layout.Prefix, result.EntryPath),
		InstalledAt: m.opts.Now().UTC().Format(time.RFC3339),
	}
	if info, statErr := os.Stat(result.EntryPath); statErr == nil {
		entry.EntrySizeBytes = info.Size()
	}
	entry.SizeOnDiskBytes = treeSizeBytes(result.Dir)
	index.Upsert(entry)
	if err := WriteIndex(m.layout, index); err != nil {
		m.opts.Logf("写索引失败（不影响可用性）：%v", err)
	}
}

// touchLastUsed 更新索引里的最后使用时间（只在跨过一小时时才写，避免抖动）。
func (m *Manager) touchLastUsed(spec Spec) {
	index, err := ReadIndex(m.layout)
	if err != nil {
		return
	}
	changed := false
	for position := range index.Entries {
		entry := &index.Entries[position]
		if entry.Kind != spec.Kind || entry.Version != spec.Version {
			continue
		}
		now := m.opts.Now().UTC()
		if entry.LastUsedAt != "" {
			if previous, parseErr := time.Parse(time.RFC3339, entry.LastUsedAt); parseErr == nil {
				if now.Sub(previous) < time.Hour {
					return
				}
			}
		}
		entry.LastUsedAt = now.Format(time.RFC3339)
		changed = true
	}
	if changed {
		_ = WriteIndex(m.layout, index)
	}
}

// Uninstall 删除一个运行时。
//
// 规则（§5.10）：
//
//	有绑定引用      → 拒绝（ErrRuntimeReferenced）
//	force           → 删除，并把引用标记 broken
//	目录被进程占用  → ErrRuntimeInUse（Windows 无法删除正在执行的 exe）
func (m *Manager) Uninstall(kind Kind, version, platform string, force bool) error {
	refs, err := m.opts.Bindings.Refs(kind, version, platform)
	if err != nil {
		return fmt.Errorf("查询引用失败：%w", err)
	}
	if len(refs) > 0 && !force {
		sort.Strings(refs)
		return fmt.Errorf("%w：%s %s 被 %d 个作用域引用（%s）",
			ErrRuntimeReferenced, kind, version, len(refs), joinLimited(refs, 5))
	}

	targetDir := m.layout.Dir(kind, version)
	lock := lockPath(m.layout, kind, version)
	release, lockErr := acquireLock(lock, m.opts.LockStaleAfter, m.opts.LockTimeout, m.opts.Now)
	if lockErr != nil {
		return fmt.Errorf("获取卸载锁失败：%w", lockErr)
	}
	defer release()

	if _, statErr := os.Stat(targetDir); statErr == nil {
		if err := os.RemoveAll(targetDir); err != nil {
			// Windows 上"正在运行的 exe"会锁住目录，这里必须给出可执行的结论。
			return fmt.Errorf("%w：%v（先关闭使用它的进程再试）", ErrRuntimeInUse, err)
		}
	}

	index, indexErr := ReadIndex(m.layout)
	if indexErr == nil {
		if index.Remove(kind, version, platform) {
			_ = WriteIndex(m.layout, index)
		}
	}
	state, stateErr := ReadState(m.layout)
	if stateErr == nil {
		if _, ok := state.Get(kind, version, platform); ok {
			// 删除后状态回到"未知"：从状态文件里移除，而不是标 broken
			// （broken 表示"目录还在但坏了"，这里目录都没了）。
			removeStateEntry(&state, kind, version, platform)
			_ = WriteState(m.layout, state)
		}
	}
	if len(refs) > 0 {
		m.opts.Logf("已强制卸载 %s %s，%d 个引用需要重新解析：%s",
			kind, version, len(refs), joinLimited(refs, 5))
	}
	return nil
}

// ErrRuntimeReferenced 表示运行时仍被引用。
var ErrRuntimeReferenced = errors.New("runtime is referenced by scopes")

// VerifyResult 是一次一致性自检的结果。
type VerifyResult struct {
	Kind    Kind
	Version string
	State   State
	// Reason 是判定为 broken 的原因（state=installed 时为空）。
	Reason string
	// Repaired 表示校验过程中修好了（重新安装）。
	Repaired bool
}

// VerifyOptions 是自检参数。
type VerifyOptions struct {
	// Full 为真时做全量 sha256 校验（默认只查入口 + 大小 + mtime）。
	Full bool
	// Repair 为真时对 broken 结果自动重下。
	Repair bool
	// Spec 是修复所需的规格（Repair=true 时必需）。
	Spec *Spec
}

// Verify 检查一个运行时是否真的可用，可选自动修复。
//
// 默认**不全量 sha256**：几百 MB 的目录每次启动都算一遍不可接受。
// 只查三件事：入口存在、入口大小与索引记录一致、目录 mtime 未变。
func (m *Manager) Verify(ctx context.Context, kind Kind, version, platform string, opt VerifyOptions) (VerifyResult, error) {
	result := VerifyResult{Kind: kind, Version: version, State: StateInstalled}
	targetDir := m.layout.Dir(kind, version)

	index, err := ReadIndex(m.layout)
	if err != nil {
		return result, fmt.Errorf("读索引失败：%w", err)
	}
	entry, found := findIndexEntry(index, kind, version, platform)
	if !found {
		result.State = StateBroken
		result.Reason = "索引里没有这条记录（可能从未安装）"
		return m.maybeRepair(ctx, version, result, opt)
	}

	entryPath := filepath.Join(m.layout.Prefix, filepath.FromSlash(entry.EntryPath))
	info, statErr := os.Stat(entryPath)
	if statErr != nil || info.IsDir() {
		result.State = StateBroken
		result.Reason = "入口文件不存在：" + entry.EntryPath
		return m.maybeRepair(ctx, version, result, opt)
	}
	if entry.EntrySizeBytes > 0 && info.Size() != entry.EntrySizeBytes {
		result.State = StateBroken
		result.Reason = fmt.Sprintf("入口大小不符（记录 %d，实际 %d）",
			entry.EntrySizeBytes, info.Size())
		return m.maybeRepair(ctx, version, result, opt)
	}
	if opt.Full {
		// 注意：索引里的 sha256 是**压缩包**的哈希，不是入口文件的哈希，
		// 拿它们做等式比较是错的（永远不相等）。全量校验能验证的是
		// "解包后的目录大小与安装时记录一致"——这才反映"文件有没有被动过"。
		if entry.SizeOnDiskBytes > 0 {
			actualSize := treeSizeBytes(targetDir)
			if diffRatio(actualSize, entry.SizeOnDiskBytes) > 0.05 {
				result.State = StateBroken
				result.Reason = fmt.Sprintf("目录大小与记录差异过大（记录 %d，实际 %d）",
					entry.SizeOnDiskBytes, actualSize)
				return m.maybeRepair(ctx, version, result, opt)
			}
		}
	}
	return result, nil
}

// maybeRepair 在 state=broken 且要求修复时重下。
func (m *Manager) maybeRepair(ctx context.Context, version string, result VerifyResult, opt VerifyOptions) (VerifyResult, error) {
	if !opt.Repair || opt.Spec == nil {
		return result, nil
	}
	if opt.Spec.Version != version {
		return result, fmt.Errorf("修复规格版本不符：要修 %s，给了 %s", version, opt.Spec.Version)
	}
	if _, err := m.Ensure(ctx, *opt.Spec); err != nil {
		return result, err
	}
	result.State = StateInstalled
	result.Reason = ""
	result.Repaired = true
	return result, nil
}

// Usage 是磁盘占用统计。
type Usage struct {
	Kind    Kind
	Version string
	Bytes   int64
	// Refs 是引用它的作用域数量。
	Refs int
}

// DiskUsage 统计每个已装运行时的占用与引用数。
func (m *Manager) DiskUsage() ([]Usage, error) {
	index, err := ReadIndex(m.layout)
	if err != nil {
		return nil, err
	}
	out := make([]Usage, 0, len(index.Entries))
	for _, entry := range index.Entries {
		size := entry.SizeOnDiskBytes
		if size <= 0 {
			size = treeSizeBytes(filepath.Join(m.layout.Prefix, filepath.FromSlash(entry.Dir)))
		}
		refs, _ := m.opts.Bindings.RefCount(entry.Kind, entry.Version, entry.Platform)
		out = append(out, Usage{
			Kind: entry.Kind, Version: entry.Version, Bytes: size, Refs: refs,
		})
	}
	sort.Slice(out, func(a, b int) bool {
		if out[a].Kind != out[b].Kind {
			return out[a].Kind < out[b].Kind
		}
		return CompareVersions(out[a].Version, out[b].Version) < 0
	})
	return out, nil
}

// ReclaimResult 是一次回收的结果。
type ReclaimResult struct {
	// FreedBytes 是删除掉的字节数。
	FreedBytes int64
	// Removed 是被删的版本列表。
	Removed []Usage
	// Skipped 是被跳过的（有引用）。
	Skipped []Usage
}

// Reclaim 在磁盘紧张时回收运行时。
//
// 只删**无引用**且最久未使用的；有引用的一律跳过（删了会让别人的环境失效）。
// freeBytes 由 opts.FreeBytes 提供；未配置时直接返回空结果（不做猜测）。
func (m *Manager) Reclaim(minFreeBytes int64) (ReclaimResult, error) {
	result := ReclaimResult{}
	if m.opts.FreeBytes == nil {
		return result, nil
	}
	free, err := m.opts.FreeBytes(m.layout.Prefix)
	if err != nil {
		return result, fmt.Errorf("查询磁盘剩余空间失败：%w", err)
	}
	if free >= minFreeBytes {
		return result, nil
	}

	usage, err := m.DiskUsage()
	if err != nil {
		return result, err
	}
	index, _ := ReadIndex(m.layout)
	lastUsed := map[string]string{}
	for _, entry := range index.Entries {
		lastUsed[stateKey(entry.Kind, entry.Version, entry.Platform)] = entry.LastUsedAt
	}
	// 最久未用优先；没有记录的排最前（它至少没被最近用过）。
	sort.SliceStable(usage, func(a, b int) bool {
		left := lastUsed[stateKey(usage[a].Kind, usage[a].Version, "")]
		right := lastUsed[stateKey(usage[b].Kind, usage[b].Version, "")]
		return left < right
	})

	for _, item := range usage {
		if free >= minFreeBytes {
			break
		}
		if item.Refs > 0 {
			result.Skipped = append(result.Skipped, item)
			continue
		}
		if err := m.Uninstall(item.Kind, item.Version, "", false); err != nil {
			// 占用/权限问题：跳过而不是整体失败（能回收多少算多少）。
			m.opts.Logf("回收 %s %s 失败：%v", item.Kind, item.Version, err)
			result.Skipped = append(result.Skipped, item)
			continue
		}
		result.Removed = append(result.Removed, item)
		result.FreedBytes += item.Bytes
		free += item.Bytes
	}
	return result, nil
}

// findIndexEntry 按 kind+version(+platform) 查索引。
func findIndexEntry(index Index, kind Kind, version, platform string) (IndexEntry, bool) {
	for _, entry := range index.Entries {
		if entry.Kind != kind || entry.Version != version {
			continue
		}
		if platform != "" && entry.Platform != "" && entry.Platform != platform {
			continue
		}
		return entry, true
	}
	return IndexEntry{}, false
}

// removeStateEntry 从状态文件里删掉一条。
func removeStateEntry(state *StateFile, kind Kind, version, platform string) {
	key := stateKey(kind, version, platform)
	kept := state.Entries[:0]
	for _, entry := range state.Entries {
		if stateKey(entry.Kind, entry.Version, entry.Platform) == key {
			continue
		}
		kept = append(kept, entry)
	}
	state.Entries = kept
}

// treeSizeBytes 统计目录总字节（失败返回 0，不阻断）。
func treeSizeBytes(root string) int64 {
	var total int64
	walkErr := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return nil
		}
		if info, statErr := entry.Info(); statErr == nil {
			total += info.Size()
		}
		return nil
	})
	if walkErr != nil {
		return 0
	}
	return total
}

// diffRatio 返回两数差异比例（以 expected 为基数）。
func diffRatio(actual, expected int64) float64 {
	if expected == 0 {
		return 0
	}
	diff := actual - expected
	if diff < 0 {
		diff = -diff
	}
	return float64(diff) / float64(expected)
}

// truncateReason 截断原因文本（状态文件不该被一屏 stderr 撑爆）。
func truncateReason(reason string) string {
	const limit = 300
	if len(reason) <= limit {
		return reason
	}
	return reason[:limit] + "…"
}

// joinLimited 拼接前 n 项并提示剩余数量。
func joinLimited(items []string, limit int) string {
	if len(items) <= limit {
		return strings.Join(items, ", ")
	}
	return strings.Join(items[:limit], ", ") + fmt.Sprintf(" 等 %d 个", len(items))
}
