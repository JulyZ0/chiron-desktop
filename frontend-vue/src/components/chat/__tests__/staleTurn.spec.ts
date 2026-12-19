import { describe, expect, it } from 'vitest'
import { shouldFinalizeStaleTurn, TURN_SILENCE_FINALIZE_MS } from '../staleTurn'

const base = {
  loading: true,
  lastFrameAt: 1_000,
  now: 1_000 + TURN_SILENCE_FINALIZE_MS,
  runningTools: 0,
  pendingInteractions: 0,
}

describe('shouldFinalizeStaleTurn', () => {
  it('静默够久且没有别的等待 → 收尾', () => {
    expect(shouldFinalizeStaleTurn(base)).toBe(true)
  })

  it('还没静默到阈值 → 不动（避免把正常的长间隔当死掉）', () => {
    expect(shouldFinalizeStaleTurn({ ...base, now: 1_000 + TURN_SILENCE_FINALIZE_MS - 1 })).toBe(false)
  })

  it('不在生成中 → 不动', () => {
    expect(shouldFinalizeStaleTurn({ ...base, loading: false })).toBe(false)
  })

  it('还有工具在跑 → 不动（工具可能正跑几分钟）', () => {
    expect(shouldFinalizeStaleTurn({ ...base, runningTools: 1 })).toBe(false)
  })

  it('还有待审批 / 待回答 → 不动（这是人在拖，不是事件丢了）', () => {
    expect(shouldFinalizeStaleTurn({ ...base, pendingInteractions: 1 })).toBe(false)
  })

  it('这一轮一帧都没收到 → 不动（交给建流/建会话的错误路径）', () => {
    expect(shouldFinalizeStaleTurn({ ...base, lastFrameAt: 0 })).toBe(false)
  })

  it('时间戳非法 → 不动', () => {
    expect(shouldFinalizeStaleTurn({ ...base, lastFrameAt: Number.NaN })).toBe(false)
    expect(shouldFinalizeStaleTurn({ ...base, now: Number.NaN })).toBe(false)
  })
})
