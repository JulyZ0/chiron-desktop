import api from './index'

export type RuntimeStatus = 'available' | 'installing' | 'installed' | 'verified' | 'broken' | 'removing'

export interface RuntimeCatalogItem {
  kind: string
  version: string
  platform: string
  name?: string
  lts?: boolean
  status: RuntimeStatus
  backend?: string
  policy?: string
  id?: string
  size_bytes?: number
  size_on_disk_bytes?: number
  last_used_at?: string
  verified_at?: string
  bound_scopes?: string[]
  component_count?: number
  /** 最近一次校验失败的可读原因（缺哪个文件/哪条校验失败）。 */
  error?: string
}

export interface RuntimeVerdict {
  id: string
  kind: string
  version: string
  platform: string
  /** ready = 磁盘产物齐全；broken = 真的缺东西。 */
  status: 'ready' | 'broken'
  code?: 'entry_missing' | 'checksum_mismatch'
  reason?: string
  missing?: string[]
  checked?: string[]
  /** 这次校验顺带把 DB 里的陈旧路径按清单/磁盘对齐了。 */
  repaired?: boolean
}

export interface RuntimeRecheckResponse {
  verdict: RuntimeVerdict
  install: RuntimeCatalogItem
}

export interface RuntimeRecheckAllResponse {
  items: RuntimeVerdict[]
  ready: number
  broken: number
}

export interface RuntimeInstallJob {
  job_id: string
  kind: string
  version: string
  status: 'installing' | 'installed' | 'failed'
  error?: string
  started_at: string
  finished_at?: string
}

export interface RuntimeInstallResponse {
  job_id: string
  status: string
  kind: string
  version: string
}

export interface RuntimeComponent {
  id: string
  kind: string
  name: string
  version: string
  root_path: string
  entry_path: string
  sha256: string
  size_bytes: number
  installed_at: string
}

export interface RuntimeBinding {
  kind: string
  version: string
  position?: number
  components?: Record<string, unknown>
}

export interface RuntimeSnapshot {
  id: string
  scope_kind: string
  scope_id: string
  manifest: Record<string, unknown>
  manifest_hash: string
  created_at: string
}

export interface RuntimeEnvironmentItem {
  snapshot: RuntimeSnapshot
  current_hash: string
  changed?: boolean
  compare_error?: string
}

function unwrap<T>(payload: unknown): T {
  if (payload && typeof payload === 'object' && 'data' in (payload as Record<string, unknown>)) {
    return (payload as { data: T }).data
  }
  return payload as T
}

export async function listRuntimes(): Promise<{ items: RuntimeCatalogItem[] }> {
  const resp = await api.get('/v1/system/runtimes')
  return unwrap<{ items: RuntimeCatalogItem[] }>(resp.data)
}

export async function installRuntime(kind: string, version: string): Promise<RuntimeInstallResponse> {
  const resp = await api.post('/v1/system/runtimes/install', { kind, version })
  return unwrap<RuntimeInstallResponse>(resp.data)
}

export async function deleteRuntime(id: string): Promise<{ ok: boolean }> {
  const resp = await api.delete(`/v1/system/runtimes/${encodeURIComponent(id)}`)
  return unwrap<{ ok: boolean }>(resp.data)
}

export async function verifyRuntime(id: string): Promise<{ install: unknown }> {
  const resp = await api.post(`/v1/system/runtimes/${encodeURIComponent(id)}/verify`)
  return unwrap<{ install: unknown }>(resp.data)
}

/** 重新校验/修复单条安装：幂等，能把 broken 修回 verified。 */
export async function recheckRuntime(id: string): Promise<RuntimeRecheckResponse> {
  const resp = await api.post(`/v1/system/runtimes/${encodeURIComponent(id)}/recheck`)
  return unwrap<RuntimeRecheckResponse>(resp.data)
}

/** 批量重新校验全部安装（一次把陈旧状态拉回真实结果）。 */
export async function recheckAllRuntimes(): Promise<RuntimeRecheckAllResponse> {
  const resp = await api.post('/v1/system/runtimes/recheck')
  return unwrap<RuntimeRecheckAllResponse>(resp.data)
}

/** 安装任务状态：失败时带完整原因（为什么装完还是 broken）。 */
export async function getRuntimeJob(id: string): Promise<RuntimeInstallJob> {
  const resp = await api.get(`/v1/system/runtime-jobs/${encodeURIComponent(id)}`)
  return unwrap<{ job: RuntimeInstallJob }>(resp.data).job
}

export async function listRuntimeComponents(id: string): Promise<{ items: RuntimeComponent[] }> {
  const resp = await api.get(`/v1/system/runtimes/${encodeURIComponent(id)}/components`)
  return unwrap<{ items: RuntimeComponent[] }>(resp.data)
}

export async function bindRuntimes(
  scopeKind: string,
  scopeId: string,
  bindings: RuntimeBinding[],
): Promise<{ ok: boolean }> {
  const resp = await api.put('/v1/system/runtimes/bindings', {
    scope_kind: scopeKind,
    scope_id: scopeId,
    bindings,
  })
  return unwrap<{ ok: boolean }>(resp.data)
}

export async function listEnvironments(): Promise<{ items: RuntimeEnvironmentItem[] }> {
  const resp = await api.get('/v1/system/environments')
  return unwrap<{ items: RuntimeEnvironmentItem[] }>(resp.data)
}

export async function snapshotEnvironment(
  scopeKind: string,
  scopeId: string,
): Promise<{ snapshot: RuntimeSnapshot }> {
  const resp = await api.post('/v1/system/environments', {
    scope_kind: scopeKind,
    scope_id: scopeId,
  })
  return unwrap<{ snapshot: RuntimeSnapshot }>(resp.data)
}

export async function pruneRuntimes(
  apply = false,
  keep = 3,
): Promise<Record<string, unknown>> {
  const resp = await api.post('/v1/system/runtimes/prune', { apply, keep })
  return unwrap<Record<string, unknown>>(resp.data)
}
