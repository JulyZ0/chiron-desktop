// 进程内网关 adapter：把 axios 请求转成 Wails 绑定调用，不经 TCP。
//
// 设计取舍见 docs/plans/04-gateway.md：
//   - 只接管「有 Wails 运行时 + 桌面模式」的场景，浏览器调试仍走原 adapter
//   - 请求体统一转 base64（Go 侧 `[]byte` 走 JSON 会自动 base64），二进制上传不会坏
//   - 响应按 responseType 解码：json / text / blob / arraybuffer
//   - 多值响应头用 values（单值 map 会把 Set-Cookie 按 ", " 合并坏）
//
// 未实现：`onUploadProgress`（进程内没有网络层可观测进度）。带该回调的请求
// 会退回到默认 adapter——见 shouldBridge 的判定。
import type { AxiosAdapter, AxiosResponse, InternalAxiosRequestConfig } from 'axios'

const GATEWAY_FQN =
  'github.com/JulyZ0/chiron-desktop/internal/shell/gatewaybridge.Service.Do'

interface GatewayResponse {
  status: number
  body: string | null
  headers: Record<string, string>
  values: Record<string, string[]>
}

function callByName(): ((name: string, ...args: unknown[]) => Promise<unknown>) | null {
  const wails = (globalThis as { wails?: { Call?: { ByName?: unknown } } }).wails
  const fn = wails?.Call?.ByName
  return typeof fn === 'function'
    ? (fn as (name: string, ...args: unknown[]) => Promise<unknown>).bind(wails!.Call)
    : null
}

/** 桌面模式 + Wails 运行时可用时才接管。浏览器里调试时始终为 false。 */
export function shouldBridge(): boolean {
  const host = (globalThis as { chironDesktop?: { isDesktop?: boolean } }).chironDesktop
  return host?.isDesktop === true && callByName() !== null
}

function bytesToBase64(bytes: Uint8Array): string {
  let binary = ''
  const chunk = 0x8000
  for (let i = 0; i < bytes.length; i += chunk) {
    binary += String.fromCharCode.apply(null, Array.from(bytes.subarray(i, i + chunk)))
  }
  return btoa(binary)
}

function base64ToBytes(b64: string): Uint8Array {
  const binary = atob(b64)
  const out = new Uint8Array(binary.length)
  for (let i = 0; i < binary.length; i += 1) out[i] = binary.charCodeAt(i)
  return out
}

/** 把 baseURL + url + params 折成一个 path（丢掉 origin——桥只认 path）。 */
function resolvePath(config: InternalAxiosRequestConfig): string {
  const url = String(config.url ?? '')
  const base = String(config.baseURL ?? '')
  const full = /^https?:\/\//i.test(url)
    ? url
    : `${base.replace(/\/+$/, '')}/${url.replace(/^\/+/, '')}`
  const parsed = new URL(full, 'http://local.invalid')
  const params = config.params as Record<string, unknown> | undefined
  if (params && typeof params === 'object') {
    for (const [key, value] of Object.entries(params)) {
      if (value === undefined || value === null) continue
      if (Array.isArray(value)) {
        for (const item of value) parsed.searchParams.append(key, String(item))
      } else {
        parsed.searchParams.append(key, String(value))
      }
    }
  }
  return parsed.pathname + (parsed.search || '')
}

/** 请求体转 base64。FormData 交给 Response 序列化成 multipart，并同步 Content-Type 的 boundary。 */
async function encodeBody(config: InternalAxiosRequestConfig): Promise<string | null> {
  const data = config.data as unknown
  if (data === undefined || data === null || data === '') return null

  if (typeof data === 'string') {
    return bytesToBase64(new TextEncoder().encode(data))
  }
  if (typeof FormData !== 'undefined' && data instanceof FormData) {
    const serialized = new Response(data)
    const contentType = serialized.headers.get('content-type')
    if (contentType) config.headers.set('Content-Type', contentType)
    return bytesToBase64(new Uint8Array(await serialized.arrayBuffer()))
  }
  if (typeof Blob !== 'undefined' && data instanceof Blob) {
    return bytesToBase64(new Uint8Array(await data.arrayBuffer()))
  }
  if (data instanceof ArrayBuffer) {
    return bytesToBase64(new Uint8Array(data))
  }
  if (ArrayBuffer.isView(data)) {
    const view = data as ArrayBufferView
    return bytesToBase64(new Uint8Array(view.buffer, view.byteOffset, view.byteLength))
  }
  if (!config.headers.get('Content-Type')) {
    config.headers.set('Content-Type', 'application/json')
  }
  return bytesToBase64(new TextEncoder().encode(JSON.stringify(data)))
}

function flattenHeaders(config: InternalAxiosRequestConfig): Record<string, string> {
  const out: Record<string, string> = {}
  const raw = config.headers as unknown
  if (!raw) return out
  const entries =
    typeof (raw as { toJSON?: () => Record<string, unknown> }).toJSON === 'function'
      ? (raw as { toJSON: () => Record<string, unknown> }).toJSON()
      : (raw as Record<string, unknown>)
  for (const [key, value] of Object.entries(entries)) {
    if (value === undefined || value === null) continue
    out[key] = Array.isArray(value) ? value.join(', ') : String(value)
  }
  return out
}

function decodeBody(resp: GatewayResponse, config: InternalAxiosRequestConfig): unknown {
  const bytes = resp.body ? base64ToBytes(resp.body) : new Uint8Array()
  const type = config.responseType

  if (type === 'arraybuffer') return bytes.buffer
  if (type === 'blob') {
    const contentType = resp.headers['Content-Type'] || resp.headers['content-type'] || ''
    // TS 的 BlobPart 不接受 Uint8Array<ArrayBufferLike>，切成独立的 ArrayBuffer 再传。
    const buffer = bytes.buffer.slice(
      bytes.byteOffset,
      bytes.byteOffset + bytes.byteLength,
    ) as ArrayBuffer
    return new Blob([buffer], contentType ? { type: contentType } : undefined)
  }

  const text = new TextDecoder().decode(bytes)
  if (type === 'text') return text
  if (!text) return text
  try {
    return JSON.parse(text)
  } catch {
    // 204 / 空体 / 非 JSON 都走到这里：原样回文本，调用方自己判断。
    return text
  }
}

export const gatewayAdapter: AxiosAdapter = async (config) => {
  const invoke = callByName()
  if (!invoke) throw new Error('wails runtime unavailable')

  const request = {
    method: String(config.method ?? 'get').toUpperCase(),
    path: resolvePath(config),
    body: await encodeBody(config),
    headers: flattenHeaders(config),
  }

  const resp = (await invoke(GATEWAY_FQN, request)) as GatewayResponse
  const response: AxiosResponse = {
    data: decodeBody(resp, config),
    status: resp.status,
    statusText: '',
    headers: (resp.values ?? resp.headers ?? {}) as AxiosResponse['headers'],
    config,
    request,
  }
  return response
}
