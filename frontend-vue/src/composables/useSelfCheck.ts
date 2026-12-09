import { computed, ref } from 'vue'

import { api, listModels } from '../api'
import {
  getDiagnosticsSummary,
  type DiagSummaryCheck,
  type DiagSummaryStatus,
} from '../api/admin'
import { useAuthStore } from '../stores/auth'


export type SelfCheckStatus = 'ok' | 'warn' | 'error' | 'unknown'

export type SelfCheckKey =
  | 'schema'
  | 'tables'
  | 'knowledge'
  | 'checkpoints'
  | 'deps'
  | 'models'
  | 'pricing'

export interface SelfCheckItem {
  key: SelfCheckKey
  status: SelfCheckStatus
  detail: string
  fixPath: string | null
  extra?: {
    count?: number
    total?: number
    priced?: number
    unpriced?: number
    days?: number
  }
}

export const SELF_CHECK_TTL_MS = 5 * 60_000

export const SELF_CHECK_FIX_PATHS: Record<SelfCheckKey, string | null> = {
  schema: '/schema-mismatch',
  tables: null,
  knowledge: '/knowledge/settings',
  checkpoints: null,
  deps: '/admin/deps',
  models: '/models',
  pricing: '/billing',
}

export const SELF_CHECK_SUMMARY_KEYS: readonly SelfCheckKey[] = [
  'schema',
  'tables',
  'knowledge',
  'checkpoints',
  'deps',
]

const PRICE_COVERAGE_URL = '/v1/admin/billing/price-coverage'

interface PriceCoverageLite {
  period_days?: number
  total_models?: number
  priced_models?: number
  unpriced_models?: number
}


const items = ref<SelfCheckItem[]>([])
const loading = ref(false)
const error = ref('')
const fetchedAt = ref(0)

let inFlight: Promise<void> | null = null

function errorText(e: unknown): string {
  const err = e as { response?: { data?: { error?: unknown } }; message?: string }
  const server = err?.response?.data?.error
  if (typeof server === 'string' && server) return server
  return typeof err?.message === 'string' ? err.message : ''
}

function isFresh(now: number): boolean {
  return fetchedAt.value > 0 && now - fetchedAt.value < SELF_CHECK_TTL_MS
}


async function readSummary(): Promise<{ checks: DiagSummaryCheck[]; error: string }> {
  try {
    const res = await getDiagnosticsSummary()
    return { checks: Array.isArray(res.checks) ? res.checks : [], error: '' }
  } catch (e) {
    return { checks: [], error: errorText(e) }
  }
}

async function readModelCount(): Promise<{ ok: boolean; count: number; error: string }> {
  try {
    const models = await listModels()
    return { ok: true, count: Array.isArray(models) ? models.length : 0, error: '' }
  } catch (e) {
    return { ok: false, count: 0, error: errorText(e) }
  }
}

async function readPriceCoverage(): Promise<PriceCoverageLite | null> {
  try {
    const resp = await api.get(PRICE_COVERAGE_URL, { __silent: true })
    const data = (resp?.data?.data ?? resp?.data) as PriceCoverageLite | undefined
    if (!data || typeof data.total_models !== 'number') return null
    return data
  } catch {
    return null
  }
}

function normalizeStatus(status: DiagSummaryStatus | undefined): SelfCheckStatus {
  switch (status) {
    case 'ok':
    case 'warn':
    case 'error':
    case 'unknown':
      return status
    default:
      return 'unknown'
  }
}

export function buildSelfCheckItems(
  checks: DiagSummaryCheck[],
  modelCount: { ok: boolean; count: number },
  coverage: PriceCoverageLite | null,
): SelfCheckItem[] {
  const byKey = new Map(checks.map(c => [c.id, c]))
  const out: SelfCheckItem[] = SELF_CHECK_SUMMARY_KEYS.map(key => {
    const hit = byKey.get(key)
    return {
      key,
      status: normalizeStatus(hit?.status),
      detail: hit?.detail ?? '',
      fixPath: SELF_CHECK_FIX_PATHS[key],
    }
  })

  out.push({
    key: 'models',
    status: modelCount.ok ? (modelCount.count > 0 ? 'ok' : 'error') : 'unknown',
    detail: '',
    fixPath: SELF_CHECK_FIX_PATHS.models,
    extra: { count: modelCount.count },
  })

  if (coverage) {
    const total = Math.max(0, Math.trunc(coverage.total_models ?? 0))
    const priced = Math.max(0, Math.trunc(coverage.priced_models ?? 0))
    const unpriced =
      typeof coverage.unpriced_models === 'number'
        ? Math.max(0, Math.trunc(coverage.unpriced_models))
        : Math.max(0, total - priced)
    out.push({
      key: 'pricing',
      status: total <= 0 ? 'unknown' : unpriced > 0 ? 'warn' : 'ok',
      detail: '',
      fixPath: SELF_CHECK_FIX_PATHS.pricing,
      extra: {
        total,
        priced,
        unpriced,
        days: Math.max(0, Math.trunc(coverage.period_days ?? 90)),
      },
    })
  }

  return out
}

async function collect(): Promise<{ items: SelfCheckItem[]; error: string }> {
  const [summary, models, coverage] = await Promise.all([
    readSummary(),
    readModelCount(),
    readPriceCoverage(),
  ])

  return {
    items: buildSelfCheckItems(summary.checks, models, coverage),
    error: summary.error || models.error,
  }
}

function load(force: boolean): Promise<void> {
  if (!force && isFresh(Date.now())) return Promise.resolve()
  if (inFlight) return inFlight

  loading.value = true
  inFlight = (async () => {
    const result = await collect()
    items.value = result.items
    error.value = result.error
    fetchedAt.value = result.error ? 0 : Date.now()
  })().finally(() => {
    loading.value = false
    inFlight = null
  })

  return inFlight
}

export function resetSelfCheckForTest(): void {
  inFlight = null
  items.value = []
  loading.value = false
  error.value = ''
  fetchedAt.value = 0
}


export function useSelfCheck() {
  const auth = useAuthStore()

  const available = computed(() => {
    try {
      return !!auth?.isPlatformOwner
    } catch {
      return false
    }
  })

  const overall = computed<SelfCheckStatus>(() => {
    const list = items.value
    if (!list.length) return 'unknown'
    if (list.some(i => i.status === 'error')) return 'error'
    if (list.some(i => i.status === 'warn')) return 'warn'
    if (list.some(i => i.status === 'unknown')) return 'unknown'
    return 'ok'
  })

  const issueCount = computed(
    () => items.value.filter(i => i.status === 'error' || i.status === 'warn').length,
  )

  function ensureLoaded(): Promise<void> {
    if (!available.value) return Promise.resolve()
    return load(false)
  }

  function refresh(): Promise<void> {
    if (!available.value) return Promise.resolve()
    return load(true)
  }

  return {
    available,
    items,
    loading,
    error,
    fetchedAt,
    overall,
    issueCount,
    ensureLoaded,
    refresh,
  }
}
