import { api } from './index'
import { errorCode, errorStatus } from '../utils/apiError'

export interface Plan {
  plan_id: string
  session_id: string
  turn_id?: string
  revision: number
  content: string
  approved: boolean
  epoch: number
}

export type PlanDiffKind = 'same' | 'add' | 'del'

export interface PlanDiffLine {
  kind: PlanDiffKind
  text: string
}

export interface PlanDiff {
  lines: PlanDiffLine[]
  added: number
  removed: number
  truncated: boolean
}

export interface PlanView {
  plan: Plan | null
  diff?: PlanDiff
}

export type PlanDecision = 'approve' | 'reject'

export async function getPlan(sessionId: string): Promise<PlanView> {
  if (!sessionId) return { plan: null }
  const { data } = await api.get(`/v1/conversations/${encodeURIComponent(sessionId)}/plan`)
  return normalizePlanView(data?.data)
}

export async function revisePlan(
  sessionId: string,
  payload: { content: string; planId?: string; turnId?: string },
): Promise<PlanView> {
  const { data } = await api.post(`/v1/conversations/${encodeURIComponent(sessionId)}/plan`, {
    plan_id: payload.planId ?? '',
    content: payload.content,
    turn_id: payload.turnId ?? '',
  })
  return normalizePlanView(data?.data)
}

export interface DecideResult {
  applied: boolean
  view: PlanView
}

export async function decidePlan(
  sessionId: string,
  planId: string,
  revision: number,
  action: PlanDecision,
): Promise<DecideResult> {
  try {
    const { data } = await api.post(
      `/v1/conversations/${encodeURIComponent(sessionId)}/plan/${encodeURIComponent(planId)}/decide`,
      { revision, action },
    )
    return { applied: true, view: normalizePlanView(data?.data) }
  } catch (err) {
    if (isRevisionConflict(err)) {
      const current = (err as { response?: { data?: { data?: unknown } } })?.response?.data?.data
      return { applied: false, view: normalizePlanView(current) }
    }
    throw err
  }
}

export async function getPlanEpoch(sessionId: string): Promise<number> {
  if (!sessionId) return 0
  const { data } = await api.get(`/v1/conversations/${encodeURIComponent(sessionId)}/plan/epoch`)
  const raw = data?.data?.epoch
  return typeof raw === 'number' && Number.isFinite(raw) && raw > 0 ? raw : 0
}

export function isRevisionConflict(err: unknown): boolean {
  return errorStatus(err) === 409 && errorCode(err) === 'plan_revision_conflict'
}

function normalizePlanView(raw: unknown): PlanView {
  if (!raw || typeof raw !== 'object') return { plan: null }
  const o = raw as Record<string, unknown>
  return { plan: normalizePlan(o.plan), diff: normalizeDiff(o.diff) }
}

function normalizePlan(raw: unknown): Plan | null {
  if (!raw || typeof raw !== 'object') return null
  const o = raw as Record<string, unknown>
  const planId = typeof o.plan_id === 'string' ? o.plan_id : ''
  if (!planId) return null
  const revision = toInt(o.revision)
  if (revision <= 0) return null
  return {
    plan_id: planId,
    session_id: typeof o.session_id === 'string' ? o.session_id : '',
    turn_id: typeof o.turn_id === 'string' ? o.turn_id : undefined,
    revision,
    content: typeof o.content === 'string' ? o.content : '',
    approved: o.approved === true,
    epoch: toInt(o.epoch),
  }
}

function normalizeDiff(raw: unknown): PlanDiff | undefined {
  if (!raw || typeof raw !== 'object') return undefined
  const o = raw as Record<string, unknown>
  const lines = Array.isArray(o.lines)
    ? (o.lines as unknown[])
        .map((l) => normalizeDiffLine(l))
        .filter((l): l is PlanDiffLine => l !== null)
    : []
  return {
    lines,
    added: toInt(o.added),
    removed: toInt(o.removed),
    truncated: o.truncated === true,
  }
}

function normalizeDiffLine(raw: unknown): PlanDiffLine | null {
  if (!raw || typeof raw !== 'object') return null
  const o = raw as Record<string, unknown>
  const kind = o.kind
  if (kind !== 'same' && kind !== 'add' && kind !== 'del') return null
  return { kind, text: typeof o.text === 'string' ? o.text : '' }
}

function toInt(raw: unknown): number {
  if (typeof raw === 'number' && Number.isFinite(raw)) return Math.trunc(raw)
  if (typeof raw === 'string' && raw.trim() !== '') {
    const n = Number(raw.trim())
    return Number.isFinite(n) ? Math.trunc(n) : 0
  }
  return 0
}
