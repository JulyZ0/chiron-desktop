import type { CheckpointGcResult } from '../api/checkpoints'

export interface GcPlanBinding {
  workspaceId: string
  generation: number
  digest: string
  result: CheckpointGcResult
}

function fnv1a(text: string): string {
  let hash = 0x811c9dc5
  for (let i = 0; i < text.length; i += 1) {
    hash ^= text.charCodeAt(i)
    hash = Math.imul(hash, 0x01000193) >>> 0
  }
  return hash.toString(16).padStart(8, '0')
}

export function resolveGcPlanDigest(plan: CheckpointGcResult, workspaceId: string): string {
  const serverDigest = typeof plan.plan_digest === 'string' ? plan.plan_digest.trim() : ''
  return serverDigest || computeGcPlanDigest(plan, workspaceId)
}

export function hasServerSignedDigest(plan: CheckpointGcResult): boolean {
  return typeof plan.plan_digest === 'string' && plan.plan_digest.trim().length > 0
}

export function computeGcPlanDigest(plan: CheckpointGcResult, workspaceId: string): string {
  const canonical = JSON.stringify({
    v: 1,
    workspace: workspaceId,
    retention_days: plan.retention_days,
    scanned: plan.scanned,
    referenced: plan.referenced,
    expired: plan.expired,
    tree_paths: plan.tree_paths,
    deleted: plan.deleted,
    freed_bytes: plan.freed_bytes,
    planned: [...(plan.planned ?? [])],
    dangling_refs: [...(plan.dangling_refs ?? [])].sort(),
  })
  return fnv1a(canonical)
}

export function isGcPlanCurrent(
  plan: Pick<GcPlanBinding, 'workspaceId' | 'generation'>,
  currentWorkspaceId: string,
  currentGeneration: number,
): boolean {
  if (!plan.workspaceId) return false
  if (plan.workspaceId !== currentWorkspaceId) return false
  return plan.generation === currentGeneration
}

export function verifyGcPlan(
  plan: GcPlanBinding,
  currentWorkspaceId: string,
  currentGeneration: number,
): { ok: true } | { ok: false; reason: 'target_changed' | 'plan_tampered' } {
  if (!isGcPlanCurrent(plan, currentWorkspaceId, currentGeneration)) {
    return { ok: false, reason: 'target_changed' }
  }
  if (computeGcPlanDigest(plan.result, plan.workspaceId) !== plan.digest) {
    return { ok: false, reason: 'plan_tampered' }
  }
  return { ok: true }
}
