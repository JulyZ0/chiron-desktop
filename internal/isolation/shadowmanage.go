package isolation

import (
	"fmt"
	"sort"
)

// 影子管理的常量。对应 shadow/manager.py:140-141。
const (
	// ShadowSweepIntervalSeconds 是自动清扫的最小间隔。
	//
	// **3600 秒**：清扫要遍历所有项目目录并统计体积，代价不低。
	// 每小时一次足够让过期影子及时消失，而每次创建都扫会让
	// 创建变慢。
	ShadowSweepIntervalSeconds = 3600.0
	// ShadowLazyModeFull 是「全量」模式。
	ShadowLazyModeFull = "full"
	// ShadowLazyModeLazy 是懒加载模式。
	ShadowLazyModeLazy = "lazy"
	// ShadowUnknownChangeCount 表示改动数未知。
	//
	// **-1 而不是 0**：0 是「读过且没改动」，-1 是「读不到」。
	// 两者在界面上该长得不同——把 -1 显示成 0 会让用户以为
	// 影子是干净的，而实际上它可能已经和真实仓库脱节。
	ShadowUnknownChangeCount = -1
	// ShadowGcReasonTTL 是过期回收的原因。
	ShadowGcReasonTTL = "ttl"
)

// ---------- 物化 ----------

// ShadowMaterializeInput 是一次物化请求的观测值。
type ShadowMaterializeInput struct {
	HasMeta        bool
	IsLazy         bool
	WorktreeExists bool
	TurnActive     bool
	// Copied / Skipped 是复制结果。
	Copied  int
	Skipped int
}

// ShadowMaterializeOutcome 是物化的结果。
type ShadowMaterializeOutcome struct {
	OK           bool
	Error        string
	Materialized int
	Skipped      int
	Mode         string
	// AlreadyFull 表示本来就是全量模式，什么都没做。
	AlreadyFull bool
}

// AsDict 把结果转成映射。
//
// 注意 `already_full` 只在为真时出现——成功物化时写
// `already_full: false` 会让调用方以为有额外的状态要处理。
func (o ShadowMaterializeOutcome) AsDict() map[string]any {
	if !o.OK {
		return map[string]any{"ok": false, "error": o.Error}
	}
	out := map[string]any{
		"ok":           true,
		"materialized": o.Materialized,
		"mode":         o.Mode,
	}
	if o.AlreadyFull {
		out["already_full"] = true
	} else {
		out["skipped"] = o.Skipped
	}
	return out
}

// DecideShadowMaterialize 判定一次物化该做什么。
//
// 对应 `materialize_all`。**四道门控，顺序固定**：
//
//  1. meta 缺失 → 未就绪
//  2. **不是懒加载模式 → 直接成功+已全量**
//  3. worktree 不存在 → 未就绪
//  4. turn 活跃 → 忙
//
// 第 2 道是这里最特别的地方：**「已经是全量」是成功而不是
// 错误**。把它当错误会让「重复调用 materialize」失败，而重复
// 调用正是幂等接口该容忍的。
//
// 第 2 道在第 3 道之前：全量模式下根本不需要 worktree 存在
// 就能回答「不需要物化」。
func DecideShadowMaterialize(input ShadowMaterializeInput) ShadowMaterializeOutcome {
	if !input.HasMeta {
		return ShadowMaterializeOutcome{Error: ShadowErrNotReady}
	}
	// **已全量 → 成功**
	if !input.IsLazy {
		return ShadowMaterializeOutcome{
			OK: true, Mode: ShadowLazyModeFull, AlreadyFull: true,
		}
	}
	if !input.WorktreeExists {
		return ShadowMaterializeOutcome{Error: ShadowErrNotReady}
	}
	if input.TurnActive {
		return ShadowMaterializeOutcome{Error: ShadowErrBusy}
	}
	return ShadowMaterializeOutcome{
		OK:           true,
		Materialized: input.Copied,
		Skipped:      input.Skipped,
		Mode:         ShadowLazyModeFull,
	}
}

// FilterMaterializedEntries 过滤清单条目，只保留磁盘上存在的。
//
// 对应 `entries = {rel: entry for rel, entry in entries.items()
// if (worktree / rel).is_file()}`。
//
// **复制后必须过滤**：跳过或失败的文件还在清单里，清单就描述了
// 一个不存在于磁盘上的状态。之后 `diff` 会拿它当基线，于是
// 「清单说有、磁盘没有」被当成一次删除——而用户什么都没删。
func FilterMaterializedEntries(entries map[string]ShadowFileEntry,
	existsOnDisk func(relative string) bool) map[string]ShadowFileEntry {

	if existsOnDisk == nil {
		return entries
	}
	out := make(map[string]ShadowFileEntry, len(entries))
	for relative, entry := range entries {
		if existsOnDisk(relative) {
			out[relative] = entry
		}
	}
	return out
}

// ---------- 清扫 ----------

// ShadowSweepCandidate 是一个待清扫的候选。
type ShadowSweepCandidate struct {
	ProjectID string
	HasMeta   bool
	// State 是影子的状态。
	State string
	// TurnActive 表示该项目的 turn 活跃。
	TurnActive bool
	// UpdatedAt 是最后更新时刻。
	UpdatedAt float64
	// CreatedAt 是创建时刻（UpdatedAt 缺失时用它）。
	CreatedAt float64
	// SizeBytes 是影子目录的体积。
	SizeBytes int64
}

// ShouldSweepShadow 判断一个影子是否该被回收。
//
// 对应 `sweep_shadows` 的三道跳过。**两个跳过条件都关于「正在用」**：
//
//	state == "creating"     → 创建流程正拿着这个目录
//	turn_active             → 有 Agent 正在里面跑
//
// 少了任一条，清扫会删掉一个正在被写入的目录，而**创建流程
// 拿到的错误会是「文件不存在」，看起来像磁盘故障**。
//
// 第三个条件才是真正的 TTL：`ttl != 0 && current - updated > ttl`。
// ttl 为 0 表示「永不过期」，不是「立刻过期」。
func ShouldSweepShadow(candidate ShadowSweepCandidate, now, ttlSeconds float64) bool {
	if !candidate.HasMeta {
		return false
	}
	if candidate.State == ShadowStateCreating {
		return false
	}
	if candidate.TurnActive {
		return false
	}
	if ttlSeconds == 0 {
		return false
	}
	return now-shadowLastUpdated(candidate) > ttlSeconds
}

// shadowLastUpdated 取最后更新时刻。
//
// 对应 `meta.get("updated_at") or meta.get("created_at") or 0`。
// **`or` 而不是 `??`**：0 也算缺失，因为 0 是「没记录」的
// 哨兵值而不是「1970 年创建的」。
func shadowLastUpdated(candidate ShadowSweepCandidate) float64 {
	if candidate.UpdatedAt != 0 {
		return candidate.UpdatedAt
	}
	return candidate.CreatedAt
}

// ShadowSweepRemoval 是一条回收记录。
type ShadowSweepRemoval struct {
	ProjectID string
	Reason    string
	Bytes     int64
}

// AsDict 把回收记录转成映射。
func (r ShadowSweepRemoval) AsDict() map[string]any {
	return map[string]any{
		"project_id": r.ProjectID,
		"reason":     r.Reason,
		"bytes":      r.Bytes,
	}
}

// ShadowSweepOutcome 是一次清扫的结果。
type ShadowSweepOutcome struct {
	Removed    []ShadowSweepRemoval
	FreedBytes int64
	At         float64
}

// AsDict 把清扫结果转成映射。
func (o ShadowSweepOutcome) AsDict() map[string]any {
	removed := make([]any, 0, len(o.Removed))
	for _, removal := range o.Removed {
		removed = append(removed, removal.AsDict())
	}
	return map[string]any{
		"removed":     removed,
		"freed_bytes": o.FreedBytes,
		"at":          o.At,
	}
}

// PlanShadowSweep 规划一次清扫。
//
// 对应 `sweep_shadows`。**单个删除失败要跳过而不是中断**：
// 源实现里 `except: continue`，因为一次权限错误不该让其余
// 过期影子永远留在那里。
//
// `failed` 参数列出删除失败的项目——它们的体积不计入
// `FreedBytes`，因为磁盘上那些字节还在。
func PlanShadowSweep(candidates []ShadowSweepCandidate, now, ttlSeconds float64,
	failed map[string]struct{}) ShadowSweepOutcome {

	outcome := ShadowSweepOutcome{At: now, Removed: make([]ShadowSweepRemoval, 0, 4)}

	for _, candidate := range candidates {
		if !ShouldSweepShadow(candidate, now, ttlSeconds) {
			continue
		}
		// **删除失败的项目不计入释放量**
		if failed != nil {
			if _, broke := failed[candidate.ProjectID]; broke {
				continue
			}
		}
		outcome.Removed = append(outcome.Removed, ShadowSweepRemoval{
			ProjectID: candidate.ProjectID,
			Reason:    ShadowGcReasonTTL,
			Bytes:     candidate.SizeBytes,
		})
		outcome.FreedBytes += candidate.SizeBytes
	}
	return outcome
}

// ShouldAutoSweep 判断是否该自动清扫。
//
// 对应 `maybe_sweep`：距上次清扫不足一小时就跳过。
//
// **`lastSweep == 0` 时立刻扫**：进程刚起来时该先清一次，
// 否则一个长期运行的部署在重启前积累的过期影子会一直留着。
func ShouldAutoSweep(now, lastSweep float64) bool {
	if lastSweep == 0 {
		return true
	}
	return now-lastSweep >= ShadowSweepIntervalSeconds
}

// ---------- 用量 ----------

// ShadowUsage 是一个项目的用量。
type ShadowUsage struct {
	SizeBytes  int64
	QuotaBytes int64
	OverQuota  bool
}

// AsDict 把用量转成映射。
func (u ShadowUsage) AsDict() map[string]any {
	return map[string]any{
		"size_bytes":  u.SizeBytes,
		"quota_bytes": u.QuotaBytes,
		"over_quota":  u.OverQuota,
	}
}

// BuildShadowUsage 构造一个项目的用量。
//
// 对应 `usage`。**`over_quota` 的两个前置**：
//
//	quota != 0  且  size > quota
//
// `quota` 为 0 表示「不限」。少了第一个前置，不限配额的部署
// 会永久显示「超配额」。
func BuildShadowUsage(sizeBytes, quotaBytes int64) ShadowUsage {
	return ShadowUsage{
		SizeBytes:  sizeBytes,
		QuotaBytes: quotaBytes,
		OverQuota:  quotaBytes != 0 && sizeBytes > quotaBytes,
	}
}

// ---------- 列表 ----------

// ShadowListEntry 是影子列表里的一项。
type ShadowListEntry struct {
	ProjectID string
	RealRoot  string
	Worktree  string
	State     string
	CreatedAt float64
	UpdatedAt float64
	SizeBytes int64
	Changes   int
	Busy      bool
}

// AsDict 把列表项转成映射。
func (e ShadowListEntry) AsDict() map[string]any {
	return map[string]any{
		"project_id": e.ProjectID,
		"real_root":  e.RealRoot,
		"worktree":   e.Worktree,
		"state":      e.State,
		"created_at": e.CreatedAt,
		"updated_at": e.UpdatedAt,
		"size_bytes": e.SizeBytes,
		"changes":    e.Changes,
		"busy":       e.Busy,
	}
}

// ResolveShadowChangeCount 归一改动计数。
//
// 对应 `list_shadows` 里的三支：
//
//	tracked 不可用 → -1
//	扫描异常      → -1
//	成功          → 实际条数
//
// **「读不到」用 -1 而不是 0**：0 是「读过且没改动」。
// 把读不到显示成 0 会让用户以为影子是干净的，而实际上它可能
// 已经和真实仓库脱节。
func ResolveShadowChangeCount(scanOK bool, changeCount int) int {
	if !scanOK {
		return ShadowUnknownChangeCount
	}
	return changeCount
}

// BuildShadowList 构造影子列表。
//
// 对应 `list_shadows`。**按 `updated_at` 升序**：最久未动的排
// 最前，用户一打开就看到该清理的那些。
func BuildShadowList(entries []ShadowListEntry) []ShadowListEntry {
	out := make([]ShadowListEntry, len(entries))
	copy(out, entries)
	sort.SliceStable(out, func(left, right int) bool {
		return out[left].UpdatedAt < out[right].UpdatedAt
	})
	return out
}

// ShadowListSummary 是一次列表查询的汇总。
type ShadowListSummary struct {
	Root             string
	Volume           ShadowVolumeInfo
	QuotaBytes       int64
	GlobalQuotaBytes int64
	TTLSeconds       float64
	TotalBytes       int64
	Items            []ShadowListEntry
}

// AsDict 把汇总转成映射。
//
// 对应 `list_shadows` 返回的七个键。
func (s ShadowListSummary) AsDict() map[string]any {
	items := make([]any, 0, len(s.Items))
	for _, entry := range s.Items {
		items = append(items, entry.AsDict())
	}
	return map[string]any{
		"root":               s.Root,
		"volume":             s.Volume.AsDict(),
		"quota_bytes":        s.QuotaBytes,
		"global_quota_bytes": s.GlobalQuotaBytes,
		"ttl_seconds":        s.TTLSeconds,
		"total_bytes":        s.TotalBytes,
		"items":              items,
	}
}

// BuildShadowListSummary 构造列表汇总。
//
// `TotalBytes` 是各项之和——**用已收集的 `SizeBytes` 而不是
// 再扫一遍磁盘**：列表本身已经逐个测过体积了。
func BuildShadowListSummary(root string, volume ShadowVolumeInfo,
	quotaBytes, globalQuotaBytes int64, ttlSeconds float64,
	items []ShadowListEntry) ShadowListSummary {

	total := int64(0)
	for _, entry := range items {
		total += entry.SizeBytes
	}
	return ShadowListSummary{
		Root:             root,
		Volume:           volume,
		QuotaBytes:       quotaBytes,
		GlobalQuotaBytes: globalQuotaBytes,
		TTLSeconds:       ttlSeconds,
		TotalBytes:       total,
		Items:            items,
	}
}

// ---------- 描述 ----------

// DescribeShadowMaterialize 返回物化结果的一行描述。
func DescribeShadowMaterialize(outcome ShadowMaterializeOutcome) string {
	if !outcome.OK {
		return "shadow materialize: failed (" + outcome.Error + ")"
	}
	if outcome.AlreadyFull {
		return "shadow materialize: already full"
	}
	return fmt.Sprintf("shadow materialize: %d copied, %d skipped → %s",
		outcome.Materialized, outcome.Skipped, outcome.Mode)
}

// DescribeShadowSweep 返回清扫结果的一行描述。
func DescribeShadowSweep(outcome ShadowSweepOutcome) string {
	if len(outcome.Removed) == 0 {
		return "shadow sweep: nothing expired"
	}
	return fmt.Sprintf("shadow sweep: %d removed, %d bytes freed",
		len(outcome.Removed), outcome.FreedBytes)
}

// DescribeShadowUsage 返回用量的一行描述。
func DescribeShadowUsage(usage ShadowUsage) string {
	note := ""
	if usage.OverQuota {
		note = " (over quota)"
	}
	return fmt.Sprintf("shadow usage: %d / %d bytes%s",
		usage.SizeBytes, usage.QuotaBytes, note)
}
