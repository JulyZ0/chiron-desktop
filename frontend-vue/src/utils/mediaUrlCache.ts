export interface MediaCacheScope {
  userId: string
  tenantId: string
  mode: string
  origin: string
}

export function normalizeMediaScope(raw: Partial<MediaCacheScope> | undefined | null): MediaCacheScope {
  return {
    userId: String(raw?.userId ?? ''),
    tenantId: String(raw?.tenantId ?? ''),
    mode: String(raw?.mode ?? ''),
    origin: String(raw?.origin ?? ''),
  }
}

export function mediaScopeKey(raw: Partial<MediaCacheScope> | undefined | null): string {
  const s = normalizeMediaScope(raw)
  return `${s.origin}|${s.mode}|${s.tenantId}|${s.userId}`
}

export interface MediaCacheEntry {
  url: string
  exp: number
}

export const MEDIA_CACHE_EXPIRY_MARGIN_MS = 30_000

export class MediaUrlCache {
  private entries = new Map<string, MediaCacheEntry>()
  private scope = ''

  setScope(raw: Partial<MediaCacheScope> | undefined | null): void {
    const next = mediaScopeKey(raw)
    if (next !== this.scope) {
      this.entries.clear()
      this.scope = next
    }
  }

  get currentScope(): string {
    return this.scope
  }

  private key(id: string): string {
    return `${this.scope}::${id}`
  }

  get(id: string, now = Date.now()): MediaCacheEntry | null {
    const hit = this.entries.get(this.key(id))
    if (!hit) return null
    if (hit.exp - MEDIA_CACHE_EXPIRY_MARGIN_MS <= now) {
      this.entries.delete(this.key(id))
      return null
    }
    return hit
  }

  set(id: string, url: string, exp: number): void {
    this.entries.set(this.key(id), { url, exp })
  }

  invalidate(id: string): void {
    this.entries.delete(this.key(id))
  }

  clear(): void {
    this.entries.clear()
  }

  prune(now = Date.now()): void {
    for (const [key, value] of this.entries) {
      if (value.exp - MEDIA_CACHE_EXPIRY_MARGIN_MS <= now) this.entries.delete(key)
    }
  }

  get size(): number {
    return this.entries.size
  }
}

export function canRenderFileUrlDirectly(
  raw: string,
  options: { selfOrigin?: string; trustedOrigins?: string[] } = {},
): boolean {
  const text = String(raw || '').trim()
  if (!text) return false
  if (text.startsWith('//')) return false
  if (text.startsWith('/')) return text.startsWith('/media/') || text.startsWith('/v1/')
  const lower = text.toLowerCase()
  if (lower.startsWith('blob:')) return true
  if (lower.startsWith('data:')) {
    return ['data:image/png', 'data:image/jpeg', 'data:image/webp', 'data:image/gif'].some(p =>
      lower.startsWith(p),
    )
  }
  let url: URL
  try {
    url = new URL(text)
  } catch {
    return false
  }
  if (url.protocol !== 'http:' && url.protocol !== 'https:') return false
  const trusted = new Set<string>()
  const self = options.selfOrigin ? normalizeOrigin(options.selfOrigin) : ''
  if (self) trusted.add(self)
  for (const origin of options.trustedOrigins ?? []) {
    const normalized = normalizeOrigin(origin)
    if (normalized) trusted.add(normalized)
  }
  return trusted.has(url.origin)
}

function normalizeOrigin(value: string): string {
  try {
    const url = new URL(value)
    if (url.protocol !== 'http:' && url.protocol !== 'https:') return ''
    return url.origin
  } catch {
    return ''
  }
}
