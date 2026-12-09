import { ref, watch, nextTick, type Ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { api } from '../api'
import { notify } from '../utils/notify'
import { errorStatus } from '../utils/apiError'
import { mergeHistory } from '../components/chat/chat-history'
import type { ChatItem, HistoryMessage, HistoryToolCall } from '../components/chat/chat-types'

export const HISTORY_PAGE_SIZE = 50

export interface ReplayRunStateLike {
  loading: boolean
  items: ChatItem[]
  gen?: number
  turnSeq?: number
}

export interface ResyncSnapshot {
  gen: number
  turnSeq: number
}

export function resyncSnapshot(run: ReplayRunStateLike): ResyncSnapshot {
  return { gen: run.gen ?? 0, turnSeq: run.turnSeq ?? 0 }
}

export function canCommitResync(run: ReplayRunStateLike, snapshot: ResyncSnapshot): boolean {
  if (run.loading) return false
  if ((run.gen ?? 0) !== snapshot.gen) return false
  return (run.turnSeq ?? 0) === snapshot.turnSeq
}

export interface HistoryPageMeta {
  cursor?: string
  has_more?: boolean
  tool_cursor?: string
  tool_calls_partial?: boolean
}

export function isRetriableLoadError(error: unknown): boolean {
  const status = errorStatus(error)
  if (status === undefined) return true
  return status >= 500 || status === 408 || status === 429
}

export function projectHistory(
  run: ReplayRunStateLike,
  messages: readonly HistoryMessage[] | null | undefined,
  toolCalls: readonly HistoryToolCall[] | null | undefined,
): ChatItem[] | null {
  if (!messages) return null
  if (run.loading || run.items.length !== 0) return null
  return mergeHistory(messages, toolCalls || [])
}

export interface UseSessionSwitchOptions {
  sessionId: () => string
  items: () => ChatItem[]
  setItems: (items: ChatItem[]) => void
  runOf: (sid: string) => ReplayRunStateLike
  isActiveSession: (sid: string) => boolean
  scrollToBottom: () => void
}

export interface SessionSwitch {
  initialLoading: Ref<boolean>
  hasMore: Ref<boolean>
  loadingEarlier: Ref<boolean>
  earlierLoadFailed: Ref<boolean>
  beginSwitch: () => number
  isStale: (seq: number) => boolean
  endSwitch: (seq: number) => void
  applyPageMeta: (data: HistoryPageMeta) => void
  loadEarlier: () => Promise<void>
  resyncSessionHistory: (sid: string) => Promise<void>
  scheduleGapResync: (sid: string) => void
  flushGapResync: (sid: string) => void
}

export function useSessionSwitch(options: UseSessionSwitchOptions): SessionSwitch {
  const { t } = useI18n()

  const hasMore = ref(false)
  const earliestCursor = ref('')
  const earliestToolCursor = ref('')
  const toolCallsPartial = ref(false)
  const loadingEarlier = ref(false)
  const earlierLoadFailed = ref(false)
  const initialLoading = ref(false)
  const switchSeq = ref(0)

  watch(toolCallsPartial, (now, before) => {
    if (now && !before) notify.warning(t('chat.tool_calls_partial_warning'))
  })

  const gapPendingResync = new Set<string>()

  function applyPageMeta(data: HistoryPageMeta) {
    earliestCursor.value = data.cursor || ''
    hasMore.value = !!data.has_more
    earliestToolCursor.value = data.tool_cursor || ''
    toolCallsPartial.value = !!data.tool_calls_partial
  }

  function beginSwitch(): number {
    const mySeq = ++switchSeq.value
    hasMore.value = false; earliestCursor.value = ''; earliestToolCursor.value = ''
    loadingEarlier.value = false
    earlierLoadFailed.value = false
    toolCallsPartial.value = false
    initialLoading.value = true
    return mySeq
  }

  function isStale(seq: number): boolean {
    return seq !== switchSeq.value
  }

  function endSwitch(seq: number) {
    if (seq === switchSeq.value) initialLoading.value = false
  }

  async function loadEarlier() {
    if (loadingEarlier.value || !hasMore.value || !options.sessionId()) return
    if (!earliestCursor.value) {
      console.warn('[chat] hasMore=true but cursor is empty; ending pagination', {
        sessionId: options.sessionId(),
      })
      hasMore.value = false
      return
    }

    const mySeq = switchSeq.value
    const mySession = options.sessionId()
    loadingEarlier.value = true
    earlierLoadFailed.value = false
    try {
      let url = `/v1/conversations/${encodeURIComponent(mySession)}?limit=${HISTORY_PAGE_SIZE}&before=${encodeURIComponent(earliestCursor.value)}`
      if (earliestToolCursor.value) {
        url += `&tool_before=${encodeURIComponent(earliestToolCursor.value)}`
      }
      const res = await api.get(url)
      if (mySeq !== switchSeq.value || mySession !== options.sessionId()) return
      const data = res.data?.data || res.data
      toolCallsPartial.value = !!data?.tool_calls_partial
      if (data?.messages?.length) {
        const earlier = mergeHistory(data.messages, data.tool_calls || [])
        const seen = new Set(options.items().map(i => i.id))
        const fresh = earlier.filter(i => !seen.has(i.id))
        if (fresh.length) options.setItems([...fresh, ...options.items()])
        earliestCursor.value = data.cursor || ''
        hasMore.value = !!data.has_more
        earliestToolCursor.value = data.tool_cursor || ''
        if (hasMore.value && !earliestCursor.value) {
          console.warn('[chat] server says has_more but sent no cursor; stopping', { sessionId: mySession })
          hasMore.value = false
        }
      } else {
        hasMore.value = false
      }
    } catch (error) {
      if (mySeq !== switchSeq.value || mySession !== options.sessionId()) return
      if (isRetriableLoadError(error)) {
        earlierLoadFailed.value = true
        hasMore.value = true
        console.warn('[chat] load earlier failed (retriable)', { sessionId: mySession, error })
      } else {
        hasMore.value = false
      }
    } finally {
      if (mySeq === switchSeq.value) loadingEarlier.value = false
    }
  }

  async function resyncSessionHistory(sid: string) {
    const snapshot = resyncSnapshot(options.runOf(sid))
    try {
      const res = await api.get(`/v1/conversations/${sid}?limit=${HISTORY_PAGE_SIZE}`)
      const data = res.data?.data || res.data
      if (!data?.messages) return
      const run = options.runOf(sid)
      if (!canCommitResync(run, snapshot)) return
      run.items = mergeHistory(data.messages, data.tool_calls || [])
      if (options.isActiveSession(sid)) {
        await nextTick()
        options.scrollToBottom()
      }
    } catch {
    }
  }

  function scheduleGapResync(sid: string) {
    if (!sid) return
    if (options.runOf(sid).loading) {
      gapPendingResync.add(sid)
      return
    }
    void resyncSessionHistory(sid)
  }

  function flushGapResync(sid: string) {
    if (gapPendingResync.delete(sid)) void resyncSessionHistory(sid)
  }

  return {
    initialLoading,
    hasMore,
    loadingEarlier,
    earlierLoadFailed,
    beginSwitch,
    isStale,
    endSwitch,
    applyPageMeta,
    loadEarlier,
    resyncSessionHistory,
    scheduleGapResync,
    flushGapResync,
  }
}
