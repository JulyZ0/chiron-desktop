import { api } from './index'

export interface CapabilityState {
  name: string
  version: string
  installed: boolean
  bundled: boolean
  root?: string
  binary?: string
  installable: boolean
  hint?: string
  missing_requires?: string[]
}

export interface CapabilityProgress {
  name: string
  phase: string
  bytes: number
  total: number
  error?: string
}

function unwrap(data: unknown): Record<string, unknown> {
  const res = data as { data?: unknown } | null
  const inner = (res?.data ?? res) as Record<string, unknown> | null
  return inner && typeof inner === 'object' ? inner : {}
}

export async function listCapabilities(): Promise<CapabilityState[]> {
  const res = await api.get('/v1/system/capabilities', { timeout: 8000 })
  const data = unwrap(res?.data)
  return Array.isArray(data.capabilities) ? (data.capabilities as CapabilityState[]) : []
}

export async function installCapability(name: string): Promise<void> {
  await api.post(`/v1/system/capabilities/${encodeURIComponent(name)}/install`, {}, { timeout: 15000 })
}

export async function cancelCapability(name: string): Promise<void> {
  await api.post(`/v1/system/capabilities/${encodeURIComponent(name)}/cancel`, {}, { timeout: 15000 })
}

export async function capabilityProgress(name: string): Promise<CapabilityProgress | null> {
  const res = await api.get(`/v1/system/capabilities/${encodeURIComponent(name)}/progress`, { timeout: 8000 })
  const data = unwrap(res?.data)
  const progress = data.progress as CapabilityProgress | undefined
  return progress ?? null
}

export async function importCapability(name: string, path: string): Promise<{ ok: boolean; message?: string }> {
  const res = await api.post(
    `/v1/system/capabilities/${encodeURIComponent(name)}/import`,
    { path },
    { timeout: 120000 },
  )
  const data = unwrap(res?.data)
  return { ok: Boolean(data.ok), message: typeof data.message === 'string' ? data.message : undefined }
}

/** 安装阶段的中文说明；未知阶段原样返回，便于排查。 */
export function phaseLabel(phase: string, t: (key: string) => string): string {
  switch (phase) {
    case 'resolve': return t('settings.capabilities_phase_resolve')
    case 'download': return t('settings.capabilities_phase_download')
    case 'verify': return t('settings.capabilities_phase_verify')
    case 'extract': return t('settings.capabilities_phase_extract')
    case 'done': return t('settings.capabilities_phase_done')
    case 'failed': return t('settings.capabilities_phase_failed')
    default: return phase
  }
}
