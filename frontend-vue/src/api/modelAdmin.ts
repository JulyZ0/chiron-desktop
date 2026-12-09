import { api } from './index'

export interface AdminModel {
  id: string
  provider: string
  name: string
  display_name?: string
  enabled: boolean
  context_window: number
  created_at?: string
}

function unwrap<T>(payload: unknown): T {
  const p = payload as { data?: unknown } | null | undefined
  return (p?.data !== undefined ? p.data : payload) as T
}

export async function listAdminModels(): Promise<AdminModel[]> {
  const res = await api.get('/v1/admin/models')
  return unwrap<{ models?: AdminModel[] }>(res.data)?.models ?? []
}

export async function upsertAdminModel(payload: {
  provider: string
  name: string
  display_name?: string
  enabled?: boolean
  context_window?: number
}): Promise<void> {
  await api.post('/v1/admin/models', { enabled: true, ...payload })
}

export async function updateAdminModel(
  id: string,
  patch: Partial<Pick<AdminModel, 'enabled' | 'context_window' | 'display_name'>>,
): Promise<void> {
  await api.put(`/v1/admin/models/${encodeURIComponent(id)}`, patch)
}

export async function batchUpdateAdminModels(ids: string[], enabled: boolean): Promise<number> {
  const res = await api.put('/v1/admin/models/batch', { ids, enabled })
  const data = unwrap<{ updated?: number }>(res.data)
  return Number(data?.updated ?? 0)
}

export async function deleteAdminModel(id: string): Promise<void> {
  await api.delete(`/v1/admin/models/${encodeURIComponent(id)}`)
}

export interface ProviderOption {
  id: string
  name: string
  hasKey: boolean
}

interface RawProvider {
  id?: unknown
  name?: unknown
  label?: unknown
  key_count?: unknown
  keyCount?: unknown
}

export async function listProviderOptions(): Promise<ProviderOption[]> {
  const res = await api.get('/v1/admin/llm-providers')
  const data = unwrap<{
    providers?: RawProvider[]
    items?: RawProvider[]
    key_counts?: Record<string, number>
    keyCounts?: Record<string, number>
  }>(res.data) ?? {}
  const providers = data.providers ?? data.items ?? []
  const counts: Record<string, number> = data.key_counts ?? data.keyCounts ?? {}
  return providers.map(p => ({
    id: String(p.id ?? p.name ?? ''),
    name: String(p.name ?? p.label ?? p.id ?? ''),
    hasKey: Number(p.key_count ?? p.keyCount ?? counts[String(p.id ?? '')] ?? 0) > 0,
  }))
}
