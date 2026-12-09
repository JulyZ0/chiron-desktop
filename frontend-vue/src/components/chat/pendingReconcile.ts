import type { PendingInteraction } from '../../api/interactions'

export interface LiveTicketRef {
  id: string
  kind: 'approval' | 'question' | 'budget'
  toolCallId?: string
}

export interface ReconciledRow extends PendingInteraction {
  live: boolean
  expired: boolean
}

export function interactionExpired(expiresAt: string | undefined, now = Date.now()): boolean {
  if (!expiresAt) return false
  const at = Date.parse(expiresAt)
  return Number.isFinite(at) && at <= now
}

export function allowFreeTextOf(item: PendingInteraction): boolean {
  return item.request?.allow_free_text !== false
}

export const INTERACTIONS_CHANGED_EVENT = 'interactions:changed'

export function notifyInteractionsChanged(): void {
  if (typeof window === 'undefined') return
  window.dispatchEvent(new CustomEvent(INTERACTIONS_CHANGED_EVENT))
}

function keysOf(id?: string, toolCallId?: string): string[] {
  const keys: string[] = []
  if (id) keys.push(id)
  if (toolCallId && toolCallId !== id) keys.push(toolCallId)
  return keys
}

function liveKeySet(live: readonly LiveTicketRef[]): Set<string> {
  const set = new Set<string>()
  for (const t of live) for (const k of keysOf(t.id, t.toolCallId)) set.add(k)
  return set
}

export function reconcilePending(
  history: readonly PendingInteraction[],
  live: readonly LiveTicketRef[],
  now = Date.now(),
): ReconciledRow[] {
  const liveKeys = liveKeySet(live)
  return history.map((item) => {
    const keys = keysOf(item.id, item.tool_call_id)
    return {
      ...item,
      live: keys.some((k) => liveKeys.has(k)),
      expired: interactionExpired(item.expires_at, now),
    }
  })
}

export function pendingUnionCount(
  history: readonly PendingInteraction[],
  live: readonly LiveTicketRef[],
): number {
  const aliasToTicket = new Map<string, number>()
  let tickets = 0
  const adopt = (keys: string[]): void => {
    if (!keys.length) return
    const known = keys
      .map((k) => aliasToTicket.get(k))
      .filter((v): v is number => v !== undefined)
    if (known.length) {
      const owner = known[0]!
      for (const k of keys) aliasToTicket.set(k, owner)
      for (const other of known.slice(1)) {
        if (other === owner) continue
        for (const [k, v] of aliasToTicket) if (v === other) aliasToTicket.set(k, owner)
      }
      return
    }
    const id = tickets++
    for (const k of keys) aliasToTicket.set(k, id)
  }
  for (const item of history) adopt(keysOf(item.id, item.tool_call_id))
  for (const t of live) adopt(keysOf(t.id, t.toolCallId))
  return tickets
}
