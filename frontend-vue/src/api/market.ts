import { api } from './index'
import { t } from '../i18n'
import { errorStatus } from '../utils/apiError'


export type MarketKind = 'agent' | 'skill' | 'knowledge' | 'mcp'

export const MARKET_KINDS: readonly MarketKind[] = ['agent', 'skill', 'knowledge', 'mcp']

export const BUILTIN_SOURCE_ID = 'builtin'

export type MarketSourceType = 'builtin' | 'operator' | 'user'

export interface MarketRequires {
  env?: string[]
  model?: boolean
  approval?: boolean
  fs?: string[]
  net?: string[]
  shell?: boolean
}

export interface MarketItem {
  kind: MarketKind
  id: string
  name: string
  description?: string
  version?: string
  author?: string
  tags?: string[]
  homepage?: string
  requires?: MarketRequires
  source: string
  signed: boolean
  stale?: boolean
  manifest_url?: string
  payload?: unknown
}

export interface MarketSource {
  id: string
  name: string
  url?: string
  type: MarketSourceType
  enabled: boolean
  last_ok_at?: string
  last_error?: string
  stale?: boolean
  count: number
}

export interface MarketWarning {
  source: string
  reason: string
  detail?: string
}

export interface MarketCatalog {
  items: MarketItem[]
  total: number
  page: number
  page_size: number
  sources: MarketSource[]
  warnings: MarketWarning[]
}

export interface MarketLimits {
  remote_enabled: boolean
  allow_user_sources: boolean
  allow_remote_mcp: boolean
  max_sources: number
}

export const EMPTY_MARKET_LIMITS: MarketLimits = {
  remote_enabled: false,
  allow_user_sources: false,
  allow_remote_mcp: false,
  max_sources: 0,
}

export interface MarketSourcesResponse {
  sources: MarketSource[]
  limits: MarketLimits
}

export interface MarketItemDetail {
  item: MarketItem
  warnings: MarketWarning[]
}

export interface MarketCatalogParams {
  kind?: MarketKind
  q?: string
  tag?: string
  source?: string
  page?: number
  page_size?: number
}

export interface MarketInstallBody {
  source: string
  kind: MarketKind
  id: string
  env?: Record<string, string>
}

export interface MarketInstallResult {
  installed: boolean
  source: string
  kind: MarketKind
  id: string
  ref?: Record<string, unknown>
  already_installed?: boolean
  enabled: boolean
  requires_approval: boolean
}

export interface MarketInstalledItem {
  source: string
  kind: MarketKind
  id: string
  ref?: Record<string, unknown>
  installed_at?: string
  enabled: boolean
}

const DEFAULT_PAGE_SIZE = 20


export async function listMarketCatalog(params: MarketCatalogParams = {}): Promise<MarketCatalog> {
  const { data } = await api.get('/v1/market/catalog', {
    params: {
      kind: params.kind || undefined,
      q: params.q || undefined,
      tag: params.tag || undefined,
      source: params.source || undefined,
      page: params.page,
      page_size: params.page_size,
    },
  })
  const body = (data?.data ?? {}) as Partial<MarketCatalog>
  return {
    items: body.items ?? [],
    total: body.total ?? 0,
    page: body.page ?? 1,
    page_size: body.page_size ?? DEFAULT_PAGE_SIZE,
    sources: body.sources ?? [],
    warnings: body.warnings ?? [],
  }
}

export async function getMarketItem(source: string, id: string): Promise<MarketItemDetail> {
  const { data } = await api.get(
    `/v1/market/items/${encodeURIComponent(source)}/${encodeURIComponent(id)}`,
  )
  const body = (data?.data ?? {}) as Partial<MarketItemDetail>
  if (!body.item) {
    throw new Error('market item missing in response')
  }
  return { item: body.item, warnings: body.warnings ?? [] }
}


export async function listMarketSources(): Promise<MarketSourcesResponse> {
  const { data } = await api.get('/v1/market/sources')
  const body = (data?.data ?? {}) as Partial<MarketSourcesResponse>
  return {
    sources: body.sources ?? [],
    limits: body.limits ?? EMPTY_MARKET_LIMITS,
  }
}

export async function createMarketSource(body: { url: string; name?: string }): Promise<MarketSource | undefined> {
  const { data } = await api.post('/v1/market/sources', body)
  return (data?.data?.source ?? data?.data) as MarketSource | undefined
}

export async function deleteMarketSource(id: string): Promise<void> {
  await api.delete(`/v1/market/sources/${encodeURIComponent(id)}`)
}


export async function installMarketItem(body: MarketInstallBody): Promise<MarketInstallResult> {
  const env: Record<string, string> = {}
  for (const [k, v] of Object.entries(body.env ?? {})) {
    const trimmed = (v ?? '').trim()
    if (trimmed) env[k] = trimmed
  }
  const { data } = await api.post('/v1/market/install', {
    source: body.source,
    kind: body.kind,
    id: body.id,
    ...(Object.keys(env).length ? { env } : {}),
  })
  const body2 = (data?.data ?? {}) as Partial<MarketInstallResult>
  return {
    installed: body2.installed ?? true,
    source: body2.source ?? body.source,
    kind: body2.kind ?? body.kind,
    id: body2.id ?? body.id,
    ref: body2.ref,
    already_installed: body2.already_installed,
    enabled: body2.enabled ?? true,
    requires_approval: body2.requires_approval ?? false,
  }
}

export async function uninstallMarketItem(
  source: string,
  kind: MarketKind,
  id: string,
): Promise<void> {
  await api.delete(
    `/v1/market/install/${encodeURIComponent(source)}/${encodeURIComponent(kind)}/${encodeURIComponent(id)}`,
  )
}

export async function enableMarketItem(
  source: string,
  kind: MarketKind,
  id: string,
): Promise<MarketInstallResult> {
  const { data } = await api.post(
    `/v1/market/install/${encodeURIComponent(source)}/${encodeURIComponent(kind)}/${encodeURIComponent(id)}/enable`,
  )
  return normalizeToggleResult(data?.data, { source, kind, id })
}

export async function disableMarketItem(
  source: string,
  kind: MarketKind,
  id: string,
): Promise<MarketInstallResult> {
  const { data } = await api.post(
    `/v1/market/install/${encodeURIComponent(source)}/${encodeURIComponent(kind)}/${encodeURIComponent(id)}/disable`,
  )
  return normalizeToggleResult(data?.data, { source, kind, id })
}

function normalizeToggleResult(
  raw: unknown,
  fallback: { source: string; kind: MarketKind; id: string },
): MarketInstallResult {
  const body = (raw ?? {}) as Partial<MarketInstallResult>
  return {
    installed: body.installed ?? true,
    source: body.source ?? fallback.source,
    kind: body.kind ?? fallback.kind,
    id: body.id ?? fallback.id,
    ref: body.ref,
    already_installed: body.already_installed,
    enabled: body.enabled ?? false,
    requires_approval: body.requires_approval ?? false,
  }
}

export async function listInstalledMarketItems(kind?: MarketKind): Promise<MarketInstalledItem[]> {
  const { data } = await api.get('/v1/market/install', {
    params: { kind: kind || undefined },
  })
  return ((data?.data?.items ?? []) as MarketInstalledItem[])
}


export function marketItemKey(v: { source: string; kind: MarketKind; id: string }): string {
  return `${v.source}/${v.kind}/${v.id}`
}

export function sortSourcesWithBuiltinFirst(sources: MarketSource[]): MarketSource[] {
  const builtin = sources.filter(s => s.id === BUILTIN_SOURCE_ID)
  const rest = sources.filter(s => s.id !== BUILTIN_SOURCE_ID)
  return [...builtin, ...rest]
}

export function marketWarningKey(w: MarketWarning): string {
  return `${w.source}|${w.reason}`
}

export type MarketErrorOp =
  | 'catalog'
  | 'install'
  | 'uninstall'
  | 'enable'
  | 'disable'
  | 'source_add'
  | 'source_remove'

export function describeMarketError(error: unknown, op: MarketErrorOp = 'catalog'): string {
  const status = errorStatus(error)
  if (status === 403) {
    if (op === 'source_add' || op === 'source_remove') {
      return t('market.error.user_sources_forbidden')
    }
    if (op === 'enable') {
      return t('market.error.enable_denied')
    }
  }
  if (status === 409) {
    if (op === 'source_add') return t('market.error.source_limit_reached')
    if (op === 'enable') return t('market.error.enable_conflict')
    return t('market.error.conflict')
  }
  if (status === 422 && (op === 'install' || op === 'enable')) {
    return t('market.error.integrity_failed')
  }
  return t('market.error.request_failed')
}
