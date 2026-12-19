import { describe, expect, it } from 'vitest'
import {
  computeGcPlanDigest,
  isGcPlanCurrent,
  resolveGcPlanDigest,
  verifyGcPlan,
  type GcPlanBinding,
} from '../checkpointGcPlan'
import type { CheckpointGcResult } from '../../api/checkpoints'

function makePlan(over: Partial<CheckpointGcResult> = {}): CheckpointGcResult {
  const base = {
    scanned: 10,
    referenced: 4,
    deleted: 0,
    freed_bytes: 0,
    dry_run: true,
    expired: 6,
    orphan: 0,
    kept_young: 4,
    store_files: 8,
    store_bytes: 1024,
    refs: 3,
    commits: 5,
    tree_paths: 12,
    dangling_refs: ['ref-1', 'ref-2'],
    planned: ['a', 'b'],
    retention_days: 30,
  } as unknown as CheckpointGcResult
  return { ...base, ...over }
}

function binding(plan: CheckpointGcResult, workspaceId = 'ws-1', generation = 3): GcPlanBinding {
  return {
    workspaceId,
    generation,
    digest: computeGcPlanDigest(plan, workspaceId),
    result: plan,
  }
}

describe('computeGcPlanDigest', () => {
  it('同一输入得到稳定的 8 位十六进制摘要', () => {
    const first = computeGcPlanDigest(makePlan(), 'ws-1')
    expect(computeGcPlanDigest(makePlan(), 'ws-1')).toBe(first)
    expect(first).toMatch(/^[0-9a-f]{8}$/)
  })

  it('工作区不同则摘要不同', () => {
    expect(computeGcPlanDigest(makePlan(), 'ws-1')).not.toBe(
      computeGcPlanDigest(makePlan(), 'ws-2'),
    )
  })

  it('dangling_refs 顺序不影响摘要（内部先排序）', () => {
    expect(computeGcPlanDigest(makePlan({ dangling_refs: ['ref-1', 'ref-2'] }), 'ws-1')).toBe(
      computeGcPlanDigest(makePlan({ dangling_refs: ['ref-2', 'ref-1'] }), 'ws-1'),
    )
  })

  it('数组缺省按空数组处理，不抛异常', () => {
    const plan = makePlan({ planned: undefined, dangling_refs: undefined })
    expect(() => computeGcPlanDigest(plan, 'ws-1')).not.toThrow()
  })

  it('retention_days 变了摘要就变（所有字段都进哈希）', () => {
    expect(computeGcPlanDigest(makePlan({ retention_days: 30 }), 'ws-1')).not.toBe(
      computeGcPlanDigest(makePlan({ retention_days: 31 }), 'ws-1'),
    )
  })
})

describe('resolveGcPlanDigest', () => {
  it('服务端给了 plan_digest 就优先用它', () => {
    expect(resolveGcPlanDigest(makePlan({ plan_digest: 'server-abc' }), 'ws-1')).toBe('server-abc')
  })

  it('plan_digest 为空白或缺省时回落本地计算', () => {
    const expected = computeGcPlanDigest(makePlan(), 'ws-1')
    expect(resolveGcPlanDigest(makePlan({ plan_digest: '   ' }), 'ws-1')).toBe(expected)
    expect(resolveGcPlanDigest(makePlan(), 'ws-1')).toBe(expected)
  })
})

describe('isGcPlanCurrent', () => {
  it('工作区与 generation 都一致才为 true', () => {
    expect(isGcPlanCurrent({ workspaceId: 'ws-1', generation: 3 }, 'ws-1', 3)).toBe(true)
    expect(isGcPlanCurrent({ workspaceId: 'ws-1', generation: 3 }, 'ws-1', 4)).toBe(false)
    expect(isGcPlanCurrent({ workspaceId: 'ws-2', generation: 3 }, 'ws-1', 3)).toBe(false)
  })

  it('workspaceId 为空视为不当前，不因空值放行', () => {
    expect(isGcPlanCurrent({ workspaceId: '', generation: 3 }, '', 3)).toBe(false)
  })
})

describe('verifyGcPlan', () => {
  it('工作区与 generation 一致且摘要吻合时通过', () => {
    expect(verifyGcPlan(binding(makePlan()), 'ws-1', 3)).toEqual({ ok: true })
  })

  it('工作区切换后判为 target_changed', () => {
    expect(verifyGcPlan(binding(makePlan()), 'ws-2', 3)).toEqual({
      ok: false,
      reason: 'target_changed',
    })
  })

  it('generation 变了判为 target_changed', () => {
    expect(verifyGcPlan(binding(makePlan()), 'ws-1', 4)).toEqual({
      ok: false,
      reason: 'target_changed',
    })
  })

  it('freed_bytes 被改过则判为 plan_tampered', () => {
    const tampered: GcPlanBinding = {
      ...binding(makePlan()),
      result: makePlan({ freed_bytes: 4096 }),
    }
    expect(verifyGcPlan(tampered, 'ws-1', 3)).toEqual({ ok: false, reason: 'plan_tampered' })
  })

  it('planned 列表被追加元素也判为 plan_tampered', () => {
    const tampered: GcPlanBinding = {
      ...binding(makePlan()),
      result: makePlan({ planned: ['a', 'b', 'c'] }),
    }
    expect(verifyGcPlan(tampered, 'ws-1', 3)).toEqual({ ok: false, reason: 'plan_tampered' })
  })
})
