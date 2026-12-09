import { api, API_URL, openEventStream, type SSEHandle } from './index'

export type InteractionKind = 'approval' | 'question' | 'budget'
export type InteractionStatus = 'pending' | 'answered'

export interface PendingInteraction {
  id: string
  session_id?: string
  kind: InteractionKind
  status: InteractionStatus
  tool_name?: string
  tool_call_id?: string
  request?: Record<string, unknown>
  decision?: Record<string, unknown>
  reason?: string
  created_at?: string
  expires_at?: string
}

export async function listPendingInteractions(sessionId: string, limit = 20): Promise<PendingInteraction[]> {
  if (!sessionId) return []
  const { data } = await api.get(`/v1/agent/sessions/${encodeURIComponent(sessionId)}/interactions`, {
    params: { limit },
  })
  const items = data?.data?.items
  return Array.isArray(items) ? (items as PendingInteraction[]) : []
}

export async function listMyPendingInteractions(limit = 20): Promise<PendingInteraction[]> {
  const { data } = await api.get('/v1/agent/interactions', { params: { limit } })
  const items = data?.data?.items
  return Array.isArray(items) ? (items as PendingInteraction[]) : []
}

export function createUserEventsConnection(onEvent: (data: unknown) => void): SSEHandle {
  const clientId = `ui-${Math.random().toString(36).slice(2)}-${Date.now()}`
  return openEventStream(
    `${API_URL}/v1/agent/interactions/stream?client_id=${encodeURIComponent(clientId)}`,
    onEvent,
    undefined,
    { autoReconnect: true },
  )
}

export async function resolveInteraction(params: {
  interactionId: string
  sessionId: string
  response: Record<string, unknown>
}): Promise<boolean> {
  const { data } = await api.post(
    `/v1/agent/interactions/${encodeURIComponent(params.interactionId)}/resolve`,
    { session_id: params.sessionId, response: params.response },
  )
  return !!(data?.success && data?.data)
}
