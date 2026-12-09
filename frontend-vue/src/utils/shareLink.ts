export const SHARE_PATH_PREFIX = '/s/'

export function sharePath(token: string): string {
  return `${SHARE_PATH_PREFIX}${encodeURIComponent(token)}`
}

export type ShareLinkErrorReason =
  | 'not-configured'
  | 'not-absolute'

export class ShareLinkUnavailableError extends Error {
  readonly reason: ShareLinkErrorReason

  constructor(reason: ShareLinkErrorReason) {
    super(
      reason === 'not-absolute'
        ? 'share url from server is not an absolute http(s) url'
        : 'share url unavailable: page is not served over http(s) and server did not provide one',
    )
    this.name = 'ShareLinkUnavailableError'
    this.reason = reason
  }
}

export function isAbsoluteHttpUrl(value: string): boolean {
  return /^https?:\/\/[^\s]+$/i.test(value)
}

export function resolveShareUrl(
  provided: string | null | undefined,
  origin: string,
  token: string,
): string {
  const serverUrl = (provided ?? '').trim()
  if (serverUrl) {
    if (!isAbsoluteHttpUrl(serverUrl)) throw new ShareLinkUnavailableError('not-absolute')
    return serverUrl
  }

  const base = (origin ?? '').trim().replace(/\/+$/, '')
  if (!isAbsoluteHttpUrl(base)) throw new ShareLinkUnavailableError('not-configured')

  const id = (token ?? '').trim()
  if (!id) throw new ShareLinkUnavailableError('not-configured')
  return `${base}${sharePath(id)}`
}

export function safeShareUrl(
  provided: string | null | undefined,
  origin: string,
  token: string,
): string {
  try {
    return resolveShareUrl(provided, origin, token)
  } catch {
    return ''
  }
}

export function shareUrl(token: string, origin?: string): string {
  const t = String(token ?? '').trim()
  if (!t) return ''
  const base = origin ?? (typeof window !== 'undefined' ? window.location.origin : '')
  return safeShareUrl(undefined, base, t)
}
