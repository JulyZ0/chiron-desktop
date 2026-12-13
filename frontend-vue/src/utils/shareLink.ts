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

// 进程内桥 / WebView 自己的伪 authority：它们长得像合法 URL，但谁也访问不到。
//   - `local`         ← gatewaybridge 给进程内请求填的 Host（Go 侧 requestAuthorityUsable 同款）
//   - `wails*`        ← Wails 资源服务器，只在 WebView 内部有意义
// 判断口径与 internal/api 的 requestAuthorityUsable 保持一致：
// 单段裸主机名不算地址，IP / 带点域名 / localhost 才算。
const PSEUDO_HOSTS = new Set(['local', 'wails', 'wails.localhost', 'localhost.localdomain'])
const IPV4_RE = /^\d{1,3}(\.\d{1,3}){3}$/

export function isUsableHttpUrl(value: string): boolean {
  const raw = (value ?? '').trim()
  if (!isAbsoluteHttpUrl(raw)) return false
  let parsed: URL
  try {
    parsed = new URL(raw)
  } catch {
    return false
  }
  if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') return false
  const host = parsed.hostname.toLowerCase().replace(/^\[/, '').replace(/\]$/, '')
  if (!host || PSEUDO_HOSTS.has(host)) return false
  if (host === 'localhost' || IPV4_RE.test(host)) return true
  if (host.includes(':')) return true
  return host.includes('.')
}

// 链接是否只对「跑服务的那台机器」有意义（回环地址）。
// 桌面版没有公网域名，服务端会回落到 http://127.0.0.1:<端口>：
// 这种链接能打开，但复制给别人的时候必须说清楚。
export function isLoopbackUrl(value: string): boolean {
  const raw = (value ?? '').trim()
  if (!isAbsoluteHttpUrl(raw)) return false
  let parsed: URL
  try {
    parsed = new URL(raw)
  } catch {
    return false
  }
  const host = parsed.hostname.toLowerCase().replace(/^\[/, '').replace(/\]$/, '')
  if (host === 'localhost') return true
  if (host === '::1' || host === '0:0:0:0:0:0:0:1') return true
  return IPV4_RE.test(host) && host.startsWith('127.')
}

export function resolveShareUrl(
  provided: string | null | undefined,
  origin: string,
  token: string,
): string {
  const serverUrl = (provided ?? '').trim()
  // 服务端给了可用地址就用它（配了对外地址 / 真实 Host 的情况）。
  if (serverUrl && isUsableHttpUrl(serverUrl)) return serverUrl
  // 给了地址但 authority 是伪主机（例如旧版后端拼出来的 http://local/s/x）：
  // 当作没给，回落到当前页面的 origin，别把一个打不开的链接复制给用户。
  if (serverUrl && !isAbsoluteHttpUrl(serverUrl)) throw new ShareLinkUnavailableError('not-absolute')

  const base = (origin ?? '').trim().replace(/\/+$/, '')
  if (!isUsableHttpUrl(base)) throw new ShareLinkUnavailableError('not-configured')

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
