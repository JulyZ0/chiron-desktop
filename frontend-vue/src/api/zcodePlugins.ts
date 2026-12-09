import { api } from './index'

export interface ZcodePluginUiSurface {
  id?: string
  title?: { 'zh-CN'?: string; 'en-US'?: string } | string
  entry?: string
  resourceUri?: string
}

export interface ZcodePluginUi {
  root?: string
  entry?: string
  surfaces?: ZcodePluginUiSurface[]
}

export interface ZcodePluginPackage {
  name: string
  version: string
  license: string
  license_status: 'ok' | 'blocked' | string
  tier: string
  skills: string | null
  commands: string | null
  mcp: boolean
  ui: boolean
  sha256: string | null
  loadable: boolean
  blocked_reason: string
  load_error: string
  ui_meta?: ZcodePluginUi | null
}

export async function listZcodePlugins(): Promise<ZcodePluginPackage[]> {
  const resp = await api.get('/v1/zcode-plugins')
  const packages = resp.data?.data?.packages
  return Array.isArray(packages) ? (packages as ZcodePluginPackage[]) : []
}
