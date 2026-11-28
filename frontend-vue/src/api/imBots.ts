/** IM 机器人连接（N15）：凭据写入即单向，响应永不包含 secret。 */
import { api } from './index'

export type IMProvider = 'feishu' | 'dingtalk' | 'qq'
export type IMDomain = 'feishu' | 'lark' | 'dingtalk' | 'qq'

export interface IMConnectionConfig {
  app_id?: string
  mode?: string
  project_id?: string
  model?: string
  provider?: string
  tools_mode?: 'ask' | 'auto' | 'yolo' | string
  persona_id?: string
  locale?: string
  require_mention?: boolean
  allow_groups?: boolean
  group_ids?: string[]
  webhook_port?: number
}

export interface IMConnection {
  id: string
  provider: IMProvider
  domain: IMDomain
  label: string
  enabled: boolean
  status: string
  config: IMConnectionConfig
  owner_bound: boolean
  owner_display_name?: string
  bound_at?: string
  has_secret: boolean
  last_error?: string
  last_connected_at?: string
}

export interface IMConnectionInput {
  provider: IMProvider
  domain: IMDomain
  label: string
  enabled?: boolean
  config: IMConnectionConfig
  secret: { app_secret?: string; client_secret?: string; verification_token?: string }
}

function normalize(raw: Record<string, unknown>): IMConnection {
  return {
    id: String(raw.id ?? ''),
    provider: String(raw.provider ?? 'feishu') as IMProvider,
    domain: String(raw.domain ?? 'feishu') as IMDomain,
    label: String(raw.label ?? ''),
    enabled: !!raw.enabled,
    status: String(raw.status ?? 'disabled'),
    config: (raw.config ?? {}) as IMConnectionConfig,
    owner_bound: !!raw.owner_bound,
    owner_display_name: typeof raw.owner_display_name === 'string' ? raw.owner_display_name : undefined,
    bound_at: typeof raw.bound_at === 'string' ? raw.bound_at : undefined,
    has_secret: !!raw.has_secret,
    last_error: typeof raw.last_error === 'string' ? raw.last_error : undefined,
    last_connected_at: typeof raw.last_connected_at === 'string' ? raw.last_connected_at : undefined,
  }
}

export async function listIMConnections(): Promise<IMConnection[]> {
  const { data } = await api.get('/v1/im/connections')
  const list = data?.data?.connections
  return Array.isArray(list) ? list.map(normalize) : []
}

export async function createIMConnection(body: IMConnectionInput): Promise<IMConnection> {
  const { data } = await api.post('/v1/im/connections', body)
  return normalize((data?.data ?? {}) as Record<string, unknown>)
}

export async function updateIMConnection(
  id: string,
  body: { label?: string; enabled?: boolean; config?: IMConnectionConfig },
): Promise<IMConnection> {
  const { data } = await api.patch(`/v1/im/connections/${encodeURIComponent(id)}`, body)
  return normalize((data?.data ?? {}) as Record<string, unknown>)
}

export async function deleteIMConnection(id: string): Promise<void> {
  await api.delete(`/v1/im/connections/${encodeURIComponent(id)}`)
}

export async function rotateIMSecret(id: string, secret: { app_secret?: string; client_secret?: string; verification_token?: string }): Promise<void> {
  await api.post(`/v1/im/connections/${encodeURIComponent(id)}/rotate`, { secret })
}

export async function issueBindCode(id: string): Promise<{ code: string; expires_at: string; instruction: string }> {
  const { data } = await api.post(`/v1/im/connections/${encodeURIComponent(id)}/bind-code`)
  const p = data?.data ?? {}
  return {
    code: String(p.code ?? ''),
    expires_at: String(p.expires_at ?? ''),
    instruction: String(p.instruction ?? ''),
  }
}

export async function unbindIMOwner(id: string): Promise<void> {
  await api.post(`/v1/im/connections/${encodeURIComponent(id)}/unbind`)
}

export async function testIMConnection(id: string): Promise<void> {
  await api.post(`/v1/im/connections/${encodeURIComponent(id)}/test`)
}

export interface IMChat {
  ConnectionID: string
  RemoteChatID: string
  ThreadID: string
  ChatType: string
  SessionID: string
  ProjectID: string
  LastActiveAt: string
}

export async function listIMChats(id: string): Promise<IMChat[]> {
  const { data } = await api.get(`/v1/im/connections/${encodeURIComponent(id)}/chats`)
  const list = data?.data?.chats
  return Array.isArray(list) ? list : []
}
