import {
  formatClock,
  splitThinking,
  stripUserInputTag,
  type ChatItem,
  type HistoryMessage,
  type HistoryToolCall,
  type InlineToolCall,
} from './chat-types'
import { t } from '../../i18n'

export function normalizeMeta(raw: unknown): Record<string, unknown> | undefined {
  if (!raw) return undefined
  let value: unknown = raw
  if (typeof value === 'string') {
    try {
      value = JSON.parse(value)
    } catch {
      return undefined
    }
  }
  if (!value || typeof value !== 'object' || Array.isArray(value)) return undefined
  return value as Record<string, unknown>
}

function guardrailReason(input: string): string {
  const raw = (input || '').trim()
  if (raw) {
    if (raw.startsWith('{')) {
      try {
        const parsed = JSON.parse(raw) as { reason?: unknown }
        if (typeof parsed?.reason === 'string' && parsed.reason) return parsed.reason
      } catch {
      }
    } else {
      return raw
    }
  }
  return t('admin.request_blocked_by_security_policy')
}

function compactionText(input: string): string {
  const k = (n: number) => (n ? `${(n / 1000).toFixed(1)}k` : '0')
  try {
    const report = JSON.parse((input || '').trim() || '{}') as {
      before_tokens?: unknown
      after_tokens?: unknown
    }
    if (typeof report.before_tokens === 'number' && typeof report.after_tokens === 'number') {
      return t('common.compressed_before_after', {
        before: k(report.before_tokens),
        after: k(report.after_tokens),
      })
    }
  } catch {
  }
  return ''
}

function interruptedKey(input: string): string {
  try {
    const report = JSON.parse((input || '').trim() || '{}') as { reason?: unknown }
    if (report.reason === 'timeout') return 'common.turnTimeout'
  } catch {
  }
  return 'common.turnInterrupted'
}

function goalIncompletePayload(input: string): { text: string; unverified?: string[] } {
  try {
    const report = JSON.parse((input || '').trim() || '{}') as {
      outcome?: unknown
      reasons?: unknown
      unverified?: unknown
    }
    const reasons = Array.isArray(report.reasons)
      ? report.reasons.filter((r): r is string => typeof r === 'string' && r.trim() !== '')
      : []
    const unverified = Array.isArray(report.unverified)
      ? report.unverified.filter((u): u is string => typeof u === 'string' && u.trim() !== '')
      : []
    if (!reasons.length && !unverified.length) return { text: '' }
    const head = reasons.slice(0, 3).join('；')
    const more = reasons.length > 3 ? `（${t('chat.turn_incomplete_more', { n: reasons.length - 3 })}）` : ''
    const text = reasons.length
      ? t('chat.turn_incomplete_reasons', { reasons: head + more })
      : t('chat.turn_unverified_targets', { targets: unverified.slice(0, 3).join('、') })
    return { text, unverified: unverified.length ? unverified : undefined }
  } catch {
  }
  return { text: '' }
}

function goalContinuationText(content: string): string {
  const reasons = content.split('\u672a\u6ee1\u8db3\u9879\uff1a')[1]?.split('\n\n')[0] ?? ''
  const pending = (reasons.match(/^-\s+/gm) || []).length
  const budget = content.match(
    /\u7eed\u8dd1\u9884\u7b97\uff1a\u5f53\u524d\u5c0f\u76ee\u6807\u8fd8\u5269\s*(\d+)\s*\u8f6e\uff0c\u8fd9\u6761\u4efb\u52a1\u603b\u5171\u8fd8\u5269\s*(\d+)\s*\u8f6e/,
  )
  return budget
    ? t('workflow.goal_enforce_notice_budget', {
        pending,
        left: Number(budget[1]),
        total: Number(budget[2]),
      })
    : t('workflow.goal_enforce_notice', { pending })
}

export function mergeHistory(
  messages: readonly HistoryMessage[] | null | undefined,
  toolCalls: readonly HistoryToolCall[] | null | undefined,
): ChatItem[] {
  interface TimelineEntry {
    t: number
    items: ChatItem[]
  }
  const turnOf = (m: { turn_id?: string }): string | undefined =>
    m?.turn_id ? String(m.turn_id) : undefined
  const timeline: TimelineEntry[] = (messages || [])
    .filter(m => (m.role === 'user' || m.role === 'assistant') && m.content)
    .map(m => {
      const content = m.content || ''
      const clock = formatClock(m.created_at)
      const turnId = turnOf(m)
      const items: ChatItem[] = []
      if (m.role === 'user' && m.source === 'goal_enforce') {
        items.push({
          kind: 'notice',
          tone: 'info',
          content: goalContinuationText(content),
          time: clock,
          id: m.id,
          turnId,
        })
      } else if (m.role === 'user') {
        items.push({
          kind: 'text',
          role: 'user',
          content: stripUserInputTag(content),
          time: clock,
          id: m.id,
          turnId,
          ...(m.source ? { source: m.source } : {}),
          ...(m.origin ? { origin: m.origin } : {}),
        })
      } else {
        const { reasoning, body } = splitThinking(content, { loose: true })
        if (reasoning) {
          items.push({ kind: 'reasoning', content: reasoning, time: clock, id: `${m.id}:r`, turnId })
        }
        if (body) {
          items.push({
            kind: 'text',
            role: 'assistant',
            content: body,
            time: clock,
            id: m.id,
            turnId,
            ...(m.origin ? { origin: m.origin } : {}),
            metadata: normalizeMeta(m.metadata),
          })
        }
      }
      if (m.id) {
        for (const it of items) it.messageId = m.id
      }
      return { t: new Date(m.created_at || '').getTime(), items }
    })

  const callsById = new Map<string, HistoryToolCall>(
    (toolCalls || []).map(call => [call.id, call]),
  )
  for (const m of messages || []) {
    if (m.role !== 'assistant' || !m.tool_calls || m.tool_calls === '[]') continue
    let inline: unknown
    if (typeof m.tool_calls === 'string') {
      try {
        inline = JSON.parse(m.tool_calls)
      } catch {
        continue
      }
    } else {
      inline = m.tool_calls
    }
    for (const raw of Array.isArray(inline) ? inline : []) {
      if (!raw) continue
      if (typeof raw === 'string') {
        if (!callsById.has(raw)) {
          callsById.set(raw, {
            id: raw,
            tool_name: 'tool',
            input: '',
            output: '',
            is_error: false,
            created_at: m.created_at,
            turn_id: m.turn_id,
          })
        }
        continue
      }
      const tc = raw as InlineToolCall
      if (!tc.id) continue
      const known = callsById.get(tc.id)
      if (known) {
        if (!known.turn_id) known.turn_id = m.turn_id
        continue
      }
      callsById.set(tc.id, {
        id: tc.id,
        tool_name: tc.function?.name ?? tc.name,
        input: tc.function?.arguments ?? tc.arguments ?? '',
        output: '',
        is_error: false,
        created_at: m.created_at,
        turn_id: m.turn_id,
      })
    }
  }

  for (const tc of callsById.values()) {
    const turnId = turnOf(tc)
    if ((tc.tool_name || '') === 'guardrail') {
      timeline.push({
        t: new Date(tc.created_at || '').getTime(),
        items: [{
          kind: 'notice',
          tone: 'warning',
          content: guardrailReason(tc.input || ''),
          time: formatClock(tc.created_at),
          id: tc.id,
          turnId,
        }],
      })
      continue
    }
    if ((tc.tool_name || '') === 'compaction') {
      const text = compactionText(tc.input || '')
      if (text) {
        timeline.push({
          t: new Date(tc.created_at || '').getTime(),
          items: [{
            kind: 'notice',
            tone: 'info',
            content: text,
            time: formatClock(tc.created_at),
            id: tc.id,
            turnId,
          }],
        })
      }
      continue
    }
    if ((tc.tool_name || '') === 'interrupted') {
      timeline.push({
        t: new Date(tc.created_at || '').getTime(),
        items: [{
          kind: 'notice',
          tone: 'warning',
          content: t(interruptedKey(tc.input || '')),
          time: formatClock(tc.created_at),
          id: tc.id,
          turnId,
        }],
      })
      continue
    }
    if ((tc.tool_name || '') === 'goal_incomplete') {
      const payload = goalIncompletePayload(tc.input || '')
      if (payload.text) {
        timeline.push({
          t: new Date(tc.created_at || '').getTime(),
          items: [{
            kind: 'notice',
            tone: 'warning',
            content: payload.text,
            unverified: payload.unverified,
            time: formatClock(tc.created_at),
            id: tc.id,
            turnId,
          }],
        })
      }
      continue
    }
    const callItems: ChatItem[] = [
      {
        kind: 'tool_call',
        id: tc.id,
        name: tc.tool_name || '',
        arguments: tc.input || '',
        status: 'done',
        turnId,
      },
    ]
    if (tc.output) {
      callItems.push({
        kind: 'tool_result',
        toolCallId: tc.id,
        id: `${tc.id}:res`,
        content: tc.output,
        isError: !!tc.is_error,
        outputBytes: tc.output_bytes,
        outputTruncated: tc.output_truncated,
        turnId,
      })
    }
    timeline.push({ t: new Date(tc.created_at || '').getTime(), items: callItems })
  }
  timeline.sort((a, b) => a.t - b.t)
  const flat = timeline.flatMap(e => e.items)
  const merged: ChatItem[] = []
  let prevDay = ''
  timeline.forEach((e, i) => {
    const d = new Date(e.t)
    const dayKey = `${d.getFullYear()}-${d.getMonth() + 1}-${d.getDate()}`
    if (i > 0 && prevDay !== dayKey) {
      merged.push({
        kind: 'date_divider',
        content: t('chat.time.monthDay', { month: d.getMonth() + 1, day: d.getDate() }),
        id: `date-${dayKey}-${i}`,
      })
    }
    merged.push(...e.items)
    prevDay = dayKey
  })
  return merged.length > flat.length ? merged : flat
}
