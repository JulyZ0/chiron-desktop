import { computed, type ComputedRef } from 'vue'
import type { SubagentEvent } from '../api/subagent'

type ActivityEvent = Partial<SubagentEvent> & { session_id?: string }

export interface UseSessionActivityOptions {
  subagentLiveEvents: () => readonly (SubagentEvent | ActivityEvent)[]
  liveRunSessionIds: () => Set<string>
}

export function activeSubagentRunCount(events: readonly (SubagentEvent | ActivityEvent)[]): number {
  const active = new Set<string>()
  for (const e of events) {
    const id = e?.run_id
    if (!id) continue
    if (e.type === 'subagent.done') active.delete(id)
    else active.add(id)
  }
  return active.size
}

export function runningSessionIdList(events: readonly (SubagentEvent | ActivityEvent)[]): string[] {
  const open = new Set<string>()
  for (const raw of events) {
    const e = raw as ActivityEvent
    const sid = e?.session_id
    if (!sid || !e?.run_id) continue
    if (e.type === 'subagent.done') open.delete(sid)
    else open.add(sid)
  }
  return [...open]
}

export interface SessionActivity {
  subagentActiveCount: ComputedRef<number>
  runningSessionIds: ComputedRef<string[]>
  sidebarRunningIds: ComputedRef<Set<string>>
}

export function useSessionActivity(options: UseSessionActivityOptions): SessionActivity {
  const subagentActiveCount = computed(() => activeSubagentRunCount(options.subagentLiveEvents()))

  const runningSessionIds = computed<string[]>(() =>
    runningSessionIdList(options.subagentLiveEvents()),
  )

  const sidebarRunningIds = computed(() => {
    const set = new Set<string>(runningSessionIds.value)
    for (const sid of options.liveRunSessionIds()) set.add(sid)
    return set
  })

  return { subagentActiveCount, runningSessionIds, sidebarRunningIds }
}
