// 前端自诊断：把启动时的真实环境写进应用日志（startup.log）。
//
// 走**同源** POST，因此即使进程内桥接或 apiUrl 都失效，这条上报仍能到达。
// 起因：界面出现"列表与健康面板全空"，而后端经实测完全正常
// （本地引导能签发 token、带 token 请求 /v1/system/components 返回真实数据）。
// 故障在前端请求链路，而 release 构建拿不到 webview 的 console，
// 所以让前端自己把事实写到唯一可读的日志里。
//
// 本文件在 main.ts 里以副作用方式导入，随应用启动执行一次。
// 诊断失败绝不影响启动：所有路径都吞掉异常。

interface DesktopHostShape {
  apiUrl?: string
  mode?: string
  isDesktop?: boolean
}

interface WailsShape {
  Call?: { ByName?: unknown }
}

// hasBrowser 判断当前是否在浏览器（webview）里。
//
// 这个模块在 main.ts 里以副作用方式导入，而单元测试跑在 Node 环境：
// 直接访问 location / window 会让整个测试文件在 import 阶段就崩掉
// （实测：ReferenceError: location is not defined）。
function hasBrowser(): boolean {
  return typeof window !== 'undefined' && typeof location !== 'undefined'
}

function reportDiagnostic(payload: Record<string, unknown>): void {
  if (!hasBrowser()) return
  try {
    const body = JSON.stringify({ at: new Date().toISOString(), ...payload })
    void fetch('/__chiron/diag', { method: 'POST', body, keepalive: true }).catch(() => {})
  } catch {
    // 静默：诊断本身不能影响启动。
  }
}

function bootSnapshot(tag: string): void {
  const host = (globalThis as { chironDesktop?: DesktopHostShape }).chironDesktop
  const wails = (globalThis as { wails?: WailsShape }).wails
  reportDiagnostic({
    event: tag,
    href: location.href,
    origin: location.origin,
    apiUrl: host?.apiUrl ?? null,
    mode: host?.mode ?? null,
    isDesktop: host?.isDesktop ?? null,
    hasWails: typeof wails === 'object' && wails !== null,
    hasByName: typeof wails?.Call?.ByName === 'function',
  })
}

// 运行时是异步加载的：模块求值那一刻 hasWails 一定是 false。
// 所以要复测，否则会把"还没加载"误判成"桥接坏了"（我第一次就这么误判了）。
const RECHECK_DELAYS_MS = [1500, 6000] as const

// 上报失败请求：能直接看出前端到底在跟谁说话、拿到什么状态码。
const MAX_REQUEST_REPORTS = 8
let requestReports = 0

function reportRequestFailure(status: number, url: string, detail: string): void {
  if (requestReports >= MAX_REQUEST_REPORTS) return
  requestReports += 1
  reportDiagnostic({ event: 'request-failed', status, url, detail })
}

export function installFrontendDiagnostics(): void {
  if (!hasBrowser()) return
  bootSnapshot('boot')
  for (const delay of RECHECK_DELAYS_MS) {
    setTimeout(() => bootSnapshot(`boot@${delay}ms`), delay)
  }

  window.addEventListener('error', event => {
    reportDiagnostic({
      event: 'error',
      message: String(event.message),
      source: String(event.filename),
    })
  })
  window.addEventListener('unhandledrejection', event => {
    reportDiagnostic({
      event: 'rejection',
      reason: String((event as PromiseRejectionEvent).reason),
    })
  })
}

// 记录一次请求结果（由 api 层的拦截器调用）。
export function reportApiFailure(status: number, url: string, detail: string): void {
  reportRequestFailure(status, url, detail)
}

// 通用诊断上报（给 SSE 等高频路径用），带总量上限避免刷爆日志。
const MAX_GENERIC_REPORTS = 80
let genericReports = 0

export function reportDiag(event: string, payload?: Record<string, unknown>): void {
  if (genericReports >= MAX_GENERIC_REPORTS) return
  genericReports += 1
  reportDiagnostic({ event, ...(payload ?? {}) })
}

// 记录一次成功请求（只报前几条，用于正向证明数据链路通了）。
const MAX_SUCCESS_REPORTS = 8
let successReports = 0

export function reportApiSuccess(status: number, url: string): void {
  if (successReports >= MAX_SUCCESS_REPORTS) return
  if (!url.startsWith('/v1/')) return
  successReports += 1
  reportDiagnostic({ event: 'request-ok', status, url })
}

installFrontendDiagnostics()
