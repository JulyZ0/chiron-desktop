import api from './index'

import { projectParams } from '../composables/useProject'
import { t } from '../i18n'

export type MemorySlot = 'identity' | 'preference' | 'decision' | 'fact'
export type MemorySource = 'user_confirmed' | 'derived' | 'tool_written'

export type MemoryScope = 'global' | 'project'

export interface MemoryEntry {
  id: string
  slot: string
  slot_label: string
  key: string
  value: string
  confidence: number
  source: string
  source_label: string
  has_embedding: boolean
  access_count: number
  last_accessed_at: string | null
  status: string
  created_at: string
  updated_at: string
  project?: string
  scope?: MemoryScope
}

export interface MemorySearchHit extends MemoryEntry {
  similarity: number
  score: number
}

export interface OrganizeResult {
  backfilled: number
  merged: number
  archived: number
  evicted: number
  errors: string[]
}

export interface OrganizeStatus {
  running: boolean
  started_at: number | null
  finished_at: number | null
  result: OrganizeResult | null
  error: string | null
}

function emptyOrganizeStatus(): OrganizeStatus {
  return { running: false, started_at: null, finished_at: null, result: null, error: null }
}

function unwrap<T>(payload: unknown): T {
  const wrapped = payload as { data?: unknown } | null | undefined
  if (wrapped && typeof wrapped === 'object' && wrapped.data !== undefined) {
    return wrapped.data as T
  }
  return payload as T
}

export interface ProfileListResponse {
  entries: MemoryEntry[]
  counts: Record<string, number>
  total: number
  pending_purge?: number
  slots: { slot: string; label: string }[]
  organize: OrganizeStatus
}

export async function listMemory(includeArchived = false): Promise<ProfileListResponse> {
  const { data } = await api.get('/v1/memory/profile', {
    params: { ...(includeArchived ? { archived: 'true' } : {}), ...projectParams() },
  })
  const body = unwrap<Partial<ProfileListResponse>>(data)
  return {
    entries: body?.entries ?? [],
    counts: body?.counts ?? {},
    total: body?.total ?? 0,
    pending_purge: typeof body?.pending_purge === 'number' ? body.pending_purge : 0,
    slots: body?.slots ?? [],
    organize: body?.organize ?? emptyOrganizeStatus(),
  }
}

export async function upsertMemory(body: {
  slot: MemorySlot
  key: string
  value: string
  confidence?: number
  source?: MemorySource
}, opts?: {
  project?: string
}): Promise<{
  entry: MemoryEntry
  created: boolean
  duplicate_of?: MemoryEntry
  evicted?: number
  conflict?: { old_value?: unknown; new_value?: unknown }
}> {
  const params =
    opts && opts.project !== undefined
      ? opts.project
        ? { project: opts.project }
        : {}
      : projectParams()
  const { data } = await api.post('/v1/memory/profile', body, { params })
  return unwrap(data)
}

export async function updateMemory(body: {
  id: string
  key?: string
  value?: string
  confidence?: number
  source?: MemorySource
}): Promise<{ entry: MemoryEntry }> {
  const { data } = await api.put('/v1/memory/profile', body, { params: projectParams() })
  return unwrap(data)
}

export interface MemoryDeleteResult {
  deleted: number
  soft_deleted: boolean
  purge_after: string
}

export async function deleteMemory(id: string): Promise<MemoryDeleteResult> {
  const { data } = await api.delete(`/v1/memory/profile/${encodeURIComponent(id)}`, {
    params: projectParams(),
  })
  const body = unwrap(data) as Record<string, unknown>
  return {
    deleted: typeof body?.deleted === 'number' ? body.deleted : 1,
    soft_deleted: !!body?.soft_deleted,
    purge_after: typeof body?.purge_after === 'string' ? body.purge_after : '',
  }
}

export async function purgeMemory(id: string): Promise<{ purged: boolean; remaining: number }> {
  const { data } = await api.post(
    `/v1/memory/profile/${encodeURIComponent(id)}/purge`,
    { confirm: true },
    { params: projectParams() },
  )
  const body = unwrap(data) as Record<string, unknown>
  return {
    purged: !!body?.purged,
    remaining: typeof body?.remaining === 'number' ? body.remaining : 0,
  }
}

export async function purgeExpiredMemory(): Promise<{ purged: number; remaining: number }> {
  const { data } = await api.post(
    '/v1/memory/purge',
    { confirm: true },
    { params: projectParams() },
  )
  const body = unwrap(data) as Record<string, unknown>
  return {
    purged: typeof body?.purged === 'number' ? body.purged : 0,
    remaining: typeof body?.remaining === 'number' ? body.remaining : 0,
  }
}

export async function moveMemoryScope(id: string, toProject: string): Promise<{ entry: MemoryEntry }> {
  const { data } = await api.post(
    `/v1/memory/profile/${encodeURIComponent(id)}/scope`,
    { to_project: toProject },
    { params: projectParams() },
  )
  return unwrap(data)
}

export async function clearMemory(): Promise<MemoryDeleteResult> {
  const { data } = await api.post(
    '/v1/memory/profile/clear',
    { confirm: true },
    { params: projectParams() },
  )
  const body = unwrap(data) as Record<string, unknown>
  return {
    deleted: typeof body?.deleted === 'number' ? body.deleted : 0,
    soft_deleted: !!body?.soft_deleted,
    purge_after: typeof body?.purge_after === 'string' ? body.purge_after : '',
  }
}

export interface MemorySummary {
  id: string
  session_id: string
  content: string
  topics: string[]
  turn_range: number[]
  access_count: number
  created_at: number | null
  has_embedding: boolean
  status: string
}

export type MemorySearchSummary = MemorySummary

export interface MemorySearchResponse {
  query: string
  mode: 'semantic' | 'keyword'
  count: number
  results: MemorySearchHit[]
  summaries: MemorySearchSummary[]
  summary_count: number
  summary_mode?: 'semantic' | 'recent' | 'keyword' | 'empty'
}

export async function searchMemory(
  query: string,
  opts?: { top_k?: number; slot?: MemorySlot },
): Promise<MemorySearchResponse> {
  const { data } = await api.post(
    '/v1/memory/search',
    {
      query,
      top_k: opts?.top_k ?? 10,
      slot: opts?.slot,
    },
    { params: projectParams() },
  )
  const body = unwrap<Partial<MemorySearchResponse>>(data)
  const results = body?.results ?? []
  const summaries = body?.summaries ?? []
  return {
    query: body?.query ?? query,
    mode: body?.mode ?? 'keyword',
    count: body?.count ?? results.length,
    results,
    summaries,
    summary_count: body?.summary_count ?? summaries.length,
    summary_mode: body?.summary_mode,
  }
}

export async function startOrganize(): Promise<{ started: boolean; status: OrganizeStatus }> {
  const { data } = await api.post('/v1/memory/organize', undefined, {
    params: projectParams(),
  })
  const body = unwrap<{ started?: boolean; status?: OrganizeStatus }>(data)
  return { started: body?.started === true, status: body?.status ?? emptyOrganizeStatus() }
}

export async function listSummaries(
  limit = 50,
): Promise<{ summaries: MemorySummary[]; count: number }> {
  const { data } = await api.get('/v1/memory/summaries', { params: { limit } })
  const body = unwrap<{ summaries?: MemorySummary[]; count?: number }>(data)
  const summaries = body?.summaries ?? []
  return { summaries, count: body?.count ?? summaries.length }
}

export async function getOrganizeStatus(): Promise<OrganizeStatus> {
  const { data } = await api.get('/v1/memory/organize/status', {
    params: projectParams(),
  })
  const body = unwrap<{ status?: OrganizeStatus }>(data)
  return body?.status ?? emptyOrganizeStatus()
}

export const MEMORY_SLOTS: { slot: MemorySlot; label: string }[] = [
  { slot: 'identity', label: t('admin.identity') },
  { slot: 'preference', label: t('settings.preferences') },
  { slot: 'decision', label: t('common.key_decisions') },
  { slot: 'fact', label: t('common.long_term_facts') },
]


export interface MemoryConflict {
  conflict_id: string
  slot: string
  item_key: string
  old_value: string
  new_value: string
  source: string
  created_at: number
}

export interface ConflictListResponse {
  conflicts: MemoryConflict[]
  count: number
}

export async function listConflicts(): Promise<ConflictListResponse> {
  const { data } = await api.get('/v1/memory/conflicts')
  const body = unwrap<{ conflicts?: MemoryConflict[]; count?: number }>(data)
  const conflicts = body?.conflicts ?? []
  return { conflicts, count: body?.count ?? conflicts.length }
}

export interface ResolveConflictResponse {
  conflict_id: string
  final_value: string
  resolution: string
  slot: string
  item_key: string
  profile_update?: {
    success: boolean
    item: string | null
  }
}

export async function resolveConflict(
  conflictId: string,
  resolution: 'keep_old' | 'use_new' | 'manual',
  manualValue?: string,
): Promise<ResolveConflictResponse> {
  const body: { resolution: string; manual_value?: string } = { resolution }
  if (resolution === 'manual' && manualValue !== undefined) {
    body.manual_value = manualValue
  }
  const { data } = await api.post(`/v1/memory/conflicts/${encodeURIComponent(conflictId)}/resolve`, body)
  return unwrap<{ conflict: ResolveConflictResponse }>(data)?.conflict
}

export async function deleteConflict(conflictId: string): Promise<{ deleted: string }> {
  const { data } = await api.delete(`/v1/memory/conflicts/${encodeURIComponent(conflictId)}`)
  return unwrap(data)
}
