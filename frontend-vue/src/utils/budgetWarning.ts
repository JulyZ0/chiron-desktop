export interface BudgetSnapshot {
  user_used_cents: number
  user_limit_cents: number
  tenant_used_cents: number
  tenant_limit_cents: number
}

export interface BudgetWarning {
  scope: 'user' | 'tenant'
  level: 80 | 100
  pct: number
  usedCents: number
  limitCents: number
}

export function evaluateBudget(b: BudgetSnapshot): BudgetWarning[] {
  const out: BudgetWarning[] = []
  const pairs: Array<{ scope: 'user' | 'tenant'; used: number; limit: number }> = [
    { scope: 'user', used: b.user_used_cents, limit: b.user_limit_cents },
    { scope: 'tenant', used: b.tenant_used_cents, limit: b.tenant_limit_cents },
  ]
  for (const p of pairs) {
    if (p.limit <= 0) continue
    const pct = Math.floor((p.used / p.limit) * 100)
    if (pct >= 80) {
      out.push({ scope: p.scope, level: 80, pct, usedCents: p.used, limitCents: p.limit })
    }
    if (pct >= 100) {
      out.push({ scope: p.scope, level: 100, pct, usedCents: p.used, limitCents: p.limit })
    }
  }
  return out
}
