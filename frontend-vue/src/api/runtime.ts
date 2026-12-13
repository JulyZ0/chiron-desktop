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
  bound_scopes?: string[]
  component_count?: number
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
