export interface AttachmentUrlOptions {
  selfOrigin?: string
  trustedOrigins?: string[]
  allowLoopbackHttp?: boolean
}

const LOOPBACK_HOSTS = new Set(['localhost', '127.0.0.1', '[::1]', '::1'])
const SAFE_RELATIVE_PREFIXES = ['/media/', '/v1/']
const SAFE_DATA_PREFIXES = ['data:image/png', 'data:image/jpeg', 'data:image/webp', 'data:image/gif']

function normalizeOrigin(value: string): string {
  try {
    const url = new URL(value)
    if (url.protocol !== 'http:' && url.protocol !== 'https:') return ''
    return url.origin
  } catch {
    return ''
  }
}

function isLoopbackHost(hostname: string): boolean {
  return LOOPBACK_HOSTS.has(hostname.toLowerCase())
}

export function sanitizeAttachmentUrl(raw: unknown, options: AttachmentUrlOptions = {}): string {
  const text = String(raw ?? '').trim()
  if (!text) return ''

  if (text.startsWith('//')) return ''

  if (text.startsWith('/')) {
    return SAFE_RELATIVE_PREFIXES.some(prefix => text.startsWith(prefix)) ? text : ''
  }

  const lower = text.toLowerCase()
  if (lower.startsWith('data:')) {
    return SAFE_DATA_PREFIXES.some(prefix => lower.startsWith(prefix)) ? text : ''
  }

  if (lower.startsWith('blob:')) return text

  let url: URL
  try {
    url = new URL(text)
  } catch {
    return ''
  }
  const allowLoopbackHttp = options.allowLoopbackHttp !== false
  const trusted = new Set<string>()
  const self = options.selfOrigin ? normalizeOrigin(options.selfOrigin) : ''
  if (self) trusted.add(self)
  for (const origin of options.trustedOrigins ?? []) {
    const normalized = normalizeOrigin(origin)
    if (normalized) trusted.add(normalized)
  }

  if (url.protocol === 'https:') {
    return trusted.has(url.origin) ? url.toString() : ''
  }
  if (url.protocol === 'http:') {
    if (!allowLoopbackHttp || !isLoopbackHost(url.hostname)) return ''
    if (trusted.size && !trusted.has(url.origin)) return ''
    return url.toString()
  }
  return ''
}

export { normalizeOrigin as normalizeAttachmentOrigin, isLoopbackHost }
