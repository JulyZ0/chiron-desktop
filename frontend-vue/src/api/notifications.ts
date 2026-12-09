import { api } from './index'

export type NotificationKind = 'subagent_failed' | 'share_revoked' | string

export interface NotificationItem {
  id: string
  kind: NotificationKind
  payload: Record<string, unknown>
  session_id?: string
  read: boolean
  read_at?: string
  created_at: string
}

export interface NotificationList {
  items: NotificationItem[]
  unread_count: number
}

function str(v: unknown): string {
  return typeof v === 'string' ? v : ''
}

function normalizeItem(raw: unknown): NotificationItem | null {
  const r = (raw ?? {}) as Record<string, unknown>
  const id = str(r.id)
  if (!id) return null
  const payload = (r.payload ?? {}) as Record<string, unknown>
  return {
    id,
    kind: str(r.kind),
    payload: payload && typeof payload === 'object' ? payload : {},
    session_id: str(r.session_id),
    read: r.read === true,
    read_at: str(r.read_at) || undefined,
    created_at: str(r.created_at),
  }
}

export async function listNotifications(
  options: { unreadOnly?: boolean; limit?: number } = {},
): Promise<NotificationList> {
  const params: Record<string, string> = {}
  if (options.unreadOnly) params.unread = '1'
  if (options.limit) params.limit = String(options.limit)
  const { data } = await api.get('/v1/notifications', { params })
  const payload = data?.data ?? {}
  const rawItems: unknown[] = Array.isArray(payload.items) ? payload.items : []
  return {
    items: rawItems.map(normalizeItem).filter((it): it is NotificationItem => it !== null),
    unread_count: typeof payload.unread_count === 'number' ? payload.unread_count : 0,
  }
}

export async function fetchUnreadCount(): Promise<number> {
  const { data } = await api.get('/v1/notifications/unread', { __silent: true })
  const n = data?.data?.unread_count
  return typeof n === 'number' ? n : 0
}

export async function markNotificationsRead(
  body: { ids?: string[]; all?: boolean },
): Promise<number> {
  const { data } = await api.post('/v1/notifications/read', body)
  const n = data?.data?.updated
  return typeof n === 'number' ? n : 0
}

export async function deleteNotification(id: string): Promise<number> {
  const { data } = await api.delete(`/v1/notifications/${encodeURIComponent(id)}`)
  const n = data?.data?.deleted
  return typeof n === 'number' ? n : 0
}

export async function clearNotifications(scope: 'read' | 'unread' | 'all' = 'read'): Promise<number> {
  const { data } = await api.delete('/v1/notifications', { params: { read: scope } })
  const n = data?.data?.deleted
  return typeof n === 'number' ? n : 0
}
