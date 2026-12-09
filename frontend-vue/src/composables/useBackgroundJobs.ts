import { reactive } from 'vue'

import {
  getBackgroundJob,
  isTerminalJob,
  killBackgroundJob,
  listBackgroundJobs,
  type BackgroundJob,
} from '../api/jobs'

const jobsBySession = reactive<Record<string, BackgroundJob[]>>({})
const loadingBySession = reactive<Record<string, boolean>>({})
const errorBySession = reactive<Record<string, string>>({})
const killing = reactive<Record<string, boolean>>({})
const refreshSeq = new Map<string, number>()
const refreshTimers = new Map<string, ReturnType<typeof setTimeout>>()

function sortJobs(list: BackgroundJob[]): BackgroundJob[] {
  return [...list].sort((a, b) => {
    const ta = Number(a.created_at || 0) || 0
    const tb = Number(b.created_at || 0) || 0
    if (ta !== tb) return tb - ta
    return String(b.job_id).localeCompare(String(a.job_id))
  })
}

async function refresh(sessionId: string, limit = 50): Promise<void> {
  if (!sessionId) return
  const seq = (refreshSeq.get(sessionId) || 0) + 1
  refreshSeq.set(sessionId, seq)
  loadingBySession[sessionId] = true
  try {
    const list = await listBackgroundJobs(sessionId, limit)
    if (refreshSeq.get(sessionId) !== seq) return
    const merged = new Map(list.map(j => [j.job_id, j]))
    for (const prev of jobsBySession[sessionId] || []) {
      if (!merged.has(prev.job_id) && !isTerminalJob(String(prev.status))) {
        merged.set(prev.job_id, prev)
      }
    }
    jobsBySession[sessionId] = sortJobs([...merged.values()])
    errorBySession[sessionId] = ''
  } catch (e) {
    if (refreshSeq.get(sessionId) !== seq) return
    errorBySession[sessionId] = e instanceof Error ? e.message : String(e)
  } finally {
    if (refreshSeq.get(sessionId) === seq) loadingBySession[sessionId] = false
  }
}

function scheduleRefresh(sessionId: string): void {
  if (!sessionId) return
  const prev = refreshTimers.get(sessionId)
  if (prev) clearTimeout(prev)
  refreshTimers.set(sessionId, setTimeout(() => {
    refreshTimers.delete(sessionId)
    void refresh(sessionId)
  }, 250))
}

function applyEvent(sessionId: string, raw: Record<string, unknown>): void {
  if (!sessionId) return
  if (raw.task_type && raw.task_type !== 'tool_job') return
  const jobId = String(raw.job_id || '')
  if (!jobId) return
  const status = String(raw.status || (raw.type === 'job.started' ? 'running' : 'unknown'))
  const error = typeof raw.error === 'string' ? raw.error : ''
  const list = jobsBySession[sessionId] || []
  const index = list.findIndex(j => j.job_id === jobId)
  if (index >= 0) {
    list[index] = {
      ...list[index],
      status,
      ...(error ? { error } : {}),
    }
  } else {
    list.unshift({
      job_id: jobId,
      command: '',
      status,
      output: '',
      created_at: String(Date.now() / 1000),
      updated_at: String(Date.now() / 1000),
    })
  }
  jobsBySession[sessionId] = sortJobs(list)
  scheduleRefresh(sessionId)
}

function jobsFor(sessionId: string): BackgroundJob[] {
  return jobsBySession[sessionId] || []
}

function runningCount(sessionId: string): number {
  return jobsFor(sessionId).filter(j => !isTerminalJob(String(j.status))).length
}

function isLoading(sessionId: string): boolean {
  return !!loadingBySession[sessionId]
}

function errorFor(sessionId: string): string {
  return errorBySession[sessionId] || ''
}

function isKilling(jobId: string): boolean {
  return !!killing[jobId]
}

async function kill(sessionId: string, jobId: string): Promise<void> {
  if (!sessionId || !jobId || killing[jobId]) return
  killing[jobId] = true
  try {
    await killBackgroundJob(sessionId, jobId)
    const list = jobsBySession[sessionId] || []
    const index = list.findIndex(j => j.job_id === jobId)
    if (index >= 0) list[index] = { ...list[index], status: 'cancelled' }
    jobsBySession[sessionId] = sortJobs(list)
  } finally {
    killing[jobId] = false
  }
}

async function loadFullOutput(sessionId: string, jobId: string): Promise<BackgroundJob | null> {
  return await getBackgroundJob(sessionId, jobId)
}

export function useBackgroundJobs() {
  return {
    refresh,
    applyEvent,
    jobsFor,
    runningCount,
    isLoading,
    errorFor,
    isKilling,
    kill,
    loadFullOutput,
  }
}
