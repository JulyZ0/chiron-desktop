import { api } from './index'

export interface ResolvedValue {
  value: string
  source: 'request' | 'session' | 'default' | 'system' | 'auto' | string
}

export interface SessionRuntime {
  mode?: string
  tools_mode?: string
  model?: string
  provider?: string
  compaction?: Record<string, unknown>
  context?: Record<string, unknown>
  context_snapshot?: Record<string, unknown>
  plan_phase?: string
  updated_at?: string
  updated_by?: string
}

export interface SessionRuntimeView {
  runtime: SessionRuntime
  defaults?: Record<string, string>
  resolved?: {
    mode?: ResolvedValue
    tools_mode?: ResolvedValue
    model?: ResolvedValue
    provider?: ResolvedValue
  }
}

export interface SessionMetrics {
  source: 'redis' | 'db' | string
  totals: {
    turns?: number
    input_tokens?: number
    output_tokens?: number
    cached_tokens?: number
    cache_hits?: number
    cache_hit_rate?: number
    cost_cents?: number
  }
  throughput?: {
    ttft_ms_p50?: number
    output_tps_p50?: number
    output_tps_p95?: number
    sample_turns?: number
  }
  turns?: Array<Record<string, unknown>>
}

export async function getSessionRuntime(sessionId: string): Promise<SessionRuntimeView> {
  const res = await api.get(`/v1/sessions/${encodeURIComponent(sessionId)}/runtime`)
  return res.data?.data ?? res.data
}

export async function putSessionRuntime(
  sessionId: string,
  patch: Partial<
    Record<
      | 'mode'
      | 'tools_mode'
      | 'model'
      | 'provider'
      | 'compaction'
      | 'context'
      | 'context_snapshot',
      unknown
    >
  >,
): Promise<SessionRuntimeView> {
  const res = await api.put(`/v1/sessions/${encodeURIComponent(sessionId)}/runtime`, patch)
  return res.data?.data ?? res.data
}

export async function getSessionMetrics(sessionId: string): Promise<SessionMetrics> {
  const res = await api.get(`/v1/sessions/${encodeURIComponent(sessionId)}/metrics`)
  return res.data?.data ?? res.data
}
