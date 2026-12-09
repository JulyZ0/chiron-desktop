const LOOPBACK_HOSTS = new Set(['localhost', '127.0.0.1', '::1'])

export function isLoopbackHostname(hostname: string): boolean {
  const host = String(hostname || '').toLowerCase().replace(/^\[|\]$/g, '')
  if (LOOPBACK_HOSTS.has(host)) return true
  return /^127\./.test(host)
}

export interface ApiUrlVerdict {
  ok: boolean
  url?: string
  isLoopback?: boolean
  reason?: string
  messageKey?: string
}

export function classifyApiUrl(raw: string, options: { allowInsecure?: boolean } = {}): ApiUrlVerdict {
  const text = String(raw || '').trim()
  if (!text) return { ok: false, reason: 'empty', messageKey: 'apiUrl.empty' }

  let url: URL
  try {
    url = new URL(text)
  } catch {
    return { ok: false, reason: 'unparsable', messageKey: 'apiUrl.unparsable' }
  }
  if (url.protocol !== 'https:' && url.protocol !== 'http:') {
    return { ok: false, reason: 'scheme', messageKey: 'apiUrl.scheme' }
  }
  if (url.username || url.password) {
    return { ok: false, reason: 'credentials-in-url', messageKey: 'apiUrl.credentialsInUrl' }
  }

  const loopback = isLoopbackHostname(url.hostname)
  if (url.protocol === 'http:' && !loopback && options.allowInsecure !== true) {
    return {
      ok: false,
      reason: 'insecure-scheme',
      isLoopback: false,
      messageKey: 'apiUrl.insecure',
    }
  }
  return { ok: true, url: url.origin, isLoopback: loopback }
}

export function canSendCredentials(
  raw: string,
  options: { allowInsecure?: boolean } = {},
): { ok: boolean; reason?: string } {
  const verdict = classifyApiUrl(raw, { allowInsecure: true })
  if (!verdict.ok) return { ok: false, reason: verdict.reason }
  const url = String(verdict.url || '')
  if (url.startsWith('https:') || verdict.isLoopback) return { ok: true }
  if (url.startsWith('http:') && options.allowInsecure === true) return { ok: true }
  return { ok: false, reason: 'plaintext-non-loopback' }
}
