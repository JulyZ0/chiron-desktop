import type { ChatAttachment } from './chat-types'
import { privateKey } from '../../utils/privateStorage'

export interface OutboxEntry {
  id: string
  content: string
  attachments?: ChatAttachment[]
  failedAt: number
  retryCount: number
  clientMsgId?: string
}

const KEY_BASE = 'chiron:outbox:v1'

function storageKey(sessionId: string, userId?: string | null): string {
  return privateKey(`${KEY_BASE}:${sessionId}`, userId)
}

export function readOutbox(sessionId: string, userId?: string | null): OutboxEntry[] {
  if (!sessionId) return []
  try {
    const raw = localStorage.getItem(storageKey(sessionId, userId))
    if (!raw) return []
    const parsed: unknown = JSON.parse(raw)
    if (!Array.isArray(parsed)) return []
    return parsed.filter(
      (e): e is OutboxEntry =>
        !!e &&
        typeof e === 'object' &&
        typeof (e as OutboxEntry).id === 'string' &&
        typeof (e as OutboxEntry).content === 'string',
    )
  } catch {
    return []
  }
}

function writeOutbox(sessionId: string, userId: string | null | undefined, entries: OutboxEntry[]): OutboxEntry[] {
  if (!sessionId) return []
  try {
    const key = storageKey(sessionId, userId)
    if (entries.length === 0) localStorage.removeItem(key)
    else localStorage.setItem(key, JSON.stringify(entries))
  } catch {
  }
  return entries
}

export function addToOutbox(
  sessionId: string,
  userId: string | null | undefined,
  input: { content: string; attachments?: ChatAttachment[]; clientMsgId?: string },
): OutboxEntry[] {
  const entries = readOutbox(sessionId, userId)
  entries.push({
    id: typeof crypto !== 'undefined' && 'randomUUID' in crypto ? crypto.randomUUID() : `o-${Date.now()}`,
    content: input.content,
    attachments: input.attachments?.length ? input.attachments : undefined,
    failedAt: Date.now(),
    retryCount: 0,
    clientMsgId: input.clientMsgId,
  })
  return writeOutbox(sessionId, userId, entries)
}

export function removeFromOutbox(
  sessionId: string,
  userId: string | null | undefined,
  id: string,
): OutboxEntry[] {
  return writeOutbox(sessionId, userId, readOutbox(sessionId, userId).filter(e => e.id !== id))
}

export function bumpRetryCount(
  sessionId: string,
  userId: string | null | undefined,
  id: string,
): OutboxEntry[] {
  const entries = readOutbox(sessionId, userId).map(e =>
    e.id === id ? { ...e, retryCount: e.retryCount + 1 } : e,
  )
  return writeOutbox(sessionId, userId, entries)
}

export function clearOutbox(sessionId: string, userId?: string | null): OutboxEntry[] {
  return writeOutbox(sessionId, userId, [])
}
