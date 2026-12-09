import type { ChatItem } from './chat-types'

type Obj = Record<string, unknown>

export function projectToolCall(items: ChatItem[], d: Obj): void {
  items.push({
    kind: 'tool_call',
    id: String(d.id ?? Date.now()),
    name: String(d.name ?? 'tool'),
    arguments: String(d.arguments ?? ''),
    status: 'running',
  })
}

export function projectToolResult(items: ChatItem[], d: Obj): void {
  const callId = String(d.tool_call_id ?? d.id ?? '')
  const call = items.find(it => it.kind === 'tool_call' && it.id === callId)
  if (call && call.kind === 'tool_call') call.status = 'done'
  const content = d.content ?? d.result ?? ''
  if (!content) return
  items.push({
    kind: 'tool_result',
    toolCallId: callId,
    id: `${callId}:res`,
    content: typeof content === 'string' ? content : JSON.stringify(content),
    isError: !!d.error,
  })
}

export function projectTodoEvent(
  sid: string,
  d: Obj,
  evt: Obj,
  applyTodo: (sid: string, todos: unknown[], revision: unknown) => void,
): void {
  let todos: unknown = []
  try {
    todos = JSON.parse(String(d.content ?? evt.content ?? '[]'))
  } catch {
    todos = []
  }
  if (Array.isArray(todos)) applyTodo(sid, todos, d.revision ?? evt.revision)
}

export function projectCompletion(
  items: ChatItem[],
  raw: string,
  noticeOf: (raw: string) => string,
  now: () => number = Date.now,
): void {
  const notice = noticeOf(raw)
  if (!notice) return
  items.push({
    kind: 'notice',
    tone: 'warning',
    content: notice,
    time: new Date(now()).toLocaleTimeString(),
    id: `completion:${now()}`,
    unverified: completionUnverified(raw),
  })
}

export function completionUnverified(raw: string): string[] | undefined {
  try {
    const payload = JSON.parse((raw || '').trim() || '{}') as {
      acceptance?: { unverified?: unknown }
    }
    const list = Array.isArray(payload.acceptance?.unverified)
      ? payload.acceptance.unverified.filter(
          (u): u is string => typeof u === 'string' && u.trim() !== '',
        )
      : []
    return list.length ? list : undefined
  } catch {
    return undefined
  }
}

export function projectUsage(
  items: ChatItem[],
  st: { streamStatsId: string },
  d: Obj,
  evt: Obj,
  merge: (
    items: ChatItem[],
    id: string,
    usage: { inputTokens: number; outputTokens: number; durationMs: number },
    genId: () => string,
  ) => string,
  genId: () => string,
): void {
  const inputTokens = Number(d.input_tokens ?? evt.input_tokens ?? 0) || 0
  const outputTokens = Number(d.output_tokens ?? evt.output_tokens ?? 0) || 0
  const durationMs = Number(d.duration_ms ?? evt.duration_ms ?? 0) || 0
  if (!inputTokens && !outputTokens) return
  st.streamStatsId = merge(
    items,
    st.streamStatsId,
    { inputTokens, outputTokens, durationMs },
    genId,
  )
}

export function projectKnowledgeRetrieval(
  items: ChatItem[],
  d: Obj,
  evt: Obj,
  now: () => number = Date.now,
): void {
  let kbEvent: Record<string, unknown> = {}
  try {
    const parsed = JSON.parse(String(d.content ?? evt.content ?? '{}'))
    kbEvent = parsed && typeof parsed === 'object' ? parsed : {}
  } catch {
    kbEvent = {}
  }
  const kbIds = Array.isArray(kbEvent.kb_ids) ? kbEvent.kb_ids.map(v => String(v)) : []
  const errors = Array.isArray(kbEvent.errors)
    ? (kbEvent.errors as Array<Record<string, unknown>>).map(e => ({
      kbId: String(e?.kb_id ?? ''),
      category: String(e?.category ?? 'unknown'),
      message: String(e?.message ?? ''),
    }))
    : []
  items.push({
    kind: 'knowledge',
    kbIds,
    queried: Number(kbEvent.queried ?? kbIds.length) || 0,
    hits: Number(kbEvent.hits ?? 0) || 0,
    citations: Number(kbEvent.citations ?? 0) || 0,
    zeroHit: kbEvent.zero_hit === true,
    errors,
    id: `kb:${now()}`,
  })
}

export interface VerificationSnapshot {
  status: 'passed' | 'failed' | 'unverified' | 'not-needed'
  command: string
  exitCode: number | null
}

export function normalizeVerification(value: unknown): VerificationSnapshot | null {
  if (!value || typeof value !== 'object') return null
  const v = value as Obj
  const status = String(v.status ?? '')
  if (status !== 'passed' && status !== 'failed' && status !== 'unverified' && status !== 'not-needed') {
    return null
  }
  const rawCode = v.exit_code
  return {
    status,
    command: String(v.command ?? ''),
    exitCode: typeof rawCode === 'number' ? rawCode : null,
  }
}

export function projectVerification(
  items: ChatItem[],
  verification: unknown,
  t: (key: string, params?: Record<string, unknown>) => string,
  now: () => number = Date.now,
): void {
  const snapshot = normalizeVerification(verification)
  if (!snapshot || snapshot.status === 'not-needed') return
  const content =
    snapshot.status === 'passed'
      ? t('common.verification_passed', { command: snapshot.command })
      : snapshot.status === 'failed'
        ? t('common.verification_failed', {
          command: snapshot.command,
          code: String(snapshot.exitCode ?? '?'),
        })
        : t('common.verification_unverified')
  if (!content) return
  items.push({
    kind: 'notice',
    tone: snapshot.status === 'passed' ? 'info' : 'warning',
    content,
    id: `verify:${now()}`,
  })
}

export interface BudgetSnapshot {
  used?: number
  limit?: number
}

export interface ContextSnapshot {
  used?: number
  limit?: number
  compact_ratio?: number
  breakdown?: Record<string, number>
  largest?: Array<{ class?: string; role?: string; tokens?: number }>
  estimated?: boolean
}

export interface CacheSnapshot {
  prefix_changed?: string[]
  first_turn?: boolean
}

export interface CompactionInfo {
  beforeTokens: number
  afterTokens: number
  savedTokens: number
}

export function projectCompaction(
  items: ChatItem[],
  d: Obj,
  evt: Obj,
  onInfo: (info: CompactionInfo) => void,
  label: (before: string, after: string) => string,
  now: () => number = Date.now,
): void {
  let info: { saved_tokens?: unknown; before_tokens?: unknown; after_tokens?: unknown } = {}
  try {
    const parsed = JSON.parse(String(d.content ?? evt.content ?? '{}'))
    info = parsed && typeof parsed === 'object' ? parsed : {}
  } catch {
    info = {}
  }
  if (!info.saved_tokens) return
  const beforeTokens = Number(info.before_tokens) || 0
  const afterTokens = Number(info.after_tokens) || 0
  onInfo({ beforeTokens, afterTokens, savedTokens: Number(info.saved_tokens) || 0 })
  const kTok = (n: number) => (n ? `${(n / 1000).toFixed(1)}k` : '0')
  items.push({
    kind: 'notice',
    tone: 'info',
    content: label(kTok(beforeTokens), kTok(afterTokens)),
    id: `compaction-${String(d.id ?? now())}`,
  })
}

export function projectSteerNotice(
  items: ChatItem[],
  content: unknown,
  label: string,
  now: () => number = Date.now,
): void {
  if (!String(content ?? '')) return
  items.push({
    kind: 'notice',
    tone: 'info',
    content: label,
    time: new Date(now()).toLocaleTimeString(),
    id: `steer:${now()}`,
  })
}


export function completionNotice(
  raw: string,
  t: (key: string, params?: Record<string, unknown>) => string,
): string {
  try {
    const payload = JSON.parse((raw || '').trim() || '{}') as {
      outcome?: unknown
      reasons?: unknown
      acceptance?: { unverified?: unknown }
    }
    const outcome = typeof payload.outcome === 'string' ? payload.outcome : ''
    const reasons = Array.isArray(payload.reasons)
      ? payload.reasons.filter((r): r is string => typeof r === 'string' && r.trim() !== '')
      : []
    const unverified = Array.isArray(payload.acceptance?.unverified)
      ? payload.acceptance.unverified.filter((u): u is string => typeof u === 'string' && u.trim() !== '')
      : []

    const parts: string[] = []
    if (outcome && outcome !== 'completed' && outcome !== 'none') {
      const head = reasons.slice(0, 3).join('；')
      const more = reasons.length > 3
        ? `（${t('chat.turn_incomplete_more', { n: reasons.length - 3 })}）`
        : ''
      parts.push(t('chat.turn_incomplete_reasons', { reasons: head + more || outcome }))
    }
    if (unverified.length) {
      const shown = unverified.slice(0, 3).join('、')
      const more = unverified.length > 3
        ? t('chat.turn_unverified_more', { n: unverified.length - 3 })
        : ''
      parts.push(t('chat.turn_unverified_targets', { targets: shown + more }))
    }
    return parts.join(' ')
  } catch {
    return ''
  }
}
