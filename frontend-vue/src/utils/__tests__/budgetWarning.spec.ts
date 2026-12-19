import { describe, expect, it } from 'vitest'
import { evaluateBudget, type BudgetSnapshot } from '../budgetWarning'

function snap(over: Partial<BudgetSnapshot> = {}): BudgetSnapshot {
  return {
    user_used_cents: 0,
    user_limit_cents: 1000,
    tenant_used_cents: 0,
    tenant_limit_cents: 10000,
    ...over,
  }
}

describe('evaluateBudget', () => {
  it('用量低于 80% 时没有任何告警', () => {
    expect(evaluateBudget(snap({ user_used_cents: 799 }))).toEqual([])
  })

  it('恰好 80% 只报 level 80', () => {
    expect(evaluateBudget(snap({ user_used_cents: 800 }))).toEqual([
      { scope: 'user', level: 80, pct: 80, usedCents: 800, limitCents: 1000 },
    ])
  })

  it('达到 100% 时同时给出 80 与 100 两条，且 80 在前', () => {
    const warnings = evaluateBudget(snap({ user_used_cents: 1000 }))
    expect(warnings.map(w => w.level)).toEqual([80, 100])
    expect(warnings[1]).toMatchObject({ scope: 'user', pct: 100 })
  })

  it('超支时 pct 可以大于 100', () => {
    const warnings = evaluateBudget(snap({ user_used_cents: 1500 }))
    expect(warnings.map(w => w.pct)).toEqual([150, 150])
  })

  it('limit 为 0 或负数时跳过该 scope（不限额不告警）', () => {
    expect(evaluateBudget(snap({ user_limit_cents: 0, user_used_cents: 999 }))).toEqual([])
    expect(evaluateBudget(snap({ user_limit_cents: -1, user_used_cents: 999 }))).toEqual([])
  })

  it('pct 向下取整：99.9% 不算 100%', () => {
    const warnings = evaluateBudget(snap({ user_used_cents: 999, user_limit_cents: 1000 }))
    expect(warnings.map(w => w.level)).toEqual([80])
    expect(warnings[0].pct).toBe(99)
  })

  it('两个 scope 各自独立告警，user 在前 tenant 在后', () => {
    const warnings = evaluateBudget(snap({ user_used_cents: 900, tenant_used_cents: 9000 }))
    expect(warnings.map(w => w.scope)).toEqual(['user', 'tenant'])
    expect(warnings.map(w => w.pct)).toEqual([90, 90])
  })
})
