import { api } from '../../api'

import type {
  BranchRequest,
  BranchResult,
  ForkNodeHint,
  ForkPoint,
  ForkPointsResult,
  ForkResult,
  SaveWorkspaceResult,
  SessionMapNode,
  SessionMapWorkspace,
  WorkspaceSummary,
} from './types'

function normalizeWorkspace(raw: unknown): SessionMapWorkspace {
  const ws = (raw ?? {}) as Partial<SessionMapWorkspace>
  return {
    id: typeof ws.id === 'string' ? ws.id : '',
    name: typeof ws.name === 'string' ? ws.name : '',
    viewport: ws.viewport && typeof ws.viewport === 'object' ? ws.viewport : {},
    nodes: Array.isArray(ws.nodes) ? (ws.nodes as SessionMapNode[]) : [],
    created_at: ws.created_at,
    updated_at: ws.updated_at,
  }
}

export async function listWorkspaces(): Promise<WorkspaceSummary[]> {
  const { data } = await api.get('/v1/session-map/workspaces')
  const list = data?.data?.workspaces
  if (!Array.isArray(list)) return []
  return list
    .map((it: Partial<WorkspaceSummary>) => ({ id: String(it?.id ?? ''), name: String(it?.name ?? '') }))
    .filter((it: WorkspaceSummary) => it.id !== '')
}

export async function createWorkspace(name: string): Promise<SessionMapWorkspace> {
  const { data } = await api.post('/v1/session-map/workspaces', { name })
  return normalizeWorkspace(data?.data)
}

export async function getWorkspace(id: string): Promise<SessionMapWorkspace> {
  const { data } = await api.get(`/v1/session-map/workspaces/${encodeURIComponent(id)}`)
  return normalizeWorkspace(data?.data)
}

export async function saveWorkspace(
  id: string,
  workspace: Pick<SessionMapWorkspace, 'name' | 'viewport' | 'nodes'>,
): Promise<SaveWorkspaceResult> {
  const { data } = await api.put(`/v1/session-map/workspaces/${encodeURIComponent(id)}`, workspace)
  const result = (data?.data ?? {}) as SaveWorkspaceResult
  return { saved: !!result.saved, nodes: result.nodes, degraded: !!result.degraded }
}

export async function deleteWorkspace(id: string): Promise<void> {
  await api.delete(`/v1/session-map/workspaces/${encodeURIComponent(id)}`)
}

export async function requestForkNode(
  workspaceId: string,
  params: { node_id: string; from_index: number; title?: string },
): Promise<ForkNodeHint> {
  const { data } = await api.post(
    `/v1/session-map/workspaces/${encodeURIComponent(workspaceId)}/fork-node`,
    params,
  )
  return data?.data as ForkNodeHint
}

export async function forkConversation(
  sessionId: string,
  params: { from_index: number; title?: string },
): Promise<ForkResult> {
  const { data } = await api.post(`/v1/conversations/${encodeURIComponent(sessionId)}/fork`, params)
  return data?.data as ForkResult
}

export async function getForkPoints(sessionId: string): Promise<ForkPointsResult> {
  const { data } = await api.get(`/v1/conversations/${encodeURIComponent(sessionId)}/fork-points`)
  const raw = (data?.data ?? {}) as Partial<ForkPointsResult>
  const points = Array.isArray(raw.points) ? (raw.points as ForkPoint[]) : []
  return {
    points: points.filter(p => Number.isInteger(p?.index) && p.index > 0),
    total: typeof raw.total === 'number' ? raw.total : points.length,
  }
}

export async function branchConversation(
  sessionId: string,
  body: BranchRequest,
): Promise<BranchResult> {
  const { data } = await api.post(
    `/v1/conversations/${encodeURIComponent(sessionId)}/branch`,
    body,
  )
  return data?.data as BranchResult
}

export async function retryBranchCondense(sessionId: string): Promise<void> {
  await api.post(`/v1/conversations/${encodeURIComponent(sessionId)}/branch/retry`)
}
