import axios from 'axios'
import type { AxiosAdapter } from 'axios'
import { gatewayAdapter, shouldBridge } from './gatewayAdapter'
import { reportApiFailure, reportApiSuccess } from '../utils/frontendDiagnostics'
import { openEventStreamViaBridge } from './sseBridge'
import { describeApiError, serverErrorDetail } from '../utils/apiError'
import { toToolList, type ToolInfo } from '../utils/toolList'
import {
  canAutoRetry,
  isUploadPayload,
  readHeader,
  readRetryable,
  replayVerdict,
  resolveResponseWaitMs,
  shouldRetryResponse,
  IDEMPOTENCY_KEY_HEADER,
  type ReplayVerdict,
} from '../utils/rateLimitBackoff'
import { isNewerStreamId } from '../utils/streamId'
import type { WorkstationType } from '../types/workstation'

import { t } from '../i18n'
import { currentDeviceMode, isDevAuthBypassEnabled, type ChironMode } from '../stores/device'
import { sanitizeAttachmentUrl } from '../utils/safeAttachmentUrl'
import { redactText, summarizeApiError } from '../utils/redact'
import { canSendCredentials, classifyApiUrl } from '../utils/apiUrlPolicy'
import {
  MEDIA_CACHE_EXPIRY_MARGIN_MS,
  MediaUrlCache,
  canRenderFileUrlDirectly,
} from '../utils/mediaUrlCache'
type DesktopHost = {
  apiUrl?: string
  isDesktop?: boolean
  allowInsecure?: boolean
  deviceToken?: string
  getToken?: () => Promise<string>
  saveToken?: (token: string) => Promise<unknown>
  clearToken?: () => Promise<unknown>
}
const desktopHost = (globalThis as { chironDesktop?: DesktopHost }).chironDesktop
export const API_URL = desktopHost?.apiUrl || import.meta.env.VITE_API_URL || ''
const isDesktop = Boolean(desktopHost?.isDesktop)

const LOCAL_NOT_READY_RETRY_DELAYS_MS = [1000, 2000, 3000, 4000, 5000, 5000] as const

export function getDeviceMode(): ChironMode {
  return currentDeviceMode()
}

export type { ChironMode }

const DESKTOP_TOKEN_KEY = 'chiron_desktop_token'
let bearerToken = ''
let localBearerToken = ''

export type TokenScope = 'cloud' | 'local'

export function desktopDeviceToken(): string {
  const raw = desktopHost?.deviceToken
  return typeof raw === 'string' ? raw.trim() : ''
}

function requestToken(): string {
  if (getDeviceMode() === 'local') return desktopDeviceToken() || localBearerToken
  return bearerToken
}

let authGeneration = 0

export function currentAuthGeneration(): number {
  return authGeneration
}

let cancelInFlightLoader: Promise<{ requestManager: { cancelAll: () => void } } | null> | null = null

function cancelInFlightRequests(): void {
  cancelInFlightLoader ??= import('../utils/requestOptimizer').catch(() => null)
  void cancelInFlightLoader.then((mod) => {
    try {
      mod?.requestManager.cancelAll()
    } catch {
      // ignore
    }
  })
}

const authScopedResetHooks = new Set<() => void>()

export function registerAuthScopedReset(hook: () => void): () => void {
  authScopedResetHooks.add(hook)
  return () => {
    authScopedResetHooks.delete(hook)
  }
}

export function bumpAuthGeneration(reason = 'auth-switch'): number {
  authGeneration += 1
  cancelInFlightRequests()
  try {
    for (const hook of authScopedResetHooks) {
      try {
        hook()
      } catch {
        // ignore
      }
    }
    signedMediaCache.clear()
  } catch {
    // ignore
  }
  lastAuthExpiredAt = 0
  if (reason) {
    void reason
  }
  return authGeneration
}

function isStaleAuthRequest(config: unknown): boolean {
  const cfg = (config ?? {}) as { __authGeneration?: number; __authToken?: string }
  if (typeof cfg.__authGeneration === 'number' && cfg.__authGeneration !== authGeneration) return true
  if (typeof cfg.__authToken === 'string' && cfg.__authToken !== requestToken()) return true
  return false
}

export function setAuthToken(token: string, scope: TokenScope = 'cloud') {
  if (scope === 'local') {
    localBearerToken = token || ''
    return
  }
  bearerToken = token || ''
  if (!isDesktop || getDeviceMode() === 'local') return
  try {
    if (bearerToken) void desktopHost?.saveToken?.(bearerToken)
    else void desktopHost?.clearToken?.()
    localStorage.removeItem(DESKTOP_TOKEN_KEY)
  } catch {
    // ignore
  }
}

export async function loadDesktopToken(): Promise<string> {
  if (!isDesktop) return ''
  try {
    const stored = (await desktopHost?.getToken?.()) || ''
    if (stored) return stored
    const legacy = localStorage.getItem(DESKTOP_TOKEN_KEY) || ''
    if (legacy) {
      void desktopHost?.saveToken?.(legacy)
      localStorage.removeItem(DESKTOP_TOKEN_KEY)
    }
    return legacy
  } catch {
    return ''
  }
}

// 桌面模式优先走进程内桥（Wails 绑定 → 网关 handler 树，不经 TCP）。
//
// 可用性必须在**每次请求时**判定：Wails 运行时是懒加载的（`/wails/runtime.js`
// 异步 import），建实例时 `window.wails` 还不存在。带 onUploadProgress 的请求
// 退回默认 adapter——进程内没有网络层可观测进度。
const desktopBridgeAdapter: AxiosAdapter = (config) => {
  if (shouldBridge() && !config.onUploadProgress) {
    return gatewayAdapter(config)
  }
  return axios.getAdapter(axios.defaults.adapter)(config)
}

export const api = axios.create({
  baseURL: API_URL,
  timeout: 30000,
  withCredentials: !isDesktop,
  adapter: desktopBridgeAdapter,
})

function assertTransportSafe(url: string): { sendCredentials: boolean } {
  const verdict = classifyApiUrl(url, { allowInsecure: true })
  if (!verdict.ok) return { sendCredentials: true }
  return {
    sendCredentials: canSendCredentials(url, {
      allowInsecure: desktopHost?.allowInsecure === true,
    }).ok,
  }
}

api.interceptors.request.use((config) => {
  const token = requestToken()
  if (token) {
    const transport = assertTransportSafe(String(config.baseURL || API_URL || ''))
    if (transport.sendCredentials) {
      config.headers.set('Authorization', `Bearer ${token}`)
    } else {
      ;(config as { __anonymous?: boolean }).__anonymous = true
    }
  }
  config.__authGeneration = authGeneration
  config.__authToken = token
  return config
})

export async function recoverSession(sessionId: string) {
  return api.post(`/v1/agent/sessions/${encodeURIComponent(sessionId)}/recover`)
}

export async function submitApproval(params: {
  session_id: string
  tool_call_id: string
  approved: boolean
  decision?: 'approve' | 'reject' | 'edit'
  arguments?: string
  reason?: string
}): Promise<boolean> {
  const { data } = await api.post('/v1/agent/approval', params)
  return !!(data?.data?.ok ?? data?.ok)
}

export async function submitAnswer(params: {
  session_id: string
  tool_call_id: string
  answer: string
  declined?: boolean
}): Promise<boolean> {
  const { data } = await api.post('/v1/agent/answer', params)
  return !!(data?.data?.ok ?? data?.ok)
}

export async function steerRun(params: { session_id: string; text: string }): Promise<boolean> {
  const { data } = await api.post('/v1/agent/steer', params)
  return !!(data?.data?.ok ?? data?.ok ?? data?.success)
}

export async function updateConversation(id: string, patch: { title?: string; pinned?: boolean; tag?: string; alias?: string }) {
  const { data } = await api.put(`/v1/conversations/${encodeURIComponent(id)}`, patch)
  return data?.data
}


export interface Agent {
  id: string
  name: string
  description?: string
  system_prompt?: string
  tools?: unknown[]
  llm_config?: Record<string, unknown>
  max_turns: number
  timeout_seconds: number
  enabled: boolean
  kb_id?: string
  skills?: string[]
  plugins?: string[]
  workflows?: string[]
  user_id?: string
  visibility?: 'private' | 'tenant'
  created_at: string
  updated_at: string
}

export interface AgentSession {
  id: string
  agent_id?: string
  agent_name?: string
  task: string
  status: 'pending' | 'running' | 'completed' | 'failed'
  result?: string
  created_at: string
  updated_at: string
}

export async function listAgents(): Promise<Agent[]> {
  const { data } = await api.get('/v1/agents')
  return data?.data ?? []
}

export async function createAgent(body: Partial<Agent>): Promise<Agent> {
  const { data } = await api.post('/v1/agents', body, { __noRetry: true })
  return data?.data
}

export async function updateAgent(id: string, body: Partial<Agent>): Promise<Agent> {
  const { data } = await api.put(`/v1/agents/${encodeURIComponent(id)}`, body)
  return data?.data
}

export async function deleteAgent(id: string): Promise<void> {
  await api.delete(`/v1/agents/${encodeURIComponent(id)}`)
}

export async function runAgent(id: string, task: string): Promise<AgentSession> {
  const { data } = await api.post(`/v1/agents/${encodeURIComponent(id)}/run`, { task }, { __noRetry: true })
  return data?.data
}

export async function listAgentSessions(): Promise<AgentSession[]> {
  const { data } = await api.get('/v1/agents/sessions')
  return data?.data ?? []
}

export async function getAgentSession(id: string): Promise<AgentSession> {
  const { data } = await api.get(`/v1/agents/sessions/${encodeURIComponent(id)}`)
  return data?.data
}

export interface QuickExecuteResult {
  success: boolean
  session_id?: string
  trace_id?: string
  output?: string
  error?: string
  metadata?: {
    task_id?: string
    duration_ms?: number
    subtasks_completed?: number
  }
}

export async function getChatSessionMessages(sessionId: string) {
  const { data } = await api.get(`/v1/chat/sessions/${encodeURIComponent(sessionId)}/messages`)
  return data
}

export interface RewindWorkspace {
  requested: boolean
  checkpoint_id?: string
  applied: boolean
  degraded: boolean
  reason?: string
}

export interface RewindResult {
  session_id: string
  kept: number
  deleted: number
  removed_turns: number
  removed_tool_calls: number
  removed_folds: number
  workspace: RewindWorkspace
  already_at_or_after?: boolean
}

export interface RewindRequest {
  up_to_message_id?: string
  keep?: number
  rollback_checkpoint?: boolean
  checkpoint_id?: string
  force?: boolean
  mode?: string
  stash_dirty?: boolean
}

export async function rewindConversation(
  sessionId: string,
  body: RewindRequest,
): Promise<RewindResult> {
  const { data } = await api.post(
    `/v1/conversations/${encodeURIComponent(sessionId)}/rewind`,
    body,
  )
  return (data?.data ?? data) as RewindResult
}

export interface ToolOutputChunk {
  content: string
  total_bytes: number
  total_chars: number
  offset: number
  limit: number
  next_offset: number
}

export async function getToolCallOutput(
  sessionId: string,
  toolCallId: string,
  offset = 0,
  limit = 8192,
): Promise<ToolOutputChunk> {
  const { data } = await api.get(
    `/v1/chat/sessions/${encodeURIComponent(sessionId)}/tool-calls/${encodeURIComponent(toolCallId)}/output`,
    { params: { offset, limit } },
  )
  return data?.data
}

export interface ShareInfo {
  share_id: string
  created_at?: string
  has_password?: boolean
  max_views?: number | null
}

export async function createShare(
  sessionId: string,
  messageIds: string[],
  protection?: { password?: string; maxViews?: number },
): Promise<ShareInfo> {
  const body: Record<string, unknown> = { message_ids: messageIds }
  if (protection?.password) body.password = protection.password
  if (typeof protection?.maxViews === 'number') body.max_views = protection.maxViews
  const { data } = await api.post(`/v1/conversations/${encodeURIComponent(sessionId)}/share`, body)
  return data?.data
}

export async function getActiveShare(sessionId: string): Promise<ShareInfo> {
  const { data } = await api.get(`/v1/conversations/${encodeURIComponent(sessionId)}/share`)
  return data?.data
}

export async function revokeShare(sessionId: string): Promise<void> {
  await api.delete(`/v1/conversations/${encodeURIComponent(sessionId)}/share`)
}

export interface SharedMessage {
  role: 'user' | 'assistant'
  content: string
  created_at: string
}

export interface PublicShare {
  id: string
  title: string
  created_at: string
  messages: SharedMessage[]
}

export const PUBLIC_SHARE_TIMEOUT_MS = 10_000

export async function getPublicShare(shareId: string, password?: string): Promise<PublicShare> {
  const headers = password ? { 'X-Share-Password': password } : undefined
  const { data } = await api.get(`/v1/share/${encodeURIComponent(shareId)}`, {
    timeout: PUBLIC_SHARE_TIMEOUT_MS,
    __silent: true,
    headers,
  })
  const payload = data?.data
  if (!payload || typeof payload !== 'object') {
    throw new Error('share: empty payload')
  }
  return payload as PublicShare
}


declare module 'axios' {
  export interface AxiosRequestConfig {
    __silent?: boolean
    __noRetry?: boolean
    __authGeneration?: number
    __authToken?: string
  }
}

function requestReplayVerdict(config: unknown): ReplayVerdict {
  const cfg = (config ?? {}) as {
    method?: string
    headers?: unknown
    data?: unknown
    __noRetry?: boolean
  }
  return replayVerdict({
    method: cfg.method,
    idempotencyKey: readHeader(cfg.headers, IDEMPOTENCY_KEY_HEADER),
    isUpload: isUploadPayload(cfg.data, readHeader(cfg.headers, 'content-type')),
    retryDisabled: cfg.__noRetry === true,
  })
}

const AUTH_EXPIRED_NOTICE_MS = 10_000
let lastAuthExpiredAt = 0

api.interceptors.response.use(
  (response) => {
    // 诊断：记录前几条成功的 /v1 请求，用来正向证明"数据确实拉到了"。
    reportApiSuccess(response.status, String(response.config?.url ?? ''))
    return response
  },
  async (error) => {
    if (error.config?.__silent === true) return Promise.reject(error)
    if (axios.isCancel(error) || error.code === 'ERR_CANCELED') {
      return Promise.reject(error)
    }
    const status: number | undefined = error.response?.status
    // 把失败请求也写进诊断日志（上限 8 条）：能直接看出前端在跟谁说话、拿到什么状态码。
    reportApiFailure(
      typeof status === 'number' ? status : 0,
      String(error.config?.url ?? ''),
      String(error.message ?? ''),
    )
    const retryable = readRetryable(error.response?.data?.retryable)

    // 进程内网关尚未构建完成时，桥接会抛 "gateway not ready"（没有 HTTP 状态码）。
    // 这不是错误，而是启动时序：实测首屏 8 个请求全部撞在这里，而日志显示
    // gateway:ready 只晚了几十毫秒。不重试就会以"空列表 + 空健康面板"呈现且不会自愈。
    // 复用与 503 相同的退避表，避免再造一套节奏。
    const gatewayStarting =
      (typeof status !== 'number' || status === 0) &&
      String(error?.message ?? '').toLowerCase().includes('gateway not ready')
    if (gatewayStarting && getDeviceMode() === 'local') {
      const startConfig = error.config as (typeof error.config & { __localReadyRetry?: number }) | undefined
      const startAttempt = (startConfig?.__localReadyRetry ?? 0) + 1
      const startDelayMs = LOCAL_NOT_READY_RETRY_DELAYS_MS[startAttempt - 1]
      if (startConfig && startDelayMs !== undefined && requestReplayVerdict(error.config).safe) {
        startConfig.__localReadyRetry = startAttempt
        await new Promise(resolve => setTimeout(resolve, startDelayMs))
        return api.request(startConfig)
      }
    }

    if (status === 503 && getDeviceMode() === 'local' && retryable !== true) {
      const localConfig = error.config as (typeof error.config & { __localReadyRetry?: number }) | undefined
      const localAttempt = (localConfig?.__localReadyRetry ?? 0) + 1
      const delayMs = LOCAL_NOT_READY_RETRY_DELAYS_MS[localAttempt - 1]
      const localReplay = requestReplayVerdict(error.config)
      if (localConfig && localReplay.safe && delayMs !== undefined && !isStaleAuthRequest(error.config)) {
        localConfig.__localReadyRetry = localAttempt
        await new Promise(resolve => setTimeout(resolve, delayMs))
        if (isStaleAuthRequest(error.config)) return Promise.reject(error)
        return api.request(localConfig)
      }
      const base = t('errors.local_service_not_ready')
      const detail = serverErrorDetail(error, '')
      const safeDetail = redactText(detail)
      const message = safeDetail ? `${base}（${safeDetail}）` : base
      error.message = message
      const summary = summarizeApiError(error)
      if (summary.requestId) {
        ;(error as { __requestId?: string }).__requestId = summary.requestId
      }
      const payload = error.response?.data
      if (payload && typeof payload === 'object') {
        payload.code = 'local_service_not_ready'
      }
      window.dispatchEvent(new CustomEvent('api:error', { detail: { message } }))
      return Promise.reject(error)
    }

    if (shouldRetryResponse(status, retryable)) {
      const config = error.config as (typeof error.config & { __rateLimitRetry?: number }) | undefined
      const attempt = (config?.__rateLimitRetry ?? 0) + 1
      const replay = requestReplayVerdict(error.config)
      if (config && replay.safe && canAutoRetry(attempt) && !isStaleAuthRequest(error.config)) {
        config.__rateLimitRetry = attempt
        const waitMs = resolveResponseWaitMs(
          attempt,
          error.response?.headers?.['retry-after'],
          error.response?.data,
        )
        if (attempt === 1) {
          window.dispatchEvent(new CustomEvent('api:error', {
            detail: { message: t('errors.server_busy_retrying_automatically_in_n_seconds', { n: Math.ceil(waitMs / 1000) }) },
          }))
        }
        await new Promise(resolve => setTimeout(resolve, waitMs))
        if (isStaleAuthRequest(error.config)) return Promise.reject(error)
        return api.request(config)
      }
      window.dispatchEvent(new CustomEvent('api:error', {
        detail: { message: t('errors.server_busy_please_try_again_later') },
      }))
      return Promise.reject(error)
    }

    if (status === 501 && getDeviceMode() === 'local') {
      const message = t('errors.local_mode_feature_unavailable')
      error.message = message
      const detail = error.response?.data
      if (detail && typeof detail === 'object') {
        detail.code = 'local_mode_feature_unavailable'
      }
      window.dispatchEvent(new CustomEvent('api:error', { detail: { message } }))
      return Promise.reject(error)
    }

    if (status === 401) {
      if (isStaleAuthRequest(error.config)) return Promise.reject(error)
      if (isDevAuthBypassEnabled()) {
        return Promise.reject(error)
      }

      const now = Date.now()
      const alreadyNoticed = now - lastAuthExpiredAt < AUTH_EXPIRED_NOTICE_MS
      lastAuthExpiredAt = now

      if (getDeviceMode() === 'local') {
        if (!alreadyNoticed) {
          window.dispatchEvent(new CustomEvent('api:error', {
            detail: { message: t('errors.auth_required') },
          }))
        }
        return Promise.reject(error)
      }
      if (alreadyNoticed) return Promise.reject(error)
      const expiredGeneration = bumpAuthGeneration('session-expired')
      localStorage.removeItem('user')
      setAuthToken('')
      window.dispatchEvent(new CustomEvent('api:error', {
        detail: { message: t('auth.session_expired_please_sign_in_again') }
      }))
      setTimeout(() => {
        if (authGeneration !== expiredGeneration) return
        if (window.location.protocol === 'file:') {
          window.location.hash = '#/'
          return
        }
        if (window.location.pathname === '/login') return
        const redirect = window.location.pathname + window.location.search
        window.location.href = `/login?redirect=${encodeURIComponent(redirect)}`
      }, 500)
    } else if (error.response?.status >= 500) {
      window.dispatchEvent(new CustomEvent('api:error', {
        detail: { message: describeApiError(error) }
      }))
    } else if (error.code === 'ECONNABORTED' || !error.response) {
      window.dispatchEvent(new CustomEvent('api:error', {
        detail: { message: t('errors.network_connection_failed_please_check_your_network_and_retry') }
      }))
    }
    return Promise.reject(error)
  }
)

const INLINE_UPLOAD_LIMIT = 50 * 1024 * 1024

function assertTrustedUploadUrl(raw: unknown): string {
  const url = typeof raw === 'string' ? raw.trim() : ''
  const safe = sanitizeAttachmentUrl(url, {
    selfOrigin: typeof window !== 'undefined' ? window.location?.origin : '',
    trustedOrigins: String(import.meta.env.VITE_MEDIA_TRUSTED_ORIGINS || '')
      .split(',')
      .map(o => o.trim())
      .filter(Boolean),
  })
  if (!safe) {
    throw new Error('invalid media upload response')
  }
  return safe
}

export async function uploadFile(file: File): Promise<{
  id: string
  url: string
  name: string
  size: number
  mimeType: string
}> {
  if (file.size > INLINE_UPLOAD_LIMIT) {
    const { createChunkUpload } = await import('../utils/uploader')
    const handle = await createChunkUpload(file, { purpose: 'media' })
    const done = await handle.done
    if (!done || typeof done.asset_id !== 'string' || !done.asset_id
      || typeof done.file_url !== 'string' || !done.file_url) {
      throw new Error('invalid chunk upload response')
    }
    const chunkUrl = assertTrustedUploadUrl(done.file_url)
    return {
      id: done.asset_id,
      url: chunkUrl,
      name: file.name,
      size: done.size || file.size,
      mimeType: file.type,
    }
  }

  const form = new FormData()
  form.append('file', file)
  const resp = await api.post('/v1/media/upload', form, { __noRetry: true })
  const envelope = resp.data as { success?: boolean; data?: Record<string, unknown> }
  const d = envelope?.success === true ? envelope.data : undefined
  const id = typeof d?.id === 'string' ? d.id : ''
  const url = typeof d?.file_url === 'string' ? d.file_url : ''
  if (!d || !id || !url) throw new Error('invalid media upload response')
  const safeUrl = assertTrustedUploadUrl(url)
  const name = typeof d.name === 'string' && d.name
    ? d.name
    : typeof d.filename === 'string' && d.filename ? d.filename : file.name
  const mimeType = typeof d.mime_type === 'string' && d.mime_type
    ? d.mime_type
    : typeof d.contentType === 'string' && d.contentType ? d.contentType : file.type
  return {
    id,
    url: safeUrl,
    name,
    size: Number(d.size) || file.size,
    mimeType,
  }
}


export interface AudioAvailability {
  available: boolean
  reason: string
  model: string
  loaded: boolean
}

export interface SSEConnectionOptions {
  initialLastEventId?: string
  autoReconnect?: boolean
  maxAutoReconnects?: number
  onLastEventId?: (id: string) => void
  heartbeatTimeoutMs?: number
  reconnectOnResume?: boolean
}

export const SSE_HEARTBEAT_MS = 15_000

export const SSE_SILENT_TIMEOUT_MS = SSE_HEARTBEAT_MS * 3

export interface SSEHandle {
  close(): void
}

export interface SSEFrameMeta {
  id: string
}

const SSE_RECONNECT_BASE_MS = 800
const SSE_RECONNECT_MAX_MS = 15_000

function reconnectDelay(attempt: number): number {
  const base = Math.min(SSE_RECONNECT_BASE_MS * 2 ** Math.max(0, attempt - 1), SSE_RECONNECT_MAX_MS)
  const jitter = base * 0.2
  return Math.round(base - jitter + Math.random() * jitter * 2)
}

function parseSSEFrame(frame: string): { data: string; event: string; id: string } {
  let event = ''
  let id = ''
  const dataLines: string[] = []
  for (const line of frame.split('\n')) {
    if (!line || line.startsWith(':')) continue
    const sep = line.indexOf(':')
    const field = sep === -1 ? line : line.slice(0, sep)
    let value = sep === -1 ? '' : line.slice(sep + 1)
    if (value.startsWith(' ')) value = value.slice(1)
    if (field === 'data') dataLines.push(value)
    else if (field === 'event') event = value
    else if (field === 'id') id = value
  }
  return { data: dataLines.join('\n'), event, id }
}

export function openEventStream(
  url: string,
  onMessage: (data: unknown, meta: SSEFrameMeta) => void,
  onError?: () => void,
  opts: SSEConnectionOptions = {},
): SSEHandle {
  // 桌面模式优先走 Wails Events：SSE 的 Go 侧 handler 用 http.Flusher + 常驻循环，
  // 进程内桥的 ResponseRecorder 吃不下（会死循环撑爆 body）。桥不支持这个端点时
  // （bridged 返回 null）回退到下面的 fetch 实现——浏览器调试与远程模式都靠它。
  const bridged = openEventStreamViaBridge(url, onMessage, onError, opts)
  if (bridged) return bridged

  const {
    initialLastEventId = '', autoReconnect = false, maxAutoReconnects = 8,
    heartbeatTimeoutMs = 0, reconnectOnResume = true,
  } = opts
  const onLastEventId = opts.onLastEventId

  let lastEventId = initialLastEventId
  let closed = false
  let controller: AbortController | null = null
  let reconnectTimer: ReturnType<typeof setTimeout> | null = null
  let failedReconnects = 0
  let lastActivityAt = Date.now()
  let watchdogTimer: ReturnType<typeof setInterval> | null = null
  const WATCHDOG_TICK_MS = heartbeatTimeoutMs > 0
    ? Math.max(500, Math.min(Math.floor(heartbeatTimeoutMs / 3), 5000))
    : 0

  const isSilent = () => heartbeatTimeoutMs > 0 && Date.now() - lastActivityAt >= heartbeatTimeoutMs

  const stopWatchdog = () => {
    if (watchdogTimer !== null) {
      clearInterval(watchdogTimer)
      watchdogTimer = null
    }
  }

  const startWatchdog = () => {
    if (heartbeatTimeoutMs <= 0 || watchdogTimer !== null) return
    watchdogTimer = setInterval(() => {
      if (closed || !isSilent()) return
      controller?.abort()
      controller = null
      retry()
    }, WATCHDOG_TICK_MS)
  }

  const requestHeaders = (): Record<string, string> => {
    const headers: Record<string, string> = { Accept: 'text/event-stream' }
    const token = requestToken()
    if (token) headers.Authorization = `Bearer ${token}`
    if (lastEventId) headers['Last-Event-ID'] = lastEventId
    return headers
  }

  const stop = () => {
    closed = true
    stopWatchdog()
    if (reconnectTimer !== null) {
      clearTimeout(reconnectTimer)
      reconnectTimer = null
    }
    if (reconnectOnResume && heartbeatTimeoutMs > 0 && typeof window !== 'undefined') {
      window.removeEventListener('online', onResume)
      if (typeof document !== 'undefined') {
        document.removeEventListener('visibilitychange', onVisibility)
      }
    }
    controller?.abort()
    controller = null
  }

  const fail = () => {
    if (closed) return
    stop()
    onError?.()
  }

  const retry = () => {
    if (closed) return
    stopWatchdog()
    if (autoReconnect && failedReconnects < maxAutoReconnects) {
      failedReconnects++
      controller = null
      reconnectTimer = setTimeout(() => {
        reconnectTimer = null
        void connect()
      }, reconnectDelay(failedReconnects))
      return
    }
    fail()
  }

  const handleFrame = (frame: string) => {
    const parsed = parseSSEFrame(frame)
    if (parsed.id) {
      if (!isNewerStreamId(parsed.id, lastEventId)) return
      lastEventId = parsed.id
      onLastEventId?.(parsed.id)
    }
    if (!parsed.data || (parsed.event && parsed.event !== 'message')) return
    try {
      onMessage(JSON.parse(parsed.data), { id: parsed.id })
    } catch {
      // ignore
    }
  }

  const connect = async () => {
    if (closed) return
    lastActivityAt = Date.now()
    controller = new AbortController()
    const active = controller
    let response: Response
    try {
      response = await fetch(url, {
        headers: requestHeaders(),
        signal: active.signal,
        credentials: isDesktop ? 'same-origin' : 'include',
      })
    } catch {
      if (closed || active.signal.aborted) return
      retry()
      return
    }
    if (closed) return
    if (!response.ok || !response.body) {
      fail()
      return
    }

    const reader = response.body.getReader()
    const decoder = new TextDecoder()
    let buffer = ''
    startWatchdog()
    try {
      for (;;) {
        const { done, value } = await reader.read()
        if (done) break
        if (value && value.byteLength > 0) {
          failedReconnects = 0
          lastActivityAt = Date.now()
        }
        buffer = (buffer + decoder.decode(value, { stream: true })).replace(/\r\n/g, '\n')
        for (;;) {
          const idx = buffer.indexOf('\n\n')
          if (idx === -1) break
          handleFrame(buffer.slice(0, idx))
          buffer = buffer.slice(idx + 2)
          if (closed) return
        }
      }
    } catch {
      if (closed || active.signal.aborted) return
      retry()
      return
    }
    if (closed) return
    retry()
  }

  const onResume = () => {
    if (closed || heartbeatTimeoutMs <= 0) return
    if (!isSilent()) return
    if (reconnectTimer !== null) {
      clearTimeout(reconnectTimer)
      reconnectTimer = null
    }
    stopWatchdog()
    controller?.abort()
    controller = null
    void connect()
  }
  const onVisibility = () => {
    if (typeof document === 'undefined') return
    if (document.visibilityState === 'visible') onResume()
  }

  if (heartbeatTimeoutMs > 0 && reconnectOnResume && typeof window !== 'undefined') {
    window.addEventListener('online', onResume)
    if (typeof document !== 'undefined') document.addEventListener('visibilitychange', onVisibility)
  }

  void connect()

  return { close: stop }
}

export function createSSEConnection(
  sessionId: string,
  onMessage: (data: unknown, meta: SSEFrameMeta) => void,
  onError?: () => void,
  opts: SSEConnectionOptions = {},
): SSEHandle {
  return openEventStream(
    `${API_URL}/events?session_id=${encodeURIComponent(sessionId)}`,
    onMessage,
    onError,
    opts,
  )
}

export default api



const signedMediaCache = new MediaUrlCache()
const SIGNED_URL_EXPIRY_MARGIN_MS = MEDIA_CACHE_EXPIRY_MARGIN_MS

function refreshMediaCacheScope(): void {
  let userId = ''
  let tenantId = ''
  try {
    const stored = JSON.parse(localStorage.getItem('user') || '{}') as {
      id?: unknown
      tenant_id?: unknown
      tenantId?: unknown
    }
    if (typeof stored.id === 'string') userId = stored.id
    const tenant = stored.tenant_id ?? stored.tenantId
    if (typeof tenant === 'string') tenantId = tenant
    else if (typeof tenant === 'number') tenantId = String(tenant)
  } catch {
    // ignore
  }
  signedMediaCache.setScope({
    userId,
    tenantId,
    mode: String((globalThis as { __chironDeviceMode?: string }).__chironDeviceMode || ''),
    origin: API_URL,
  })
}

registerAuthScopedReset(() => {
  signedMediaCache.clear()
  revokeAllBridgedMedia()
})

function signedUrlExpiry(url: string): number {
  try {
    const exp = Number(new URL(url, window.location.origin).searchParams.get('exp'))
    return Number.isFinite(exp) && exp > 0 ? exp * 1000 : 0
  } catch {
    return 0
  }
}

export function invalidateMediaUrl(id: string): void {
  signedMediaCache.invalidate(id)
  revokeBridgedMedia(id)
}

// 桌面模式没有可达的 HTTP origin：网关 handler 树跑在进程内，只经 Wails 桥可达，
// 没有 TCP 监听（`/media/s/...` 这类相对路径因此打不开）。凡是给 <img src>、
// <video>、window.open() 用的媒体地址，在这里改走桥下载字节 + blob: URL，
// 浏览器（vite 代理 /media）与远程模式不受影响，仍用签名直链。
const bridgedMediaBlobs = new Map<string, string>()
// 字节缓存：blob: URL 与「包装成 File」两条路都从这里取，避免同一次预览下载两遍。
const bridgedMediaBlobData = new Map<string, Blob>()

function bridgedMediaKey(id: string): string {
  let scope = ''
  try {
    const stored = JSON.parse(localStorage.getItem('user') || '{}') as {
      id?: unknown
      tenant_id?: unknown
      tenantId?: unknown
    }
    scope = `${String(stored.id ?? '')}|${String(stored.tenant_id ?? stored.tenantId ?? '')}`
  } catch {
    scope = ''
  }
  return `${API_URL}|${scope}|${id}`
}

function revokeBridgedMedia(id: string): void {
  for (const [key, url] of bridgedMediaBlobs) {
    if (!key.endsWith(`|${id}`)) continue
    bridgedMediaBlobs.delete(key)
    URL.revokeObjectURL(url)
  }
  for (const key of Array.from(bridgedMediaBlobData.keys())) {
    if (key.endsWith(`|${id}`)) bridgedMediaBlobData.delete(key)
  }
}

function revokeAllBridgedMedia(): void {
  for (const url of bridgedMediaBlobs.values()) URL.revokeObjectURL(url)
  bridgedMediaBlobs.clear()
  bridgedMediaBlobData.clear()
}

/** 经进程内桥取媒体字节（带缓存）。 */
export async function fetchMediaBlob(id: string, force = false): Promise<Blob> {
  const key = bridgedMediaKey(id)
  if (!force) {
    const cached = bridgedMediaBlobData.get(key)
    if (cached) return cached
  }
  const resp = await api.get(`/v1/media/${encodeURIComponent(id)}/download`, {
    responseType: 'blob',
  })
  const blob = resp.data as Blob | undefined
  if (!blob || typeof blob.size !== 'number' || blob.size === 0) {
    throw new Error('empty media body')
  }
  bridgedMediaBlobData.set(key, blob)
  return blob
}

/** 经进程内桥下载一个媒体资产，返回可直接放进 src 的 blob: URL。 */
export async function fetchMediaBlobUrl(id: string, force = false): Promise<string> {
  const key = bridgedMediaKey(id)
  if (!force) {
    const cached = bridgedMediaBlobs.get(key)
    if (cached) return cached
  }
  const blob = await fetchMediaBlob(id, force)
  const url = URL.createObjectURL(blob)
  const previous = bridgedMediaBlobs.get(key)
  if (previous) URL.revokeObjectURL(previous)
  bridgedMediaBlobs.set(key, url)
  return url
}

/**
 * 取媒体字节并包成**带文件名**的 File。
 *
 * @file-viewer 按扩展名选渲染器，而桌面模式的 blob: URL 没有扩展名，
 * 因此这里把字节连同原文件名一起交给它（File.name 就是扩展名的唯一来源）。
 */
export async function fetchMediaFile(
  id: string,
  name: string,
  mimeType?: string,
  force = false,
): Promise<File> {
  const blob = await fetchMediaBlob(id, force)
  return new File([blob], name, { type: mimeType || blob.type || '' })
}

export function isMediaUrlExpired(url: string): boolean {
  const expiry = signedUrlExpiry(url)
  return expiry > 0 && expiry - SIGNED_URL_EXPIRY_MARGIN_MS <= Date.now()
}

export async function signMediaUrl(id: string): Promise<string> {
  const resp = await api.post(`/v1/media/${id}/sign`)
  return resp.data?.data?.url || resp.data?.url || ''
}

export async function resolveMediaUrl(
  asset: { id?: string; file_url?: string },
  force = false,
): Promise<string> {
  const f = String(asset?.file_url || '')
  const id = String(asset?.id || '')
  refreshMediaCacheScope()

  const trustedOrigins = String(import.meta.env.VITE_MEDIA_TRUSTED_ORIGINS || '')
    .split(',')
    .map(o => o.trim())
    .filter(Boolean)
  const selfOrigin = typeof window !== 'undefined' ? window.location?.origin : ''
  const renderDirectly = canRenderFileUrlDirectly(f, { selfOrigin, trustedOrigins })

  if (renderDirectly && !f.startsWith('/media/')) return f
  if (!id) {
    return ''
  }

  // 桌面进程内桥：签名直链只有相对路径，而桌面壳没有可访问的 HTTP origin
  // （见 fetchMediaBlobUrl 的注释）。此时必须改用桥下载字节，否则 <img>/
  // window.open() 全部指向一个打不开的地址。
  if (f.startsWith('/media/') && shouldBridge()) {
    try {
      return await fetchMediaBlobUrl(id, force)
    } catch (error) {
      revokeBridgedMedia(id)
      if (force) throw error
      return ''
    }
  }

  signedMediaCache.prune()

  const cached = force ? null : signedMediaCache.get(id)
  if (cached) return cached.url

  try {
    const url = await signMediaUrl(id)
    if (!url) throw new Error('empty signed media URL')
    const safe = sanitizeAttachmentUrl(url, { selfOrigin, trustedOrigins })
    if (!safe) throw new Error('untrusted signed media URL')
    const expiry = signedUrlExpiry(safe) || Date.now() + 12 * 60 * 1000
    signedMediaCache.set(id, safe, expiry)
    return safe
  } catch (error) {
    invalidateMediaUrl(id)
    if (force) throw error
    return renderDirectly ? f : ''
  }
}


export interface LlmModel {
  provider: string
  name: string
  display_name: string
  context_window: number
}

export async function listModels(): Promise<LlmModel[]> {
  const resp = await api.get('/v1/models')
  const d = resp.data?.data ?? resp.data
  return Array.isArray(d?.models) ? d.models : []
}

export interface WorkbenchResource {
  id: string
  name: string
}

function toWorkbenchResources(raw: unknown): WorkbenchResource[] {
  if (!Array.isArray(raw)) return []
  const out: WorkbenchResource[] = []
  for (const item of raw) {
    const record = item as Record<string, unknown> | null
    const id = typeof record?.id === 'string' && record.id
      ? record.id
      : typeof record?.kb_id === 'string' ? record.kb_id : ''
    if (!id) continue
    const name = typeof record?.name === 'string' && record.name ? record.name : id
    out.push({ id, name })
  }
  return out
}

export async function listKnowledgeBases(): Promise<WorkbenchResource[]> {
  const resp = await api.get('/v1/kb')
  return toWorkbenchResources(resp.data?.data?.knowledge_bases)
}

export async function listSkillResources(): Promise<WorkbenchResource[]> {
  const resp = await api.get('/v1/skills')
  return toWorkbenchResources(resp.data?.data?.skills)
}

export interface DiscoveredSkill {
  name: string
  description: string
  version: string
  author: string
  source: string
  catalogUrl: string
  installed: boolean
}

export interface SkillDiscovery {
  local: DiscoveredSkill[]
  remote: DiscoveredSkill[]
}

function toDiscoveredSkills(raw: unknown): DiscoveredSkill[] {
  if (!Array.isArray(raw)) return []
  const out: DiscoveredSkill[] = []
  for (const item of raw) {
    if (!item || typeof item !== 'object') continue
    const rec = item as Record<string, unknown>
    const name = typeof rec.name === 'string' ? rec.name : ''
    if (!name) continue
    out.push({
      name,
      description: typeof rec.description === 'string' ? rec.description : '',
      version: typeof rec.version === 'string' ? rec.version : '',
      author: typeof rec.author === 'string' ? rec.author : '',
      source: typeof rec.source === 'string' ? rec.source : '',
      catalogUrl: typeof rec.catalog_url === 'string' ? rec.catalog_url : '',
      installed: rec.installed === true,
    })
  }
  return out
}

export async function discoverSkills(catalogUrl?: string): Promise<SkillDiscovery> {
  const { data } = await api.get('/v1/skills/discover', {
    params: catalogUrl ? { url: catalogUrl } : undefined,
  })
  const body = data?.data ?? {}
  return {
    local: toDiscoveredSkills(body.local),
    remote: toDiscoveredSkills(body.remote),
  }
}

export async function listPlugins(): Promise<WorkbenchResource[]> {
  const resp = await api.get('/v1/plugins')
  return toWorkbenchResources(resp.data?.data)
}

export interface Capability {
  capability_id: string
  name: string
  description: string
  workstation_type: WorkstationType
  capability_type: string
  tags?: string[]
  status?: string
  version?: string
  stats?: { call_count?: number; success_rate?: number; avg_duration_ms?: number }
}

export async function listTools(): Promise<ToolInfo[]> {
  const resp = await api.get('/v1/tools')
  return toToolList(resp.data)
}

export async function setAgentVisibility(id: string, visibility: 'private' | 'tenant' | 'public'): Promise<unknown> {
  const resp = await api.put(`/v1/agents/${id}/visibility`, { visibility })
  return resp.data
}

export async function setKBVisibility(id: string, visibility: 'private' | 'tenant' | 'public'): Promise<unknown> {
  const resp = await api.put(`/v1/kb/${id}/visibility`, { visibility })
  return resp.data
}


export type WorkspaceMode = 'none' | 'shadow'
export type NetworkPolicy = 'default' | 'offline'
export type CredentialPolicy = 'standard' | 'isolated'
export type GitNetworkPolicy = 'allow' | 'deny'
export type IsolationInherit = 'inherit'

export interface WorkspaceIsolationSettings {
  workspace_mode: WorkspaceMode
  network_policy: NetworkPolicy
  credential_policy: CredentialPolicy
  git_network?: GitNetworkPolicy
  shadow_root?: string
  previous_shadow_root?: string
}

export interface SandboxInfo {
  level: string
  requested: string
  network: string
  allow_write: string[]
  reasons?: string[]
}

export interface ShadowVolumeInfo {
  root?: string
  fs?: string
  free_bytes?: number
  total_bytes?: number
  same_volume_as_source?: boolean
  cow?: string
  tight_free?: boolean
  notes?: string[]
  config_error?: string
  quota_exceeds_free?: boolean
}

export interface ShadowRootCheck {
  ok: boolean
  error?: string
  shadow_root?: string
  volume?: ShadowVolumeInfo
}

export interface ShadowUsageItem {
  project_id: string
  real_root: string
  worktree: string
  state: string
  created_at: number
  updated_at: number
  size_bytes: number
  changes: number
  busy: boolean
  volume?: ShadowVolumeInfo
}

export interface ShadowUsageList {
  root: string
  volume: ShadowVolumeInfo
  quota_bytes: number
  global_quota_bytes: number
  ttl_seconds: number
  total_bytes: number
  items: ShadowUsageItem[]
}

export interface ShadowSweepResult {
  removed: { project_id: string; reason: string; bytes: number }[]
  freed_bytes: number
}

export interface IsolationEffective {
  workspace_mode: WorkspaceMode
  network_policy: NetworkPolicy
  credential_policy: CredentialPolicy
  git_network?: GitNetworkPolicy
  source_network: string
  source_credentials: string
  source_git_network?: string
  source_workspace: string
}

export interface ProjectIsolation {
  project_id: string
  network_policy: NetworkPolicy | IsolationInherit
  credential_policy: CredentialPolicy | IsolationInherit
  git_network: GitNetworkPolicy | IsolationInherit
  effective: IsolationEffective
}

export interface SessionIsolation {
  session_id: string
  network_policy: NetworkPolicy | null
  credential_policy: CredentialPolicy | null
  git_network: GitNetworkPolicy | null
  effective: IsolationEffective
}

export interface ShadowChange {
  path: string
  kind: 'added' | 'modified' | 'deleted'
  tracked: boolean
  sensitive: boolean
  size: number
}

export interface ShadowSkippedItem {
  path: string
  reason: string
  size: number
}

export interface ShadowStatus {
  state: 'missing' | 'ready' | 'dirty' | 'error' | 'creating'
  project_id: string
  real_root: string
  shadow_root: string
  strategy?: string
  base_commit?: string
  base_head?: string
  base_branch?: string
  credential_policy?: CredentialPolicy
  created_at?: number
  changes: { modified: number; added: number; deleted: number; sensitive: number }
  change_list: ShadowChange[]
  conflicts: string[]
  repo_drift?: Record<string, string>
  turn_owner?: string
  size_bytes?: number
  disk_bytes?: number
  quota_bytes?: number
  over_quota?: boolean
  skipped?: { total: number; truncated: boolean; items: ShadowSkippedItem[] }
  unmigrated_commits?: number
  progress?: { phase?: string; done?: number; total?: number }
  cancelable?: boolean
  volume?: ShadowVolumeInfo
  mode?: 'lazy' | 'full'
  busy?: boolean
  workspace_mode?: WorkspaceMode
  network_policy?: NetworkPolicy
}

export interface ShadowSyncResult {
  ok: boolean
  mode?: 'follow' | 'rebase'
  error?: string
  hint?: string
  conflicts?: string[]
  detail?: string
  noop?: boolean
  replayed_commits?: number
  carried_changes?: number
  from?: { head?: string; branch?: string }
  to?: { head?: string; branch?: string }
}

export interface ShadowApplyResult {
  ok: boolean
  error?: string
  applied: string[]
  skipped_sensitive: string[]
  skipped_delete: string[]
  conflicts: string[]
  errors: string[]
  rolled_back: boolean
  rollback_backup_dir?: string
  forced_drift?: Record<string, string>
  drift?: Record<string, string>
  hint?: string
  shadow_commits?: number
  patch_dir?: string
  patch_files?: string[]
  pre_apply?: {
    kind: string
    seq: number
    ref_name?: string
    commit_sha?: string
    state?: string
    succeeded?: boolean
    file_count?: number
  } | null
  stale?: { reason?: string; at?: number; paths?: string[] } | null
}

export type ShadowMigrateResult = {
  ok: boolean
  error?: string
  commits?: number
  branch?: string
  head?: string
  conflicts?: string[]
  paths?: string[]
  patch_dir?: string
  hint?: string
  detail?: string
}

function unwrapData<T>(payload: unknown): T {
  return ((payload as { data?: T } | undefined)?.data ?? payload) as T
}

export interface SystemPulse {
  workspace_mode: WorkspaceMode
  network_policy: NetworkPolicy
  credential_policy: CredentialPolicy
  git_network: GitNetworkPolicy
}

export async function getSystemPulse(): Promise<SystemPulse> {
  const resp = await api.get('/v1/system/pulse')
  return unwrapData<SystemPulse>(resp.data)
}

export async function getWorkspaceIsolation(): Promise<WorkspaceIsolationSettings> {
  const resp = await api.get('/v1/system/workspace-isolation')
  return unwrapData<WorkspaceIsolationSettings>(resp.data)
}

export async function getSandboxInfo(): Promise<SandboxInfo> {
  const resp = await api.get('/v1/system/sandbox')
  return unwrapData<SandboxInfo>(resp.data)
}

export async function setWorkspaceIsolation(
  body: Partial<WorkspaceIsolationSettings> & { reason?: string },
): Promise<WorkspaceIsolationSettings> {
  const resp = await api.put('/v1/system/workspace-isolation', body)
  return unwrapData<WorkspaceIsolationSettings>(resp.data)
}

export async function checkShadowRoot(
  shadowRoot: string,
  root?: string,
): Promise<ShadowRootCheck> {
  const resp = await api.post('/v1/system/workspace-isolation/shadow-config', {
    shadow_root: shadowRoot,
    root: root || '',
  })
  return unwrapData<ShadowRootCheck>(resp.data)
}

export async function listShadows(): Promise<ShadowUsageList> {
  const resp = await api.get('/v1/system/workspace-isolation/shadows')
  return unwrapData<ShadowUsageList>(resp.data)
}

export async function sweepShadows(): Promise<ShadowSweepResult> {
  const resp = await api.post('/v1/system/workspace-isolation/shadows/sweep')
  return unwrapData<ShadowSweepResult>(resp.data)
}

export async function getProjectIsolation(projectId: string): Promise<ProjectIsolation> {
  const resp = await api.get(`/v1/session-map/projects/${encodeURIComponent(projectId)}/isolation`)
  return unwrapData<ProjectIsolation>(resp.data)
}

export async function setProjectIsolation(
  projectId: string,
  body: {
    network_policy?: NetworkPolicy | IsolationInherit
    credential_policy?: CredentialPolicy | IsolationInherit
    git_network?: GitNetworkPolicy | IsolationInherit
  },
): Promise<ProjectIsolation> {
  const resp = await api.put(`/v1/session-map/projects/${encodeURIComponent(projectId)}/isolation`, body)
  return unwrapData<ProjectIsolation>(resp.data)
}

export async function getSessionIsolation(sessionId: string): Promise<SessionIsolation> {
  const resp = await api.get(`/v1/sessions/${encodeURIComponent(sessionId)}/isolation`)
  return unwrapData<SessionIsolation>(resp.data)
}

export async function setSessionIsolation(
  sessionId: string,
  body: {
    network_policy?: NetworkPolicy | null
    credential_policy?: CredentialPolicy | null
    git_network?: GitNetworkPolicy | null
  },
): Promise<SessionIsolation> {
  const resp = await api.put(`/v1/sessions/${encodeURIComponent(sessionId)}/isolation`, body)
  return unwrapData<SessionIsolation>(resp.data)
}

export async function getShadowStatus(projectId: string): Promise<ShadowStatus> {
  const resp = await api.get(`/v1/session-map/projects/${encodeURIComponent(projectId)}/shadow`)
  return unwrapData<ShadowStatus>(resp.data)
}

export async function getShadowDiff(
  projectId: string,
  path: string,
): Promise<{
  path: string
  diff: string
  binary?: boolean
  sensitive?: boolean
  too_large?: boolean
  size?: number
  limit?: number
}> {
  const resp = await api.get(
    `/v1/session-map/projects/${encodeURIComponent(projectId)}/shadow/diff`,
    { params: { path } },
  )
  return unwrapData(resp.data)
}

export async function applyShadow(
  projectId: string,
  body: {
    allow_delete?: boolean
    paths?: string[]
    force?: boolean
    skip_checkpoint?: boolean
  } = {},
): Promise<ShadowApplyResult> {
  const resp = await api.post(
    `/v1/session-map/projects/${encodeURIComponent(projectId)}/shadow/apply`,
    body,
  )
  return unwrapData<ShadowApplyResult>(resp.data)
}

export async function syncShadow(
  projectId: string,
  body: { mode?: 'follow' | 'rebase' } = {},
): Promise<ShadowSyncResult> {
  const resp = await api.post(
    `/v1/session-map/projects/${encodeURIComponent(projectId)}/shadow/sync`,
    body,
  )
  return unwrapData<ShadowSyncResult>(resp.data)
}

export async function materializeShadow(
  projectId: string,
): Promise<{ ok: boolean; error?: string; materialized?: number; mode?: string }> {
  const resp = await api.post(
    `/v1/session-map/projects/${encodeURIComponent(projectId)}/shadow/materialize`,
    {},
  )
  return unwrapData<{ ok: boolean; error?: string; materialized?: number; mode?: string }>(
    resp.data,
  )
}

export async function discardShadow(projectId: string): Promise<{ ok: boolean; error?: string; cancelling?: boolean }> {  const resp = await api.post(
    `/v1/session-map/projects/${encodeURIComponent(projectId)}/shadow/discard`,
    {},
  )
  return unwrapData(resp.data)
}

export async function rebuildShadow(projectId: string): Promise<{ ok: boolean; shadow_root: string }> {
  const resp = await api.post(
    `/v1/session-map/projects/${encodeURIComponent(projectId)}/shadow/rebuild`,
    {},
  )
  return unwrapData(resp.data)
}

export async function migrateShadowCommits(
  projectId: string,
  body: { force?: boolean } = {},
): Promise<ShadowMigrateResult> {
  const resp = await api.post(
    `/v1/session-map/projects/${encodeURIComponent(projectId)}/shadow/migrate`,
    body,
  )
  return unwrapData<ShadowMigrateResult>(resp.data)
}

export async function abortShadowMigration(
  projectId: string,
): Promise<{ ok: boolean; error?: string; branch?: string }> {
  const resp = await api.post(
    `/v1/session-map/projects/${encodeURIComponent(projectId)}/shadow/migrate/abort`,
    {},
  )
  return unwrapData(resp.data)
}


export interface SuperagentTakeover {
  id: string
  session_id: string
  enabled: boolean
  schedule_kind: 'once' | 'interval'
  once_at?: string | null
  interval_seconds: number
  tools_mode: 'ask' | 'auto' | 'yolo' | string
  daily_token_budget: number
  tokens_used_today: number
  budget_day?: string
  last_run_at?: string | null
  last_verdict?: string
  last_reason?: string
  melt_state: string
  melt_reason?: string
  cooldown_until?: string | null
  consecutive_failures: number
  created_at?: string | null
  updated_at?: string | null
}

export interface SuperagentSettings {
  enabled: boolean
  max_sessions: number
  day_token_budget: number
  idle_minutes: number
  updated_at?: string | null
}

export interface SuperagentSaveResult {
  takeover: SuperagentTakeover
  warnings: string[]
}

export interface SuperagentStatus {
  engine_enabled: boolean
  tick_seconds: number
  max_sessions: number
  min_interval_seconds: number
  max_once_horizon_seconds: number
  presence_ttl_seconds: number
  segment_ttl_seconds: number
  unattended_tools_mode: string
  unsafe_tools_mode: string
}

export interface TakeoverSegment {
  active: boolean
  known: boolean
  session_id: string
  takeover_id: string
  started_at?: string | number | null
}

export interface TakeoverInterruptResult {
  ok: boolean
  session_id: string
  stopped_run: boolean
  cooldown_until?: string | null
  disabled: boolean
  note: string
}

function unwrap<T>(payload: unknown): T {
  return ((payload as { data?: T } | undefined)?.data ?? payload) as T
}

export async function listTakeovers(options: { silent?: boolean } = {}): Promise<SuperagentTakeover[]> {
  const resp = await api.get('/v1/superagent/takeovers', { __silent: options.silent !== false })
  const d = unwrap<SuperagentTakeover[] | null>(resp.data)
  return Array.isArray(d) ? d : []
}

export interface TakeoverDraft {
  session_id: string
  enabled?: boolean
  schedule_kind?: 'once' | 'interval'
  once_at?: string | null
  interval_seconds?: number
  tools_mode?: string
  daily_token_budget?: number
}

export async function createTakeover(body: TakeoverDraft): Promise<SuperagentSaveResult> {
  const resp = await api.post('/v1/superagent/takeovers', body)
  return unwrap<SuperagentSaveResult>(resp.data)
}

export async function updateTakeover(
  id: string,
  body: Partial<TakeoverDraft> & { clear_melt?: boolean },
): Promise<SuperagentSaveResult> {
  const resp = await api.put(`/v1/superagent/takeovers/${encodeURIComponent(id)}`, body)
  return unwrap<SuperagentSaveResult>(resp.data)
}

export async function deleteTakeover(id: string): Promise<void> {
  await api.delete(`/v1/superagent/takeovers/${encodeURIComponent(id)}`)
}

export async function getTakeoverSettings(): Promise<SuperagentSettings> {
  const resp = await api.get('/v1/superagent/settings')
  return unwrap<SuperagentSettings>(resp.data)
}

export async function saveTakeoverSettings(
  body: Partial<Omit<SuperagentSettings, 'updated_at'>>,
): Promise<SuperagentSettings> {
  const resp = await api.put('/v1/superagent/settings', body)
  return unwrap<SuperagentSettings>(resp.data)
}

export async function getSuperagentStatus(): Promise<SuperagentStatus> {
  const resp = await api.get('/v1/superagent/status')
  return unwrap<SuperagentStatus>(resp.data)
}

export async function reportPresence(): Promise<{ ok: boolean; ttl_seconds: number }> {
  try {
    const resp = await api.post('/v1/superagent/presence', {}, { __silent: true })
    return unwrap<{ ok: boolean; ttl_seconds: number }>(resp.data)
  } catch {
    return { ok: false, ttl_seconds: 0 }
  }
}

export async function getTakeoverSegment(
  sessionId: string,
  options: { silent?: boolean } = {},
): Promise<TakeoverSegment> {
  const resp = await api.get(`/v1/superagent/segment/${encodeURIComponent(sessionId)}`, {
    __silent: options.silent !== false,
  })
  return unwrap<TakeoverSegment>(resp.data)
}

export async function interruptTakeover(
  sessionId: string,
  takeoverId = '',
  reason = 'user_interrupt',
): Promise<TakeoverInterruptResult> {
  const resp = await api.post('/v1/superagent/interrupt', {
    session_id: sessionId,
    takeover_id: takeoverId,
    reason,
  })
  return unwrap<TakeoverInterruptResult>(resp.data)
}

export async function interruptAgentRun(sessionId: string): Promise<boolean> {
  try {
    await api.post('/v1/agent/interrupt', { session_id: sessionId })
    return true
  } catch {
    return false
  }
}

