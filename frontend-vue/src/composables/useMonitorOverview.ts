import { onScopeDispose, ref } from 'vue'

import { getMonitorOverview, type MonitorOverview, type MonitorWindow } from '@/api/admin'


export const MONITOR_REFRESH_MS = 10_000

const HISTORY_MAX = 60

const overview = ref<MonitorOverview | null>(null)
const loading = ref(false)
const error = ref<string | null>(null)
const windowRange = ref<MonitorWindow>('15m')
const autoRefresh = ref(true)
const updatedAt = ref<string | null>(null)

const history = ref<{
  queueDepth: number[]
  redisHitRate: number[]
  llmHitRate: number[]
}>({ queueDepth: [], redisHitRate: [], llmHitRate: [] })

let timer: ReturnType<typeof setInterval> | null = null
let inFlight: Promise<void> | null = null
let consumers = 0

function pushHistory(list: number[], value: number | null | undefined) {
  if (typeof value !== 'number' || !Number.isFinite(value)) return
  list.push(value)
  if (list.length > HISTORY_MAX) list.shift()
}

function errorText(e: unknown): string {
  if (e instanceof Error && e.message) return e.message
  return String(e)
}

export function refreshMonitorOverview(): Promise<void> {
  if (inFlight) return inFlight
  loading.value = true
  inFlight = (async () => {
    try {
      const data = await getMonitorOverview(windowRange.value)
      overview.value = data
      updatedAt.value = data.generated_at
      error.value = null
      const engineStream = data.queue?.streams?.find(s => s.name === 'engine')
      pushHistory(history.value.queueDepth, engineStream?.depth)
      pushHistory(history.value.redisHitRate, data.cache?.redis?.hit_rate_percent)
      pushHistory(history.value.llmHitRate, data.cache?.llm?.hit_rate_percent)
    } catch (e) {
      error.value = errorText(e)
    } finally {
      loading.value = false
      inFlight = null
    }
  })()
  return inFlight
}

function stopTimer() {
  if (timer !== null) {
    clearInterval(timer)
    timer = null
  }
}

function startTimer() {
  if (timer !== null || !autoRefresh.value) return
  timer = setInterval(() => {
    void refreshMonitorOverview()
  }, MONITOR_REFRESH_MS)
}

export function setMonitorWindow(next: MonitorWindow): void {
  if (windowRange.value === next) return
  windowRange.value = next
  void refreshMonitorOverview()
}

export function setMonitorAutoRefresh(on: boolean): void {
  autoRefresh.value = on
  if (on) {
    startTimer()
    void refreshMonitorOverview()
  } else {
    stopTimer()
  }
}

export function resetMonitorOverviewForTest(): void {
  stopTimer()
  inFlight = null
  consumers = 0
  overview.value = null
  loading.value = false
  error.value = null
  windowRange.value = '15m'
  autoRefresh.value = true
  updatedAt.value = null
  history.value = { queueDepth: [], redisHitRate: [], llmHitRate: [] }
}

export function useMonitorOverview() {
  consumers++
  startTimer()
  if (overview.value === null && !inFlight) {
    void refreshMonitorOverview()
  }
  onScopeDispose(() => {
    consumers--
    if (consumers <= 0) {
      consumers = 0
      stopTimer()
    }
  })
  return {
    overview,
    loading,
    error,
    windowRange,
    autoRefresh,
    updatedAt,
    history,
    refresh: refreshMonitorOverview,
    setWindow: setMonitorWindow,
    setAutoRefresh: setMonitorAutoRefresh,
  }
}
