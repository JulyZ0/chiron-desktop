import { api } from './index'

export type CheckpointKind = 'pre_turn' | 'post_turn' | string

export type CheckpointState = 'ok' | string

export interface CheckpointStats {
  sample_count: number
  avg_file_count: number
  avg_byte_size: number
  window_days: number
  current_files?: number
  current_bytes?: number
  store_files?: number
  store_bytes?: number
}

export interface CheckpointDiffPreview {
  restored: string[]
  added: string[]
  removed: string[]
  protected_removed: string[]
  unsupported: string[]
  sparse_skipped: string[]
  untracked_omitted: boolean
  stats: CheckpointStats
}

export interface CheckpointGcResult {
  scanned: number
  referenced: number
  deleted: number
  freed_bytes: number
  dry_run: boolean
  expired: number
  orphan: number
  kept_young: number
  store_files: number
  store_bytes: number
  refs: number
  commits: number
  tree_paths: number
  dangling_refs: string[]
  planned: string[]
  retention_days: number
  plan_digest?: string
  stats: CheckpointStats
}

export interface CheckpointListResult {
  checkpoints: ProjectCheckpoint[]
  lanes: CheckpointLane[]
  transitions: CheckpointTransition[]
  stats: CheckpointStats | null
  has_more: boolean
  next_cursor: string
}

export interface CheckpointLane {
  id: string
  repo_key: string
  branch_name: string
  detached_sha: string
  node_count: number
  last_node_at: string
}

export interface CheckpointTransition {
  id: string
  from_node_id: string
  to_node_id: string
  kind: 'branch_switch' | 'detected_switch' | string
  from_branch: string
  to_branch: string
  from_head: string
  to_head: string
  detected_by: 'tool' | 'external' | string
  created_at: string
}

export interface ProjectCheckpoint {
  id: string
  seq: number
  kind: CheckpointKind
  state: CheckpointState
  label: string
  commit_sha: string
  ref_name: string
  branch_name: string
  backend?: string
  head_sha?: string
  lane_id?: string
  segment_id?: number
  trigger?: string
  parent_node_id?: string
  branch_from?: string
  head_before?: string
  head_after?: string
  branch_changed?: boolean
  exactness?: string
  session_id?: string
  file_count: number
  skipped_count: number
  byte_size: number
  error_code?: string
  error_msg?: string
  applied_at?: string
  created_at: string
}

export interface RestoreResult {
  ok: boolean
  written: string[]
  added: string[]
  deleted: string[]
  pruned_dirs: string[]
  failed: Array<{ path: string; error: string }>
  skipped_removed: string[]
  protected_removed: string[]
  unsupported: string[]
  sparse_skipped?: string[]
  metadata_failed?: Array<{ path: string; error: string }>
  metadata_dirs?: string[]
  filters_neutralized?: string[]
  lfs_fetched?: string[]
  index_stale?: string[]
  pre_restore?: {
    session_id: string
    seq: number
    kind: string
    repo_key: string
    commit_sha: string
  } | null
}

function str(v: unknown): string {
  return typeof v === 'string' ? v : ''
}

function num(v: unknown): number {
  return typeof v === 'number' && Number.isFinite(v) ? v : 0
}

function strList(v: unknown): string[] {
  return Array.isArray(v) ? v.filter((x): x is string => typeof x === 'string') : []
}

function normalizeCheckpoint(raw: unknown): ProjectCheckpoint | null {
  const c = (raw ?? {}) as Record<string, unknown>
  const id = str(c.id)
  if (!id) return null
  return {
    id,
    seq: num(c.seq),
    kind: str(c.kind) || 'pre_turn',
    state: str(c.state) || 'ok',
    label: str(c.label),
    commit_sha: str(c.commit_sha),
    ref_name: str(c.ref_name),
    branch_name: str(c.branch_name),
    backend: str(c.backend) || undefined,
    head_sha: str(c.head_sha) || undefined,
    lane_id: str(c.lane_id) || undefined,
    segment_id: num(c.segment_id),
    trigger: str(c.trigger) || undefined,
    parent_node_id: str(c.parent_node_id) || undefined,
    branch_from: str(c.branch_from) || undefined,
    head_before: str(c.head_before) || undefined,
    head_after: str(c.head_after) || undefined,
    branch_changed: !!c.branch_changed,
    exactness: str(c.exactness) || undefined,
    session_id: str(c.session_id) || undefined,
    file_count: num(c.file_count),
    skipped_count: num(c.skipped_count),
    byte_size: num(c.byte_size),
    error_code: str(c.error_code) || undefined,
    error_msg: str(c.error_msg) || undefined,
    applied_at: str(c.applied_at) || undefined,
    created_at: str(c.created_at),
  }
}

function normalizeStats(raw: unknown): CheckpointStats | null {
  if (!raw || typeof raw !== 'object') return null
  const s = raw as Record<string, unknown>
  return {
    sample_count: num(s.sample_count),
    avg_file_count: num(s.avg_file_count),
    avg_byte_size: num(s.avg_byte_size),
    window_days: num(s.window_days) || 30,
    current_files: num(s.current_files),
    current_bytes: num(s.current_bytes),
    store_files: num(s.store_files),
    store_bytes: num(s.store_bytes),
  }
}

export async function listProjectCheckpoints(
  projectId: string,
  options: { sessionId?: string; limit?: number; cursor?: string } = {},
): Promise<CheckpointListResult> {
  const params = new URLSearchParams()
  if (options.sessionId) params.set('session_id', options.sessionId)
  if (options.limit && options.limit > 0) params.set('limit', String(options.limit))
  if (options.cursor) params.set('cursor', options.cursor)
  const query = params.toString() ? `?${params.toString()}` : ''
  const { data } = await api.get(
    `/v1/session-map/projects/${encodeURIComponent(projectId)}/checkpoints${query}`,
  )
  const payload = data?.data ?? {}
  const list: unknown[] = Array.isArray(payload.checkpoints) ? payload.checkpoints : []
  const laneList: unknown[] = Array.isArray(payload.lanes) ? payload.lanes : []
  const transitionList: unknown[] = Array.isArray(payload.transitions) ? payload.transitions : []
  return {
    checkpoints: list
      .map(normalizeCheckpoint)
      .filter((c): c is ProjectCheckpoint => c !== null),
    lanes: laneList.map((raw) => {
      const l = (raw ?? {}) as Record<string, unknown>
      return {
        id: str(l.id),
        repo_key: str(l.repo_key),
        branch_name: str(l.branch_name),
        detached_sha: str(l.detached_sha),
        node_count: num(l.node_count),
        last_node_at: str(l.last_node_at),
      }
    }).filter((l) => l.id),
    transitions: transitionList.map((raw) => {
      const t = (raw ?? {}) as Record<string, unknown>
      return {
        id: str(t.id),
        from_node_id: str(t.from_node_id),
        to_node_id: str(t.to_node_id),
        kind: str(t.kind),
        from_branch: str(t.from_branch),
        to_branch: str(t.to_branch),
        from_head: str(t.from_head),
        to_head: str(t.to_head),
        detected_by: str(t.detected_by),
        created_at: str(t.created_at),
      }
    }).filter((t) => t.id),
    stats: normalizeStats(payload.stats),
    has_more: payload.has_more === true,
    next_cursor: str(payload.next_cursor),
  }
}

export interface CheckpointHealth {
  tracked_blacklisted: string[]
  count: number
  can_checkpoint: boolean
}

export async function getCheckpointHealth(projectId: string): Promise<CheckpointHealth> {
  const { data } = await api.get(
    `/v1/session-map/projects/${encodeURIComponent(projectId)}/checkpoint-health`,
  )
  const p = data?.data ?? {}
  const list = Array.isArray(p.tracked_blacklisted)
    ? p.tracked_blacklisted.filter((x: unknown): x is string => typeof x === 'string')
    : []
  return {
    tracked_blacklisted: list,
    count: Number(p.count ?? list.length) || 0,
    can_checkpoint: p.can_checkpoint !== false,
  }
}

export interface CheckpointSettings {
  index_mode: 'ask' | 'stage' | 'reset'
  trust_filters: boolean
  extra_blacklist: string[]
  metadata_tier: number
}

function normalizeIndexMode(v: unknown): CheckpointSettings['index_mode'] {
  return v === 'stage' || v === 'reset' ? v : 'ask'
}

function normalizeSettings(raw: unknown): CheckpointSettings {
  const p = (raw ?? {}) as Record<string, unknown>
  return {
    index_mode: normalizeIndexMode(p.index_mode),
    trust_filters: p.trust_filters === true,
    extra_blacklist: strList(p.extra_blacklist),
    metadata_tier: num(p.metadata_tier) || 1,
  }
}

export async function getCheckpointSettings(projectId: string): Promise<CheckpointSettings> {
  const { data } = await api.get(
    `/v1/session-map/projects/${encodeURIComponent(projectId)}/checkpoint-settings`,
  )
  return normalizeSettings(data?.data)
}

export async function saveCheckpointSettings(
  projectId: string,
  settings: CheckpointSettings,
): Promise<CheckpointSettings> {
  const { data } = await api.put(
    `/v1/session-map/projects/${encodeURIComponent(projectId)}/checkpoint-settings`,
    {
      index_mode: settings.index_mode,
      trust_filters: settings.trust_filters,
      extra_blacklist: settings.extra_blacklist,
      metadata_tier: settings.metadata_tier,
    },
  )
  return normalizeSettings(data?.data)
}

export async function previewCheckpointDiff(
  checkpointId: string,
): Promise<CheckpointDiffPreview> {
  const { data } = await api.post(
    `/v1/checkpoints/${encodeURIComponent(checkpointId)}/diff`,
    {},
    { timeout: 5 * 60 * 1000 },
  )
  const p = data?.data ?? {}
  return {
    restored: strList(p.restored),
    added: strList(p.added),
    removed: strList(p.removed),
    protected_removed: strList(p.protected_removed),
    unsupported: strList(p.unsupported),
    sparse_skipped: strList(p.sparse_skipped),
    untracked_omitted: p.untracked_omitted === undefined ? true : !!p.untracked_omitted,
    stats: normalizeStats(p.stats) ?? {
      sample_count: 0, avg_file_count: 0, avg_byte_size: 0, window_days: 30,
    },
  }
}

export async function runCheckpointGc(options: {
  retentionDays?: number
  dryRun?: boolean
  workspaceId?: string
  planDigest?: string
} = {}): Promise<CheckpointGcResult> {
  const body: Record<string, unknown> = {}
  if (options.retentionDays !== undefined) body.retention_days = options.retentionDays
  if (options.dryRun !== undefined) body.dry_run = options.dryRun
  if (options.workspaceId) body.workspace_id = options.workspaceId
  if (options.planDigest) body.plan_digest = options.planDigest
  const { data } = await api.post('/v1/admin/checkpoints/gc', body)
  const p = data?.data ?? {}
  return {
    scanned: num(p.scanned),
    referenced: num(p.referenced),
    deleted: num(p.deleted),
    freed_bytes: num(p.freed_bytes),
    dry_run: p.dry_run === undefined ? true : !!p.dry_run,
    expired: num(p.expired),
    orphan: num(p.orphan),
    kept_young: num(p.kept_young),
    store_files: num(p.store_files),
    store_bytes: num(p.store_bytes),
    refs: num(p.refs),
    commits: num(p.commits),
    tree_paths: num(p.tree_paths),
    dangling_refs: strList(p.dangling_refs),
    planned: strList(p.planned),
    retention_days: num(p.retention_days) || 30,
    plan_digest: typeof p.plan_digest === 'string' ? p.plan_digest : undefined,
    stats: normalizeStats(p.stats) ?? {
      sample_count: 0, avg_file_count: 0, avg_byte_size: 0, window_days: 30,
    },
  }
}

export interface CheckpointPreflight {
  checkpoint_id: string
  checkpoint_branch: string
  checkpoint_head: string
  current_branch: string
  current_head: string
  clean: boolean
  same_lane: boolean
  branch_exists: boolean
  action_required: 'none' | 'switch' | 'stash' | 'unsupported' | string
}

export async function preflightCheckpoint(checkpointId: string): Promise<CheckpointPreflight> {
  const { data } = await api.post(
    `/v1/checkpoints/${encodeURIComponent(checkpointId)}/preflight`,
    {},
  )
  const p = data?.data ?? {}
  return {
    checkpoint_id: str(p.checkpoint_id),
    checkpoint_branch: str(p.checkpoint_branch),
    checkpoint_head: str(p.checkpoint_head),
    current_branch: str(p.current_branch),
    current_head: str(p.current_head),
    clean: p.clean !== false,
    same_lane: !!p.same_lane,
    branch_exists: !!p.branch_exists,
    action_required: str(p.action_required) || 'none',
  }
}

export async function restoreCheckpoint(
  checkpointId: string,
  options: {
    allowDelete?: boolean
    paths?: string[]
    force?: boolean
    mode?: 'direct' | 'switch' | 'force'
    stashDirty?: boolean
  } = {},
): Promise<RestoreResult> {
  const body: Record<string, unknown> = {}
  if (options.allowDelete !== undefined) body.allow_delete = options.allowDelete
  if (options.paths !== undefined) body.paths = options.paths
  if (options.force === true) body.force = true
  if (options.mode) body.mode = options.mode
  if (options.stashDirty === true) body.stash_dirty = true
  const { data } = await api.post(
    `/v1/checkpoints/${encodeURIComponent(checkpointId)}/restore`,
    body,
    { timeout: 30 * 60 * 1000 },
  )
  const p = data?.data ?? {}
  const rawFailed: unknown[] = Array.isArray(p.failed) ? p.failed : []
  const rawMetaFailed: unknown[] = Array.isArray(p.metadata_failed) ? p.metadata_failed : []
  return {
    ok: !!p.ok,
    written: strList(p.written),
    added: strList(p.added),
    deleted: strList(p.deleted),
    pruned_dirs: strList(p.pruned_dirs),
    failed: rawFailed
      .map((f: unknown) => {
        const o = (f ?? {}) as Record<string, unknown>
        const path = str(o.path)
        return path ? { path, error: str(o.error) } : null
      })
      .filter((f): f is { path: string; error: string } => f !== null),
    skipped_removed: strList(p.skipped_removed),
    protected_removed: strList(p.protected_removed),
    unsupported: strList(p.unsupported),
    sparse_skipped: strList(p.sparse_skipped),
    metadata_failed: rawMetaFailed
      .map((f: unknown) => {
        const o = (f ?? {}) as Record<string, unknown>
        const path = str(o.path)
        return path ? { path, error: str(o.error) } : null
      })
      .filter((f): f is { path: string; error: string } => f !== null),
    metadata_dirs: strList(p.metadata_dirs),
    filters_neutralized: strList(p.filters_neutralized),
    lfs_fetched: strList(p.lfs_fetched),
    index_stale: strList(p.index_stale),
    pre_restore: (p.pre_restore ?? null) as RestoreResult['pre_restore'],
  }
}

export interface CheckpointIndexResult {
  ok: boolean
  mode: 'stage' | 'reset'
  done: string[]
  failed: Array<{ path: string; error: string }>
  patch_bytes: number
  patch_truncated: boolean
  patch_text: string
  patch_sha: string
}

export async function applyCheckpointIndex(
  checkpointId: string,
  mode: 'stage' | 'reset',
  paths: string[],
): Promise<CheckpointIndexResult> {
  const { data } = await api.post(
    `/v1/checkpoints/${encodeURIComponent(checkpointId)}/index`,
    { mode, paths },
    { timeout: 5 * 60 * 1000 },
  )
  const p = data?.data ?? {}
  const rawFailed: unknown[] = Array.isArray(p.failed) ? p.failed : []
  return {
    ok: !!p.ok,
    mode: p.mode === 'reset' ? 'reset' : 'stage',
    done: strList(p.done),
    failed: rawFailed
      .map((f: unknown) => {
        const o = (f ?? {}) as Record<string, unknown>
        const path = str(o.path)
        return path ? { path, error: str(o.error) } : null
      })
      .filter((f): f is { path: string; error: string } => f !== null),
    patch_bytes: num(p.patch_bytes),
    patch_truncated: !!p.patch_truncated,
    patch_text: str(p.patch_text),
    patch_sha: str(p.patch_sha),
  }
}

export async function downloadCheckpointIndexPatch(
  checkpointId: string,
  sha: string,
): Promise<string> {
  const { data } = await api.get(
    `/v1/checkpoints/${encodeURIComponent(checkpointId)}/index-patch/${encodeURIComponent(sha)}`,
  )
  return str(data?.data?.text)
}
