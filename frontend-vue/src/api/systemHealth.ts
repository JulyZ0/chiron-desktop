import { api } from './index'

export interface ComponentHealth {
  available?: boolean
  healthy?: boolean
  ping_ok?: boolean
  ping_error?: string
  error?: string
  reason?: string
  [key: string]: unknown
}

export interface ComponentsHealth {
  postgres?: ComponentHealth
  redis?: ComponentHealth
  gateway?: ComponentHealth
  memory?: Record<string, Record<string, unknown>>
}

export function isComponentUp(h?: ComponentHealth | null): boolean {
  if (!h) return false
  if (h.ping_ok === false) return false
  return h.healthy === true || h.available === true
}

export async function fetchComponentsHealth(): Promise<ComponentsHealth | null> {
  try {
    const res = await api.get('/v1/system/components', { timeout: 6000 })
    const data = res?.data?.data ?? res?.data
    if (!data || typeof data !== 'object') return null
    // 只认真的带组件字段的响应。
    // 错误体（{error:...} / {message:...}）同样是对象，之前被当成健康数据，
    // 于是面板把 undefined 当组件、一律渲染成"离线"，启动闸也提前放行。
    const record = data as Record<string, unknown>
    if (!('postgres' in record) && !('redis' in record)) return null
    return data as ComponentsHealth
  } catch {
    return null
  }
}

export interface BrowserRuntimeStatus {
  playwright_installed: boolean
  source: 'bundled' | 'system' | 'explicit' | 'cdp' | 'unavailable' | string
  bundled_path: string
  bundled_available: boolean
  system_browser: string
  explicit_executable: string
  cdp_url: string
  available: boolean
  hint: string
}

export async function fetchBrowserRuntimeStatus(): Promise<BrowserRuntimeStatus | null> {
  try {
    const res = await api.get('/v1/system/browser-status', { timeout: 6000 })
    const data = res?.data?.data ?? res?.data
    if (!data || typeof data !== 'object') return null
    return data as BrowserRuntimeStatus
  } catch {
    return null
  }
}
