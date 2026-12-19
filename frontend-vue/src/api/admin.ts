import api from './index'


export interface AdminMetrics {
  concurrent_connections: number
  queue_backlog: number
  cache_hit_rate: number
  api_latency_p99: number
  [key: string]: unknown
}

export interface AdminUser {
  id: string
  email: string
  name: string
  role: string
  created_at: string
  updated_at: string
}

export interface SystemInfo {
  version: string
  uptime_seconds: number
  database: string
  redis: string
  [key: string]: unknown
}

export interface StorageConfig {
  backend: string
  config: Record<string, unknown>
}

export interface RedisInfo {
  mode: string
  stats: Record<string, unknown>
}

export interface QueueStats {
  stream_key: string
  task_queue_length: number
  vip_queue_length: number
  groups: number
  consumers: number
  lag: number
  throughput_qps: number
  active_requests: number
  waiting_tasks: QueueTask[]
}

export interface QueueTask {
  task_id: string
  user_id: string
  content: string
  queued_at: string
  position: number
  is_vip: boolean
}

export interface CacheStats {
  available: boolean
  enabled: boolean
  total_hit_rate: number
  total_requests: number
  total_hits: number
  total_misses: number
  l1_hits: number
  l2_hits: number
  l3_hits: number
  l3_similar_hits: number
  stores: number
  entries: number
  bytes: number
  evictions: number
  expirations: number
  l1_capacity: number
  l2_ttl_seconds: number
  l3_ttl_seconds: number
  semantic_threshold: number
  semantic_active: boolean
  config_source: string
  source: string
  redis_hit_rate: number
  redis_keyspace_hits: number
  redis_keyspace_misses: number
  redis_memory_mb: number
  redis_max_memory_mb: number
  hot_queries: HotQuery[]
}

export interface HotQuery {
  query: string
  hits: number
  hit_rate: number
  avg_latency_ms: number
}

export interface PerformanceStats {
  gateway: {
    instances: number
    cpu_percent: number
    memory_mb: number
    goroutines: number
    connections: number
    redis_latency_ms: number
    db_latency_ms: number
    uptime_seconds: number
    version: string
  }
  latency_distribution: Record<string, number>
  qps_trend: { time: string; qps: number }[]
}

export interface ApiKey {
  id: string
  provider: string
  key_preview: string
  status: 'active' | 'rate_limited' | 'circuit_open'
  weight: number
  remark: string
}

export type LlmProviderCategory = 'international' | 'china' | 'aggregator' | 'self_hosted'

export type LlmProviderKind = 'openai' | 'anthropic'

export interface LlmProviderPreset {
  id: string
  label: string
  vendor: string
  category: LlmProviderCategory
  kind: LlmProviderKind
  base_url: string
  api_key_env: string
  api_key_prefix: string
  model_prefixes: string[]
  docs_url: string
  cost: number
  quality: number
  requires_key: boolean
  model_discovery: boolean
  configured: boolean
  key_count: number
  base_url_override: string
  effective_base_url: string
}


export async function getMetrics(): Promise<AdminMetrics> {
  const { data } = await api.get('/v1/admin/metrics')
  return data.data
}



export async function getStorage(): Promise<StorageConfig> {
  const { data } = await api.get('/v1/admin/storage')
  return data.data
}

export async function getMonitorOverview(window: MonitorWindow = '15m'): Promise<MonitorOverview> {
  const { data } = await api.get('/v1/admin/monitor/overview', { params: { window } })
  const body = data?.data
  if (!body || typeof body !== 'object') {
    // 后端在无权限或依赖不可用时可能不返回 data；抛明确错误，避免视图读取
    // undefined.generated_at 之类的 TypeError。
    throw new Error('monitor overview unavailable')
  }
  return body as MonitorOverview
}

export async function getMonitorHistory(hours = 24): Promise<MonitorHistory> {
  const { data } = await api.get('/v1/admin/monitor/history', { params: { hours } })
  const body = data?.data
  if (!body || typeof body !== 'object') {
    throw new Error('monitor history unavailable')
  }
  return body as MonitorHistory
}


export async function getRetention(): Promise<AdminRetentionInfo> {
  const { data } = await api.get('/v1/admin/retention')
  const body = data?.data
  if (!body || typeof body !== 'object') {
    throw new Error('retention info unavailable')
  }
  return body as AdminRetentionInfo
}


export type MonitorWindow = '5m' | '15m' | '60m'
export type MonitorSectionStatus = 'ok' | 'partial' | 'unavailable'

export interface MonitorComponentError {
  component: string
  message: string
}

export interface MonitorSectionMeta {
  generated_at: string
  status: MonitorSectionStatus
  sources: string[]
  errors: MonitorComponentError[]
}

export interface MonitorBucket {
  at: string
  count: number
  errors: number
  p95_ms: number
  avg_ms: number
}

export interface MonitorRequestStats {
  has_samples: boolean
  samples: number
  success: number
  client_errors: number | null
  server_errors: number
  error_rate_percent: number
  p50_ms: number | null
  p95_ms: number | null
  p99_ms: number | null
  max_ms: number | null
  note?: string
  buckets: MonitorBucket[]
  rollup_samples?: number
  tail_samples?: number
  sources?: string[]
}

export interface MonitorDBPool {
  total_conns: number
  idle_conns: number
  acquired_conns: number
  max_conns: number
  constructing_conns: number
  empty_acquire_count: number
  acquire_duration_ms: number
  utilization_percent: number
  source: string
}

export interface MonitorGoRuntime {
  goroutines: number
  heap_alloc_mb: number
  heap_sys_mb: number
  heap_inuse_mb: number
  gc_runs: number
  gomaxprocs: number
  cpu_percent: number
  uptime_seconds: number
  source: string
  cpu_note: string
}

export interface MonitorEngineProcess {
  configured: boolean
  reachable: boolean
  instances: number
  version: string
  uptime_seconds: number
  memory_mb: number
  cpu_percent: number
  active_tasks: number
  source: string
  cpu_note: string
}

export interface MonitorPerformance extends MonitorSectionMeta {
  window_seconds: number
  window: string
  requests: MonitorRequestStats
  db_pool: MonitorDBPool | null
  go_runtime: MonitorGoRuntime
  engine: MonitorEngineProcess | null
  redis_latency_ms: number | null
  db_latency_ms: number | null
}

export interface MonitorStreamStats {
  name: string
  key: string
  depth: number | null
  pending: number | null
  lag: number | null
  groups: number | null
  consumers: number | null
  dlq_depth: number | null
  oldest_wait_seconds: number | null
  oldest_task_at?: string
  source: string
  consumption?: MonitorStreamConsumption | null
}

export interface MonitorStreamConsumption {
  has_samples: boolean
  xack_per_minute: number
  samples: number
  window_seconds: number
  per_minute: number[]
  source: string
}

export interface MonitorRunCounts {
  active: number | null
  awaiting_input: number | null
  failed_last_hour: number | null
  timeout_last_hour: number | null
  run_leases: number | null
  source: string
}

export interface MonitorQueue extends MonitorSectionMeta {
  streams: MonitorStreamStats[]
  run_state: MonitorRunCounts | null
}

export interface MonitorRedisCache {
  used_memory_mb: number | null
  max_memory_mb: number | null
  hit_rate_percent: number | null
  keyspace_hits: number | null
  keyspace_misses: number | null
  keys: number | null
  keys_with_ttl: number | null
  avg_ttl_ms: number | null
  evicted_keys: number | null
  expired_keys: number | null
  maxmemory_policy: string
  source: string
}

export interface MonitorLLMCache {
  available: boolean
  enabled: boolean
  l1_hits: number
  l2_hits: number
  l3_hits: number
  l3_similar_hits: number
  misses: number
  requests: number
  hit_rate_percent: number
  entries: number
  bytes: number
  evictions: number
  expirations: number
  stores: number
  l1_capacity: number
  l2_ttl_seconds: number
  l3_ttl_seconds: number
  semantic_threshold: number
  semantic_active: boolean
  config_source: string
  source: string
}

export interface MonitorCache extends MonitorSectionMeta {
  redis: MonitorRedisCache | null
  llm: MonitorLLMCache | null
}

export interface MonitorHistoryPoint {
  at: string
  count: number
  errors: number
  p95_ms: number | null
}

export interface MonitorHistory {
  generated_at: string
  from: string
  to: string
  hours: number
  step_seconds: number
  status: MonitorSectionStatus
  sources: string[]
  errors: MonitorComponentError[]
  points: MonitorHistoryPoint[]
  total_count: number
  total_errors: number
  note?: string
}

export interface RetentionConfig {
  usage_days: number
  share_days: number
  checkpoint_days: number
}

export interface RetentionTaskStats {
  table: string
  cutoff: string
  deleted: number
  matched?: number
  batches: number
  dry_run: boolean
  truncated?: boolean
  error?: string
}

export interface CheckpointGcStats {
  retention_days: number
  dry_run: boolean
  roots: number
  deleted: number
  freed_bytes: number
  expired: number
  orphan: number
  kept_young: number
  error?: string
}

export interface RetentionRunStats {
  run_at: string
  duration_ms: number
  dry_run: boolean
  config: RetentionConfig
  tasks: RetentionTaskStats[]
  checkpoint?: CheckpointGcStats | null
  total_deleted: number
}

export interface AdminRetentionInfo {
  config: RetentionConfig
  defaults: RetentionConfig
  settings_category: string
  interval_minutes: number
  batch_limit: number
  database_available: boolean
  last_run: RetentionRunStats | null
  note: string
}

export interface MonitorOverview {
  generated_at: string
  window_seconds: number
  window: MonitorWindow
  partial: boolean
  performance: MonitorPerformance
  queue: MonitorQueue
  cache: MonitorCache
}


export async function listApiKeys(): Promise<ApiKey[]> {
  const { data } = await api.get('/v1/admin/api-keys')
  return data.data?.keys || []
}

export async function addApiKey(key: { provider: string; key: string; remark?: string; base_url?: string }): Promise<void> {
  await api.post('/v1/admin/api-keys', key)
}

export async function updateApiKey(id: string, updates: Partial<ApiKey>): Promise<void> {
  await api.put(`/v1/admin/api-keys/${id}`, updates)
}

export async function updateApiKeyWeight(id: string, weight: number) {
  await api.put(`/v1/admin/api-keys/${id}/weight`, { weight })
}

export async function deleteApiKey(id: string): Promise<void> {
  await api.delete(`/v1/admin/api-keys/${id}`)
}


export async function listLlmProviders(): Promise<LlmProviderPreset[]> {
  const { data } = await api.get('/v1/admin/llm-providers')
  return data.data?.providers || []
}

export async function saveLlmProviderBaseURL(id: string, baseUrl: string): Promise<void> {
  await api.put(`/v1/admin/llm-providers/${encodeURIComponent(id)}`, { base_url: baseUrl })
}


export interface RetentionChange {
  field: 'usage_days' | 'share_days' | 'checkpoint_days'
  old: number
  new: number
  tightened: boolean
}

export interface RetentionPreview {
  current: RetentionConfig
  proposed: RetentionConfig
  changes: RetentionChange[]
  requires_confirm: boolean
  reason_required: boolean
  impact: Record<string, number>
  max_days: number
  changes_effective: string
}

export async function previewRetention(config: RetentionConfig): Promise<RetentionPreview> {
  const { data } = await api.post('/v1/admin/retention/preview', { config })
  return data.data as RetentionPreview
}

export async function saveSettings(category: string, config: Record<string, unknown>): Promise<void> {
  await api.put('/v1/admin/settings', { category, config })
}

export async function getSettings(category: string): Promise<Record<string, unknown>> {
  const { data } = await api.get(`/v1/admin/settings?category=${encodeURIComponent(category)}`)
  return data?.data?.config ?? {}
}

export interface AdminMailConfig {
  provider: 'smtp' | 'qingchen'
  host: string
  port: number
  username: string
  security: 'none' | 'starttls' | 'ssl'
  from: string
  from_name: string
  reply_to: string
  base_url: string
  timeout_seconds: number
  has_password: boolean
  has_api_key: boolean
  ready: boolean
  problem?: string
}

export async function getMailConfig(): Promise<AdminMailConfig> {
  const { data } = await api.get('/v1/admin/mail')
  return data?.data
}

export interface MailConfigPatch {
  provider?: string
  host?: string
  port?: number
  username?: string
  password?: string
  security?: string
  from?: string
  from_name?: string
  reply_to?: string
  base_url?: string
  api_key?: string
  timeout_seconds?: number
  clear_password?: boolean
  clear_api_key?: boolean
}

export async function saveMailConfig(patch: MailConfigPatch): Promise<AdminMailConfig> {
  const { data } = await api.put('/v1/admin/mail', patch)
  return data?.data
}

export async function testMailConfig(to?: string): Promise<{ sent: boolean; to: string }> {
  const { data } = await api.post('/v1/admin/mail/test', to ? { to } : {})
  return data?.data
}

export interface AdminSearchConfig {
  base_url: string
  language: string
  timeout_seconds: number
  allow_private: boolean
  provider: 'searxng' | 'duckduckgo'
  configured: boolean
  ddg_fallback: boolean
}

export interface SearchConfigPatch {
  base_url: string
  language: string
  timeout_seconds: number
  allow_private: boolean
}

export interface SearchProbeResult {
  ok: boolean
  result_count?: number
  error?: string
}

export async function getSearchConfig(): Promise<AdminSearchConfig> {
  const { data } = await api.get('/v1/system/web-search')
  return data?.data
}

export async function saveSearchConfig(patch: SearchConfigPatch): Promise<AdminSearchConfig> {
  const { data } = await api.put('/v1/system/web-search', patch)
  return data?.data
}

export async function testSearchConfig(
  patch?: Partial<SearchConfigPatch>,
): Promise<{ provider: string; probe: SearchProbeResult }> {
  const { data } = await api.post('/v1/system/web-search/test', patch ?? {})
  return data?.data
}

export async function exportTenantData(): Promise<Blob> {
  const res = await api.get('/v1/admin/export', { responseType: 'blob' })
  return res.data
}


export const AGENT_SETTINGS_CATEGORY = 'agent'

export const AGENT_PLAN_APPROVALS = ['never', 'always'] as const
export type AgentPlanApproval = (typeof AGENT_PLAN_APPROVALS)[number]

export const AGENT_NARRATIONS = ['off', 'brief', 'detailed'] as const
export type AgentNarration = (typeof AGENT_NARRATIONS)[number]

export interface AgentSettingsConfig {
  plan_approval: AgentPlanApproval
  interaction_wait_seconds: number
  narration: AgentNarration
  no_progress_notice: boolean
  no_progress_threshold: number
  token_window_ratio: number
}

export const AGENT_SETTINGS_DEFAULTS: AgentSettingsConfig = {
  plan_approval: 'never',
  interaction_wait_seconds: 240,
  narration: 'off',
  no_progress_notice: true,
  no_progress_threshold: 3,
  token_window_ratio: 8,
}

function pickChoice<T extends string>(raw: unknown, allowed: readonly T[], fallback: T): T {
  const v = String(raw ?? '').trim().toLowerCase()
  return (allowed as readonly string[]).includes(v) ? (v as T) : fallback
}

function pickNumber(raw: unknown, fallback: number): number {
  const n = Number(raw)
  return Number.isFinite(n) ? n : fallback
}

export function normalizeAgentSettings(raw: Record<string, unknown>): AgentSettingsConfig {
  const d = AGENT_SETTINGS_DEFAULTS
  return {
    plan_approval: pickChoice(raw.plan_approval, AGENT_PLAN_APPROVALS, d.plan_approval),
    interaction_wait_seconds: pickNumber(raw.interaction_wait_seconds, d.interaction_wait_seconds),
    narration: pickChoice(raw.narration, AGENT_NARRATIONS, d.narration),
    no_progress_notice:
      raw.no_progress_notice === undefined || raw.no_progress_notice === null
        ? d.no_progress_notice
        : Boolean(raw.no_progress_notice),
    no_progress_threshold: pickNumber(raw.no_progress_threshold, d.no_progress_threshold),
    token_window_ratio: pickNumber(raw.token_window_ratio, d.token_window_ratio),
  }
}

export async function getAgentSettings(): Promise<AgentSettingsConfig> {
  return normalizeAgentSettings(await getSettings(AGENT_SETTINGS_CATEGORY))
}

export async function saveAgentSettings(cfg: AgentSettingsConfig): Promise<void> {
  await saveSettings(AGENT_SETTINGS_CATEGORY, { ...cfg })
}


export const MARKET_SETTINGS_CATEGORY = 'market'

export const MAX_MARKET_SOURCES = 20

export interface MarketSettingsConfig {
  remote_enabled: boolean
  catalog_sources: string[]
  allow_user_sources: boolean
  allow_remote_mcp: boolean
  max_sources: number
}

export function emptyMarketSettings(): MarketSettingsConfig {
  return {
    remote_enabled: false,
    catalog_sources: [],
    allow_user_sources: false,
    allow_remote_mcp: false,
    max_sources: MAX_MARKET_SOURCES,
  }
}

function asBool(value: unknown): boolean {
  if (typeof value === 'boolean') return value
  if (typeof value === 'number') return value !== 0
  if (typeof value === 'string') {
    const v = value.trim().toLowerCase()
    return v === 'true' || v === '1' || v === 'yes'
  }
  return false
}

export function parseCatalogSources(value: unknown): string[] {
  let raw: unknown = value
  if (typeof raw === 'string') {
    try {
      raw = JSON.parse(raw)
    } catch {
      return []
    }
  }
  if (!Array.isArray(raw)) return []
  const out: string[] = []
  for (const item of raw) {
    if (typeof item !== 'string') continue
    const url = item.trim()
    if (url && !out.includes(url)) out.push(url)
  }
  return out
}

export function normalizeMarketSettings(raw: Record<string, unknown> | null | undefined): MarketSettingsConfig {
  if (!raw) return emptyMarketSettings()
  return {
    remote_enabled: asBool(raw.remote_enabled),
    catalog_sources: parseCatalogSources(raw.catalog_sources),
    allow_user_sources: asBool(raw.allow_user_sources),
    allow_remote_mcp: asBool(raw.allow_remote_mcp),
    max_sources: MAX_MARKET_SOURCES,
  }
}

export async function getMarketSettings(): Promise<MarketSettingsConfig> {
  return normalizeMarketSettings(await getSettings(MARKET_SETTINGS_CATEGORY))
}

export async function saveMarketSettings(config: MarketSettingsConfig): Promise<void> {
  await saveSettings(MARKET_SETTINGS_CATEGORY, {
    remote_enabled: config.remote_enabled,
    catalog_sources: [...config.catalog_sources],
    allow_user_sources: config.allow_user_sources,
    allow_remote_mcp: config.allow_remote_mcp,
    max_sources: MAX_MARKET_SOURCES,
  })
}


export type DiagnosticStatus = 'ok' | 'warn' | 'fail' | 'skipped'

export interface DiagnosticCheck {
  id: string
  title: string
  category: string
  status: DiagnosticStatus
  detail: string
  remediation?: string
}

export interface DiagnosticsReport {
  generated_at: number
  status: DiagnosticStatus
  counts: Record<string, number>
  checks: DiagnosticCheck[]
}

export async function getDiagnostics(): Promise<DiagnosticsReport> {
  const { data } = await api.get('/v1/admin/diagnostics')
  return data?.data ?? { generated_at: 0, status: 'skipped', counts: {}, checks: [] }
}


export type DiagSummaryStatus = 'ok' | 'warn' | 'error' | 'unknown'

export interface DiagSummaryCheck {
  id: string
  title: string
  status: DiagSummaryStatus
  detail: string
  fix: string
}

export interface DiagSummaryResponse {
  generated_at: number
  status: DiagSummaryStatus
  counts: Record<string, number>
  checks: DiagSummaryCheck[]
}

export async function getDiagnosticsSummary(): Promise<DiagSummaryResponse> {
  const { data } = await api.get('/v1/admin/diagnostics/summary')
  return data?.data ?? { generated_at: 0, status: 'unknown', counts: {}, checks: [] }
}


export interface GatewayBreaker {
  provider: string
  chat: string
  embed: string
  avg_latency_ms: number
}

export async function getGatewayBreakers(): Promise<GatewayBreaker[]> {
  const { data } = await api.get('/v1/admin/gateway/breakers')
  return data?.data?.breakers ?? []
}

export async function resetGatewayBreaker(provider: string): Promise<void> {
  await api.post('/v1/admin/gateway/reset-breaker', { provider })
}


export interface UsageBucket {
  bucket: string
  input_tokens: number
  output_tokens: number
  cost_cents: number
  records: number
}

export interface UsageCatalog {
  group_by: string
  from: string
  to: string
  buckets: UsageBucket[]
  total: UsageBucket
  bucket_cnt: number
  note: string
}


export interface OnboardingFunnelStep {
  step: string
  completed: number
  skipped: number
  pending: number
  completion_rate: number
  skip_rate: number
}

export interface OnboardingFunnel {
  entered: number
  finished: number
  finished_rate: number
  steps: OnboardingFunnelStep[]
  steps_order: string[]
}

export async function getOnboardingFunnel(): Promise<OnboardingFunnel> {
  const { data } = await api.get('/v1/admin/onboarding/funnel')
  return data?.data ?? { entered: 0, finished: 0, finished_rate: 0, steps: [], steps_order: [] }
}


export interface AdminShareDay {
  date: string
  count: number
}

export interface AdminShareItem {
  share_id: string
  session_id: string
  user_id: string
  user_email: string
  title: string
  message_count: number
  created_at: string
  expires_at: string
  url?: string
  views_24h?: number
  views_total?: number
  last_viewed_at?: string | null
  daily?: AdminShareDay[]
}

export async function listAdminShares(): Promise<AdminShareItem[]> {
  const { data } = await api.get('/v1/admin/shares')
  return data?.data?.items ?? []
}

export async function revokeAdminShare(shareId: string): Promise<void> {
  await api.delete(`/v1/admin/shares/${encodeURIComponent(shareId)}`)
}

export interface AdminShareBulkResult {
  requested: number
  revoked: number
  revoked_ids: string[]
  failed: { id: string; reason: string }[]
}

export async function revokeAdminShares(shareIds: string[]): Promise<AdminShareBulkResult> {
  const { data } = await api.delete('/v1/admin/shares', {
    params: { ids: shareIds.join(',') },
  })
  return data?.data ?? { requested: 0, revoked: 0, revoked_ids: [], failed: [] }
}


export interface PluginAllowlist {
  commands: string[]
  file_commands: string[]
  env_commands: string[]
  configured: boolean
}

export async function getPluginAllowlist(): Promise<PluginAllowlist> {
  const { data } = await api.get('/v1/admin/plugin-allowlist')
  return data?.data ?? { commands: [], file_commands: [], env_commands: [], configured: false }
}

export async function updatePluginAllowlist(commands: string[]): Promise<PluginAllowlist> {
  const { data } = await api.put('/v1/admin/plugin-allowlist', { commands })
  return data?.data ?? { commands: [], file_commands: [], env_commands: [], configured: false }
}


export interface AdminManagedUser {
  id: string
  email: string
  username?: string
  name: string
  nickname?: string
  role: string
  status: 'active' | 'disabled' | 'deleted' | string
  last_login_at?: string
  created_at: string
  updated_at: string
}

export async function listAdminUsers(params: { page?: number; per_page?: number } = {}) {
  const { data } = await api.get('/v1/admin/users', { params })
  return data?.data as { users: AdminManagedUser[]; total: number; page: number; per_page: number }
}

export async function createAdminUser(payload: {
  email: string
  username?: string
  nickname?: string
  role: string
  initial_password?: string
}): Promise<{ user: AdminManagedUser; initial_password: string }> {
  const { data } = await api.post('/v1/admin/users', payload)
  return data?.data
}

export async function updateAdminUser(id: string, payload: {
  email?: string
  username?: string
  name?: string
  nickname?: string
  role?: string
}): Promise<void> {
  await api.put(`/v1/admin/users/${encodeURIComponent(id)}`, payload)
}

export async function resetAdminUserPassword(id: string): Promise<AdminPasswordReset> {
  const { data } = await api.post(`/v1/admin/users/${encodeURIComponent(id)}/password/reset`)
  return data?.data
}

export async function setAdminUserDisabled(id: string, disabled: boolean): Promise<void> {
  const action = disabled ? 'disable' : 'enable'
  await api.post(`/v1/admin/users/${encodeURIComponent(id)}/${action}`)
}

export async function forceLogoutAdminUser(id: string): Promise<void> {
  await api.post(`/v1/admin/users/${encodeURIComponent(id)}/force-logout`)
}

export async function deleteAdminUser(id: string): Promise<void> {
  await api.delete(`/v1/admin/users/${encodeURIComponent(id)}`)
}


export interface AdminServiceInfo {
  listen_addr: string
  port: string
  bind_host: string
  public_base_url: string
  service_mode: boolean
  cookie_secure: boolean
  restart_required: boolean
  saved_bind_host: string
  saved_public_base_url: string
  local_addresses: string[]
  warning: string
}

export async function getServiceInfo(): Promise<AdminServiceInfo> {
  const { data } = await api.get('/v1/admin/service')
  return data?.data
}

export async function saveServiceInfo(payload: {
  bind_host?: string
  public_base_url?: string
  service_mode?: boolean
}): Promise<AdminServiceInfo> {
  const { data } = await api.put('/v1/admin/service', payload)
  return data?.data
}


export interface AdminKnowledgeInfo {
  saved: { mode?: string; service_url?: string } & Record<string, unknown>
  runtime: {
    mode?: string
    service_url?: string
    bootstrap_url?: string
    using_bootstrap?: boolean
    probe?: { ok: boolean; status_code: number; detail: string }
  } | null
  engine_available: boolean
  pending_restart: boolean
}

export async function getKnowledgeInfo(): Promise<AdminKnowledgeInfo> {
  const { data } = await api.get('/v1/admin/knowledge')
  return data?.data
}

export async function saveKnowledgeInfo(payload: {
  mode?: 'local' | 'remote'
  service_url?: string
}): Promise<AdminKnowledgeInfo> {
  const { data } = await api.put('/v1/admin/knowledge', payload)
  return data?.data
}

export async function testKnowledgeService(serviceUrl: string): Promise<{
  ok: boolean
  engine_available: boolean
  detail: string
  status_code?: number
  target?: string
}> {
  const { data } = await api.post('/v1/admin/knowledge/test', { service_url: serviceUrl })
  return data?.data
}

/**
 * 本地知识库服务（pageindex-service）的运行态。
 *
 * 后端在本机以子进程方式拉起它；`state` 是状态机，`base_url` 只在运行中有值。
 * 失败时 `reason` 一定非空（缺 Python / 缺源码 / 缺依赖会分别给不同文案）。
 */
export interface AdminLocalKnowledgeStatus {
  ok: boolean
  state: 'not_installed' | 'stopped' | 'starting' | 'running' | 'failed'
  running: boolean
  base_url: string
  port: number
  pid: number
  interpreter: string
  interpreter_source: string
  service_dir: string
  service_source: string
  reason: string
  detail: string
  started_at: string
}

export async function getLocalKnowledgeStatus(): Promise<AdminLocalKnowledgeStatus> {
  const { data } = await api.get('/v1/admin/knowledge/local/status')
  return data?.data
}

export async function startLocalKnowledge(): Promise<AdminLocalKnowledgeStatus> {
  const { data } = await api.post('/v1/admin/knowledge/local/start')
  return data?.data
}

export async function stopLocalKnowledge(): Promise<AdminLocalKnowledgeStatus> {
  const { data } = await api.post('/v1/admin/knowledge/local/stop')
  return data?.data
}


export interface AuditLogRow {
  id: string
  user_id?: string
  action?: string
  resource_type?: string
  resource_id?: string
  details?: unknown
  ip_address?: string
  created_at?: string
}

export interface AuditLogQuery {
  page?: number
  per_page?: number
  action?: string
  user_id?: string
  resource_type?: string
  from?: string
  to?: string
}

export interface AuditLogPage {
  items: AuditLogRow[]
  total: number
  page: number
  per_page: number
}

export async function listAuditLogs(query: AuditLogQuery = {}): Promise<AuditLogPage> {
  const { data } = await api.get('/v1/admin/audit-logs', { params: query })
  return data?.data
}

export async function downloadAuditLogs(query: AuditLogQuery = {}): Promise<void> {
  const res = await api.get('/v1/admin/audit-logs/export.csv', {
    params: query,
    responseType: 'blob',
  })
  const blob = new Blob([res.data], { type: 'text/csv;charset=utf-8' })
  const url = URL.createObjectURL(blob)
  const link = document.createElement('a')
  link.href = url
  link.download = 'chiron-audit.csv'
  document.body.appendChild(link)
  link.click()
  link.remove()
  setTimeout(() => URL.revokeObjectURL(url), 1000)
}


export interface AdminUserInvite {
  /** 完整可复制链接；没有可用对外地址时为空串。 */
  invite_url: string
  /** 站内路径（/invite/<token>），invite_url 为空时用它兜底。 */
  invite_path?: string
  /** 拼出 invite_url 的前缀；空串表示服务端不知道对外地址。 */
  base_url?: string
  token: string
  expires_at: string
  email_sent?: boolean
  email_note?: string
}

export async function createAdminUserInvite(id: string): Promise<AdminUserInvite> {
  const { data } = await api.post(`/v1/admin/users/${encodeURIComponent(id)}/invite`)
  return data?.data
}

export interface AdminPasswordReset {
  temporary_password: string
  must_change_password?: boolean
  /** 重置的是自己：当前会话已被吊销，需要用新口令重新登录。 */
  self?: boolean
  sessions_revoked?: boolean
}
