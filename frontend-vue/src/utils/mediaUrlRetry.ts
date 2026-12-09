export type MediaFailureKind = 'expired' | 'unauthorized' | 'gone' | 'transient' | 'unknown'

export interface MediaFailureInput {
  status?: number
  body?: string
  url?: string
  now?: number
}

export interface MediaRetryState {
  attempts: number
  nextAt: number
  lastKind: MediaFailureKind
}

export type MediaRetryAction =
  | { action: 'resign'; reason: MediaFailureKind }
  | { action: 'wait'; until: number; reason: MediaFailureKind }
  | { action: 'unavailable'; reason: MediaFailureKind }

export const MEDIA_RESIGN_LIMIT = 3
export const MEDIA_TRANSIENT_BACKOFF_MS = 1000
export const MEDIA_TRANSIENT_BACKOFF_MAX_MS = 8000

export function mediaUrlExpiry(url: string): number | null {
  const text = String(url || '')
  if (!text) return null
  let parsed: URL
  try {
    parsed = new URL(text, 'http://placeholder.local')
  } catch {
    return null
  }
  const raw = parsed.searchParams.get('exp') || parsed.searchParams.get('expires')
  if (!raw) return null
  const value = Number(raw)
  if (!Number.isFinite(value) || value <= 0) return null
  return value < 1e12 ? value * 1000 : value
}

export function classifyMediaFailure(input: MediaFailureInput): MediaFailureKind {
  const now = input.now ?? Date.now()
  const status = Number(input.status || 0)
  const body = String(input.body || '').toLowerCase()

  if (status === 404 || status === 410) return 'gone'
  if (status === 401 || status === 403) {
    return body.includes('expired') ? 'expired' : 'unauthorized'
  }

  const exp = mediaUrlExpiry(String(input.url || ''))
  if (exp !== null && exp <= now) return 'expired'

  if (status === 0 || status === 408 || status === 429 || status >= 500) return 'transient'
  if (body.includes('link expired')) return 'expired'
  return 'unknown'
}

export function nextMediaAction(
  state: MediaRetryState | undefined,
  kind: MediaFailureKind,
  now = Date.now(),
): MediaRetryAction {
  const attempts = state?.attempts ?? 0

  if (kind === 'gone') return { action: 'unavailable', reason: kind }

  if (kind === 'expired') {
    return attempts >= MEDIA_RESIGN_LIMIT
      ? { action: 'unavailable', reason: kind }
      : { action: 'resign', reason: kind }
  }

  if (kind === 'unauthorized') {
    return attempts >= MEDIA_RESIGN_LIMIT
      ? { action: 'unavailable', reason: kind }
      : { action: 'resign', reason: kind }
  }

  const backoff = Math.min(MEDIA_TRANSIENT_BACKOFF_MS * 2 ** attempts, MEDIA_TRANSIENT_BACKOFF_MAX_MS)
  const until = now + backoff
  return { action: 'wait', until, reason: kind }
}

export function recordMediaFailure(
  state: MediaRetryState | undefined,
  kind: MediaFailureKind,
  now = Date.now(),
): MediaRetryState {
  const attempts = (state?.attempts ?? 0) + 1
  const next = nextMediaAction(state, kind, now)
  return {
    attempts,
    nextAt: next.action === 'wait' ? next.until : 0,
    lastKind: kind,
  }
}

export function mediaUnavailableKey(kind: MediaFailureKind | undefined): string {
  switch (kind) {
    case 'gone':
      return 'media.unavailable_gone'
    case 'unauthorized':
      return 'media.unavailable_unauthorized'
    case 'expired':
      return 'media.unavailable_expired'
    case 'transient':
    case 'unknown':
      return 'media.unavailable_transient'
    default:
      return ''
  }
}
