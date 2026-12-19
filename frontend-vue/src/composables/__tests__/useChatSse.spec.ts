import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { ref } from 'vue'

import {
  TURN_DONE_WATCHDOG_MS,
  createSseDispatcher,
  type ChatSsePorts,
} from '../useChatSse'

// 造一个只够跑 done / 看门狗分支的 ports。
//
// 这个测试守的是那次"回复出来了但一直显示生成中"的事故：turn_done 丢一帧就会
// 永远转圈，必须有兜底把生成态收掉。
function makePorts() {
  const loading = ref(true)
  const ports = {
    items: ref([]),
    streamState: () => ({ streamTextId: '' }),
    genItemId: () => 'gen-1',
    runOf: () => ({ items: [], loading: false } as never),
    onTextChunk: vi.fn(),
    onThinkingChunk: vi.fn(),
    flushStreamingFlags: vi.fn(),
    applyTodos: vi.fn(),
    mergeStats: vi.fn(),
    loading,
    stopTurnTimer: vi.fn(),
    closeSessionStream: vi.fn(),
    refreshInbox: vi.fn(),
    flushPendingInboxWake: vi.fn(),
    clearPendingInboxWake: vi.fn(),
    scheduleGapResync: vi.fn(),
    flushGapResync: vi.fn(),
    refreshSessionCost: vi.fn(async () => {}),
    interactionScope: { addApproval: vi.fn(), addQuestion: vi.fn() },
    ensureApprovalTimer: vi.fn(),
    ensureAskTimer: vi.fn(),
    approvalTimeoutMs: 1000,
    askTimeoutMs: 1000,
    currentTraceId: ref(''),
    turnElapsed: ref(0),
    lastCompaction: ref(null),
    budgetSnapshot: ref(null),
    contextSnapshot: ref(null),
    cacheSnapshot: ref(null),
    verificationSnapshot: ref(null),
    pushSubagentEvent: vi.fn(),
    notify: { warning: vi.fn(), error: vi.fn() },
    offerSetupTour: vi.fn(),
    actionableStreamError: (raw: string) => raw,
    isProviderAuthError: () => false,
    t: (key: string) => key,
  } as unknown as ChatSsePorts
  return { ports, loading }
}

function doneEvent() {
  return { type: 'done', data: {} }
}

describe('done 之后的 turn_done 看门狗', () => {
  beforeEach(() => vi.useFakeTimers())
  afterEach(() => vi.useRealTimers())

  it('turn_done 丢失时兜底结束生成态', () => {
    const { ports, loading } = makePorts()
    const dispatch = createSseDispatcher(ports)
    expect(loading.value).toBe(true)

    dispatch(doneEvent(), 'sess-1')
    // 还没到兜底时间：仍在生成中。
    vi.advanceTimersByTime(TURN_DONE_WATCHDOG_MS - 100)
    expect(loading.value).toBe(true)

    vi.advanceTimersByTime(200)
    expect(loading.value).toBe(false)
    expect(ports.stopTurnTimer).toHaveBeenCalled()
    expect(ports.closeSessionStream).toHaveBeenCalledWith('sess-1')
    expect(ports.flushStreamingFlags).toHaveBeenCalled()
  })

  it('有内容产出时续命，不误杀', () => {
    const { ports, loading } = makePorts()
    const dispatch = createSseDispatcher(ports)

    dispatch(doneEvent(), 'sess-2')
    // 真的在出字 → 取消兜底。
    dispatch({ type: 'text', data: { content: '继续输出' } }, 'sess-2')
    vi.advanceTimersByTime(TURN_DONE_WATCHDOG_MS * 3)
    expect(loading.value).toBe(true)
    expect(ports.closeSessionStream).not.toHaveBeenCalled()
  })

  it('只有无内容的帧时不续命（回归：最终回答已出仍显示生成中）', () => {
    const { ports, loading } = makePorts()
    const dispatch = createSseDispatcher(ports)

    dispatch(doneEvent(), 'sess-4')
    // usage / completion / goal_continuation 都不可见，不该让生成态一直挂着。
    dispatch({ type: 'usage', data: { input_tokens: 1, output_tokens: 2 } }, 'sess-4')
    dispatch({ type: 'completion', data: { outcome: 'incomplete' } }, 'sess-4')
    dispatch({ type: 'goal_continuation', data: { round: 2 } }, 'sess-4')

    vi.advanceTimersByTime(TURN_DONE_WATCHDOG_MS + 100)
    expect(loading.value).toBe(false)
    expect(ports.closeSessionStream).toHaveBeenCalledWith('sess-4')
  })

  it('turn_done 正常到达时立即结束，且不重复收尾', () => {
    const { ports, loading } = makePorts()
    const dispatch = createSseDispatcher(ports)

    dispatch(doneEvent(), 'sess-3')
    dispatch({ type: 'turn_done', data: { session_id: 'sess-3' } }, 'sess-3')
    expect(loading.value).toBe(false)

    const closeCalls = (ports.closeSessionStream as ReturnType<typeof vi.fn>).mock.calls.length
    vi.advanceTimersByTime(TURN_DONE_WATCHDOG_MS * 2)
    // 兜底已被取消，不应再触发一次。
    expect((ports.closeSessionStream as ReturnType<typeof vi.fn>).mock.calls.length).toBe(closeCalls)
  })
})
