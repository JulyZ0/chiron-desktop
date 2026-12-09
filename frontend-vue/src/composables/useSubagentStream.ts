import { computed, watch, type ComputedRef, type WritableComputedRef } from 'vue'
import {
  createSSEConnection,
  SSE_SILENT_TIMEOUT_MS,
  type SSEConnectionOptions,
  type SSEFrameMeta,
  type SSEHandle,
} from '../api'
import type { SubagentEvent } from '../api/subagent'

export const SUBAGENT_FLUSH_MS = 50

export const SUBAGENT_LIVE_MAX = 500

export interface SubagentRunStateLike {
  subagentEvents: SubagentEvent[]
}

export interface UseSubagentStreamOptions {
  sessionId: () => string
  resolveRun: () => SubagentRunStateLike
  isTurnStreamOpen: (sid?: string) => boolean
}

export interface SubagentStream {
  subagentLiveEvents: WritableComputedRef<SubagentEvent[]> | ComputedRef<SubagentEvent[]>
  pushSubagentEvent: (raw: unknown, frameId?: string) => void
  flushSubagentBuffer: () => void
  ensureSubagentStream: () => void
  closeSubagentStream: () => void
  disposeSubagentStream: () => void
}

export function useSubagentStream(options: UseSubagentStreamOptions): SubagentStream {
  const buffer = new Map<SubagentRunStateLike, SubagentEvent[]>()
  let flushHandle: number | null = null
  let sse: SSEHandle | null = null
  let sseSession = ''
  const lastIdBySession = new Map<string, string>()
  const seenIdsByRun = new Map<string, Set<string>>()
  const SEEN_IDS_MAX = 2000

  function isFirstInRun(runId: string, frameId: string): boolean {
    if (!frameId) return true
    let seen = seenIdsByRun.get(runId)
    if (!seen) {
      seen = new Set<string>()
      seenIdsByRun.set(runId, seen)
    }
    if (seen.has(frameId)) return false
    if (seen.size >= SEEN_IDS_MAX) seen.clear()
    seen.add(frameId)
    return true
  }

  const subagentLiveEvents = computed<SubagentEvent[]>({
    get: () => options.resolveRun().subagentEvents,
    set: (v) => {
      options.resolveRun().subagentEvents = v
    },
  })

  function flushSubagentBuffer() {
    flushHandle = null
    if (!buffer.size) return
    for (const [run, events] of buffer) {
      if (!events.length) continue
      const merged = [...run.subagentEvents, ...events]
      run.subagentEvents = merged.length > SUBAGENT_LIVE_MAX
        ? merged.slice(merged.length - SUBAGENT_LIVE_MAX)
        : merged
    }
    buffer.clear()
  }

  function pushSubagentEvent(raw: unknown, frameId = '') {
    const event = raw as SubagentEvent
    const type = typeof event?.type === 'string' ? event.type : ''
    if (!type.startsWith('subagent.') || !event?.run_id) return
    if (!isFirstInRun(String(event.run_id), frameId)) return
    const run = options.resolveRun()
    const pending = buffer.get(run)
    if (pending) pending.push(event)
    else buffer.set(run, [event])
    if (flushHandle === null) {
      flushHandle = window.setTimeout(flushSubagentBuffer, SUBAGENT_FLUSH_MS)
    }
  }

  function closeSubagentStream() {
    if (sse) {
      sse.close()
      sse = null
    }
    sseSession = ''
  }

  function ensureSubagentStream() {
    const sid = options.sessionId() || ''
    if (!sid) {
      closeSubagentStream()
      return
    }
    if (sse && sseSession === sid) return
    closeSubagentStream()
    sseSession = sid
    const resume = lastIdBySession.get(sid) || ''
    const streamOpts: SSEConnectionOptions = {
      autoReconnect: true,
      heartbeatTimeoutMs: SSE_SILENT_TIMEOUT_MS,
    }
    if (resume) streamOpts.initialLastEventId = resume
    sse = createSSEConnection(
      sid,
      (raw, meta: SSEFrameMeta) => {
        const frameId = meta?.id || ''
        if (frameId) lastIdBySession.set(sid, frameId)
        if (!options.isTurnStreamOpen(sid)) pushSubagentEvent(raw, frameId)
      },
      () => { closeSubagentStream() },
      streamOpts,
    )
  }

  function disposeSubagentStream() {
    closeSubagentStream()
    if (flushHandle !== null) {
      clearTimeout(flushHandle)
      flushHandle = null
      flushSubagentBuffer()
    }
  }

  watch(() => options.sessionId(), () => { ensureSubagentStream() }, { immediate: true })

  return {
    subagentLiveEvents,
    pushSubagentEvent,
    flushSubagentBuffer,
    ensureSubagentStream,
    closeSubagentStream,
    disposeSubagentStream,
  }
}
