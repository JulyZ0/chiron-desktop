import { api } from './index'

export interface SubagentUsage {
  input_tokens?: number
  output_tokens?: number
  steps?: number
}

export interface SubagentRunView {
  run_id: string
  parent_run_id?: string
  depth: number
  profile?: string
  status: string
  summary?: string
  usage?: SubagentUsage
  created_at?: string
  redacted_count?: number
  source?: string
  error?: string
  budget_exceeded?: boolean
}

export interface SubagentEvent {
  id?: string
  type: string
  run_id: string
  parent_run_id?: string
  depth?: number
  profile?: string
  status?: string
  content?: string
  truncated?: boolean
  usage?: SubagentUsage
  summary?: string
  tool_call_id?: string
  tool_name?: string
  tool_arguments?: string
  question?: string
  options?: string[]
  allow_free_text?: boolean
  error?: string
  dropped?: {
    dropped?: number
    delivery_dropped?: number
    pending?: number
  }
}

export interface SubagentRunsResponse {
  runs: SubagentRunView[]
  source: string
}

export interface SubagentEventsResponse {
  events: SubagentEvent[]
  source: string
}

export async function listSubagentRuns(params: {
  sessionId?: string
  parentRunId?: string
}): Promise<SubagentRunsResponse> {
  const { data } = await api.get('/v1/subagent/runs', {
    params: {
      session_id: params.sessionId || undefined,
      parent_run_id: params.parentRunId || undefined,
    },
  })
  return { runs: data?.data?.runs || [], source: data?.data?.source || 'db' }
}

export async function getSubagentRun(runId: string): Promise<SubagentRunView | null> {
  const { data } = await api.get(`/v1/subagent/runs/${encodeURIComponent(runId)}`)
  return data?.data?.run || null
}

export async function getSubagentRunEvents(runId: string, limit = 200): Promise<SubagentEventsResponse> {
  const { data } = await api.get(`/v1/subagent/runs/${encodeURIComponent(runId)}/events`, {
    params: { limit },
  })
  return { events: data?.data?.events || [], source: data?.data?.source || 'db' }
}

export async function cancelSubagentRun(runId: string): Promise<{ status: string }> {
  const { data } = await api.post(`/v1/subagent/runs/${encodeURIComponent(runId)}/cancel`)
  return { status: data?.data?.status || 'accepted' }
}

export async function cancelSessionSubagents(sessionId: string): Promise<{ status: string }> {
  const { data } = await api.post(`/v1/subagent/sessions/${encodeURIComponent(sessionId)}/cancel`)
  return { status: data?.data?.status || 'accepted' }
}

export interface SubagentRerunResult {
  status: string
  run_id: string
  rerun_of: string
  parent_run_id?: string
  depth?: number
}

export async function rerunSubagentRun(runId: string): Promise<SubagentRerunResult> {
  const { data } = await api.post(`/v1/subagent/runs/${encodeURIComponent(runId)}/rerun`)
  const d = data?.data || {}
  return {
    status: d.status || 'accepted',
    run_id: d.run_id || '',
    rerun_of: d.rerun_of || runId,
    parent_run_id: d.parent_run_id,
    depth: d.depth,
  }
}

export async function steerSubagentRun(
  runId: string,
  text: string,
): Promise<{ delivery: string }> {
  const { data } = await api.post(
    `/v1/subagent/runs/${encodeURIComponent(runId)}/steer`,
    { text },
  )
  return { delivery: data?.data?.delivery || 'shared' }
}

export async function dispatchSubagent(
  sessionId: string,
  input: { task: string; profile?: string; allowWrite?: boolean; maxTurns?: number },
): Promise<{ run_id: string }> {
  const { data } = await api.post(
    `/v1/sessions/${encodeURIComponent(sessionId)}/subagents`,
    {
      task: input.task,
      profile: input.profile || '',
      allow_write: !!input.allowWrite,
      max_turns: input.maxTurns || 10,
    },
  )
  return { run_id: String(data?.data?.run_id || '') }
}
