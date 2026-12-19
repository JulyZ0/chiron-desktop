import api from './index'

export interface ScoopBucket {
  id?: string
  name: string
  url: string
  commit_sha: string
  pinned: boolean
  enabled: boolean
  updated_at: string
}

export interface ScoopBootstrapState {
  scoop_version: string
  bootstrapped_at: string
  source: string
  git_path?: string
  seven_zip_path?: string
}

export interface ScoopExecution {
  requested: 'low_il' | 'medium'
  actual: 'low_il' | 'medium'
  isolation?: string
  degraded?: string[]
  runs: number
  updated_at?: string
}

/** 后端能力清单：supported=false 的操作要在 UI 里置灰并给出原因。 */
export interface ScoopCapability {
  supported: boolean
  endpoint?: string
  reason?: string
}

export interface ScoopStatus {
  bootstrapped: boolean
  root: string
  scoop_version?: string
  git_path?: string
  seven_zip_path?: string
  cache_bytes: number
  cache_limit_bytes: number
  buckets: ScoopBucket[]
  apps: number
  notes?: string[]
  state?: ScoopBootstrapState
  /** 执行档位事实：实际生效的是 low_il 还是 medium，以及为什么。 */
  execution?: ScoopExecution
  capabilities?: Record<string, ScoopCapability>
  updated_at: string
}

export interface ScoopBinEntry {
  path: string
  alias?: string
}

export interface ScoopPreview {
  app: string
  version: string
  bucket: string
  pinned: boolean
  manifest_ref: string
  manifest_path: string
  manifest_hash: string
  description?: string
  urls?: string[]
  hashes?: string[]
  bin?: ScoopBinEntry[]
  bin_dirs?: string[]
  has_script: boolean
  notes?: string[]
}

export interface ScoopApp {
  name: string
  version: string
  root_path: string
  size_bytes: number
  bin_dirs: string[]
  bin_paths?: string[]
  bucket?: string
  manifest_ref?: string
  id?: string
  status: string
  bound_scopes: number
  has_script_risk?: boolean
  persist_files?: number
  persist_bytes?: number
  /** 登记行上的可读原因（例如校验失败缺哪个文件）。 */
  error?: string
  /** 该版本被 scoop hold 冻结，update 不会升级它。 */
  held?: boolean
}

export interface ScoopJob {
  id: string
  action: string
  app: string
  version: string
  status: 'running' | 'succeeded' | 'failed'
  error?: string
  partial?: boolean
  notes?: string[]
  preview?: ScoopPreview
  started_at: string
  finished_at?: string
  /** 已收集的日志行数；正文用 GET /v1/system/scoop/jobs/{id}/log 流式读取。 */
  log_lines?: number
}

export interface ScoopCacheCandidate {
  path: string
  size: number
  mod_time: string
}

function unwrap<T>(payload: unknown): T {
  if (payload && typeof payload === 'object' && 'data' in (payload as Record<string, unknown>)) {
    return (payload as { data: T }).data
  }
  return payload as T
}

export async function getScoopStatus(): Promise<ScoopStatus> {
  const resp = await api.get('/v1/system/scoop/status')
  return unwrap<{ status: ScoopStatus }>(resp.data).status
}

export async function bootstrapScoop(): Promise<{ job_id: string; status: string }> {
  const resp = await api.post('/v1/system/scoop/bootstrap')
  return unwrap<{ job_id: string; status: string }>(resp.data)
}

export async function searchScoop(query: string): Promise<{ items: ScoopApp[]; notes?: string[] }> {
  const resp = await api.get('/v1/system/scoop/search', { params: { q: query } })
  return unwrap<{ items: ScoopApp[]; notes?: string[] }>(resp.data)
}

export async function previewScoopInstall(
  app: string,
  version?: string,
  bucket?: string,
): Promise<ScoopPreview> {
  const resp = await api.get('/v1/system/scoop/preview', {
    params: { app, version: version || undefined, bucket: bucket || undefined },
  })
  return unwrap<{ preview: ScoopPreview }>(resp.data).preview
}

export async function listScoopApps(): Promise<{ items: ScoopApp[]; notes?: string[] }> {
  const resp = await api.get('/v1/system/scoop/apps')
  return unwrap<{ items: ScoopApp[]; notes?: string[] }>(resp.data)
}

/**
 * 重新校验/修复一条 Scoop 应用的登记状态。
 *
 * 复用 runtime 的 recheck 端点：scoop 安装的登记行同样在 runtime_installs 里，
 * 校验规则（entry/bin/manifest）也由 runtime 侧统一给出，避免两套判定。
 */
export async function recheckScoopApp(id: string): Promise<{
  verdict: { status: 'ready' | 'broken'; reason?: string }
}> {
  const resp = await api.post(`/v1/system/runtimes/${encodeURIComponent(id)}/recheck`)
  return unwrap<{ verdict: { status: 'ready' | 'broken'; reason?: string } }>(resp.data)
}

export async function installScoop(payload: {
  app: string
  version?: string
  bucket?: string
  confirm_script?: boolean
}): Promise<{ job_id: string; status: string; preview: ScoopPreview }> {
  const resp = await api.post('/v1/system/scoop/install', payload)
  return unwrap<{ job_id: string; status: string; preview: ScoopPreview }>(resp.data)
}

export async function uninstallScoop(app: string, version?: string): Promise<{ ok: boolean }> {
  const resp = await api.delete(`/v1/system/scoop/apps/${encodeURIComponent(app)}`, {
    params: version ? { version } : undefined,
  })
  return unwrap<{ ok: boolean }>(resp.data)
}

export async function updateScoopApp(app: string): Promise<{ job_id: string; status: string }> {
  const resp = await api.post(`/v1/system/scoop/apps/${encodeURIComponent(app)}/update`)
  return unwrap<{ job_id: string; status: string }>(resp.data)
}

export async function listScoopBuckets(): Promise<{ items: ScoopBucket[] }> {
  const resp = await api.get('/v1/system/scoop/buckets')
  return unwrap<{ items: ScoopBucket[] }>(resp.data)
}

export async function updateScoopBucket(payload: {
  action: 'add' | 'remove' | 'pin' | 'unpin' | 'update'
  name: string
  url?: string
  force?: boolean
}): Promise<{ items: ScoopBucket[] }> {
  const resp = await api.put('/v1/system/scoop/buckets', payload)
  return unwrap<{ items: ScoopBucket[] }>(resp.data)
}

export async function pruneScoopCache(
  apply = false,
): Promise<{ dry_run: boolean; count: number; cache_bytes: number; candidates: ScoopCacheCandidate[] }> {
  const resp = await api.post('/v1/system/scoop/prune', { apply })
  return unwrap<{
    dry_run: boolean
    count: number
    cache_bytes: number
    candidates: ScoopCacheCandidate[]
  }>(resp.data)
}

export async function getScoopJob(id: string): Promise<ScoopJob> {
  const resp = await api.get(`/v1/system/scoop/jobs/${encodeURIComponent(id)}`)
  return unwrap<{ job: ScoopJob }>(resp.data).job
}

export interface ScoopRescanItem {
  app: string
  version: string
  status: string
  error?: string
}

export async function rescanScoop(): Promise<{ items: ScoopRescanItem[] }> {
  const resp = await api.post('/v1/system/scoop/rescan')
  return unwrap<{ items: ScoopRescanItem[] }>(resp.data)
}
