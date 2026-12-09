// 用 Wails Events 替代 EventSource/fetch-SSE。
//
// 为什么必须换：SSE 的 Go 侧 handler 用 http.Flusher + 常驻 for/select 推送，
// 进程内桥的 ResponseRecorder 不支持它的阻塞语义（会死循环撑爆 body）。所以
// SSE 不走桥，改由 gatewaybridge.StreamService 订阅事件总线、再用 Events.Emit 推过来。
//
// 与 HTTP SSE 的差异（都由这里补齐或明确放弃）：
//   - 没有 Last-Event-ID 自动重放 → 订阅建立后用 Replay 补一次缺口
//   - 没有物理连接可探测 → 保留外层的心跳看门狗，靠「事件静默」判定失联
//
// 类型就地声明（结构兼容 index.ts 的 SSEConnectionOptions / SSEHandle），
// 避免与 index.ts 形成循环依赖。

/** 这里只用到 options 的这两个字段，其余（heartbeat / reconnect）由外层负责。 */
export interface SSEBridgeOptions {
  initialLastEventId?: string
  onLastEventId?: (id: string) => void
}

export interface SSEBridgeMeta {
  id: string
}

export interface SSEBridgeHandle {
  close(): void
}

const SUBSCRIBE_FQN =
  'github.com/JulyZ0/chiron-desktop/internal/shell/gatewaybridge.StreamService.Subscribe'
const UNSUBSCRIBE_FQN =
  'github.com/JulyZ0/chiron-desktop/internal/shell/gatewaybridge.StreamService.Unsubscribe'
const REPLAY_FQN =
  'github.com/JulyZ0/chiron-desktop/internal/shell/gatewaybridge.StreamService.Replay'

const SSE_EVENT_NAME = 'chiron:sse'

interface WailsEventEnvelope {
  data?: {
    subId?: string
    event?: { id?: string; type?: string; data?: unknown }
  }
}

interface WailsRuntime {
  Call?: { ByName?: (name: string, ...args: unknown[]) => Promise<unknown> }
  Events?: { On?: (name: string, cb: (ev: WailsEventEnvelope) => void) => (() => void) | undefined }
}

function runtime(): WailsRuntime | null {
  const wails = (globalThis as { wails?: WailsRuntime }).wails
  if (!wails?.Call?.ByName || !wails?.Events?.On) return null
  return wails
}

/**
 * 判断这个 SSE 端点能不能走桥。
 *
 * 只接管两种：会话事件流（`?session_id=`）与用户交互流（`/v1/agent/interactions/stream`）。
 * 其他 SSE 端点（如果将来出现）继续走原 HTTP 实现——不要在类型不明时猜。
 */
export function bridgeableStream(url: string): { sessionId: string; path: string } | null {
  if (!runtime()) return null
  let parsed: URL
  try {
    parsed = new URL(url, 'http://local.invalid')
  } catch {
    return null
  }
  const sessionId = parsed.searchParams.get('session_id') ?? ''
  const isInteractionStream = /\/v1\/agent\/interactions\/stream$/.test(parsed.pathname)
  if (!sessionId && !isInteractionStream) return null
  return { sessionId, path: parsed.pathname }
}

export function openEventStreamViaBridge(
  url: string,
  onMessage: (data: unknown, meta: SSEBridgeMeta) => void,
  onError: (() => void) | undefined,
  opts: SSEBridgeOptions,
): SSEBridgeHandle | null {
  const rt = runtime()
  if (!rt) return null
  const target = bridgeableStream(url)
  if (!target) return null

  const call = rt.Call!.ByName!
  const subscribe = rt.Events!.On!

  let closed = false
  let subId = ''
  let lastEventId = opts.initialLastEventId ?? ''
  let delivering = false

  const deliver = (data: unknown, id: string) => {
    if (closed) return
    delivering = true
    try {
      onMessage(data, { id })
    } finally {
      delivering = false
    }
  }

  const off = subscribe(SSE_EVENT_NAME, (envelope) => {
    const payload = envelope?.data
    if (!payload || payload.subId !== subId) return
    const event = payload.event
    if (!event) return
    if (event.id) {
      lastEventId = event.id
      opts.onLastEventId?.(lastEventId)
    }
    deliver(event.data ?? event, lastEventId)
  })

  void (async () => {
    try {
      const id = (await call(SUBSCRIBE_FQN, target.sessionId)) as string
      if (closed) {
        await call(UNSUBSCRIBE_FQN, id).catch(() => undefined)
        return
      }
      subId = id

      // 订阅建立前可能错过事件：按 lastEventId 补一次缺口。
      // 交互流的 Go 侧事件没有 session 关联（SessionID 为空），不适用 Replay。
      if (target.sessionId && lastEventId) {
        const missed = (await call(REPLAY_FQN, target.sessionId, lastEventId).catch(
          () => [],
        )) as Array<{ id?: string; data?: unknown }>
        for (const event of missed ?? []) {
          if (closed) return
          if (event.id) {
            lastEventId = event.id
            opts.onLastEventId?.(lastEventId)
          }
          deliver(event.data ?? event, lastEventId)
        }
      }
    } catch {
      if (!closed) onError?.()
    }
  })()

  return {
    close() {
      if (closed) return
      closed = true
      off?.()
      if (subId) {
        void call(UNSUBSCRIBE_FQN, subId).catch(() => undefined)
      }
    },
  }
}
