export const BACKOFF_BASE_MS = 5000
export const BACKOFF_CAP_MS = 600_000
export const BACKOFF_MAX_RETRIES = 3
export const BACKOFF_JITTER = 0.15

export function isRateLimitStatus(status?: number | null): boolean {
  return status === 429 || status === 503
}

export function readRetryable(value: unknown): boolean | undefined {
  return typeof value === 'boolean' ? value : undefined
}


export const IDEMPOTENCY_KEY_HEADER = 'Idempotency-Key'

export function readHeader(headers: unknown, name: string): string {
  if (!headers || typeof headers !== 'object') return ''
  const target = name.toLowerCase()
  const holder = headers as Record<string, unknown> & {
    get?: (key: string) => unknown
    toJSON?: () => Record<string, unknown>
  }
  if (typeof holder.get === 'function') {
    const direct = holder.get(name)
    if (typeof direct === 'string' && direct.trim()) return direct.trim()
    const lower = holder.get(target)
    if (typeof lower === 'string' && lower.trim()) return lower.trim()
  }
  const flat = typeof holder.toJSON === 'function' ? holder.toJSON() : holder
  for (const [key, value] of Object.entries(flat || {})) {
    if (key.toLowerCase() !== target) continue
    if (typeof value === 'string' && value.trim()) return value.trim()
  }
  return ''
}

export function isIdempotentMethod(method?: string | null): boolean {
  const m = String(method ?? 'get').trim().toLowerCase()
  return m === 'get' || m === 'head' || m === 'options'
}

export function isUploadPayload(data: unknown, contentType?: unknown): boolean {
  const ct = typeof contentType === 'string' ? contentType.toLowerCase() : ''
  if (ct.includes('multipart/form-data')) return true
  if (typeof FormData !== 'undefined' && data instanceof FormData) return true
  return false
}

export interface ReplayInput {
  method?: string | null
  idempotencyKey?: string | null
  isUpload?: boolean
  retryDisabled?: boolean
}

export type ReplayReason =
  | 'idempotent_method'
  | 'idempotency_key'
  | 'retry_disabled'
  | 'upload_not_replayable'
  | 'unsafe_method'

export interface ReplayVerdict {
  safe: boolean
  reason: ReplayReason
}

export function replayVerdict(input: ReplayInput): ReplayVerdict {
  if (input.retryDisabled) return { safe: false, reason: 'retry_disabled' }
  if (input.isUpload) return { safe: false, reason: 'upload_not_replayable' }
  if (isIdempotentMethod(input.method)) return { safe: true, reason: 'idempotent_method' }
  if (typeof input.idempotencyKey === 'string' && input.idempotencyKey.trim()) {
    return { safe: true, reason: 'idempotency_key' }
  }
  return { safe: false, reason: 'unsafe_method' }
}

export function shouldRetryResponse(status?: number | null, retryable?: boolean): boolean {
  if (retryable !== undefined) return retryable
  return isRateLimitStatus(status)
}

export function backoffDelay(attempt: number, random: () => number = Math.random): number {
  const n = Math.max(1, Math.floor(attempt))
  const raw = Math.max(BACKOFF_BASE_MS, BACKOFF_BASE_MS) * Math.pow(2, n - 1)
  const jitter = 1 + (random() * 2 - 1) * BACKOFF_JITTER
  return Math.min(Math.round(raw * jitter), BACKOFF_CAP_MS)
}

export function canAutoRetry(attempt: number): boolean {
  return attempt < BACKOFF_MAX_RETRIES
}

export function parseRetryAfter(header: unknown, now: number = Date.now()): number | null {
  if (header == null) return null
  const raw = String(header).trim()
  if (!raw) return null

  if (/^\d+$/.test(raw)) {
    const seconds = Number(raw)
    return Number.isFinite(seconds) ? Math.max(0, seconds * 1000) : null
  }

  const at = Date.parse(raw)
  if (Number.isNaN(at)) return null
  return Math.max(0, at - now)
}

export function resolveWaitMs(
  attempt: number,
  retryAfterHeader?: unknown,
  random: () => number = Math.random,
  now: number = Date.now(),
): number {
  const fromServer = parseRetryAfter(retryAfterHeader, now)
  const wait = fromServer ?? backoffDelay(attempt, random)
  return Math.min(Math.max(0, wait), BACKOFF_CAP_MS)
}

export function parseRetryAfterParams(body: unknown): number | null {
  const raw = (body as { params?: { retry_after_seconds?: unknown } } | undefined)?.params
    ?.retry_after_seconds
  const seconds = typeof raw === 'string' ? Number(raw) : raw
  if (typeof seconds !== 'number' || !Number.isFinite(seconds)) return null
  return seconds > 0 ? seconds * 1000 : null
}

export function resolveResponseWaitMs(
  attempt: number,
  retryAfterHeader: unknown,
  body: unknown,
  random: () => number = Math.random,
  now: number = Date.now(),
): number {
  const fromHeader = parseRetryAfter(retryAfterHeader, now)
  const fromBody = fromHeader == null ? parseRetryAfterParams(body) : null
  const wait = fromHeader ?? fromBody ?? backoffDelay(attempt, random)
  return Math.min(Math.max(0, wait), BACKOFF_CAP_MS)
}
