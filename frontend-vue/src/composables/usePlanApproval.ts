import { ref, shallowRef, type Ref } from 'vue'
import type { Plan, PlanDiff, PlanView } from '../api/plan'
import { decidePlan as apiDecidePlan, getPlan as apiGetPlan } from '../api/plan'

export interface PlanApprovalDeps {
  getPlan: (sessionId: string) => Promise<PlanView>
  decidePlan: (
    sessionId: string,
    planId: string,
    revision: number,
    action: 'approve' | 'reject',
  ) => Promise<{ applied: boolean; view: PlanView }>
}

export type PlanDecisionOutcome =
  | { kind: 'approved' }
  | { kind: 'rejected' }
  | { kind: 'revised' }
  | { kind: 'failed'; error: unknown }

export interface UsePlanApproval {
  plan: Ref<Plan | null>
  diff: Ref<PlanDiff | undefined>
  loading: Ref<boolean>
  busy: Ref<boolean>
  load: (sessionId: string) => Promise<void>
  decide: (action: 'approve' | 'reject') => Promise<PlanDecisionOutcome>
  reset: () => void
}

const defaultDeps: PlanApprovalDeps = {
  getPlan: apiGetPlan,
  decidePlan: apiDecidePlan,
}

export function usePlanApproval(deps: PlanApprovalDeps = defaultDeps): UsePlanApproval {
  const plan = shallowRef<Plan | null>(null)
  const diff = ref<PlanDiff | undefined>(undefined)
  const loading = ref(false)
  const busy = ref(false)
  let owner = ''

  function reset(): void {
    plan.value = null
    diff.value = undefined
    loading.value = false
    busy.value = false
    owner = ''
  }

  async function load(sessionId: string): Promise<void> {
    if (!sessionId) {
      reset()
      return
    }
    if (sessionId !== owner) reset()
    owner = sessionId
    loading.value = true
    try {
      const view = await deps.getPlan(sessionId)
      if (owner !== sessionId) return
      plan.value = view.plan
      diff.value = view.diff
    } catch (err) {
      if (owner === sessionId) {
        plan.value = null
        diff.value = undefined
      }
      throw err
    } finally {
      if (owner === sessionId) loading.value = false
    }
  }

  async function decide(action: 'approve' | 'reject'): Promise<PlanDecisionOutcome> {
    const current = plan.value
    const sessionId = owner
    if (!current || !sessionId || busy.value) {
      return { kind: 'failed', error: new Error('no plan to decide') }
    }
    busy.value = true
    try {
      const result = await deps.decidePlan(sessionId, current.plan_id, current.revision, action)
      if (owner !== sessionId) {
        return { kind: action === 'approve' ? 'approved' : 'rejected' }
      }
      if (!result.applied) {
        plan.value = result.view.plan
        diff.value = result.view.diff
        return { kind: 'revised' }
      }
      plan.value = result.view.plan
      diff.value = result.view.diff
      return { kind: action === 'approve' ? 'approved' : 'rejected' }
    } catch (err) {
      return { kind: 'failed', error: err }
    } finally {
      if (owner === sessionId) busy.value = false
    }
  }

  return { plan, diff, loading, busy, load, decide, reset }
}
