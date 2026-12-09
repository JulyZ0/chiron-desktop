import { api } from './index'

export interface ProjectVCS {
  repo: boolean
  repo_root?: string
  own_root: boolean
  git_missing?: boolean
}

function normalize(raw: unknown): ProjectVCS {
  const v = (raw ?? {}) as Record<string, unknown>
  return {
    repo: !!v.repo,
    repo_root: typeof v.repo_root === 'string' && v.repo_root ? v.repo_root : undefined,
    own_root: !!v.own_root,
    git_missing: !!v.git_missing,
  }
}

export async function getProjectVcs(projectId: string): Promise<ProjectVCS> {
  const { data } = await api.get(
    `/v1/session-map/projects/${encodeURIComponent(projectId)}/vcs`,
  )
  return normalize(data?.data)
}

export async function initProjectVcs(projectId: string): Promise<ProjectVCS> {
  const { data } = await api.post(
    `/v1/session-map/projects/${encodeURIComponent(projectId)}/vcs/init`,
  )
  return normalize(data?.data)
}
