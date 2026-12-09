<script setup lang="ts">
import { copyTextOrThrow } from '../../utils/clipboard'
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { Empty, Modal, Spin, Tag, Tooltip, message } from 'ant-design-vue'
import { submitAnswer, submitApproval } from '../../api'
import {
  cancelSessionSubagents,
  cancelSubagentRun,
  getSubagentRunEvents,
  listSubagentRuns,
  dispatchSubagent,
  rerunSubagentRun,
  steerSubagentRun,
  type SubagentEvent,
  type SubagentRunView,
} from '../../api/subagent'
import SubAgentApprovalCard from './SubAgentApprovalCard.vue'
import SubAgentUsage from './SubAgentUsage.vue'
import SubAgentEvents from './SubAgentEvents.vue'
import SubAgentOutput from './SubAgentOutput.vue'
import SubAgentBoard from './SubAgentBoard.vue'
import SubAgentDispatchModal from './SubAgentDispatchModal.vue'
import AskCard from './AskCard.vue'
import SubagentRunCard from '../agent/SubagentRunCard.vue'
import ToolCallCard from './ToolCallCard.vue'
import ToolResultBlock from './ToolResultBlock.vue'
import { projectSubagentOutput } from './subagentOutput'

import { useI18n } from 'vue-i18n'
import { createKeyedGuard } from '../../utils/staleGuard'
const { t } = useI18n()

const emit = defineEmits<{
  (e: 'retry-run', payload: { runId: string; text: string }): void
  (e: 'preview-artifact', path: string): void
}>()

const steerText = ref('')
const steering = ref(false)
const canSteer = computed(() => {
  const run = selectedRun.value
  return !!run && !TERMINAL_STATUSES.has(String(run.status))
})

async function sendSteer(): Promise<void> {
  const run = selectedRun.value
  const text = steerText.value.trim()
  if (!run || !text || steering.value) return
  steering.value = true
  try {
    await steerSubagentRun(run.run_id, text)
    steerText.value = ''
    void message.success(t('agent.subagent_steer_sent'))
  } catch (e) {
    void message.error(t('agent.subagent_steer_failed', { reason: describeSteerError(e) }))
  } finally {
    steering.value = false
  }
}

function describeSteerError(e: unknown): string {
  const err = e as { response?: { status?: number } }
  const status = err?.response?.status
  if (status === 409) return t('agent.subagent_steer_finished')
  if (status === 429) return t('agent.subagent_steer_queue_full')
  if (status === 503) return t('agent.subagent_steer_unavailable')
  return t('errors.request_failed_2')
}

const nowTick = ref(Date.now())
let nowTimer: ReturnType<typeof globalThis.setInterval> | null = null

const rerunning = ref<Set<string>>(new Set())

function emitRetry(run: SubagentRunView) {
  const summary = (run.summary || '').trim()
  const name = run.profile || run.run_id
  emit('retry-run', {
    runId: run.run_id,
    text: summary || t('agent.subagent_card_retry_default', { name }),
  })
}

async function rerunRun(run: SubagentRunView) {
  const runId = run.run_id
  if (!runId || rerunning.value.has(runId)) return
  rerunning.value = new Set(rerunning.value).add(runId)
  let started = ''
  try {
    const res = await rerunSubagentRun(runId)
    if (res.status === 'accepted' && res.run_id) started = res.run_id
  } catch {
  } finally {
    const next = new Set(rerunning.value)
    next.delete(runId)
    rerunning.value = next
  }
  if (!started) {
    emitRetry(run)
    void message.info(t('agent.subagent_rerun_fallback'))
    return
  }
  void message.success(t('agent.subagent_rerun_started', { run: started }))
  await loadRuns()
  void selectRun(started)
}

const props = withDefaults(defineProps<{
  sessionId?: string
  liveEvents?: SubagentEvent[]
  focusRunId?: string
  focusSeq?: number
  hideHeader?: boolean
}>(), { sessionId: '', liveEvents: () => [], focusRunId: '', focusSeq: 0, hideHeader: false })

const runs = ref<SubagentRunView[]>([])
const loading = ref(false)
const source = ref('')
const selectedRunId = ref('')
const historyEvents = ref<SubagentEvent[]>([])
const historyLoading = ref(false)
const collapsed = ref<Set<string>>(new Set())
const COST_HINT_KEY = 'chiron.subagent.costHintSeen'
const showCostHint = ref(false)

let timer: ReturnType<typeof globalThis.setInterval> | undefined

const STATUS_COLOR: Record<string, string> = {
  queued: 'default',
  running: 'processing',
  reasoning: 'processing',
  responding: 'processing',
  tool: 'processing',
  retrying: 'warning',
  completed: 'success',
  failed: 'error',
  cancelled: 'default',
}

function hiddenByAncestor(run: SubagentRunView, byId: Map<string, SubagentRunView>): boolean {
  let parentId = run.parent_run_id || ''
  let guard = 0
  while (parentId && guard++ < 20) {
    if (collapsed.value.has(parentId)) return true
    parentId = byId.get(parentId)?.parent_run_id || ''
  }
  return false
}

const liveScan = computed(() => {
  const runStates: Record<string, SubagentRunView> = {}
  const tails: Record<string, string> = {}
  const approvals: Array<{ toolCallId: string; runId: string; toolName: string; args: string; content: string }> = []
  const questions: Array<{ toolCallId: string; runId: string }> = []
  const approvalSeen = new Set<string>()
  const questionSeen = new Set<string>()

  for (const e of props.liveEvents || []) {
    const id = e?.run_id
    if (!id) continue

    const prev = runStates[id]
    const done = e.type === 'subagent.done'
    runStates[id] = {
      run_id: id,
      parent_run_id: e.parent_run_id || prev?.parent_run_id || '',
      depth: Number(e.depth ?? prev?.depth ?? 1) || 1,
      profile: e.profile || prev?.profile || '',
      status: done ? (e.status || 'done') : (prev?.status || 'running'),
      summary: done ? (e.summary ?? prev?.summary) : prev?.summary,
      usage: e.usage ?? prev?.usage,
      created_at: prev?.created_at,
    }

    if (typeof e.content === 'string' && e.content) {
      tails[id] = e.content.replace(/\s+/g, ' ').slice(-120)
    }

    if (e.type === 'subagent.approval' && e.tool_call_id && !approvalSeen.has(e.tool_call_id)) {
      approvalSeen.add(e.tool_call_id)
      approvals.push({
        toolCallId: e.tool_call_id,
        runId: id,
        toolName: e.tool_name || '',
        args: e.tool_arguments || '',
        content: e.content || '',
      })
    }

    if (e.type === 'subagent.ask' && e.tool_call_id && !questionSeen.has(e.tool_call_id)) {
      questionSeen.add(e.tool_call_id)
      questions.push({ toolCallId: e.tool_call_id, runId: id })
    }
  }
  return { runStates, tails, approvals, questions }
})

const liveRuns = computed(() => {
  const known = new Set(runs.value.map(r => r.run_id))
  return Object.values(liveScan.value.runStates).filter(r => !known.has(r.run_id))
})

const displayRuns = computed(() => {
  const apiIds = new Set(runs.value.map(r => r.run_id))
  return [...runs.value, ...liveRuns.value.filter(r => !apiIds.has(r.run_id))]
})

const liveTail = computed(() => liveScan.value.tails)

const TERMINAL_STATUSES = new Set(['completed', 'failed', 'cancelled', 'killed', 'stopped', 'lost', 'done'])

const saMode = ref<'list' | 'board'>('list')

const boardColumns = computed(() => {
  const running: SubagentRunView[] = []
  const done: SubagentRunView[] = []
  const failed: SubagentRunView[] = []
  for (const run of displayRuns.value) {
    const st = String(run.status)
    if (!TERMINAL_STATUSES.has(st)) running.push(run)
    else if (st === 'completed' || st === 'done') done.push(run)
    else failed.push(run)
  }
  return [
    { id: 'running', label: 'agent.subagent_board_running', runs: running },
    { id: 'done', label: 'agent.subagent_board_done', runs: done },
    { id: 'failed', label: 'agent.subagent_board_failed', runs: failed },
  ]
})

const hasRunning = computed(() => displayRuns.value.some(r => !TERMINAL_STATUSES.has(r.status)))

watch(
  hasRunning,
  active => {
    if (active && nowTimer === null) {
      nowTick.value = Date.now()
      nowTimer = globalThis.setInterval(() => { nowTick.value = Date.now() }, 1000)
    } else if (!active && nowTimer !== null) {
      globalThis.clearInterval(nowTimer)
      nowTimer = null
    }
  },
  { immediate: true },
)

const cancelling = ref<Set<string>>(new Set())

async function stopRun(runId: string) {
  if (cancelling.value.has(runId)) return
  cancelling.value = new Set(cancelling.value).add(runId)
  try {
    const res = await cancelSubagentRun(runId)
    if (res.status === 'lost') {
      void message.warning(t('auth.this_sub_agent_lost_contact_instance_restarted_or_exited_and_is_marked_as_lost'))
    }
  } catch {
    const next = new Set(cancelling.value)
    next.delete(runId)
    cancelling.value = next
  }
}

const showDispatch = ref(false)
const dispatchTask = ref('')
const dispatchProfile = ref('')
const dispatchAllowWrite = ref(false)
const dispatching = ref(false)

function openDispatch(): void {
  dispatchTask.value = ''
  dispatchProfile.value = ''
  dispatchAllowWrite.value = false
  showDispatch.value = true
}

async function submitDispatch(): Promise<void> {
  const task = dispatchTask.value.trim()
  if (!props.sessionId || !task || dispatching.value) return
  dispatching.value = true
  try {
    const res = await dispatchSubagent(props.sessionId, {
      task,
      profile: dispatchProfile.value.trim(),
      allowWrite: dispatchAllowWrite.value,
    })
    showDispatch.value = false
    void message.success(t('agent.subagent_dispatched', { run: res.run_id.slice(-6) }))
    await loadRuns()
    if (res.run_id) {
      saTab.value = 'output'
      void selectRun(res.run_id)
    }
  } catch (e) {
    const err = e as { response?: { status?: number } }
    void message.error(
      err?.response?.status === 404
        ? t('agent.subagent_dispatch_not_found')
        : t('agent.subagent_dispatch_failed'),
    )
  } finally {
    dispatching.value = false
  }
}

async function stopAll() {
  if (!props.sessionId) return
  try {
    await cancelSessionSubagents(props.sessionId)
    cancelling.value = new Set([
      ...cancelling.value,
      ...displayRuns.value.filter(r => !TERMINAL_STATUSES.has(r.status)).map(r => r.run_id),
    ])
  } catch {
  }
}

watch(displayRuns, (list) => {
  if (!cancelling.value.size) return
  const next = new Set([...cancelling.value].filter(id =>
    !list.some(r => r.run_id === id && TERMINAL_STATUSES.has(r.status))))
  if (next.size !== cancelling.value.size) cancelling.value = next
})


const approvalDecisions = ref<Record<string, 'approved' | 'denied'>>({})
const approvalSubmitting = ref<Set<string>>(new Set())
const approvalErrors = ref<Record<string, string>>({})

const approvalEvents = computed(() => liveScan.value.approvals)

const pendingApprovals = computed(() => {
  const terminal = new Set(
    displayRuns.value.filter(r => TERMINAL_STATUSES.has(r.status)).map(r => r.run_id),
  )
  return approvalEvents.value.filter(
    a => !approvalDecisions.value[a.toolCallId] && !terminal.has(a.runId),
  )
})

const pendingByRun = computed(() => {
  const out: Record<string, number> = {}
  for (const a of pendingApprovals.value) out[a.runId] = (out[a.runId] || 0) + 1
  for (const q of pendingQuestions.value) out[q.runId] = (out[q.runId] || 0) + 1
  return out
})


const askAnswers = ref<Record<string, string>>({})
const askSubmitting = ref<Set<string>>(new Set())
const askErrors = ref<Record<string, string>>({})

const pendingQuestions = computed(() => {
  const terminal = new Set(
    displayRuns.value.filter(r => TERMINAL_STATUSES.has(r.status)).map(r => r.run_id),
  )
  return liveScan.value.questions.filter(
    q => !askAnswers.value[q.toolCallId] && !terminal.has(q.runId),
  )
})

async function resolveAsk(toolCallId: string, answer: string) {
  const id = (toolCallId || '').trim()
  const value = (answer || '').trim()
  if (!id || !value || askSubmitting.value.has(id) || askAnswers.value[id]) return
  askSubmitting.value = new Set(askSubmitting.value).add(id)
  const errs = { ...askErrors.value }
  delete errs[id]
  askErrors.value = errs
  try {
    const ok = await submitAnswer({
      session_id: props.sessionId || '',
      tool_call_id: id,
      answer: value,
    })
    if (!ok) {
      askErrors.value = { ...askErrors.value, [id]: t('errors.answer_not_delivered_may_have_timed_out') }
      return
    }
    askAnswers.value = { ...askAnswers.value, [id]: value }
  } catch (err) {
    const detail = err instanceof Error ? err.message : String(err)
    askErrors.value = { ...askErrors.value, [id]: detail }
  } finally {
    const next = new Set(askSubmitting.value)
    next.delete(id)
    askSubmitting.value = next
  }
}


async function resolveApproval(
  a: { toolCallId: string },
  approved: boolean,
  editedArguments?: string,
) {
  const id = a.toolCallId
  if (!id || approvalSubmitting.value.has(id) || approvalDecisions.value[id]) return
  approvalSubmitting.value = new Set(approvalSubmitting.value).add(id)
  const errors = { ...approvalErrors.value }
  delete errors[id]
  approvalErrors.value = errors
  try {
    const ok = await submitApproval({
      session_id: props.sessionId || '',
      tool_call_id: id,
      approved: editedArguments ? true : approved,
      decision: editedArguments ? 'edit' : approved ? 'approve' : 'reject',
      ...(editedArguments ? { arguments: editedArguments } : {}),
    })
    if (!ok) {
      approvalErrors.value = { ...approvalErrors.value, [id]: t('errors.approval_not_effective_may_have_timed_out') }
      return
    }
    approvalDecisions.value = { ...approvalDecisions.value, [id]: approved ? 'approved' : 'denied' }
  } catch (err) {
    const detail = err instanceof Error ? err.message : String(err)
    approvalErrors.value = { ...approvalErrors.value, [id]: detail }
  } finally {
    const next = new Set(approvalSubmitting.value)
    next.delete(id)
    approvalSubmitting.value = next
  }
}

function focusApprovals(runId: string) {
  saTab.value = 'output'
  void selectRun(runId)
}

const visibleRuns = computed(() => {
  const list = displayRuns.value
  const byId = new Map(list.map(r => [r.run_id, r]))
  return list.filter(r => !hiddenByAncestor(r, byId))
})

const selectedRun = computed<SubagentRunView | null>(() => {
  const id = selectedRunId.value
  if (!id) return null
  const known = runs.value.find(r => r.run_id === id)
  if (known) return known
  const live = liveRuns.value.find(r => r.run_id === id) as SubagentRunView | undefined
  if (live) return live
  if (historyEvents.value.some(e => e.run_id === id)) {
    const last = historyEvents.value.filter(e => e.run_id === id).at(-1)
    return {
      run_id: id,
      parent_run_id: last?.parent_run_id || '',
      depth: Number(last?.depth ?? 1) || 1,
      profile: last?.profile || '',
      status: String(last?.status || 'completed'),
      summary: last?.summary,
      usage: last?.usage,
    }
  }
  return null
})

const selectedEvents = computed<SubagentEvent[]>(() => {
  const runId = selectedRunId.value
  if (!runId) return []
  const live = (props.liveEvents || []).filter(e => e.run_id === runId)
  const seen = new Set(historyEvents.value.map(e => e.id).filter(Boolean) as string[])
  return [...historyEvents.value, ...live.filter(e => !e.id || !seen.has(e.id))]
})

const droppedNote = computed(() => {
  const runId = String(selectedRunId.value || '')
  if (!runId) return ''
  const events: SubagentEvent[] = [
    ...(props.liveEvents || []),
    ...(historyEvents.value || []),
  ].filter((e) => String(e.run_id) === runId)
  for (let i = events.length - 1; i >= 0; i -= 1) {
    const d = events[i]?.dropped
    if (!d) continue
    const total = Number(d.dropped || 0) + Number(d.delivery_dropped || 0)
    if (total > 0) return String(total)
  }
  return ''
})

const OUTPUT_ROW_LIMIT = 400

const outputView = computed(() => {
  const rows = projectSubagentOutput(selectedEvents.value)
  if (rows.length <= OUTPUT_ROW_LIMIT) return { rows, hidden: 0 }
  return { rows: rows.slice(-OUTPUT_ROW_LIMIT), hidden: rows.length - OUTPUT_ROW_LIMIT }
})
const outputRows = computed(() => outputView.value.rows)
const outputHiddenRows = computed(() => outputView.value.hidden)

const outputTabs = computed(() => visibleRuns.value)

const totals = computed(() => {
  let input = 0
  let output = 0
  for (const run of runs.value) {
    input += run.usage?.input_tokens || 0
    output += run.usage?.output_tokens || 0
  }
  return { input, output }
})

const FAILURE_WINDOW_MS = 24 * 60 * 60 * 1000

const failureStats = computed(() => {
  const since = Date.now() - FAILURE_WINDOW_MS
  let total = 0
  let failed = 0
  for (const run of runs.value) {
    const ts = run.created_at ? new Date(run.created_at).getTime() : Number.NaN
    if (Number.isNaN(ts) || ts < since) continue
    total += 1
    const status = String(run.status)
    if (status === 'failed' || status === 'lost') failed += 1
  }
  const rate = total ? Math.round((failed / total) * 100) : 0
  return { total, failed, rate }
})

const budgetHitCount = computed(() => {
  const since = Date.now() - FAILURE_WINDOW_MS
  return runs.value.filter((run) => {
    const ts = run.created_at ? new Date(run.created_at).getTime() : Number.NaN
    if (!Number.isNaN(ts) && ts < since) return false
    return run.budget_exceeded === true || String(run.status) === 'partial' ||
      String(run.error || '').startsWith('budget_exceeded')
  }).length
})

const childCount = computed(() => {
  const map = new Map<string, number>()
  for (const run of runs.value) {
    const parent = run.parent_run_id || ''
    map.set(parent, (map.get(parent) || 0) + 1)
  }
  return map
})

function toggleCollapse(runId: string) {
  const next = new Set(collapsed.value)
  if (next.has(runId)) next.delete(runId)
  else next.add(runId)
  collapsed.value = next
}

const runsGuard = createKeyedGuard(() => props.sessionId || '')

async function loadRuns() {
  if (!props.sessionId) {
    runs.value = []
    return
  }
  const ticket = runsGuard.ticket(props.sessionId)
  loading.value = runs.value.length === 0
  try {
    const res = await listSubagentRuns({ sessionId: props.sessionId })
    if (!runsGuard.isValid(ticket)) return
    runs.value = res.runs
    source.value = res.source
    followActiveRun(res.runs)
  } catch {
  } finally {
    if (runsGuard.isValid(ticket)) loading.value = false
  }
}

function followActiveRun(list: SubagentRunView[]) {
  if (!list.length) {
    selectedRunId.value = ''
    return
  }
  const active = list.filter(r => !TERMINAL_STATUSES.has(String(r.status)))
  const current = selectedRunId.value
    ? list.find(r => r.run_id === selectedRunId.value)
    : undefined
  if (current && active.some(r => r.run_id === current.run_id)) return
  const fallback = list[list.length - 1]?.run_id || ''
  const target = active.length ? active[active.length - 1]?.run_id || '' : (current?.run_id || fallback)
  if (!target || target === selectedRunId.value) return
  selectedRunId.value = target
  void selectRun(target)
}

async function selectRun(runId: string) {
  selectedRunId.value = runId
  historyEvents.value = []
  historyLoading.value = true
  try {
    const res = await getSubagentRunEvents(runId)
    historyEvents.value = res.events
  } catch {
    historyEvents.value = []
  } finally {
    historyLoading.value = false
  }
}

function openRunDetails(runId: string): void {
  saTab.value = 'output'
  void selectRun(runId)
}

interface RunCrumb {
  runId: string
  label: string
  known: boolean
}

function runDisplayLabel(run: SubagentRunView): string {
  const profile = String(run.profile || '').trim()
  const short = run.run_id.length > 8 ? run.run_id.slice(-6) : run.run_id
  return profile ? `${profile} · ${short}` : `${t('agent.sub_agent')} ${short}`
}

const runBreadcrumbs = computed<RunCrumb[]>(() => {
  const current = selectedRun.value
  if (!current) return []
  const byId = new Map<string, SubagentRunView>()
  for (const run of [...displayRuns.value, ...liveRuns.value]) byId.set(run.run_id, run)
  const ancestors: RunCrumb[] = []
  const seen = new Set<string>([current.run_id])
  let parentId = current.parent_run_id || ''
  while (parentId && !seen.has(parentId) && ancestors.length < 20) {
    seen.add(parentId)
    const parent = byId.get(parentId)
    if (!parent) {
      const short = parentId.length > 8 ? parentId.slice(-6) : parentId
      ancestors.unshift({
        runId: parentId,
        label: `${t('agent.sub_agent')} ${short}`,
        known: false,
      })
      break
    }
    ancestors.unshift({ runId: parent.run_id, label: runDisplayLabel(parent), known: true })
    parentId = parent.parent_run_id || ''
  }
  return [...ancestors, { runId: current.run_id, label: runDisplayLabel(current), known: true }]
})

function goRunCrumb(crumb: RunCrumb): void {
  if (!crumb.known || crumb.runId === selectedRunId.value) return
  openRunDetails(crumb.runId)
}

function backToRunList(): void {
  selectedRunId.value = ''
  saTab.value = 'runs'
}

const tailLoaded = new Set<string>()

async function pollSelectedEvents() {
  const runId = selectedRunId.value
  if (!runId || historyLoading.value) return
  const current = displayRuns.value.find(r => r.run_id === runId)
  const status = String(current?.status || 'running')
  const terminal = TERMINAL_STATUSES.has(status)
  if (terminal && tailLoaded.has(runId)) return
  try {
    const res = await getSubagentRunEvents(runId)
    if (selectedRunId.value !== runId) return
    const seen = new Set(historyEvents.value.map(e => e.id).filter(Boolean) as string[])
    const fresh = res.events.filter(e => !e.id || !seen.has(e.id))
    if (fresh.length) historyEvents.value = [...historyEvents.value, ...fresh]
    if (terminal) tailLoaded.add(runId)
  } catch {
  }
}

function dismissCostHint() {
  showCostHint.value = false
  try {
    globalThis.localStorage?.setItem(COST_HINT_KEY, '1')
  } catch { }
}

const SA_TABS = [
  { id: 'runs', labelKey: 'chat.tabs.runs' },
  { id: 'output', labelKey: 'chat.tabs.output' },
  { id: 'usage', labelKey: 'chat.tabs.usage' },
  { id: 'artifacts', labelKey: 'chat.tabs.artifacts' },
  { id: 'events', labelKey: 'chat.tabs.events' },
] as const
const saTab = ref<(typeof SA_TABS)[number]['id']>('runs')

const artifactPaths = computed<string[]>(() => {
  const raw = (selectedRun.value as { write_paths?: string } | null)?.write_paths
  if (!raw) return []
  try {
    const parsed = JSON.parse(raw)
    return Array.isArray(parsed) ? parsed.filter((p): p is string => typeof p === 'string') : []
  } catch {
    return []
  }
})

const artifactGroups = computed(() => {
  const groups = new Map<string, string[]>()
  for (const path of artifactPaths.value) {
    const idx = path.lastIndexOf('/')
    const dir = idx > 0 ? path.slice(0, idx) : '.'
    const list = groups.get(dir) ?? []
    list.push(path)
    groups.set(dir, list)
  }
  return [...groups.entries()]
    .map(([dir, paths]) => ({ dir, paths }))
    .sort((a, b) => a.dir.localeCompare(b.dir))
})

const copiedPath = ref('')

async function copyPath(path: string) {
  try {
    await copyTextOrThrow(path)
    copiedPath.value = path
    window.setTimeout(() => {
      if (copiedPath.value === path) copiedPath.value = ''
    }, 1200)
  } catch {
  }
}

watch(() => props.liveEvents?.length || 0, (len, prev) => {
  if (!len || len === prev) return
  const latest = props.liveEvents?.[len - 1]
  if (latest && !runs.value.some(r => r.run_id === latest.run_id)) void loadRuns()
})

watch(() => props.sessionId, () => { selectedRunId.value = ''; historyEvents.value = []; void loadRuns() })

watch(
  () => [props.focusRunId, props.focusSeq] as const,
  ([id]) => {
    if (!id) return
    saTab.value = 'output'
    if (id !== selectedRunId.value) void selectRun(id)
    else void pollSelectedEvents()
  },
  { immediate: true },
)

onMounted(() => {
  try {
    showCostHint.value = globalThis.localStorage?.getItem(COST_HINT_KEY) !== '1'
  } catch { showCostHint.value = true }
  void loadRuns()
  timer = globalThis.setInterval(() => {
    void loadRuns()
    void pollSelectedEvents()
  }, 3000)
})

onBeforeUnmount(() => {
  if (timer) globalThis.clearInterval(timer)
  if (nowTimer !== null) globalThis.clearInterval(nowTimer)
})
</script>

<template>
  <div class="subagent-panel">
    <div
      v-if="showCostHint"
      class="cost-hint"
    >
      <span>{{ $t('workflow.sub_agents_consume_tokens_independently_cost_multiplies_when_multiple_subtasks_run_in_parallel') }}</span>
      <button
        type="button"
        class="cost-hint-close"
        @click="dismissCostHint"
      >
        {{ $t('common.got_it') }}
      </button>
    </div>

    <div
      v-if="!hideHeader"
      class="panel-head"
    >
      <span class="panel-title">{{ $t('agent.sub_agent') }}</span>
      <span class="panel-meta">
        {{ runs.length }} {{ $t('common.running_3') }} ↑{{ totals.input }} / ↓{{ totals.output }}
        <Tooltip
          v-if="failureStats.total"
          :title="$t('agent.subagent_failure_rate_hint', { failed: failureStats.failed, total: failureStats.total })"
        >
          <span
            class="failure-rate"
            :class="{ bad: failureStats.rate >= 30 }"
          >{{ $t('agent.subagent_failure_rate', { rate: failureStats.rate }) }}</span>
        </Tooltip>
        <Tag
          v-if="budgetHitCount"
          color="warning"
          :title="$t('agent.subagent_budget_exceeded_hint')"
        >
          {{ $t('agent.subagent_budget_exceeded') }} ×{{ budgetHitCount }}
        </Tag>
        <Tooltip :title="$t('admin.data_source_redis_runtime_cache_db_history')">
          <Tag
            v-if="source"
            :color="source === 'redis' ? 'processing' : 'default'"
            class="source-tag"
          >
            {{ source }}
          </Tag>
        </Tooltip>
      </span>
    </div>

    <nav
      class="sa-tabs"
      role="tablist"
      :aria-label="$t('agent.sub_agent_view')"
    >
      <button
        v-for="tab in SA_TABS"
        :key="tab.id"
        type="button"
        role="tab"
        class="sa-tab"
        :class="{ active: saTab === tab.id }"
        :aria-selected="saTab === tab.id"
        @click="saTab = tab.id"
      >
        {{ $t(tab.labelKey) }}
        <span
          v-if="tab.id === 'runs' && runs.length"
          class="sa-tab-count"
        >{{ runs.length }}</span>
        <span
          v-if="tab.id === 'events' && liveEvents.length"
          class="sa-tab-count"
        >{{ liveEvents.length }}</span>
      </button>
      <button
        type="button"
        class="sa-tab sa-dispatch"
        @click="openDispatch"
      >＋ {{ $t('agent.subagent_dispatch') }}</button>
      <button
        v-if="saTab === 'runs'"
        type="button"
        class="sa-tab sa-mode"
        :title="$t('agent.subagent_board_toggle')"
        @click="saMode = saMode === 'list' ? 'board' : 'list'"
      >{{ saMode === 'list' ? '▦' : '☰' }}</button>
    </nav>

    <Spin
      v-show="saTab === 'runs'"
      :spinning="loading"
    >
      <Empty
        v-if="!displayRuns.length"
        :description="$t('agent.no_sub_agent_has_run_in_this_session_yet')"
        :image="Empty.PRESENTED_IMAGE_SIMPLE"
      />
      <SubAgentBoard
        v-else-if="saMode === 'board'"
        :columns="boardColumns"
        :cancelling="cancelling"
        :rerunning="rerunning"
        @open="openRunDetails"
        @stop="stopRun"
        @rerun="rerunRun"
      />

      <div
        v-else
        class="timeline"
      >
        <div
          v-if="hasRunning"
          class="bulk-stop"
        >
          <button
            type="button"
            class="run-stop"
            @click.stop="stopAll"
          >
            {{ $t('agent.stop_all_sub_agents') }}
          </button>
        </div>
        <SubagentRunCard
          v-for="run in visibleRuns"
          :key="run.run_id"
          :run="run"
          :depth="run.depth"
          :selected="run.run_id === selectedRunId"
          :child-count="childCount.get(run.run_id) || 0"
          :collapsed="collapsed.has(run.run_id)"
          :live-tail="liveTail[run.run_id] || ''"
          :pending="pendingByRun[run.run_id] || 0"
          :cancelling="cancelling.has(run.run_id)"
          :rerunning="rerunning.has(run.run_id)"
          :now="nowTick"
          @select="openRunDetails(run.run_id)"
          @toggle="toggleCollapse(run.run_id)"
          @stop="stopRun(run.run_id)"
          @pending="focusApprovals(run.run_id)"
          @rerun="rerunRun(run)"
        />
      </div>
    </Spin>

    <SubAgentUsage
      v-show="saTab === 'usage'"
      :runs="runs"
    />

    <SubAgentEvents
      v-show="saTab === 'events'"
      :events="liveEvents"
    />

    <div
      v-show="saTab === 'artifacts'"
      class="artifacts"
    >
      <template v-if="selectedRun">
        <div
          v-if="!artifactPaths.length"
          class="sa-empty"
        >
          {{ $t('media.this_run_did_not_write_any_files') }}
        </div>
        <div
          v-for="group in artifactGroups"
          :key="group.dir"
          class="art-group"
        >
          <div class="art-dir">
            {{ group.dir }}
          </div>
          <div
            v-for="path in group.paths"
            :key="path"
            class="art-row"
          >
            <button
              type="button"
              class="art-item"
              :title="`${$t('chat.artifact_open_preview')}
${path}`"
              @click="emit('preview-artifact', path)"
            >
              {{ path.split('/').pop() }}
            </button>
            <button
              type="button"
              class="art-copy"
              :class="{ copied: copiedPath === path }"
              :title="$t('chat.workbench_copy_path')"
              :aria-label="$t('chat.workbench_copy_path')"
              @click="copyPath(path)"
            >
              {{ copiedPath === path ? '✓' : '⧉' }}
            </button>
          </div>
        </div>
      </template>
      <div
        v-else
        class="sa-empty"
      >
        {{ $t('agent.select_a_sub_agent_in_run_first') }}
      </div>
    </div>

    <SubAgentOutput
      v-show="saTab === 'output'"
      v-model:steer-text="steerText"
      :session-id="sessionId"
      :selected-run="selectedRun"
      :selected-run-id="selectedRunId"
      :output-tabs="outputTabs"
      :rows="outputRows"
      :hidden-rows="outputHiddenRows"
      :dropped-note="droppedNote"
      :breadcrumbs="runBreadcrumbs"
      :history-loading="historyLoading"
      :can-steer="canSteer"
      :steering="steering"
      :pending-by-run="pendingByRun"
      :approval-submitting="approvalSubmitting"
      :approval-decisions="approvalDecisions"
      :approval-errors="approvalErrors"
      :ask-answers="askAnswers"
      :ask-errors="askErrors"
      @select-run="selectRun"
      @back="backToRunList"
      @crumb="goRunCrumb"
      @steer="sendSteer"
      @approval="(p) => resolveApproval({ toolCallId: p.toolCallId }, p.approved, p.args)"
      @answer="(p) => resolveAsk(p.toolCallId, p.value)"
    />

    <SubAgentDispatchModal
      v-model:open="showDispatch"
      v-model:task="dispatchTask"
      v-model:profile="dispatchProfile"
      v-model:allow-write="dispatchAllowWrite"
      :dispatching="dispatching"
      @submit="submitDispatch"
    />
  </div>
</template>

<style scoped>
.subagent-panel { display: flex; flex-direction: column; gap: 10px; padding: 8px; font-size: var(--fs-sm); }

.cost-hint {
  display: flex; align-items: flex-start; gap: 8px;
  padding: 8px 10px; border-radius: var(--radius-md);
  background: var(--warning-bg, rgba(245, 158, 11, 0.12));
  color: var(--text-secondary, #595959); line-height: 1.5;
}
.cost-hint-close {
  flex: none; border: none; background: none; cursor: pointer;
  color: var(--primary-color, #1677ff); font-size: var(--fs-sm);
  transition: color var(--dur-fast) ease, background-color var(--dur-fast) ease, border-color var(--dur-fast) ease;
}
.cost-hint-close:hover { color: var(--text-primary); }

.panel-head { display: flex; align-items: center; justify-content: space-between; }
.panel-title { font-weight: var(--fw-semibold); }
.panel-meta { color: var(--text-tertiary, #8c8c8c); font-size: var(--fs-xs); display: flex; align-items: center; gap: 6px; }
.source-tag { margin: 0; }
.failure-rate { font-variant-numeric: tabular-nums; color: var(--text-tertiary, #8c8c8c); }
.failure-rate.bad { color: var(--warning); font-weight: var(--fw-medium); }

.timeline { display: flex; flex-direction: column; }
.tree-row {
  display: flex; align-items: center; gap: 6px;
  padding: 4px 8px; border-radius: var(--radius-md); cursor: pointer;
  transition: color var(--dur-fast) ease, background-color var(--dur-fast) ease, border-color var(--dur-fast) ease;
}
.tree-row:hover { background: var(--surface-2, rgba(127, 127, 127, 0.08)); }
.tree-row.active { background: var(--primary-light, var(--shadow-brand)); }
.twisty {
  width: 14px; flex: none; border: none; background: none; cursor: pointer;
  color: var(--text-tertiary, #8c8c8c); font-size: var(--fs-xs); padding: 0;
  transition: color var(--dur-fast) ease, background-color var(--dur-fast) ease, border-color var(--dur-fast) ease;
}
.twisty:hover { color: var(--text-primary); }
.twisty.placeholder { cursor: default; }
.run-profile { flex: 1; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.run-usage, .run-redacted { font-size: var(--fs-xs); color: var(--text-tertiary, #8c8c8c); }
.run-stop {
  flex: none; padding: 0 6px; line-height: 18px; cursor: pointer;
  font-size: var(--fs-xs); color: var(--text-secondary, #595959);
  background: transparent; border: var(--hairline-width) solid var(--border-color, rgba(127, 127, 127, 0.24));
  border-radius: var(--radius-sm);
  transition: color var(--dur-fast) ease, background-color var(--dur-fast) ease, border-color var(--dur-fast) ease;
}
.run-stop:hover:not(:disabled) { color: var(--error, var(--error)); border-color: var(--error, var(--error)); }
.run-stop:disabled { opacity: 0.5; cursor: default; }
.bulk-stop { display: flex; justify-content: flex-end; padding: 0 8px 6px; }

.run-tail {
  flex: 1 1 auto; min-width: 40px; max-width: 50%;
  overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
  font-size: var(--fs-xs); color: var(--text-tertiary, #8c8c8c);
}

.run-approval {
  flex: none; padding: 0 6px; line-height: 18px; cursor: pointer;
  font-size: var(--fs-xs); color: var(--warning, var(--warning));
  background: transparent; border: var(--hairline-width) solid var(--warning, var(--warning)); border-radius: var(--radius-sm);
  transition: color var(--dur-fast) ease, background-color var(--dur-fast) ease, border-color var(--dur-fast) ease;
}
.run-approval:hover { filter: brightness(0.92); }

.sa-tabs {
  display: flex; gap: 2px; margin: 8px 0 10px;
  padding: 2px; border-radius: var(--radius-lg);
  background: var(--surface-2, rgba(127, 127, 127, 0.06));
}
.sa-tab {
  flex: 1; display: inline-flex; align-items: center; justify-content: center; gap: 4px;
  padding: 4px 8px; border: none; border-radius: var(--radius-md); cursor: pointer;
  background: transparent; color: var(--text-secondary, #595959); font-size: var(--fs-xs);
  transition: color var(--dur-fast) ease, background-color var(--dur-fast) ease, border-color var(--dur-fast) ease;
}
.sa-tab:hover { color: var(--text-primary, #262626); }
.sa-tab.active {
  background: var(--bg-elevated, var(--on-solid)); color: var(--text-primary, #262626);
  font-weight: var(--fw-semibold); box-shadow: var(--shadow-xs);
}
.sa-tab-count {
  min-width: 16px; padding: 0 4px; border-radius: var(--radius-lg);
  background: var(--surface-2, rgba(127, 127, 127, 0.16));
  font-size: var(--fs-xs); font-variant-numeric: tabular-nums;
}
.sa-empty { padding: 10px 2px; color: var(--text-tertiary, #8c8c8c); font-size: var(--fs-xs); }

.artifacts { display: flex; flex-direction: column; gap: 8px; }
.art-group { display: flex; flex-direction: column; gap: 2px; }
.art-dir { color: var(--text-tertiary, #8c8c8c); font-size: var(--fs-xs); font-family: var(--font-mono); }
.art-row { display: flex; align-items: center; gap: 2px; min-width: 0; }
.art-item {
  flex: 1; min-width: 0;
  padding: 3px 6px; border: none; border-radius: var(--radius-sm); cursor: pointer;
  background: transparent; color: var(--text-secondary, #595959);
  font-size: var(--fs-xs); font-family: var(--font-mono); text-align: start;
  overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
  transition: color var(--dur-fast) ease, background-color var(--dur-fast) ease, border-color var(--dur-fast) ease;
}
.art-item:hover { background: var(--surface-2, rgba(127, 127, 127, 0.08)); color: var(--text-primary, #262626); }
.art-copy {
  flex: none; width: 20px; height: 20px; padding: 0;
  display: inline-flex; align-items: center; justify-content: center;
  border: none; border-radius: var(--radius-sm); background: transparent;
  color: var(--text-tertiary, #8c8c8c); cursor: pointer;
  font-size: var(--fs-xs); opacity: 0;
  transition: opacity var(--dur-fast) ease, color var(--dur-fast) ease, background-color var(--dur-fast) ease;
}
.art-row:hover .art-copy,
.art-copy:focus-visible { opacity: 1; }
.art-copy:hover { background: var(--surface-2, rgba(127, 127, 127, 0.08)); color: var(--text-primary, #262626); }
.art-copy.copied { color: var(--success, #16a34a); opacity: 1; }
.sa-mode { flex: none; min-width: 28px; }

.sa-dispatch { flex: none; color: var(--primary); }

</style>
