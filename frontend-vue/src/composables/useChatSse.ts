import type { Ref } from 'vue'

import type { ChatItem } from '../components/chat/chat-types'
import { normalizeMeta } from '../components/chat/chat-history'
import { reportDiag } from '../utils/frontendDiagnostics'
import type { SubagentEvent } from '../api/subagent'
import type { SessionRunState } from './useChatRunState'
import {
  completionNotice,
  projectCompaction,
  projectCompletion,
  projectKnowledgeRetrieval,
  projectSteerNotice,
  projectTodoEvent,
  projectToolCall,
  projectToolResult,
  projectUsage,
  projectVerification,
  normalizeVerification,
} from '../components/chat/sseProjection'
import type {
  BudgetSnapshot,
  CacheSnapshot,
  CompactionInfo,
  ContextSnapshot,
  VerificationSnapshot,
} from '../components/chat/sseProjection'
export type { BudgetSnapshot, CacheSnapshot, ContextSnapshot }

type Obj = Record<string, unknown>

// TURN_DONE_WATCHDOG_MS 是 done 之后等待 turn_done 的兜底时长。
//
// 正常情况下 turn_done 紧跟 done 到达（同一轮 defer 里发），但事件桥是尽力投递：
// 丢一帧就会永远停在「生成中」，用户只能看到计时器一直涨。这里在 done 之后挂一个
// 短定时器，期间只要还有任何事件到达就取消它——说明循环仍在推进，不是丢帧。
export const TURN_DONE_WATCHDOG_MS = 5000

// CONTENT_EVENT_TYPES 是"界面上确实有新东西出现"的帧。
// 只有它们能让 done 之后的兜底定时器继续等下去；其余帧（usage / completion /
// goal_continuation / todo_updated …）不产生可见内容，不该续命。
const CONTENT_EVENT_TYPES = new Set<string>([
  'text',
  'thinking',
  'tool_call',
  'tool_result',
  'approval',
  'ask',
  'steer',
  'job',
  'subagent',
])

const doneWatchdogs = new Map<string, ReturnType<typeof setTimeout>>()

function clearDoneWatchdog(sid: string): void {
  const timer = doneWatchdogs.get(sid)
  if (timer !== undefined) {
    clearTimeout(timer)
    doneWatchdogs.delete(sid)
    reportDiag('sse-watchdog', { action: 'cancel', sid })
  }
}

function armDoneWatchdog(sid: string, ports: ChatSsePorts): void {
  clearDoneWatchdog(sid)
  reportDiag('sse-watchdog', { action: 'arm', sid, ms: TURN_DONE_WATCHDOG_MS })
  const timer = setTimeout(() => {
    doneWatchdogs.delete(sid)
    // 与 turn_done 分支收尾一致：结束生成态、停计时器、断开这一路事件流。
    reportDiag('sse-watchdog', { action: 'fire', sid })
    ports.flushStreamingFlags()
    ports.loading.value = false
    ports.stopTurnTimer()
    ports.closeSessionStream(sid)
  }, TURN_DONE_WATCHDOG_MS)
  doneWatchdogs.set(sid, timer)
}

export interface ChatSsePorts {
  items: Ref<ChatItem[]>
  streamState: () => SessionRunState
  genItemId: () => string
  runOf: (sid: string) => SessionRunState
  onTextChunk: (text: string) => void
  onThinkingChunk: (text: string) => void
  onToolCall?: (d: Record<string, unknown>) => void
  flushStreamingFlags: () => void
  applyTodos: (sid: string, todos: unknown[], revision: unknown) => void
  mergeStats: (
    items: ChatItem[],
    id: string,
    usage: { inputTokens: number; outputTokens: number; durationMs: number },
    genId: () => string,
  ) => string
  loading: { value: boolean }
  stopTurnTimer: () => void
  closeSessionStream: (sid: string) => void
  refreshInbox: () => void
  flushPendingInboxWake: () => void
  clearPendingInboxWake: () => void
  scheduleGapResync: (sid: string) => void
  flushGapResync: (sid: string) => void
  refreshSessionCost: (sid: string) => void
  onSessionRenamed?: (sid: string, title: string) => void
  interactionScope: {
    addApproval: (ticket: Obj) => void
    addQuestion: (ticket: Obj) => void
  }
  ensureApprovalTimer: () => void
  ensureAskTimer: () => void
  approvalTimeoutMs: number
  askTimeoutMs: number
  currentTraceId: Ref<string>
  turnElapsed: Ref<number>
  lastCompaction: Ref<CompactionInfo | null>
  budgetSnapshot: Ref<Record<string, BudgetSnapshot> | null>
  contextSnapshot: Ref<ContextSnapshot | null>
  cacheSnapshot: Ref<CacheSnapshot | null>
  verificationSnapshot: Ref<VerificationSnapshot | null>
  persistContextSnapshot?: (sid: string, snapshot: ContextSnapshot) => void
  pushJobEvent?: (sid: string, event: Record<string, unknown>) => void
  pushSubagentEvent: (event: SubagentEvent, frameId: string) => void
  notify: { warning: (msg: string) => void; error: (msg: string) => void }
  offerSetupTour: (reason: 'provider-auth', message: string, tone: 'warning' | 'error') => void
  actionableStreamError: (raw: string) => string
  isProviderAuthError: (raw: string) => boolean
  t: (key: string, params?: Record<string, unknown>) => string
}

export function createSseDispatcher(ports: ChatSsePorts) {
  return function onSSEMessage(raw: unknown, sid: string, frameId = ''): void {
    const evt = (raw ?? {}) as Obj
    const type = evt.type
    const d = (evt.data ?? {}) as Obj
    // 诊断：记录每帧的类型（有上限）。真机拿不到 console，这是定位"卡在生成中"的唯一手段。
    reportDiag('sse', { type: String(type), sid })

    // 只有**真的在产出内容**的事件才取消兜底定时器。
    //
    // 早先写成"除 done 之外的任何事件都取消"，结果续跑循环持续发 usage /
    // completion / goal_continuation 这类不带内容的帧，把兜底一次次续命，
    // loading 于是永远不落地（实测：最终回答已出现，界面仍显示"生成中"）。
    if (type === 'turn_done' || CONTENT_EVENT_TYPES.has(String(type))) clearDoneWatchdog(sid)

    if (type === 'text') {
      const text = String(d.content ?? evt.content ?? '')
      if (text) ports.onTextChunk(text)
    } else if (type === 'thinking') {
      ports.onThinkingChunk(String(d.content ?? evt.content ?? ''))
    } else if (type === 'tool_call') {
      projectToolCall(ports.items.value, d)
      ports.onToolCall?.(d)
    } else if (type === 'tool_result') {
      projectToolResult(ports.items.value, d)
    } else if (type === 'todo_updated') {
      projectTodoEvent(sid, d, evt, ports.applyTodos)
    } else if (type === 'completion') {
      projectCompletion(
        ports.items.value,
        String(d.content ?? evt.content ?? ''),
        raw => completionNotice(raw, ports.t),
      )
    } else if (type === 'usage' || type === 'turn_stats') {
      projectUsage(ports.items.value, ports.streamState(), d, evt, ports.mergeStats, ports.genItemId)
    } else if (type === 'steer') {
      projectSteerNotice(ports.items.value, d.content ?? evt.content, ports.t('common.steer_applied'))
    } else if (type === 'session_renamed') {
      ports.onSessionRenamed?.(sid, String(d.title ?? ''))
    } else if (type === 'goal_continuation') {
      const pending = Number(d.pending ?? 0) || 0
      ports.items.value.push({
        kind: 'notice',
        tone: 'info',
        content: pending
          ? ports.t('workflow.goal_enforce_notice', { pending })
          : ports.t('workflow.goal_enforce_title'),
        id: `goal-${String(d.round ?? 0)}-${ports.genItemId()}`,
      })
    } else if (type === 'knowledge_retrieval') {
      projectKnowledgeRetrieval(ports.items.value, d, evt)
    } else if (type === 'compaction') {
      projectCompaction(
        ports.items.value,
        d,
        evt,
        info => { ports.lastCompaction.value = info },
        (before, after) => ports.t('common.compressed_before_after', { before, after }),
      )
    } else if (type === 'done') {
      ports.flushStreamingFlags()
      ports.currentTraceId.value = String(d.trace_id || '')
      const doneMeta = normalizeMeta(d.metadata)
      const doneStreamId = ports.streamState().streamTextId
      if (doneMeta && Object.keys(doneMeta).length && doneStreamId) {
        const streamItem = ports.items.value.find(x => x.id === doneStreamId)
        if (streamItem?.kind === 'text' && streamItem.role === 'assistant') {
          streamItem.metadata = { ...(streamItem.metadata || {}), ...doneMeta }
        }
      }
      const it = Number(d.input_tokens ?? 0) || 0
      const ot = Number(d.output_tokens ?? 0) || 0
      if (it || ot) {
        ports.items.value.push({
          kind: 'turn_stats',
          inputTokens: it,
          outputTokens: ot,
          durationSec: ports.turnElapsed.value,
        })
      }
      ports.budgetSnapshot.value = (d.budget && typeof d.budget === 'object')
        ? (d.budget as Record<string, BudgetSnapshot>)
        : null
      if (Object.prototype.hasOwnProperty.call(d, 'context')) {
        ports.contextSnapshot.value = (d.context && typeof d.context === 'object')
          ? (d.context as ContextSnapshot)
          : null
        const snap = ports.contextSnapshot.value
        if (snap && ports.persistContextSnapshot) {
          ports.persistContextSnapshot(sid, snap)
        }
      }
      ports.cacheSnapshot.value = (d.cache && typeof d.cache === 'object')
        ? (d.cache as CacheSnapshot)
        : null
      projectVerification(ports.items.value, d.verification, ports.t)
      if (Object.prototype.hasOwnProperty.call(d, 'verification')) {
        ports.verificationSnapshot.value = normalizeVerification(d.verification)
      }
      void ports.refreshSessionCost(sid)
      // 兜底：turn_done 可能丢帧，别让「生成中」永远转下去。
      armDoneWatchdog(sid, ports)
    } else if (type === 'turn_done') {
      reportDiag('sse-finalize', { by: 'turn_done', sid })
      ports.flushStreamingFlags()
      ports.loading.value = false
      ports.stopTurnTimer()
      ports.closeSessionStream(sid)
      ports.refreshInbox()
      ports.flushPendingInboxWake()
      ports.flushGapResync(sid)
    } else if (type === 'approval') {
      const callId = String(d.id ?? d.tool_call_id ?? Date.now())
      ports.interactionScope.addApproval({
        id: callId,
        toolName: String(d.name ?? 'tool'),
        arguments: String(d.arguments ?? ''),
        expiresAt: Date.now() + ports.approvalTimeoutMs,
        sessionId: sid,
        runGen: ports.runOf(sid).gen,
      })
      ports.ensureApprovalTimer()
    } else if (type === 'ask') {
      ports.interactionScope.addQuestion({
        id: String(d.id ?? d.tool_call_id ?? Date.now()),
        question: String(d.question ?? d.content ?? ports.t('common.needs_your_confirmation')),
        options: Array.isArray(d.options) ? d.options.map((option: unknown) => String(option)) : [],
        allowFreeText: d.allow_free_text !== false,
        expiresAt: Date.now() + ports.askTimeoutMs,
        sessionId: sid,
        runGen: ports.runOf(sid).gen,
      })
      ports.ensureAskTimer()
    } else if (type === 'stream_gap') {
      ports.scheduleGapResync(sid)
    } else if (type === 'output_redacted') {
      const note = typeof d.content === 'string' && d.content
        ? d.content
        : ports.t('common.output_redacted')
      ports.items.value.push({
        kind: 'notice',
        tone: 'info',
        content: note,
        id: `redact-${String(d.id ?? Date.now())}`,
      })
    } else if (type === 'guardrail_blocked') {
      ports.flushStreamingFlags()
      ports.loading.value = false
      ports.stopTurnTimer()
      ports.closeSessionStream(sid)
      ports.clearPendingInboxWake()
      const reason = typeof d.content === 'string' && d.content
        ? d.content
        : ports.t('admin.request_blocked_by_security_policy')
      ports.items.value.push({
        kind: 'notice',
        tone: 'warning',
        content: reason,
        id: `guard-${String(d.id ?? Date.now())}`,
      })
      ports.notify.warning(reason)
    } else if (type === 'error') {
      ports.flushStreamingFlags()
      ports.loading.value = false
      ports.stopTurnTimer()
      ports.closeSessionStream(sid)
      ports.clearPendingInboxWake()
      const rawText = typeof d.content === 'string' && d.content
        ? d.content
        : (typeof d.error === 'string' && d.error ? d.error : '')
      if (rawText && ports.isProviderAuthError(rawText)) {
        ports.offerSetupTour('provider-auth', ports.actionableStreamError(rawText), 'error')
      } else {
        ports.notify.error(
          rawText ? ports.actionableStreamError(rawText) : ports.t('errors.request_failed_2'),
        )
      }
    } else if (type === 'job.started' || type === 'job.settled') {
      ports.pushJobEvent?.(sid, { ...d, type })
    } else if (typeof type === 'string' && type.startsWith('subagent.')) {
      const event = (Object.keys(d).length ? { ...d, type } : { ...evt }) as unknown as SubagentEvent
      ports.pushSubagentEvent(event, frameId)
    }
  }
}
