import { api } from './index'

export type BackgroundJobStatus =
  | 'running'
  | 'completed'
  | 'failed'
  | 'cancelled'
  | 'blocked'
  | 'deferred'
  | 'discarded'
  | 'unknown'

export interface BackgroundJob {
  job_id: string
  command: string
  status: BackgroundJobStatus | string
  exit_code?: number | null
  created_at?: string
  updated_at?: string
  output?: string
  output_truncated?: boolean
  error?: string
}

interface JobsEnvelope {
  jobs?: BackgroundJob[]
  count?: number
  session_id?: string
}

function unwrap<T>(payload: unknown): T | null {
  if (!payload || typeof payload !== 'object') return null
  const p = payload as { data?: unknown; success?: boolean }
  if (p.success === false) return null
  return (p.data ?? payload) as T
}

export async function listBackgroundJobs(sessionId: string, limit = 50): Promise<BackgroundJob[]> {
  const resp = await api.get('/v1/jobs', {
    params: { session_id: sessionId, limit },
  })
  const data = unwrap<JobsEnvelope>(resp.data)
  return Array.isArray(data?.jobs) ? data!.jobs : []
}

export async function getBackgroundJob(sessionId: string, jobId: string): Promise<BackgroundJob | null> {
  const resp = await api.get(`/v1/jobs/${encodeURIComponent(jobId)}`, {
    params: { session_id: sessionId },
  })
  const data = unwrap<BackgroundJob & { job_id?: string }>(resp.data)
  if (!data || typeof data !== 'object') return null
  return {
    job_id: String(data.job_id || jobId),
    command: String((data as { command?: string }).command || ''),
    status: String(data.status || 'unknown'),
    exit_code: typeof data.exit_code === 'number' ? data.exit_code : null,
    output: typeof data.output === 'string' ? data.output : '',
  }
}

export async function killBackgroundJob(sessionId: string, jobId: string): Promise<void> {
  await api.post(`/v1/jobs/${encodeURIComponent(jobId)}/kill`, null, {
    params: { session_id: sessionId },
  })
}

export function isTerminalJob(status: string): boolean {
  return ['completed', 'failed', 'cancelled', 'blocked', 'discarded'].includes(status)
}
