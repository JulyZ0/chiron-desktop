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


function unwrap<T>(payload: unknown): T {
  return ((payload as { data?: T } | undefined)?.data ?? payload) as T
}

export function isTerminalJob(status: DepJobStatus | string): boolean {
  return status === 'succeeded' || status === 'failed'
}
