import { api } from '../../api'

import type {
  ProjectBindConflict,
  ProjectDraft,
  ProjectSessionSummary,
  ProjectSummary,
} from './types'

function normalizeProject(raw: unknown): ProjectSummary {
  const p = (raw ?? {}) as Partial<ProjectSummary>
  return {
    id: typeof p.id === 'string' ? p.id : '',
    name: typeof p.name === 'string' ? p.name : '',
    root_path: typeof p.root_path === 'string' ? p.root_path : '',
    sort_index: typeof p.sort_index === 'number' ? p.sort_index : 0,
    session_count: typeof p.session_count === 'number' ? p.session_count : 0,
    last_active_at: typeof p.last_active_at === 'string' ? p.last_active_at : '',
    updated_at: typeof p.updated_at === 'string' ? p.updated_at : '',
    provider: p.provider === 'client' ? 'client' : 'server',
    device_id: typeof p.device_id === 'string' ? p.device_id : '',
    write_allowed: p.write_allowed === true,
  }
}

function normalizeSession(raw: unknown): ProjectSessionSummary {
  const s = (raw ?? {}) as Partial<ProjectSessionSummary>
  return {
    id: typeof s.id === 'string' ? s.id : '',
    title: typeof s.title === 'string' ? s.title : '',
    status: typeof s.status === 'string' ? s.status : '',
    updated_at: typeof s.updated_at === 'string' ? s.updated_at : '',
    pinned: !!s.pinned,
    bound_at: typeof s.bound_at === 'string' ? s.bound_at : '',
  }
}

export async function listProjects(): Promise<ProjectSummary[]> {
  const { data } = await api.get('/v1/session-map/projects')
  const list = data?.data?.projects
  if (!Array.isArray(list)) return []
  return list.map(normalizeProject).filter((p: ProjectSummary) => p.id !== '')
}

export async function createProject(draft: ProjectDraft & { root_path: string }): Promise<ProjectSummary> {
  const { data } = await api.post('/v1/session-map/projects', draft)
  return normalizeProject(data?.data)
}

export async function patchProject(id: string, draft: ProjectDraft): Promise<void> {
  await api.patch(`/v1/session-map/projects/${encodeURIComponent(id)}`, draft)
}

export async function getDeviceWriteLease(id: string): Promise<boolean> {
  const { data } = await api.get(`/v1/session-map/projects/${encodeURIComponent(id)}/device-write`)
  return Boolean(data?.data?.allowed)
}

export async function setDeviceWriteLease(id: string, allow: boolean): Promise<boolean> {
  const { data } = await api.post(`/v1/session-map/projects/${encodeURIComponent(id)}/device-write`, { allow })
  return Boolean(data?.data?.allowed)
}

export async function deleteProject(id: string): Promise<void> {
  await api.delete(`/v1/session-map/projects/${encodeURIComponent(id)}`)
}

export async function listProjectSessions(projectId: string): Promise<ProjectSessionSummary[]> {
  const { data } = await api.get(
    `/v1/session-map/projects/${encodeURIComponent(projectId)}/sessions`,
  )
  const list = data?.data?.sessions
  if (!Array.isArray(list)) return []
  return list.map(normalizeSession).filter((s: ProjectSessionSummary) => s.id !== '')
}

export async function bindSession(
  projectId: string,
  sessionId: string,
  force = false,
): Promise<void> {
  const qs = force ? '?force=true' : ''
  await api.put(
    `/v1/session-map/projects/${encodeURIComponent(projectId)}/sessions/${encodeURIComponent(sessionId)}${qs}`,
  )
}

export async function unbindSession(projectId: string, sessionId: string): Promise<void> {
  await api.delete(
    `/v1/session-map/projects/${encodeURIComponent(projectId)}/sessions/${encodeURIComponent(sessionId)}`,
  )
}

export async function listUnassignedSessions(): Promise<ProjectSessionSummary[]> {
  const { data } = await api.get('/v1/session-map/unassigned-sessions')
  const list = data?.data?.sessions
  if (!Array.isArray(list)) return []
  return list.map(normalizeSession).filter((s: ProjectSessionSummary) => s.id !== '')
}

export function bindConflictOwner(error: unknown): string | null {
  const err = error as {
    response?: { status?: number; data?: { data?: Partial<ProjectBindConflict> } }
  }
  if (err?.response?.status !== 409) return null
  const owner = err.response.data?.data?.owner_project_id
  return typeof owner === 'string' && owner ? owner : null
}

export async function sessionProject(
  sessionId: string,
): Promise<{ id: string; name: string; root_path: string } | null> {
  if (!sessionId) return null
  const { data } = await api.get(
    `/v1/session-map/sessions/${encodeURIComponent(sessionId)}/project`,
  )
  const p = data?.data?.project
  if (!p || typeof p.id !== 'string' || !p.id) return null
  return {
    id: p.id,
    name: typeof p.name === 'string' ? p.name : '',
    root_path: typeof p.root_path === 'string' ? p.root_path : '',
  }
}
