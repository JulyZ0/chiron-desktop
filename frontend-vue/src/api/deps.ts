import api from './index'


export interface DepPackage {
  name: string
  version: string
}

export interface DepListResult {
  python: string
  executable: string
  packages: DepPackage[]
  count: number
  tool?: 'uv' | 'pip' | 'metadata'
  tool_path?: string
  degraded?: boolean
  tool_reason?: string
  note?: string
}

export interface PypiResult {
  name: string
  version: string
  summary: string
  requires_python?: string
  homepage?: string
}

export interface DepSearchResult {
  query: string
  results: PypiResult[]
  count: number
  found?: boolean
  cached?: boolean
}

export type DepJobStatus = 'queued' | 'running' | 'succeeded' | 'failed'

export interface DepJob {
  id: string
  kind: 'install' | 'uninstall' | 'restore'
  target: string
  status: DepJobStatus
  message: string
  progress: number
  output: string
  returncode?: number | null
  restart_required?: boolean
  created_at: number
  finished_at?: number | null
}

export interface DepUninstallResult {
  ok: boolean
  name: string
  output: string
  restart_required?: boolean
}


export interface DepSnapshot {
  id: string
  created_at: number
  created_at_iso?: string
  trigger: string
  label: string
  package_count: number
  python?: string
  storage?: 'pg' | 'file'
}

export interface DepSnapshotListResult {
  snapshots: DepSnapshot[]
  count: number
  retention: number
  storage?: 'pg' | 'file'
  directory?: string
}

export interface DepVersionChange {
  name: string
  from: string
  to: string
}

export interface DepRestoreDiff {
  missing: DepPackage[]
  extra: DepPackage[]
  changed: DepVersionChange[]
  unchanged: number
  install_count: number
  uninstall_count: number
  total_changes: number
  limit: number
  exceeds_limit: boolean
}

export interface DepRestoreResult {
  dry_run: boolean
  snapshot: DepSnapshot
  diff: DepRestoreDiff
  job?: DepJob | null
  noop?: boolean
}

export const MAX_RESTORE_INSTALLS = 50


export const PIP_SPEC_RE = /^[A-Za-z0-9](?:[A-Za-z0-9._-]*[A-Za-z0-9])?(?:[<>=!~]=?[A-Za-z0-9.*+_-]+)?$/

export const PACKAGE_NAME_RE = /^[A-Za-z0-9](?:[A-Za-z0-9._-]*[A-Za-z0-9])?$/

export const MAX_SPEC_LEN = 128

export type DepValidationError = 'required' | 'too_long' | 'invalid'

function validate(raw: string, re: RegExp): DepValidationError | null {
  const value = (raw || '').trim()
  if (!value) return 'required'
  if (value.length > MAX_SPEC_LEN) return 'too_long'
  if (!re.test(value)) return 'invalid'
  return null
}

export function validatePipSpec(raw: string): DepValidationError | null {
  return validate(raw, PIP_SPEC_RE)
}

export function validatePackageName(raw: string): DepValidationError | null {
  return validate(raw, PACKAGE_NAME_RE)
}


function unwrap<T>(payload: unknown): T {
  return ((payload as { data?: T } | undefined)?.data ?? payload) as T
}

export async function listDeps(): Promise<DepListResult> {
  const resp = await api.get('/v1/admin/deps/list')
  const data = unwrap<DepListResult>(resp.data)
  return {
    python: data?.python ?? '',
    executable: data?.executable ?? '',
    packages: Array.isArray(data?.packages) ? data.packages : [],
    count: typeof data?.count === 'number' ? data.count : 0,
  }
}

export async function searchPypi(q: string): Promise<DepSearchResult> {
  const resp = await api.get('/v1/admin/deps/search', { params: { q } })
  const data = unwrap<DepSearchResult>(resp.data)
  return {
    query: data?.query ?? q,
    results: Array.isArray(data?.results) ? data.results : [],
    count: typeof data?.count === 'number' ? data.count : 0,
    found: data?.found,
    cached: data?.cached,
  }
}

export async function installDep(spec: string): Promise<DepJob> {
  const resp = await api.post(
    '/v1/admin/deps/install',
    { spec },
    { __retainAcrossNavigation: true },
  )
  const data = unwrap<{ job?: DepJob }>(resp.data)
  if (!data?.job) throw new Error('install job missing in response')
  return data.job
}

export async function uninstallDep(name: string): Promise<DepUninstallResult> {
  const resp = await api.post(
    '/v1/admin/deps/uninstall',
    { name },
    { __retainAcrossNavigation: true },
  )
  return unwrap<DepUninstallResult>(resp.data)
}

export async function getDepJob(id: string): Promise<DepJob> {
  const resp = await api.get(`/v1/admin/deps/jobs/${encodeURIComponent(id)}`)
  return unwrap<DepJob>(resp.data)
}

export async function listDepJobs(active = false): Promise<{ jobs: DepJob[]; active: string }> {
  const resp = await api.get('/v1/admin/deps/jobs', {
    params: active ? { active: 1 } : undefined,
  })
  const data = unwrap<{ jobs?: DepJob[]; active?: string }>(resp.data)
  return {
    jobs: Array.isArray(data?.jobs) ? data.jobs : [],
    active: typeof data?.active === 'string' ? data.active : '',
  }
}

export function isTerminalJob(status: DepJobStatus | string): boolean {
  return status === 'succeeded' || status === 'failed'
}


export function depConflictOf(error: unknown): { conflicts: string } | null {
  const resp = (error as {
    response?: { status?: number; data?: { params?: { conflicts?: unknown } } }
  } | null | undefined)?.response
  if (!resp || resp.status !== 409) return null
  const conflicts = resp.data?.params?.conflicts
  if (typeof conflicts !== 'string' || !conflicts.trim()) return null
  return { conflicts: conflicts.trim() }
}

export function depRunningJobOf(error: unknown): { jobId: string } | null {
  const resp = (error as {
    response?: { status?: number; data?: { params?: { job_id?: unknown } } }
  } | null | undefined)?.response
  if (!resp || resp.status !== 409) return null
  const jobId = resp.data?.params?.job_id
  if (typeof jobId !== 'string' || !jobId.trim()) return null
  return { jobId: jobId.trim() }
}


export async function listDepSnapshots(): Promise<DepSnapshotListResult> {
  const resp = await api.get('/v1/admin/deps/snapshots')
  const data = unwrap<DepSnapshotListResult>(resp.data)
  return {
    snapshots: Array.isArray(data?.snapshots) ? data.snapshots : [],
    count: typeof data?.count === 'number' ? data.count : 0,
    retention: typeof data?.retention === 'number' ? data.retention : 20,
    storage: data?.storage === 'file' ? 'file' : 'pg',
    directory: data?.directory,
  }
}

export async function createDepSnapshot(label = ''): Promise<DepSnapshot> {
  const resp = await api.post('/v1/admin/deps/snapshots', { label })
  const data = unwrap<{ snapshot?: DepSnapshot }>(resp.data)
  if (!data?.snapshot) throw new Error('snapshot missing in response')
  return data.snapshot
}

export async function previewDepRestore(id: string): Promise<DepRestoreResult> {
  const resp = await api.post(`/v1/admin/deps/snapshots/${encodeURIComponent(id)}/restore`, { dry_run: true })
  return unwrap<DepRestoreResult>(resp.data)
}

export async function restoreDepSnapshot(id: string): Promise<DepRestoreResult> {
  const resp = await api.post(`/v1/admin/deps/snapshots/${encodeURIComponent(id)}/restore`, { dry_run: false })
  return unwrap<DepRestoreResult>(resp.data)
}

export function isNewerVersion(latest: string, installed: string): boolean {
  const a = (latest || '').trim()
  const b = (installed || '').trim()
  if (!a || !b || a === b) return false
  const splitA = a.split('.')
  const splitB = b.split('.')
  const numeric = splitA.every(p => /^\d+$/.test(p)) && splitB.every(p => /^\d+$/.test(p))
  if (!numeric) return a !== b
  const len = Math.max(splitA.length, splitB.length)
  for (let i = 0; i < len; i++) {
    const x = Number(splitA[i] ?? 0)
    const y = Number(splitB[i] ?? 0)
    if (x > y) return true
    if (x < y) return false
  }
  return false
}
