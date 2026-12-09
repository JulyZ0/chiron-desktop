import { computed, reactive, shallowRef } from 'vue'

import type { SubagentEvent } from '../api/subagent'
import type { ChatItem } from '../components/chat/chat-types'
import type { TurnRef, TurnStopState } from './useTurnStop'
import type {
  BudgetSnapshot,
  CacheSnapshot,
  CompactionInfo,
  ContextSnapshot,
  VerificationSnapshot,
} from '../components/chat/sseProjection'

export interface SessionRunState {
  items: ChatItem[]
  loading: boolean
  gen: number
  turnSeq: number
  subagentEvents: SubagentEvent[]
  streamBuf: string
  streamTextId: string
  streamReasonId: string
  streamStatsId: string
  pendingInboxWake?: boolean
  turn?: TurnRef
  stop?: TurnStopState
  contextSnapshot?: ContextSnapshot | null
  budgetSnapshot?: Record<string, BudgetSnapshot> | null
  cacheSnapshot?: CacheSnapshot | null
  lastCompaction?: CompactionInfo | null
  verificationSnapshot?: VerificationSnapshot | null
  costCents?: number | null
  turnStartedAt?: number
}

export const RUNTIME_CACHE_LIMIT = 8

export function useChatRunState(getActiveSessionId: () => string) {
  const runtimes = reactive(new Map<string, SessionRunState>())

  function runOf(sid: string): SessionRunState {
    let run = runtimes.get(sid)
    if (!run) {
      runtimes.set(sid, {
        items: [],
        loading: false,
        gen: 1,
        turnSeq: 0,
        subagentEvents: [],
        streamBuf: '',
        streamTextId: '',
        streamReasonId: '',
        streamStatsId: '',
        contextSnapshot: null,
        budgetSnapshot: null,
        cacheSnapshot: null,
        lastCompaction: null,
        verificationSnapshot: null,
        costCents: null,
        turnStartedAt: 0,
      })
      run = runtimes.get(sid)!
      evictIdleRuns(RUNTIME_CACHE_LIMIT, sid)
    }
    return run
  }

  function evictIdleRuns(limit: number, protect: string): void {
    if (runtimes.size <= limit) return
    const active = getActiveSessionId()
    for (const [sid, run] of runtimes) {
      if (runtimes.size <= limit) return
      if (sid === protect || sid === active) continue
      if (run.loading || run.subagentEvents.length > 0) continue
      runtimes.delete(sid)
    }
  }

  const currentRun = computed(() => runOf(getActiveSessionId() || '__none__'))

  const liveRunSessionIds = computed(() => {
    const set = new Set<string>()
    for (const [sid, run] of runtimes) if (run.loading) set.add(sid)
    return set
  })

  const writingRun = shallowRef<SessionRunState | null>(null)

  function withRun<T>(run: SessionRunState, fn: () => T): T {
    const prev = writingRun.value
    writingRun.value = run
    try {
      return fn()
    } finally {
      writingRun.value = prev
    }
  }

  const loading = computed<boolean>({
    get: () => (writingRun.value ?? currentRun.value).loading,
    set: (v) => {
      ;(writingRun.value ?? currentRun.value).loading = v
    },
  })

  const items = computed<ChatItem[]>({
    get: () => (writingRun.value ?? currentRun.value).items,
    set: (v) => {
      ;(writingRun.value ?? currentRun.value).items = v
    },
  })

  function snapshotField<K extends 'contextSnapshot' | 'budgetSnapshot' | 'cacheSnapshot'
    | 'lastCompaction' | 'verificationSnapshot' | 'costCents'>(key: K) {
    type V = NonNullable<SessionRunState[K]>
    return computed<V | null>({
      get: () => (writingRun.value ?? currentRun.value)[key] ?? null,
      set: (v) => {
        ;(writingRun.value ?? currentRun.value)[key] = v
      },
    })
  }

  const contextSnapshot = snapshotField('contextSnapshot')
  const budgetSnapshot = snapshotField('budgetSnapshot')
  const cacheSnapshot = snapshotField('cacheSnapshot')
  const lastCompaction = snapshotField('lastCompaction')
  const verificationSnapshot = snapshotField('verificationSnapshot')
  const sessionCostCents = snapshotField('costCents')

  const turnStartedAt = computed<number>({
    get: () => (writingRun.value ?? currentRun.value).turnStartedAt ?? 0,
    set: (v) => {
      ;(writingRun.value ?? currentRun.value).turnStartedAt = v
    },
  })

  function streamState(): SessionRunState {
    return writingRun.value ?? currentRun.value
  }

  return {
    runtimes,
    runOf,
    currentRun,
    liveRunSessionIds,
    writingRun,
    withRun,
    loading,
    items,
    streamState,
    contextSnapshot,
    budgetSnapshot,
    cacheSnapshot,
    lastCompaction,
    verificationSnapshot,
    sessionCostCents,
    turnStartedAt,
  }
}
