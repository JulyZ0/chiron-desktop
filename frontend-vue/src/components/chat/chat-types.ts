import dayjs from 'dayjs'
import { t } from '../../i18n'

export interface ChatSession {
  id: string
  title: string
  pinned?: boolean
  tag?: string
  parent_session_id?: string
  parent_title?: string
  branch_from_seq?: number
  created_at: string
  updated_at: string
}

export type ToolStatus = 'running' | 'done' | 'error'

export interface DateDividerItem extends ChatItemBase {
  kind: 'date_divider'
  content: string
}

export interface ChatItemBase {
  kind: string
  time?: string
  id?: string
  messageId?: string
  turnId?: string
}

export interface TextItem extends ChatItemBase {
  kind: 'text'
  role: 'user' | 'assistant'
  content: string
  streaming?: boolean
  error?: boolean
  errorMsg?: string
  errorCode?: string
  errorReason?: string
  errorRetryAfterSec?: number
  errorRetryable?: boolean
  attachments?: ChatAttachment[]
  stopped?: boolean
  source?: string
  origin?: string
  metadata?: Record<string, unknown>
}

export interface ChatAttachment {
  id: string
  name: string
  size: number
  mimeType: string
  url: string
  isImage: boolean
  isAudio?: boolean
}

export interface ReasoningItem extends ChatItemBase {
  kind: 'reasoning'
  content: string
  streaming?: boolean
}

export interface ToolCallItem extends ChatItemBase {
  kind: 'tool_call'
  id: string
  name: string
  arguments: string
  status: ToolStatus
}

export interface ToolResultItem extends ChatItemBase {
  kind: 'tool_result'
  toolCallId: string
  content: string
  isError: boolean
  outputBytes?: number
  outputTruncated?: boolean
}

export interface TurnStatsItem extends ChatItemBase {
  kind: 'turn_stats'
  inputTokens: number
  outputTokens: number
  durationSec?: number
}

export interface NoticeItem extends ChatItemBase {
  kind: 'notice'
  tone: 'warning' | 'info'
  content: string
  noticeKey?: string
  noticeParams?: Record<string, unknown>
  unverified?: string[]
}

export interface KnowledgeRetrievalItem extends ChatItemBase {
  kind: 'knowledge'
  kbIds: string[]
  queried: number
  hits: number
  citations: number
  zeroHit: boolean
  errors: Array<{ kbId: string; category: string; message: string }>
}

export interface TurnStatsDelta {
  inputTokens: number
  outputTokens: number
  durationMs?: number
}

export function mergeTurnStats(
  items: ChatItem[],
  statsId: string,
  delta: TurnStatsDelta,
  makeId: () => string,
): string {
  const existing = statsId ? items.find(it => it.id === statsId) : undefined
  if (existing?.kind === 'turn_stats') {
    existing.inputTokens += delta.inputTokens
    existing.outputTokens += delta.outputTokens
    if (delta.durationMs && delta.durationMs > 0) {
      existing.durationSec = Math.round((existing.durationSec ?? 0) * 10 + delta.durationMs / 100) / 10
    }
    return statsId
  }
  const id = makeId()
  items.push({
    kind: 'turn_stats',
    id,
    inputTokens: delta.inputTokens,
    outputTokens: delta.outputTokens,
    ...(delta.durationMs && delta.durationMs > 0
      ? { durationSec: Math.round(delta.durationMs / 100) / 10 }
      : {}),
  })
  return id
}

export type ChatItem = TextItem | ReasoningItem | ToolCallItem | ToolResultItem | TurnStatsItem | DateDividerItem | NoticeItem | KnowledgeRetrievalItem

export interface InlineToolCall {
  id?: string
  name?: string
  arguments?: string
  function?: { name?: string; arguments?: string }
}

export interface HistoryMessage {
  id?: string
  role?: string
  content?: string
  tool_calls?: string | InlineToolCall[] | null
  turn_id?: string
  created_at?: string
  metadata?: unknown
  error?: unknown
  source?: string
  origin?: string
}

export interface HistoryToolCall {
  id: string
  tool_name?: string
  input?: string
  output?: string
  is_error?: boolean
  created_at?: string
  turn_id?: string
  output_bytes?: number
  output_truncated?: boolean
}

export const THINK_START = '[thinking]'
export const THINK_END = '[/thinking]'

export function formatSize(bytes: number): string {
  if (!bytes) return ''
  const k = 1024
  const sizes = ['B', 'KB', 'MB', 'GB']
  const i = Math.floor(Math.log(bytes) / Math.log(k))
  return parseFloat((bytes / Math.pow(k, i)).toFixed(1)) + ' ' + sizes[i]
}

export function formatRelativeTime(
  iso: string,
  translate: (key: string, named?: Record<string, unknown>) => string = t,
): string {
  if (!iso) return ''
  const d = new Date(iso)
  const now = new Date()
  const diff = now.getTime() - d.getTime()
  if (diff < 60000) return translate('chat.time.justNow')
  if (diff < 3600000) return translate('chat.time.minutesAgo', { n: Math.floor(diff / 60000) })
  if (diff < 86400000) return translate('chat.time.hoursAgo', { n: Math.floor(diff / 3600000) })
  return dayjs(d).format('MMM D')
}

export function formatClock(iso?: string): string {
  if (!iso) return ''
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return ''
  return `${d.getHours().toString().padStart(2, '0')}:${d.getMinutes().toString().padStart(2, '0')}`
}

export function splitThinking(src: string, opts?: { loose?: boolean }): { reasoning: string; body: string } {
  if (opts?.loose) {
    const reasoningParts: string[] = []
    const bodyParts: string[] = []
    let inThinking = false
    for (const token of src.split(/(\[thinking\]|\[\/thinking\])/)) {
      if (token === THINK_START) { inThinking = true; continue }
      if (token === THINK_END) { inThinking = false; continue }
      if (!token) continue
      if (inThinking) reasoningParts.push(token)
      else bodyParts.push(token)
    }
    return { reasoning: reasoningParts.join('').trim(), body: bodyParts.join('').trim() }
  }
  const closed = src.match(/^\s*\[thinking\]([\s\S]*?)\[\/thinking\]([\s\S]*)$/)
  if (closed) {
    return { reasoning: closed[1].trim(), body: closed[2].trim() }
  }
  const tail = src.match(/^\s*\[thinking\]([\s\S]*)$/)
  if (tail) {
    return { reasoning: tail[1].trim(), body: '' }
  }
  return { reasoning: '', body: src.trim() }
}

export function stripUserInputTag(content: string): string {
  return content.replace(/^\s*<user_input>\s*([\s\S]*?)\s*<\/user_input>\s*$/, '$1').trim()
}

export function throttleRaf<T extends (...args: never[]) => void>(fn: T): T {
  const call = fn as (...args: Parameters<T>) => void
  let raf = 0
  let lastArgs: Parameters<T> | null = null
  const schedule: (run: () => void) => number =
    typeof requestAnimationFrame === 'function'
      ? (run) => requestAnimationFrame(run)
      : (run) => setTimeout(run, 16) as unknown as number
  const wrapped = ((...args: Parameters<T>) => {
    lastArgs = args
    if (raf) return
    raf = schedule(() => {
      raf = 0
      const pending = lastArgs
      lastArgs = null
      if (pending) call(...pending)
    })
  }) as T
  return wrapped
}

export function countItemsAfter(items: readonly ChatItem[], itemId: string): number {
  const index = items.findIndex(item => item.id === itemId)
  return index < 0 ? 0 : items.length - index - 1
}
