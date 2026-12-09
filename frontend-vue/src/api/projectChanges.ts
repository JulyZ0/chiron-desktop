import { api } from './index'

export type ProjectChangeStatus = 'M' | 'A' | 'D' | 'R' | 'C' | '?' | 'U' | string

export interface ProjectChange {
  path: string
  old_path?: string
  status: ProjectChangeStatus
  staged: boolean
  unstaged: boolean
  insertions?: number
  deletions?: number
}

export interface ProjectChanges {
  repo: boolean
  git_missing?: boolean
  branch?: string
  head?: string
  changes: ProjectChange[]
  truncated: boolean
}

function normalizeChange(raw: unknown): ProjectChange | null {
  const c = (raw ?? {}) as Partial<ProjectChange>
  if (typeof c.path !== 'string' || c.path === '') return null
  return {
    path: c.path,
    old_path: typeof c.old_path === 'string' && c.old_path ? c.old_path : undefined,
    status: typeof c.status === 'string' && c.status ? c.status : 'M',
    staged: !!c.staged,
    unstaged: !!c.unstaged,
    insertions: typeof c.insertions === 'number' ? c.insertions : undefined,
    deletions: typeof c.deletions === 'number' ? c.deletions : undefined,
  }
}

export async function listProjectChanges(projectId: string): Promise<ProjectChanges> {
  const { data } = await api.get(
    `/v1/session-map/projects/${encodeURIComponent(projectId)}/changes`,
  )
  return normalizeChanges(data?.data)
}

function normalizeChanges(payload: unknown): ProjectChanges {
  const p = (payload ?? {}) as Partial<ProjectChanges>
  const list: unknown[] = Array.isArray(p.changes) ? p.changes : []
  return {
    repo: !!p.repo,
    git_missing: !!p.git_missing,
    branch: typeof p.branch === 'string' ? p.branch : undefined,
    head: typeof p.head === 'string' ? p.head : undefined,
    changes: list.map(normalizeChange).filter((c): c is ProjectChange => c !== null),
    truncated: !!p.truncated,
  }
}

export async function stageProjectPaths(
  projectId: string,
  body: { paths?: string[]; all?: boolean },
): Promise<ProjectChanges> {
  const { data } = await api.post(
    `/v1/session-map/projects/${encodeURIComponent(projectId)}/git/stage`,
    body.all ? { all: true } : { paths: body.paths || [] },
  )
  return normalizeChanges(data?.data)
}

export async function unstageProjectPaths(
  projectId: string,
  body: { paths?: string[]; all?: boolean },
): Promise<ProjectChanges> {
  const { data } = await api.post(
    `/v1/session-map/projects/${encodeURIComponent(projectId)}/git/unstage`,
    body.all ? { all: true } : { paths: body.paths || [] },
  )
  return normalizeChanges(data?.data)
}

export interface GitCommitResult {
  sha: string
  changes: ProjectChanges
}

export async function commitProjectGit(
  projectId: string,
  message: string,
): Promise<GitCommitResult> {
  const { data } = await api.post(
    `/v1/session-map/projects/${encodeURIComponent(projectId)}/git/commit`,
    { message },
  )
  return {
    sha: typeof data?.data?.commit_sha === 'string' ? data.data.commit_sha : '',
    changes: normalizeChanges(data?.data?.changes),
  }
}

export interface GeneratedCommitMessage {
  subject: string
  body: string
  model?: string
  files: string[]
}

export async function generateCommitMessage(
  projectId: string,
  body: { model?: string } = {},
): Promise<GeneratedCommitMessage> {
  const { data } = await api.post(
    `/v1/session-map/projects/${encodeURIComponent(projectId)}/git/commit-message`,
    body,
  )
  const p = data?.data ?? {}
  return {
    subject: typeof p.subject === 'string' ? p.subject : '',
    body: typeof p.body === 'string' ? p.body : '',
    model: typeof p.model === 'string' ? p.model : undefined,
    files: Array.isArray(p.files) ? p.files.filter((x: unknown): x is string => typeof x === 'string') : [],
  }
}

export async function discardProjectPaths(
  projectId: string,
  paths: string[],
): Promise<ProjectChanges> {
  const { data } = await api.post(
    `/v1/session-map/projects/${encodeURIComponent(projectId)}/git/discard`,
    { paths },
  )
  return normalizeChanges(data?.data)
}

export interface GitBranches {
  branches: string[]
  current: string
}

function normalizeBranches(payload: unknown): GitBranches {
  const p = (payload ?? {}) as Partial<GitBranches>
  const list = Array.isArray(p.branches)
    ? p.branches.filter((b): b is string => typeof b === 'string' && b !== '')
    : []
  return { branches: list, current: typeof p.current === 'string' ? p.current : '' }
}

export async function listProjectBranches(projectId: string): Promise<GitBranches> {
  const { data } = await api.get(
    `/v1/session-map/projects/${encodeURIComponent(projectId)}/git/branches`,
  )
  return normalizeBranches(data?.data)
}

export async function projectBranchAction(
  projectId: string,
  body: { action: 'create' | 'switch'; name: string; from?: string },
): Promise<GitBranches> {
  const { data } = await api.post(
    `/v1/session-map/projects/${encodeURIComponent(projectId)}/git/branch`,
    body,
  )
  return normalizeBranches(data?.data)
}

export interface ProjectDiff {
  repo: boolean
  git_missing?: boolean
  path: string
  untracked: boolean
  binary: boolean
  truncated: boolean
  diff: string
}

export async function readProjectDiff(projectId: string, path: string): Promise<ProjectDiff> {
  const { data } = await api.get(
    `/v1/session-map/projects/${encodeURIComponent(projectId)}/diff`,
    { params: { path } },
  )
  return normalizeDiff(data?.data ?? {}, path)
}

export interface ProjectCommit {
  sha: string
  short: string
  subject: string
  author: string
  date: string
}

export interface ProjectLog {
  repo: boolean
  git_missing?: boolean
  branch?: string
  upstream?: string
  ahead: number
  behind: number
  commits: ProjectCommit[]
}

export interface TimelineCheckpointRef {
  id: string
  seq: number
  kind: string
  state: string
  label?: string
  branch_name?: string
  head_sha?: string
  session_id?: string
  file_count?: number
  error_code?: string
  error_msg?: string
  applied_at?: string
  created_at: string
}

export interface ProjectTimelineEntry {
  kind: 'commit' | 'checkpoint'
  at: string
  commit?: ProjectCommit
  checkpoint?: TimelineCheckpointRef
}

export interface ProjectTimeline {
  entries: ProjectTimelineEntry[]
  repo: boolean
  git_missing?: boolean
  commit_count: number
  checkpoint_count: number
}

export async function getProjectTimeline(projectId: string): Promise<ProjectTimeline> {
  const { data } = await api.get(`/v1/session-map/projects/${encodeURIComponent(projectId)}/timeline`)
  const payload = (data?.data ?? {}) as Partial<ProjectTimeline>
  const entries = Array.isArray(payload.entries) ? payload.entries : []
  return {
    entries: entries.filter(e => e && (e.kind === 'commit' || e.kind === 'checkpoint')),
    repo: !!payload.repo,
    git_missing: !!payload.git_missing,
    commit_count: Number(payload.commit_count ?? 0),
    checkpoint_count: Number(payload.checkpoint_count ?? 0),
  }
}

function normalizeDiff(payload: Record<string, unknown>, path: string): ProjectDiff {
  return {
    repo: !!payload.repo,
    git_missing: !!payload.git_missing,
    path: typeof payload.path === 'string' && payload.path ? payload.path : path,
    untracked: !!payload.untracked,
    binary: !!payload.binary,
    truncated: !!payload.truncated,
    diff: typeof payload.diff === 'string' ? payload.diff : '',
  }
}

export async function readProjectLog(projectId: string, limit = 30): Promise<ProjectLog> {
  const { data } = await api.get(
    `/v1/session-map/projects/${encodeURIComponent(projectId)}/git-log`,
    { params: { limit } },
  )
  const payload: Record<string, unknown> = data?.data ?? {}
  const rows = Array.isArray(payload.commits) ? payload.commits : []
  return {
    repo: !!payload.repo,
    git_missing: !!payload.git_missing,
    branch: typeof payload.branch === 'string' ? payload.branch : undefined,
    upstream: typeof payload.upstream === 'string' ? payload.upstream : undefined,
    ahead: typeof payload.ahead === 'number' ? payload.ahead : 0,
    behind: typeof payload.behind === 'number' ? payload.behind : 0,
    commits: rows.map((raw) => {
      const c = (raw ?? {}) as Partial<ProjectCommit>
      return {
        sha: typeof c.sha === 'string' ? c.sha : '',
        short: typeof c.short === 'string' ? c.short : '',
        subject: typeof c.subject === 'string' ? c.subject : '',
        author: typeof c.author === 'string' ? c.author : '',
        date: typeof c.date === 'string' ? c.date : '',
      }
    }).filter(c => c.sha !== ''),
  }
}

export async function readCommitDiff(projectId: string, sha: string): Promise<ProjectDiff> {
  const { data } = await api.get(
    `/v1/session-map/projects/${encodeURIComponent(projectId)}/commit`,
    { params: { sha } },
  )
  return normalizeDiff(data?.data ?? {}, sha)
}


export interface ProjectGitRemote {
  name: string
  url: string
  host: string
  scheme: string
  embedded_credentials: boolean
}

export async function listProjectGitRemotes(projectId: string): Promise<ProjectGitRemote[]> {
  const { data } = await api.get(
    `/v1/session-map/projects/${encodeURIComponent(projectId)}/git/remotes`,
  )
  const list = data?.data?.remotes
  if (!Array.isArray(list)) return []
  return list.map((raw: unknown) => {
    const r = (raw ?? {}) as Partial<ProjectGitRemote>
    return {
      name: typeof r.name === 'string' ? r.name : '',
      url: typeof r.url === 'string' ? r.url : '',
      host: typeof r.host === 'string' ? r.host : '',
      scheme: typeof r.scheme === 'string' ? r.scheme : '',
      embedded_credentials: !!r.embedded_credentials,
    }
  }).filter(r => r.name !== '')
}

export interface PushResult {
  ok: boolean
  remote: string
  branch: string
  upstream_set: boolean
  summary: string
  credential_id: string
}

export async function pushProjectGit(
  projectId: string,
  body: { remote?: string; credential_id: string },
): Promise<PushResult> {
  const { data } = await api.post(
    `/v1/session-map/projects/${encodeURIComponent(projectId)}/git/push`,
    body,
  )
  const p = data?.data ?? {}
  return {
    ok: !!p.ok,
    remote: typeof p.remote === 'string' ? p.remote : '',
    branch: typeof p.branch === 'string' ? p.branch : '',
    upstream_set: !!p.upstream_set,
    summary: typeof p.summary === 'string' ? p.summary : '',
    credential_id: typeof p.credential_id === 'string' ? p.credential_id : '',
  }
}

export interface PullRequestView {
  created: boolean
  provider: string
  compare_url: string
  pr_url?: string
  number?: number
  state?: string
  base: string
  head: string
  title: string
  body: string
  reason?: string
  project_id: string
  remote: string
}

function normalizePullRequest(raw: unknown): PullRequestView {
  const p = (raw ?? {}) as Record<string, unknown>
  return {
    created: !!p.created,
    provider: typeof p.provider === 'string' ? p.provider : '',
    compare_url: typeof p.compare_url === 'string' ? p.compare_url : '',
    pr_url: typeof p.pr_url === 'string' && p.pr_url ? p.pr_url : undefined,
    number: typeof p.number === 'number' ? p.number : undefined,
    state: typeof p.state === 'string' ? p.state : undefined,
    base: typeof p.base === 'string' ? p.base : '',
    head: typeof p.head === 'string' ? p.head : '',
    title: typeof p.title === 'string' ? p.title : '',
    body: typeof p.body === 'string' ? p.body : '',
    reason: typeof p.reason === 'string' && p.reason ? p.reason : undefined,
    project_id: typeof p.project_id === 'string' ? p.project_id : '',
    remote: typeof p.remote === 'string' ? p.remote : '',
  }
}

export async function getProjectPullRequest(
  projectId: string,
  params: { remote?: string; branch?: string; base?: string } = {},
): Promise<PullRequestView> {
  const { data } = await api.get(
    `/v1/session-map/projects/${encodeURIComponent(projectId)}/git/pr`,
    { params },
  )
  return normalizePullRequest(data?.data)
}

export async function createProjectPullRequest(
  projectId: string,
  body: {
    remote?: string
    base?: string
    title?: string
    body?: string
    credential_id?: string
  },
): Promise<PullRequestView> {
  const { data } = await api.post(
    `/v1/session-map/projects/${encodeURIComponent(projectId)}/git/pr`,
    body,
  )
  return normalizePullRequest(data?.data)
}

export interface PullRequestStatus {
  number: number
  provider: string
  state: string
  checks_state: string
  merged: boolean
  url: string
}

export async function refreshProjectPullRequest(
  projectId: string,
  body: { credential_id: string; remote?: string },
): Promise<PullRequestStatus> {
  const { data } = await api.post(
    `/v1/session-map/projects/${encodeURIComponent(projectId)}/git/pr/status`,
    body,
  )
  const p = data?.data ?? {}
  return {
    number: typeof p.number === 'number' ? p.number : 0,
    provider: typeof p.provider === 'string' ? p.provider : '',
    state: typeof p.state === 'string' ? p.state : '',
    checks_state: typeof p.checks_state === 'string' ? p.checks_state : '',
    merged: !!p.merged,
    url: typeof p.url === 'string' ? p.url : '',
  }
}
