<script setup lang="ts">
import { copyTextOrThrow } from '../../utils/clipboard'
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  searchProjectContent,
  type ProjectContentHit,
  isImagePath,
  isPdfPath,
  listProjectFiles,
  projectFileObjectURL,
  readProjectFile,
  type ProjectFileEntry,
} from '../../api/projectFiles'
import { highlightCodeBlocks } from '../chat/codeHighlighter'
import { langOf, truncatePreview } from './previewCode'
import WorkbenchActionBar from './WorkbenchActionBar.vue'
import DeliveryDialog from './DeliveryDialog.vue'
import {
  listProjectChanges,
  commitProjectGit,
  discardProjectPaths,
  generateCommitMessage,
  listProjectBranches,
  projectBranchAction,
  readCommitDiff,
  readProjectDiff,
  readProjectLog,
  stageProjectPaths,
  unstageProjectPaths,
  listProjectGitRemotes,
  pushProjectGit,
  getProjectPullRequest,
  createProjectPullRequest,
  refreshProjectPullRequest,
  type ProjectChange,
  type ProjectChanges,
  type ProjectCommit,
  type ProjectDiff,
  type ProjectLog,
  type ProjectGitRemote,
  type PullRequestView,
} from '../../api/projectChanges'
import { listAvailableGitCredentials, type GitCredential } from '../../api/gitCredentials'
import { getShadowStatus } from '../../api'
import CheckpointTimeline from './CheckpointTimeline.vue'
import ProjectTimeline from './ProjectTimeline.vue'
import ShadowPopover from './ShadowPopover.vue'
import ProjectIsolationMenu from './ProjectIsolationMenu.vue'
import CheckpointSettingsMenu from './CheckpointSettingsMenu.vue'
import { pathKey, projectRelative } from './paths'
import { describeApiError } from '../../utils/apiError'
import { notify } from '../../utils/notify'
import { Modal } from 'ant-design-vue'
import { desktopHost } from '../../stores/device'
import { useAuthStore } from '../../stores/auth'
import { revealRequest, WORKBENCH_WIDTH_KEY } from './useWorkbench'
import { clampDockWidth, CHAT_DOCK_MIN_WIDTH, CHAT_DOCK_MAX_RATIO } from '../chat/chatLayout'
import { createKeyedGuard } from '../../utils/staleGuard'

const { t: tr } = useI18n()

const auth = useAuthStore()
const canAdmin = computed(() => auth.isAdmin)

const props = withDefaults(
  defineProps<{
    projectId?: string
    projectName?: string
    projectError?: string
    handleSide?: 'left' | 'right'
    agentWrittenPaths?: string[]
    turnWrittenPaths?: string[]
    verification?: { status: string; command?: string; exitCode?: number | null } | null
  }>(),
  { projectId: '', projectName: '', handleSide: 'right', agentWrittenPaths: () => [], turnWrittenPaths: () => [], verification: null },
)

interface ReviewItem {
  path: string
  comment: string
  lines: string[]
}

const emit = defineEmits<{
  (e: 'close'): void
  (e: 'reference', payload: { path: string; name: string }): void
  (e: 'fix-request', payload: { items: ReviewItem[] }): void
  (e: 'retry-project'): void
}>()

const MIN_WIDTH = Math.max(300, CHAT_DOCK_MIN_WIDTH)
const MAX_RATIO = CHAT_DOCK_MAX_RATIO
const DEAD_ZONE_PX = 4

const paneRef = ref<HTMLElement | null>(null)
const paneWidth = ref<number | null>(readStoredWidth())
const resizing = ref(false)

function readStoredWidth(): number | null {
  try {
    const raw = localStorage.getItem(WORKBENCH_WIDTH_KEY)
    if (!raw) return null
    const n = Number.parseInt(raw, 10)
    return Number.isFinite(n) && n > 0 ? n : null
  } catch {
    return null
  }
}

function persistWidth() {
  try {
    if (paneWidth.value) localStorage.setItem(WORKBENCH_WIDTH_KEY, String(paneWidth.value))
    else localStorage.removeItem(WORKBENCH_WIDTH_KEY)
  } catch {
  }
}

function clampWidth(next: number): number {
  return clampDockWidth({
    next,
    pane: paneRef.value,
    minWidth: MIN_WIDTH,
    maxRatio: MAX_RATIO,
  })
}

let pressing = false
let startX = 0
let startWidth = 0

function onResizeStart(e: PointerEvent) {
  const el = paneRef.value
  if (!el) return
  pressing = true
  resizing.value = false
  startX = e.clientX
  startWidth = el.getBoundingClientRect().width
  ;(e.currentTarget as HTMLElement).setPointerCapture?.(e.pointerId)
}

function onResizeMove(e: PointerEvent) {
  if (!pressing) return
  const dx = e.clientX - startX
  if (!resizing.value) {
    if (Math.abs(dx) < DEAD_ZONE_PX) return
    resizing.value = true
    window.addEventListener('keydown', onResizeEscape, true)
  }
  const signed = props.handleSide === 'left' ? -dx : dx
  paneWidth.value = clampWidth(startWidth + signed)
}

function onResizeEnd(e: PointerEvent) {
  pressing = false
  ;(e.currentTarget as HTMLElement).releasePointerCapture?.(e.pointerId)
  if (!resizing.value) return
  resizing.value = false
  window.removeEventListener('keydown', onResizeEscape, true)
  persistWidth()
}

function onResizeEscape(e: KeyboardEvent) {
  if (e.key !== 'Escape' || !resizing.value) return
  resizing.value = false
  pressing = false
  paneWidth.value = readStoredWidth()
  window.removeEventListener('keydown', onResizeEscape, true)
}

function onResizeKey(e: KeyboardEvent) {
  if (e.key !== 'ArrowLeft' && e.key !== 'ArrowRight') return
  e.preventDefault()
  const base = paneWidth.value ?? paneRef.value?.getBoundingClientRect().width ?? MIN_WIDTH
  const step = props.handleSide === 'left' ? -16 : 16
  const next = clampWidth(base + (e.key === 'ArrowLeft' ? -step : step))
  paneWidth.value = next
  persistWidth()
}

function resetWidth() {
  paneWidth.value = null
  persistWidth()
}

const paneStyle = computed(() =>
  paneWidth.value ? { width: `${paneWidth.value}px`, flex: '0 0 auto' } : {},
)
onBeforeUnmount(() => window.removeEventListener('keydown', onResizeEscape, true))

const rootPath = ref('')
const childrenOf = ref<Record<string, ProjectFileEntry[]>>({})
const expanded = ref<Set<string>>(new Set())
const loadingDirs = ref<Set<string>>(new Set())
const treeError = ref('')
let treeGeneration = 0
const truncatedDirs = ref<Set<string>>(new Set())
const showHidden = ref(false)
const showShadow = ref(false)
const shadowView = ref(false)
const shadowAvailable = ref(false)

interface Row {
  entry: ProjectFileEntry
  depth: number
}
const rows = computed<Row[]>(() => {
  const out: Row[] = []
  const walk = (prefix: string, depth: number) => {
    for (const entry of childrenOf.value[prefix] ?? []) {
      out.push({ entry, depth })
      if (entry.type === 'dir' && expanded.value.has(entry.path)) walk(entry.path, depth + 1)
    }
  }
  walk('', 0)
  return out
})

const truncatedVisible = computed(() => {
  if (truncatedDirs.value.has('')) return true
  return rows.value.some(
    r => r.entry.type === 'dir' && expanded.value.has(r.entry.path) && truncatedDirs.value.has(r.entry.path),
  )
})

const selected = ref<ProjectFileEntry | null>(null)

const activeTab = ref<'files' | 'changes' | 'artifacts' | 'timeline'>('files')
type TimelineView = 'merged' | 'checkpoints' | 'history'
const timelineView = ref<TimelineView>('merged')
const projectTimelineRef = ref<InstanceType<typeof ProjectTimeline> | null>(null)
type TabKey = 'files' | 'changes' | 'artifacts' | 'timeline'
const changesLoading = ref(false)
const changesError = ref('')
const changesData = ref<ProjectChanges | null>(null)

const agentKeys = computed<Set<string>>(() => {
  const out = new Set<string>()
  for (const raw of props.agentWrittenPaths ?? []) {
    const { rel, inside } = projectRelative(raw, rootPath.value)
    if (inside && rel) out.add(pathKey(rel))
  }
  return out
})

interface ChangeRow {
  path: string
  oldPath?: string
  status: string
  insertions?: number
  deletions?: number
  agentTouched: boolean
  agentOnly: boolean
  staged: boolean
  unstaged: boolean
}

const changeRows = computed<ChangeRow[]>(() => {
  const agent = agentKeys.value
  const rows: ChangeRow[] = []
  const seen = new Set<string>()

  for (const c of changesData.value?.changes ?? []) {
    const key = pathKey(c.path)
    seen.add(key)
    rows.push({
      path: c.path,
      oldPath: c.old_path,
      status: c.status,
      insertions: c.insertions,
      deletions: c.deletions,
      agentTouched: agent.has(key),
      agentOnly: false,
      staged: c.staged,
      unstaged: c.unstaged,
    })
  }

  for (const raw of props.agentWrittenPaths ?? []) {
    const { rel, inside } = projectRelative(raw, rootPath.value)
    if (!inside || !rel) continue
    const key = pathKey(rel)
    if (seen.has(key)) continue
    seen.add(key)
    rows.push({
      path: rel,
      status: '',
      agentTouched: true,
      agentOnly: true,
      staged: false,
      unstaged: false,
    })
  }
  return rows
})

const changeCount = computed(() => {
  const data = changesData.value
  if (!data?.repo) return 0
  return changeRows.value.filter(r => !r.agentOnly).length
})

const turnRows = computed<ChangeRow[]>(() => {
  const gitRows = new Map(changeRows.value.map(r => [pathKey(r.path), r]))
  const out: ChangeRow[] = []
  const seen = new Set<string>()
  for (const raw of props.turnWrittenPaths ?? []) {
    const { rel, inside } = projectRelative(raw, rootPath.value)
    if (!inside || !rel) continue
    const key = pathKey(rel)
    if (seen.has(key)) continue
    seen.add(key)
    const matched = gitRows.get(key)
    out.push({
      path: rel,
      status: matched?.status || '',
      insertions: matched?.insertions,
      deletions: matched?.deletions,
      agentTouched: true,
      agentOnly: matched?.agentOnly ?? false,
      staged: matched?.staged ?? false,
      unstaged: matched?.unstaged ?? false,
    })
  }
  return out
})

const artifactRows = computed<ChangeRow[]>(() => {
  const out: ChangeRow[] = []
  const seen = new Set<string>()
  for (const raw of [...(props.turnWrittenPaths ?? []), ...(props.agentWrittenPaths ?? [])]) {
    const { rel, inside } = projectRelative(raw, rootPath.value)
    if (!inside || !rel) continue
    const key = pathKey(rel)
    if (seen.has(key)) continue
    seen.add(key)
    out.push({
      path: rel,
      status: '',
      agentTouched: true,
      agentOnly: true,
      staged: false,
      unstaged: false,
    })
  }
  return out.sort((a, b) => a.path.localeCompare(b.path))
})

async function openArtifact(row: ChangeRow) {
  await revealPath(row.path)
}

const changesGuard = createKeyedGuard(() => String(props.projectId || ''))
const previewGuard = createKeyedGuard(
  () => `${props.projectId || ''}\u0000${String(selected.value?.path || '')}`,
)

async function loadChanges() {
  if (!props.projectId || changesLoading.value) return
  const ticket = changesGuard.ticket(String(props.projectId || ''))
  changesLoading.value = true
  changesError.value = ''
  try {
    const fetched = await listProjectChanges(props.projectId)
    if (!changesGuard.isValid(ticket)) return
    changesData.value = fetched
  } catch (e) {
    changesError.value = describeApiError(e)
  } finally {
    if (changesGuard.isValid(ticket)) changesLoading.value = false
  }
}

const indexBusy = ref(false)
function applyChanges(next: ProjectChanges): void {
  changesData.value = next
  changesError.value = ''
}

async function toggleStage(row: ChangeRow): Promise<void> {
  if (!props.projectId || row.agentOnly || indexBusy.value) return
  indexBusy.value = true
  try {
    const next = row.staged
      ? await unstageProjectPaths(props.projectId, { paths: [row.path] })
      : await stageProjectPaths(props.projectId, { paths: [row.path] })
    applyChanges(next)
  } catch (e) {
    notify.error(describeApiError(e))
  } finally {
    indexBusy.value = false
  }
}

async function stageAllChanges(stage: boolean): Promise<void> {
  if (!props.projectId || indexBusy.value) return
  indexBusy.value = true
  try {
    const next = stage
      ? await stageProjectPaths(props.projectId, { all: true })
      : await unstageProjectPaths(props.projectId, { all: true })
    applyChanges(next)
  } catch (e) {
    notify.error(describeApiError(e))
  } finally {
    indexBusy.value = false
  }
}

const stagedCount = computed(() => changeRows.value.filter(r => !r.agentOnly && r.staged).length)
const stageableCount = computed(() => changeRows.value.filter(r => !r.agentOnly).length)

const commitMessage = ref('')
const commitBusy = ref(false)
const commitMessageBusy = ref(false)

async function generateCommitMessageDraft() {
  if (!props.projectId || commitMessageBusy.value || !stagedCount.value) return
  const run = async () => {
    commitMessageBusy.value = true
    try {
      const generated = await generateCommitMessage(props.projectId as string)
      const text = [generated.subject, generated.body].filter((x) => x && x.trim()).join('\n\n')
      if (!text) {
        notify.warning(tr('chat.workbench_commit_message_empty'))
        return
      }
      commitMessage.value = text
      notify.success(tr('chat.workbench_commit_message_generated'))
    } catch (e) {
      notify.error(describeApiError(e))
    } finally {
      commitMessageBusy.value = false
    }
  }
  if (commitMessage.value.trim()) {
    Modal.confirm({
      title: tr('chat.workbench_commit_message_overwrite_title'),
      content: tr('chat.workbench_commit_message_overwrite_body'),
      okText: tr('common.confirm'),
      cancelText: tr('common.cancel'),
      onOk: () => { void run() },
    })
    return
  }
  await run()
}

const commitSubjectLength = computed(() => {
  const firstLine = commitMessage.value.split('\n', 1)[0] ?? ''
  return firstLine.length
})
const commitSubjectTooLong = computed(() => commitSubjectLength.value > 72)
const deliveryRemotes = ref<ProjectGitRemote[]>([])
const deliveryRemote = ref('')
const deliveryCredentials = ref<GitCredential[]>([])
const deliveryCredentialId = ref('')
const deliveryBusy = ref(false)
const deliveryError = ref('')
const deliveryPR = ref<PullRequestView | null>(null)
const deliveryPRBase = ref('')
const deliveryPRTitle = ref('')
const deliveryPRBody = ref('')
const deliveryPRStatus = ref('')
const deliveryPRChecks = ref('')

const selectedRemote = computed(() => deliveryRemotes.value.find(r => r.name === deliveryRemote.value) || null)

const pushModalOpen = ref(false)
async function openPushDialog() {
  if (!props.projectId) return
  pushModalOpen.value = true
  if (!deliveryRemotes.value.length) await loadDelivery()
}

async function loadDelivery() {
  if (!props.projectId) return
  deliveryError.value = ''
  try {
    const remotes = await listProjectGitRemotes(props.projectId)
    deliveryRemotes.value = remotes.filter(r => r.scheme === 'https' || r.scheme === 'ssh')
    if (!deliveryRemotes.value.some(r => r.name === deliveryRemote.value)) {
      deliveryRemote.value = deliveryRemotes.value[0]?.name || ''
    }
    await loadDeliveryCredentials()
    await loadDeliveryPR()
  } catch (e) {
    deliveryError.value = describeApiError(e)
  }
}

async function loadDeliveryCredentials() {
  if (!props.projectId) return
  const host = selectedRemote.value?.host || undefined
  deliveryCredentials.value = await listAvailableGitCredentials({ project_id: props.projectId, host })
  if (!deliveryCredentials.value.some(c => c.id === deliveryCredentialId.value)) {
    deliveryCredentialId.value = deliveryCredentials.value[0]?.id || ''
  }
}

async function loadDeliveryPR() {
  if (!props.projectId || !deliveryRemote.value) return
  try {
    const pr = await getProjectPullRequest(props.projectId, { remote: deliveryRemote.value })
    deliveryPR.value = pr
    deliveryPRBase.value = pr.base
    deliveryPRTitle.value = pr.title
    deliveryPRBody.value = pr.body
  } catch {
  }
}

async function onDeliveryRemoteChange() {
  try {
    await loadDeliveryCredentials()
    await loadDeliveryPR()
  } catch (e) {
    deliveryError.value = describeApiError(e)
  }
}

async function pushCurrentBranch() {
  if (!props.projectId || !deliveryCredentialId.value || deliveryBusy.value) return
  deliveryBusy.value = true
  deliveryError.value = ''
  try {
    const result = await pushProjectGit(props.projectId, {
      remote: deliveryRemote.value,
      credential_id: deliveryCredentialId.value,
    })
    notify.success(tr('chat.workbench_delivery_pushed', { branch: result.branch || '—' }))
    pushModalOpen.value = false
    await loadHistory()
    await loadChanges()
    await loadDeliveryPR()
  } catch (e) {
    deliveryError.value = describeApiError(e)
  } finally {
    deliveryBusy.value = false
  }
}

async function submitPullRequest() {
  if (!props.projectId || deliveryBusy.value) return
  deliveryBusy.value = true
  deliveryError.value = ''
  try {
    const pr = await createProjectPullRequest(props.projectId, {
      remote: deliveryRemote.value,
      base: deliveryPRBase.value,
      title: deliveryPRTitle.value,
      body: deliveryPRBody.value,
      credential_id: deliveryCredentialId.value || undefined,
    })
    deliveryPR.value = pr
    deliveryPRStatus.value = pr.state || ''
    deliveryPRChecks.value = ''
    if (pr.created) notify.success(tr('chat.workbench_delivery_pr_created'))
  } catch (e) {
    deliveryError.value = describeApiError(e)
  } finally {
    deliveryBusy.value = false
  }
}

async function refreshPRStatus() {
  if (!props.projectId || !deliveryCredentialId.value || deliveryBusy.value) return
  deliveryBusy.value = true
  deliveryError.value = ''
  try {
    const status = await refreshProjectPullRequest(props.projectId, {
      credential_id: deliveryCredentialId.value,
      remote: deliveryRemote.value,
    })
    deliveryPRStatus.value = status.state
    deliveryPRChecks.value = status.checks_state
    if (deliveryPR.value) {
      deliveryPR.value = { ...deliveryPR.value, state: status.state, pr_url: status.url || deliveryPR.value.pr_url }
    }
    await loadDeliveryPR()
  } catch (e) {
    deliveryError.value = describeApiError(e)
  } finally {
    deliveryBusy.value = false
  }
}

async function copyPRLink() {
  const link = deliveryPR.value?.pr_url || deliveryPR.value?.compare_url || ''
  if (!link) return
  try {
    await copyTextOrThrow(link)
    notify.success(tr('chat.workbench_delivery_copied'))
  } catch (e) {
    notify.error((e as Error)?.message || String(e))
  }
}


async function commitStagedChanges(): Promise<void> {
  const message = commitMessage.value.trim()
  if (!props.projectId || commitBusy.value || !stagedCount.value) return
  if (!message) {
    notify.info(tr('chat.workbench_commit_message_required'))
    return
  }
  commitBusy.value = true
  try {
    const result = await commitProjectGit(props.projectId, message)
    applyChanges(result.changes)
    commitMessage.value = ''
    notify.success(tr('chat.workbench_commit_done', { sha: result.sha || '—' }))
    if (diffRow.value) await loadDiff(diffRow.value)
  } catch (e) {
    notify.error(describeApiError(e))
  } finally {
    commitBusy.value = false
  }
}

const discardBusy = ref(false)

function canDiscardRow(row: ChangeRow | null): boolean {
  return !!row && !row.agentOnly && row.unstaged && row.status !== '?'
}

async function discardCurrentDiff(): Promise<void> {
  const row = diffRow.value
  if (!props.projectId || !row || discardBusy.value || !canDiscardRow(row)) return
  Modal.confirm({
    title: tr('chat.workbench_discard_title'),
    content: tr('chat.workbench_discard_body', { path: row.path }),
    okText: tr('chat.workbench_discard_action'),
    okType: 'danger',
    cancelText: tr('common.cancel'),
    onOk: async () => {
      discardBusy.value = true
      try {
        const next = await discardProjectPaths(props.projectId as string, [row.path])
        applyChanges(next)
        notify.success(tr('chat.workbench_discard_done'))
        if (diffRow.value) await loadDiff(diffRow.value)
      } catch (e) {
        notify.error(describeApiError(e))
      } finally {
        discardBusy.value = false
      }
    },
  })
}

const branchList = ref<string[]>([])
const branchCurrent = ref('')
const branchesLoading = ref(false)
const branchBusy = ref(false)
const newBranchName = ref('')

async function loadBranches(): Promise<void> {
  if (!props.projectId || branchesLoading.value) return
  branchesLoading.value = true
  try {
    const result = await listProjectBranches(props.projectId)
    branchList.value = result.branches
    branchCurrent.value = result.current
  } catch (e) {
    notify.error(describeApiError(e))
  } finally {
    branchesLoading.value = false
  }
}

async function switchBranch(event: Event): Promise<void> {
  const select = event.target as HTMLSelectElement
  const name = select.value
  if (!props.projectId || !name || name === branchCurrent.value || branchBusy.value) return
  branchBusy.value = true
  try {
    const result = await projectBranchAction(props.projectId, { action: 'switch', name })
    branchList.value = result.branches
    branchCurrent.value = result.current
    notify.success(tr('chat.workbench_branch_switched', { name: result.current || name }))
    await loadHistory()
    await loadChanges()
  } catch (e) {
    notify.error(describeApiError(e))
    select.value = branchCurrent.value
  } finally {
    branchBusy.value = false
  }
}

async function createBranch(): Promise<void> {
  const name = newBranchName.value.trim()
  if (!props.projectId || !name || branchBusy.value) return
  branchBusy.value = true
  try {
    const result = await projectBranchAction(props.projectId, { action: 'create', name })
    branchList.value = result.branches
    newBranchName.value = ''
    notify.success(tr('chat.workbench_branch_created', { name }))
  } catch (e) {
    notify.error(describeApiError(e))
  } finally {
    branchBusy.value = false
  }
}

async function openChange(row: ChangeRow) {
  await loadDiff(row)
}

const diffRow = ref<ChangeRow | null>(null)
const diffData = ref<ProjectDiff | null>(null)
const diffLoading = ref(false)
const diffError = ref('')
const diffGuard = createKeyedGuard(
  () => `${props.projectId || ''}\u0000${diffRow.value?.path || ''}`,
)

interface DiffLine {
  text: string
  cls: '' | 'add' | 'del' | 'hunk' | 'meta'
}
function toDiffLines(text: string): DiffLine[] {
  if (!text) return []
  return text.split('\n').map((line) => {
    if (line.startsWith('@@')) return { text: line, cls: 'hunk' }
    if (
      line.startsWith('diff ')
      || line.startsWith('index ')
      || line.startsWith('--- ')
      || line.startsWith('+++ ')
      || line.startsWith('\\ No newline')
      || line.startsWith('old mode ')
      || line.startsWith('new mode ')
      || line.startsWith('similarity index ')
      || line.startsWith('rename ')
    ) {
      return { text: line, cls: 'meta' }
    }
    if (line.startsWith('+')) return { text: line, cls: 'add' }
    if (line.startsWith('-')) return { text: line, cls: 'del' }
    return { text: line, cls: '' }
  })
}

const diffLines = computed<DiffLine[]>(() => toDiffLines(diffData.value?.diff ?? ''))

const selectedDiffLines = ref<Set<number>>(new Set())
const diffCommentOpen = ref(false)
const diffCommentText = ref('')
let diffSelectAnchor: number | null = null
const reviewTray = ref<ReviewItem[]>([])

function diffLineSelectable(line: DiffLine | undefined): boolean {
  return !!line && line.cls !== 'meta' && line.cls !== 'hunk'
}

function toggleDiffLine(index: number, event?: MouseEvent | KeyboardEvent): void {
  if (!diffLineSelectable(diffLines.value[index])) return
  const next = new Set(selectedDiffLines.value)
  if (event?.shiftKey && diffSelectAnchor !== null) {
    const from = Math.min(diffSelectAnchor, index)
    const to = Math.max(diffSelectAnchor, index)
    for (let i = from; i <= to; i++) {
      if (diffLineSelectable(diffLines.value[i])) next.add(i)
    }
  } else if (next.has(index)) {
    next.delete(index)
  } else {
    next.add(index)
  }
  diffSelectAnchor = index
  selectedDiffLines.value = next
}

function clearDiffSelection(): void {
  selectedDiffLines.value = new Set()
  diffSelectAnchor = null
  diffCommentOpen.value = false
  diffCommentText.value = ''
}

const selectedDiffCount = computed(() => selectedDiffLines.value.size)

function addDiffCommentToTray(): void {
  const row = diffRow.value
  const comment = diffCommentText.value.trim()
  if (!row || !comment || !selectedDiffCount.value) return
  const lines = [...selectedDiffLines.value]
    .sort((a, b) => a - b)
    .slice(0, 40)
    .map(i => diffLines.value[i]?.text ?? '')
  reviewTray.value = [...reviewTray.value, { path: row.path, comment, lines }]
  clearDiffSelection()
}

function removeReviewItem(index: number): void {
  reviewTray.value = reviewTray.value.filter((_, i) => i !== index)
}

function clearReviewTray(): void {
  reviewTray.value = []
}

function sendReviewTray(): void {
  if (!reviewTray.value.length) return
  emit('fix-request', { items: reviewTray.value.slice() })
  reviewTray.value = []
}

const verificationBadge = computed(() => {
  const v = props.verification
  if (!v) return null
  const command = String(v.command || '')
  if (v.status === 'passed') {
    return { tone: 'ok', text: tr('chat.workbench_verify_passed'), title: command }
  }
  if (v.status === 'failed') {
    const code = v.exitCode === null || v.exitCode === undefined ? '' : ` (exit ${v.exitCode})`
    return { tone: 'warn', text: tr('chat.workbench_verify_failed'), title: command + code }
  }
  if (v.status === 'unverified') {
    return { tone: 'warn', text: tr('chat.workbench_verify_unverified'), title: '' }
  }
  return null
})

async function loadDiff(row: ChangeRow) {
  diffRow.value = row
  diffData.value = null
  diffError.value = ''
  clearDiffSelection()
  if (!props.projectId || row.agentOnly) return
  diffLoading.value = true
  const ticket = diffGuard.ticket(`${props.projectId}\u0000${row.path}`)
  try {
    const fetched = await readProjectDiff(props.projectId, row.path)
    if (!diffGuard.isValid(ticket)) return
    diffData.value = fetched
  } catch (e) {
    if (diffGuard.isValid(ticket)) diffError.value = describeApiError(e)
  } finally {
    if (diffGuard.isValid(ticket)) diffLoading.value = false
  }
}

const historyLoading = ref(false)
const historyError = ref('')
const historyData = ref<ProjectLog | null>(null)
const historyGuard = createKeyedGuard(() => String(props.projectId || ''))
const selectedCommit = ref<ProjectCommit | null>(null)
const commitDiff = ref<ProjectDiff | null>(null)
const commitDiffLoading = ref(false)
const commitDiffError = ref('')

const commitDiffLines = computed<DiffLine[]>(() => toDiffLines(commitDiff.value?.diff ?? ''))

async function loadHistory() {
  if (!props.projectId || historyLoading.value) return
  const ticket = historyGuard.ticket(String(props.projectId || ''))
  historyLoading.value = true
  historyError.value = ''
  try {
    const fetched = await readProjectLog(props.projectId)
    if (!historyGuard.isValid(ticket)) return
    historyData.value = fetched
    if (fetched.repo) void loadDelivery()
  } catch (e) {
    historyError.value = describeApiError(e)
  } finally {
    if (historyGuard.isValid(ticket)) historyLoading.value = false
  }
}

async function openCommit(commit: ProjectCommit) {
  if (!props.projectId) return
  selectedCommit.value = commit
  commitDiff.value = null
  commitDiffError.value = ''
  commitDiffLoading.value = true
  try {
    const fetched = await readCommitDiff(props.projectId, commit.sha)
    commitDiff.value = fetched
  } catch (e) {
    commitDiffError.value = describeApiError(e)
  } finally {
    commitDiffLoading.value = false
  }
}

const contentQuery = ref('')
const contentHits = ref<ProjectContentHit[]>([])
const contentSearching = ref(false)
const contentError = ref('')
const contentUnsupported = ref(false)
const contentTruncated = ref(false)
const contentGuard = createKeyedGuard(() => String(props.projectId || ''))

async function runContentSearch() {
  const q = contentQuery.value.trim()
  contentError.value = ''
  contentHits.value = []
  contentUnsupported.value = false
  contentTruncated.value = false
  if (!props.projectId || !q) return
  const ticket = contentGuard.ticket(String(props.projectId || ''))
  contentSearching.value = true
  try {
    const res = await searchProjectContent(props.projectId, q, 50)
    if (!contentGuard.isValid(ticket)) return
    contentHits.value = res.files
    contentUnsupported.value = res.unsupported
    contentTruncated.value = res.truncated
  } catch (e) {
    if (contentGuard.isValid(ticket)) contentError.value = describeApiError(e)
  } finally {
    if (contentGuard.isValid(ticket)) contentSearching.value = false
  }
}

async function openContentHit(hit: ProjectContentHit) {
  await revealPath(hit.path)
  await nextTick()
  const lines = previewHost.value?.querySelectorAll('.code-line')
  const el = lines?.[hit.line - 1] as HTMLElement | undefined
  if (!el) return
  el.classList.add('line-focus')
  el.scrollIntoView({ block: 'center' })
  setTimeout(() => el.classList.remove('line-focus'), 1600)
}

function clearContentSearch() {
  contentQuery.value = ''
  contentHits.value = []
  contentError.value = ''
  contentUnsupported.value = false
  contentTruncated.value = false
}

function closeCommitDiff() {
  selectedCommit.value = null
  commitDiff.value = null
  commitDiffError.value = ''
}

function closeDiff() {
  diffRow.value = null
  diffData.value = null
  diffError.value = ''
  diffLoading.value = false
  clearDiffSelection()
}

async function refreshDiff() {
  if (!diffRow.value || diffRow.value.agentOnly) return
  if (activeTab.value === 'changes') void loadChanges()
  await loadDiff(diffRow.value)
}

async function openDiffInTree() {
  const row = diffRow.value
  if (!row) return
  activeTab.value = 'files'
  await revealPath(row.path)
}


async function loadDir(path: string) {
  if (!props.projectId) return
  if (loadingDirs.value.has(path)) return
  const generation = treeGeneration
  const projectId = props.projectId
  loadingDirs.value = new Set(loadingDirs.value).add(path)
  try {
    const listing = await listProjectFiles(projectId, path, {
      hidden: showHidden.value,
      shadow: showShadow.value,
    })
    if (generation !== treeGeneration) return
    rootPath.value = listing.root || rootPath.value
    shadowView.value = !!listing.shadow
    childrenOf.value = { ...childrenOf.value, [path]: listing.entries }
    const nextTrunc = new Set(truncatedDirs.value)
    if (listing.truncated) nextTrunc.add(path)
    else nextTrunc.delete(path)
    truncatedDirs.value = nextTrunc
    treeError.value = ''
  } catch (e) {
    treeError.value = describeApiError(e)
  } finally {
    const next = new Set(loadingDirs.value)
    next.delete(path)
    loadingDirs.value = next
  }
}

function toggleDir(entry: ProjectFileEntry) {
  const next = new Set(expanded.value)
  if (next.has(entry.path)) {
    next.delete(entry.path)
  } else {
    next.add(entry.path)
    if (!childrenOf.value[entry.path]) void loadDir(entry.path)
  }
  expanded.value = next
}

function reload() {
  treeGeneration += 1
  childrenOf.value = {}
  expanded.value = new Set()
  loadingDirs.value = new Set()
  truncatedDirs.value = new Set()
  treeError.value = ''
  selected.value = null
  changesData.value = null
  changesError.value = ''
  historyData.value = null
  historyError.value = ''
  closeCommitDiff()
  closeDiff()
  void loadDir('')
  if (activeTab.value === 'changes') void loadChanges()
}

function selectTab(tab: TabKey, view?: TimelineView) {
  if (tab === 'timeline') {
    if (view) timelineView.value = view
    if (timelineView.value === 'history') {
      if (!historyData.value && !historyLoading.value) void loadHistory()
      void loadBranches()
    }
  }
  activeTab.value = tab
  if (tab === 'changes' && !changesData.value && !changesLoading.value) void loadChanges()
}

function selectTimelineView(view: TimelineView) {
  timelineView.value = view
  if (activeTab.value !== 'timeline') {
    selectTab('timeline', view)
    return
  }
  if (view === 'history') {
    if (!historyData.value && !historyLoading.value) void loadHistory()
    void loadBranches()
  }
}

function onCheckpointRestored() {
  changesData.value = null
  changesError.value = ''
  reload()
  void projectTimelineRef.value?.reload()
}

watch(
  () => [props.projectId, showHidden.value, showShadow.value] as const,
  () => reload(),
  { immediate: true },
)

watch(
  () => props.projectId,
  async (id) => {
    shadowAvailable.value = false
    if (!id) return
    try {
      const status = await getShadowStatus(id)
      shadowAvailable.value = status.state === 'ready' || status.state === 'dirty'
    } catch {
      shadowAvailable.value = false
    }
  },
  { immediate: true },
)

defineExpose({ reload, refreshDiff })

const previewChunks = ref<string[]>([])
const previewChunkStarts = ref<number[]>([])
const previewChunkLines = ref<number[]>([])
const previewShownLines = ref(0)
const previewBinary = ref(false)
const previewLoading = ref(false)
const previewError = ref('')
const activeObjectURL = ref('')

function revokePreviewURL() {
  if (activeObjectURL.value) {
    URL.revokeObjectURL(activeObjectURL.value)
    activeObjectURL.value = ''
  }
}

function clearPreview() {
  revokePreviewURL()
  previewChunks.value = []
  previewChunkStarts.value = []
  previewChunkLines.value = []
  previewShownLines.value = 0
  previewBinary.value = false
  previewError.value = ''
  previewLang.value = ''
  previewTruncatedLines.value = 0
  previewOffset.value = 0
  previewTotalLines.value = 0
}

const previewLang = ref('')
const previewTruncatedLines = ref(0)
const previewOffset = ref(0)
const previewTotalLines = ref(0)
const previewLoadingMore = ref(false)
const previewHost = ref<HTMLElement | null>(null)

async function enhancePreview() {
  await nextTick()
  const host = previewHost.value
  if (host) await highlightCodeBlocks(host)
}

async function loadMorePreview() {
  const entry = selected.value
  if (!props.projectId || !entry || previewLoadingMore.value) return
  previewLoadingMore.value = true
  try {
    const ticket = previewGuard.ticket(`${props.projectId}\u0000${entry.path}`)
    const nextOffset = previewOffset.value + previewShownLines.value
    const file = await readProjectFile(props.projectId, entry.path, nextOffset, 0, { shadow: showShadow.value })
    if (!previewGuard.isValid(ticket)) return
    if (file.binary) return
    const chunk = file.content ?? ''
    if (!chunk) {
      previewTruncatedLines.value = 0
      return
    }
    const start = previewShownLines.value + 1
    previewOffset.value = file.offset ?? nextOffset
    previewTotalLines.value = file.total_lines ?? previewTotalLines.value
    const added = countLines(chunk)
    previewChunkStarts.value = [...previewChunkStarts.value, start]
    previewChunkLines.value = [...previewChunkLines.value, added]
    previewChunks.value = [...previewChunks.value, chunk]
    previewShownLines.value += added
    const total = previewTotalLines.value
    previewTruncatedLines.value = file.truncated
      ? Math.max(total - previewShownLines.value, 1)
      : 0

    await enhancePreview()
  } catch (e) {
    notify.error(describeApiError(e))
  } finally {
    previewLoadingMore.value = false
  }
}

function countLines(text: string): number {
  if (!text) return 0
  const n = text.split('\n').length
  return text.endsWith('\n') ? n - 1 : n
}

async function selectFile(entry: ProjectFileEntry) {
  selected.value = entry
  clearPreview()
  if (!props.projectId) return
  previewLoading.value = true
  try {
    if (isImagePath(entry.path) || isPdfPath(entry.path)) {
      activeObjectURL.value = await projectFileObjectURL(props.projectId, entry.path)
      previewBinary.value = true
      return
    }
    const file = await readProjectFile(props.projectId, entry.path, 0, 0, { shadow: showShadow.value })
    previewBinary.value = file.binary
    previewLang.value = langOf(entry.path)
    const cut = truncatePreview(file.content ?? '', {
      serverTruncated: file.truncated,
      totalLines: file.total_lines,
    })
    previewChunks.value = cut.text ? [cut.text] : []
    previewChunkStarts.value = [1]
    previewChunkLines.value = [countLines(cut.text)]
    previewShownLines.value = countLines(cut.text)
    previewTruncatedLines.value = cut.dropped
    previewOffset.value = file.offset ?? 0
    previewTotalLines.value = file.total_lines ?? 0
  } catch (e) {
    previewError.value = describeApiError(e)
  } finally {
    previewLoading.value = false
  }
  await enhancePreview()
}

async function revealPath(rawPath: string) {
  if (!props.projectId) return
  const normalized = String(rawPath || '').trim().replace(/\\/g, '/')
  if (!normalized) return

  let rel = normalized
  const root = rootPath.value.replace(/\\/g, '/').replace(/\/+$/, '')
  if (root && rel.toLowerCase().startsWith(`${root.toLowerCase()}/`)) {
    rel = rel.slice(root.length + 1)
  } else if (/^[a-zA-Z]:\//.test(rel) || rel.startsWith('/')) {
    if (!root) {
      await loadDir('')
      const root2 = rootPath.value.replace(/\\/g, '/').replace(/\/+$/, '')
      if (root2 && rel.toLowerCase().startsWith(`${root2.toLowerCase()}/`)) {
        rel = rel.slice(root2.length + 1)
      }
    }
    if (/^[a-zA-Z]:\//.test(rel) || rel.startsWith('/')) {
      notify.info(tr('chat.workbench_path_outside_project', { path: normalized }))
      return
    }
  }

  const parts = rel.split('/').filter(Boolean)
  if (!parts.length) return

  let prefix = ''
  for (let i = 0; i < parts.length - 1; i++) {
    prefix = prefix ? `${prefix}/${parts[i]}` : parts[i]
    expanded.value = new Set(expanded.value).add(prefix)
    if (!childrenOf.value[prefix]) await loadDir(prefix)
  }

  const parent = parts.slice(0, -1).join('/')
  const entry = (childrenOf.value[parent] ?? []).find(e => e.path === rel)
  if (!entry) {
    await selectFile({ name: parts[parts.length - 1], path: rel, type: 'file' })
    return
  }
  if (entry.type === 'dir') {
    expanded.value = new Set(expanded.value).add(entry.path)
    if (!childrenOf.value[entry.path]) await loadDir(entry.path)
    return
  }
  await selectFile(entry)
  await nextTick()
  paneRef.value?.querySelector('.wb-row.active')?.scrollIntoView({ block: 'nearest' })
}

watch(
  () => revealRequest.value?.seq,
  async seq => {
    if (!seq) return
    const req = revealRequest.value
    if (!req) return
    await revealPath(req.path)
  },
  { immediate: true },
)

watch(selected, (next, prev) => {
  if (!next && prev) revokePreviewURL()
})
onBeforeUnmount(revokePreviewURL)

function referenceSelected() {
  const entry = selected.value
  if (!entry) return
  emit('reference', { path: entry.path, name: entry.name })
}

async function copyPath(entry: ProjectFileEntry) {
  try {
    await copyTextOrThrow(entry.path)
  } catch {
  }
}

function toAbsolute(rel: string): string {
  const root = rootPath.value.replace(/[\\/]+$/, '')
  if (!root) return rel
  const sep = root.includes('\\') ? '\\' : '/'
  return `${root}${sep}${rel.split('/').join(sep)}`
}

async function openWithSystem(entry: ProjectFileEntry) {
  const host = desktopHost()
  if (!host?.openPath) {
    notify.info(tr('chat.workbench_open_needs_desktop'))
    return
  }
  try {
    const res = await host.openPath({ path: toAbsolute(entry.path), root: rootPath.value })
    if (!res?.ok) {
      notify.error(tr('chat.workbench_open_failed', { message: res?.message || res?.reason || '' }))
    }
  } catch (e) {
    notify.error(tr('chat.workbench_open_failed', { message: describeApiError(e) }))
  }
}
</script>

<template>
  <aside
    ref="paneRef"
    class="workbench-panel"
    :class="[`handle-${handleSide}`, { resizing }]"
    :style="paneStyle"
  >
    <div
      class="wb-resize"
      :class="`handle-${handleSide}`"
      role="separator"
      aria-orientation="vertical"
      :aria-label="tr('auth.drag_to_resize_double_click_to_reset')"
      tabindex="0"
      @pointerdown="onResizeStart"
      @pointermove="onResizeMove"
      @pointerup="onResizeEnd"
      @pointercancel="onResizeEnd"
      @dblclick="resetWidth"
      @keydown="onResizeKey"
    />

    <header class="wb-head">
      <span
        class="wb-title"
        :title="rootPath || projectName"
      >{{ projectName || tr('chat.workbench_title') }}</span>
      <span
        v-if="shadowView"
        class="wb-shadow-badge"
        :title="tr('chat.workbench_show_shadow')"
      >{{ tr('chat.workbench_shadow_badge') }}</span>
      <ProjectIsolationMenu
        v-if="projectId"
        :project-id="projectId"
        :project-name="projectName"
      />
      <CheckpointSettingsMenu
        v-if="projectId"
        :project-id="projectId"
      />
      <label
        class="wb-toggle"
        :title="tr('chat.workbench_show_hidden')"
      >
        <input
          v-model="showHidden"
          type="checkbox"
        >
        <span>.*</span>
      </label>
      <label
        v-if="shadowAvailable"
        class="wb-toggle"
        :title="tr('chat.workbench_show_shadow')"
      >
        <input
          v-model="showShadow"
          type="checkbox"
        >
        <span>{{ tr('chat.workbench_shadow_badge') }}</span>
      </label>
      <button
        type="button"
        class="wb-btn"
        :title="tr('common.refresh')"
        @click="reload"
      >⟳</button>
      <button
        type="button"
        class="wb-btn"
        :title="tr('common.close')"
        @click="emit('close')"
      >×</button>
    </header>

    <ShadowPopover :project-id="projectId || ''" />

    <div class="wb-readonly">
      {{ tr('chat.workbench_readonly_hint') }}
    </div>

    <div
      v-if="projectError"
      class="wb-error"
    >
      {{ projectError }}
      <button
        type="button"
        class="wb-btn"
        @click="emit('retry-project')"
      >{{ tr('common.retry') }}</button>
    </div>

    <div
      v-else-if="!projectId"
      class="wb-empty"
    >
      {{ tr('chat.workbench_no_project') }}
    </div>

    <template v-else>
      <div
        class="wb-tabs"
        role="tablist"
      >
        <button
          type="button"
          role="tab"
          class="wb-tab"
          :class="{ active: activeTab === 'files' }"
          :aria-selected="activeTab === 'files'"
          @click="selectTab('files')"
        >{{ tr('chat.workbench_tab_files') }}</button>
        <button
          type="button"
          role="tab"
          class="wb-tab"
          :class="{ active: activeTab === 'changes' }"
          :aria-selected="activeTab === 'changes'"
          @click="selectTab('changes')"
        >
          {{ tr('chat.workbench_tab_changes') }}
          <span
            v-if="changeCount"
            class="wb-tab-count"
          >{{ changeCount }}</span>
        </button>
        <button
          type="button"
          role="tab"
          class="wb-tab"
          :class="{ active: activeTab === 'artifacts' }"
          :aria-selected="activeTab === 'artifacts'"
          @click="selectTab('artifacts')"
        >
          {{ tr('chat.workbench_tab_artifacts') }}
          <span
            v-if="artifactRows.length"
            class="wb-tab-count"
          >{{ artifactRows.length }}</span>
        </button>
        <button
          type="button"
          role="tab"
          class="wb-tab"
          :class="{ active: activeTab === 'timeline' }"
          :aria-selected="activeTab === 'timeline'"
          @click="selectTab('timeline')"
        >{{ tr('chat.workbench_tab_timeline') }}</button>
      </div>

      <div
        v-if="activeTab === 'timeline'"
        class="wb-timeline-switch"
        role="group"
        :aria-label="tr('chat.workbench_tab_timeline')"
      >
        <button
          type="button"
          class="wb-seg"
          :class="{ active: timelineView === 'merged' }"
          :aria-pressed="timelineView === 'merged'"
          @click="selectTimelineView('merged')"
        >{{ tr('chat.workbench_timeline_all') }}</button>
        <button
          type="button"
          class="wb-seg"
          :class="{ active: timelineView === 'checkpoints' }"
          :aria-pressed="timelineView === 'checkpoints'"
          @click="selectTimelineView('checkpoints')"
        >{{ tr('chat.workbench_tab_checkpoints') }}</button>
        <button
          type="button"
          class="wb-seg"
          :class="{ active: timelineView === 'history' }"
          :aria-pressed="timelineView === 'history'"
          @click="selectTimelineView('history')"
        >{{ tr('chat.workbench_tab_history') }}</button>
      </div>

      <div
        v-if="activeTab === 'files'"
        class="wb-tree"
      >
        <div class="wb-search">
          <input
            v-model="contentQuery"
            class="wb-search-input"
            type="search"
            :placeholder="tr('chat.workbench_search_content_placeholder')"
            @keydown.enter.prevent="runContentSearch"
          >
          <button
            type="button"
            class="wb-btn"
            :disabled="contentSearching || !contentQuery.trim()"
            @click="runContentSearch"
          >{{ contentSearching ? tr('common.loading') : tr('chat.workbench_search_content_action') }}</button>
          <button
            v-if="contentQuery"
            type="button"
            class="wb-btn"
            :title="tr('common.close')"
            @click="clearContentSearch"
          >×</button>
        </div>
        <div
          v-if="contentError"
          class="wb-error"
        >{{ contentError }}</div>
        <div
          v-else-if="contentUnsupported"
          class="wb-empty"
        >{{ tr('chat.workbench_search_content_unsupported') }}</div>
        <div
          v-else-if="contentQuery && !contentSearching && !contentHits.length"
          class="wb-empty"
        >{{ tr('chat.workbench_search_content_empty') }}</div>
        <template v-else-if="contentHits.length">
          <div
            v-for="hit in contentHits"
            :key="`${hit.path}:${hit.line}`"
            class="wb-row wb-hit"
            role="treeitem"
            tabindex="0"
            :title="hit.path"
            @click="openContentHit(hit)"
            @keydown.enter.prevent="openContentHit(hit)"
          >
            <span class="wb-hit-path">{{ hit.path }}:{{ hit.line }}</span>
            <span class="wb-hit-text">{{ hit.text }}</span>
          </div>
          <div
            v-if="contentTruncated"
            class="wb-empty"
          >{{ tr('chat.workbench_search_content_truncated') }}</div>
        </template>
        <div
          v-if="treeError"
          class="wb-error"
        >
          {{ treeError }}
          <button
            type="button"
            class="wb-btn"
            @click="reload"
          >{{ tr('common.retry') }}</button>
        </div>
        <div
          v-else-if="!rows.length && loadingDirs.size"
          class="wb-empty"
        >
          {{ tr('common.loading') }}
        </div>
        <div
          v-else-if="!rows.length"
          class="wb-empty"
        >
          {{ tr('chat.workbench_empty_dir') }}
        </div>
        <div
          v-for="row in rows"
          :key="row.entry.path"
          class="wb-row"
          :class="{ active: selected?.path === row.entry.path }"
          :style="{ paddingInlineStart: `${8 + row.depth * 14}px` }"
          role="treeitem"
          :aria-expanded="row.entry.type === 'dir' ? expanded.has(row.entry.path) : undefined"
          tabindex="0"
          @click="row.entry.type === 'dir' ? toggleDir(row.entry) : selectFile(row.entry)"
          @keydown.enter.prevent="row.entry.type === 'dir' ? toggleDir(row.entry) : selectFile(row.entry)"
          @keydown.space.prevent="row.entry.type === 'dir' ? toggleDir(row.entry) : selectFile(row.entry)"
        >
          <span class="wb-caret">{{ row.entry.type === 'dir' ? (expanded.has(row.entry.path) ? '▾' : '▸') : '' }}</span>
          <span class="wb-name">{{ row.entry.name }}</span>
        </div>
        <div
          v-if="truncatedVisible"
          class="wb-empty"
        >{{ tr('chat.workbench_list_truncated') }}</div>
      </div>

      <div
        v-else-if="activeTab === 'changes'"
        class="wb-tree"
      >
        <div
          v-if="changesError"
          class="wb-error"
        >
          {{ changesError }}
          <button
            type="button"
            class="wb-btn"
            @click="loadChanges"
          >{{ tr('common.retry') }}</button>
        </div>
        <div
          v-else-if="changesLoading"
          class="wb-empty"
        >{{ tr('common.loading') }}</div>
        <div
          v-else-if="changesData && !changesData.repo"
          class="wb-empty"
        >{{ changesData.git_missing ? tr('chat.workbench_git_missing') : tr('chat.workbench_no_vcs') }}</div>
        <template v-else>
          <div
            v-if="reviewTray.length"
            class="wb-review-tray"
          >
            <div class="wb-review-tray-head">
              <span>{{ tr('chat.workbench_review_tray', { n: reviewTray.length }) }}</span>
              <span class="wb-review-tray-actions">
                <button
                  type="button"
                  class="wb-btn"
                  @click="clearReviewTray"
                >{{ tr('chat.workbench_review_tray_clear') }}</button>
                <button
                  type="button"
                  class="wb-btn wb-btn-primary"
                  @click="sendReviewTray"
                >{{ tr('chat.workbench_review_tray_send') }}</button>
              </span>
            </div>
            <ul class="wb-review-tray-list">
              <li
                v-for="(item, idx) in reviewTray"
                :key="`${item.path}:${idx}`"
              >
                <span class="wb-review-tray-path">{{ item.path }}</span>
                <span class="wb-review-tray-comment">{{ item.comment }}</span>
                <button
                  type="button"
                  class="wb-btn"
                  :aria-label="tr('common.remove')"
                  @click="removeReviewItem(idx)"
                >×</button>
              </li>
            </ul>
          </div>
          <div
            v-if="changesData?.head"
            class="wb-changes-head"
          >{{ tr('chat.workbench_changes_head', { head: changesData.head }) }}</div>
          <WorkbenchActionBar
            v-model="commitMessage"
            :repo="!!changesData?.repo"
            :stageable-count="stageableCount"
            :staged-count="stagedCount"
            :index-busy="indexBusy"
            :commit-busy="commitBusy"
            :generate-busy="commitMessageBusy"
            :subject-too-long="commitSubjectTooLong"
            :subject-length="commitSubjectLength"
            :verification-warn="verificationBadge?.tone === 'warn' ? verificationBadge.text : ''"
            :push-disabled="deliveryBusy"
            @stage-all="stageAllChanges"
            @commit="commitStagedChanges"
            @generate="generateCommitMessageDraft"
            @push="openPushDialog"
          />
          <div
            v-if="turnRows.length"
            class="wb-turn"
          >
            <div class="wb-turn-head">
              <span>{{ tr('chat.workbench_turn_changes', { n: turnRows.length }) }}</span>
              <button
                type="button"
                class="wb-btn"
                @click="selectTimelineView('checkpoints')"
              >{{ tr('chat.workbench_turn_changes_checkpoints') }}</button>
            </div>
            <div
              v-for="row in turnRows"
              :key="`turn-${row.path}`"
              class="wb-row wb-change"
              role="treeitem"
              tabindex="0"
              :title="row.path"
              @click="openChange(row)"
              @keydown.enter.prevent="openChange(row)"
            >
              <span
                class="wb-status"
                :class="`st-${row.status || 'x'}`"
              >{{ row.status || '•' }}</span>
              <span class="wb-name">{{ row.path }}</span>
            </div>
          </div>
          <div
            v-if="!changeRows.length"
            class="wb-empty"
          >{{ tr('chat.workbench_changes_empty') }}</div>
          <div
            v-for="row in changeRows"
            :key="row.path"
            class="wb-row wb-change"
            :class="{ 'agent-only': row.agentOnly }"
            role="treeitem"
            tabindex="0"
            :title="row.agentOnly ? tr('chat.workbench_agent_only') : row.agentTouched ? tr('chat.workbench_agent_touched') : row.path"
            @click="openChange(row)"
            @keydown.enter.prevent="openChange(row)"
            @keydown.space.prevent="openChange(row)"
          >
            <span
              v-if="!row.agentOnly"
              class="wb-stage"
              @click.stop
            >
              <input
                type="checkbox"
                :checked="row.staged"
                :disabled="indexBusy"
                :aria-label="tr('chat.workbench_stage_toggle', { path: row.path })"
                :title="row.staged && row.unstaged
                  ? tr('chat.workbench_stage_partial')
                  : tr('chat.workbench_stage_toggle', { path: row.path })"
                @change="toggleStage(row)"
              >
            </span>
            <span
              class="wb-status"
              :class="`st-${row.status || 'x'}`"
            >{{ row.agentOnly ? '•' : row.status }}</span>
            <span class="wb-name">{{ row.path }}</span>
            <span
              v-if="row.insertions !== undefined || row.deletions !== undefined"
              class="wb-stat"
            ><span class="ins">+{{ row.insertions ?? 0 }}</span><span class="del">-{{ row.deletions ?? 0 }}</span></span>
            <span
              v-if="row.agentTouched"
              class="wb-agent-dot"
              :title="tr('chat.workbench_agent_touched')"
            >◇</span>
          </div>
          <div
            v-if="changesData?.truncated"
            class="wb-empty"
          >{{ tr('chat.workbench_changes_truncated') }}</div>
        </template>
      </div>

      <div
        v-if="activeTab === 'artifacts'"
        class="wb-tree"
      >
        <div
          v-if="!artifactRows.length"
          class="wb-empty"
        >{{ tr('chat.workbench_artifacts_empty') }}</div>
        <div
          v-for="row in artifactRows"
          :key="row.path"
          class="wb-row wb-change"
          :class="{ active: selected?.path === row.path }"
          role="treeitem"
          tabindex="0"
          :title="row.path"
          @click="openArtifact(row)"
          @keydown.enter.prevent="openArtifact(row)"
          @keydown.space.prevent="openArtifact(row)"
        >
          <span class="wb-name">{{ row.path }}</span>
        </div>
      </div>

      <div
        v-if="diffRow && activeTab === 'changes'"
        class="wb-preview wb-diff-panel"
      >
        <div class="wb-preview-head">
          <span
            class="wb-preview-path"
            :title="diffRow.path"
          >{{ diffRow.path }}</span>
          <span
            v-if="verificationBadge"
            class="wb-verify-badge"
            :class="verificationBadge.tone"
            :title="verificationBadge.title"
          >{{ verificationBadge.text }}</span>
          <button
            v-if="canDiscardRow(diffRow)"
            type="button"
            class="wb-btn"
            :disabled="discardBusy"
            :title="tr('chat.workbench_discard_body', { path: diffRow.path })"
            @click="discardCurrentDiff"
          >{{ tr('chat.workbench_discard_action') }}</button>
          <button
            type="button"
            class="wb-btn"
            :title="tr('chat.workbench_diff_open_file')"
            @click="openDiffInTree"
          >{{ tr('chat.workbench_diff_open_file') }}</button>
          <button
            type="button"
            class="wb-btn"
            :title="tr('common.close')"
            @click="closeDiff"
          >×</button>
        </div>
        <div class="wb-preview-body">
          <div
            v-if="diffRow.agentOnly"
            class="wb-empty"
          >{{ tr('chat.workbench_agent_only') }}</div>
          <div
            v-else-if="diffLoading"
            class="wb-empty"
          >{{ tr('common.loading') }}</div>
          <div
            v-else-if="diffError"
            class="wb-error"
          >
            {{ diffError }}
            <button
              type="button"
              class="wb-btn"
              @click="loadDiff(diffRow)"
            >{{ tr('common.retry') }}</button>
          </div>
          <div
            v-else-if="diffData?.untracked"
            class="wb-empty wb-empty-action"
          >
            <span>{{ tr('chat.workbench_diff_untracked') }}</span>
            <button
              type="button"
              class="wb-btn"
              @click="openDiffInTree"
            >{{ tr('chat.workbench_diff_open_file') }}</button>
          </div>
          <div
            v-else-if="diffData?.binary"
            class="wb-empty"
          >{{ tr('chat.workbench_diff_binary') }}</div>
          <div
            v-else-if="diffData && !diffLines.length"
            class="wb-empty"
          >{{ tr('chat.workbench_diff_empty') }}</div>
          <template v-else-if="diffData">
            <div
              v-if="selectedDiffCount"
              class="wb-review"
            >
              <div class="wb-review-head">
                <span>{{ tr('chat.workbench_review_selected', { n: selectedDiffCount }) }}</span>
                <button
                  v-if="!diffCommentOpen"
                  type="button"
                  class="wb-btn"
                  @click="diffCommentOpen = true"
                >{{ tr('chat.workbench_review_add') }}</button>
                <button
                  v-else
                  type="button"
                  class="wb-btn"
                  @click="clearDiffSelection"
                >{{ tr('common.cancel') }}</button>
              </div>
              <div
                v-if="diffCommentOpen"
                class="wb-review-box"
              >
                <textarea
                  v-model="diffCommentText"
                  rows="2"
                  :placeholder="tr('chat.workbench_review_placeholder')"
                  @keydown.ctrl.enter.prevent="addDiffCommentToTray"
                  @keydown.meta.enter.prevent="addDiffCommentToTray"
                />
                <button
                  type="button"
                  class="wb-btn wb-btn-primary"
                  :disabled="!diffCommentText.trim()"
                  @click="addDiffCommentToTray"
                >{{ tr('chat.workbench_review_add_to_tray') }}</button>
              </div>
            </div>
            <pre class="wb-diff"><code><span
              v-for="(line, i) in diffLines"
              :key="i"
              class="wb-diff-line"
              :class="[
                line.cls,
                {
                  selectable: diffLineSelectable(line),
                  selected: selectedDiffLines.has(i),
                },
              ]"
              :title="diffLineSelectable(line) ? tr('chat.workbench_review_pick') : ''"
              :role="diffLineSelectable(line) ? 'button' : undefined"
              :tabindex="diffLineSelectable(line) ? 0 : undefined"
              :aria-pressed="diffLineSelectable(line) ? selectedDiffLines.has(i) : undefined"
              @click="toggleDiffLine(i, $event)"
              @keydown.enter.prevent="toggleDiffLine(i, $event)"
              @keydown.space.prevent="toggleDiffLine(i, $event)"
            >{{ line.text || ' ' }}</span></code></pre>
            <div
              v-if="diffData.truncated"
              class="wb-empty"
            >{{ tr('chat.workbench_diff_truncated') }}</div>
          </template>
        </div>
      </div>

      <div
        v-if="activeTab === 'timeline' && timelineView === 'merged'"
        class="wb-tree"
      >
        <ProjectTimeline
          ref="projectTimelineRef"
          :project-id="projectId"
          @open-commit="openCommit"
          @open-checkpoints="selectTimelineView('checkpoints')"
        />
      </div>

      <div
        v-if="activeTab === 'timeline' && timelineView === 'history'"
        class="wb-tree"
      >
        <div class="wb-branch-bar">
          <span class="wb-branch-current">{{ tr('chat.workbench_branch_current', { name: branchCurrent || historyData?.branch || '—' }) }}</span>
          <select
            :value="branchCurrent || historyData?.branch || ''"
            :disabled="branchesLoading || branchBusy || !branchList.length"
            :aria-label="tr('chat.workbench_branch_switch')"
            @change="switchBranch"
          >
            <option
              v-for="name in branchList"
              :key="name"
              :value="name"
            >{{ name }}</option>
          </select>
          <input
            v-model="newBranchName"
            class="wb-branch-new"
            :placeholder="tr('chat.workbench_branch_new_placeholder')"
            @keydown.enter.prevent="createBranch"
          >
          <button
            type="button"
            class="wb-btn"
            :disabled="!newBranchName.trim() || branchBusy"
            @click="createBranch"
          >{{ tr('chat.workbench_branch_create') }}</button>
        </div>
        <div
          v-if="historyError"
          class="wb-error"
        >
          {{ historyError }}
          <button
            type="button"
            class="wb-btn"
            @click="loadHistory"
          >{{ tr('common.retry') }}</button>
        </div>
        <div
          v-else-if="historyLoading"
          class="wb-empty"
        >{{ tr('common.loading') }}</div>
        <div
          v-else-if="historyData && !historyData.repo"
          class="wb-empty"
        >{{ historyData.git_missing ? tr('chat.workbench_git_missing') : tr('chat.workbench_no_vcs') }}</div>
        <template v-else-if="historyData">
          <div class="wb-history-head">
            <span class="wb-branch">{{ historyData.branch || 'HEAD' }}</span>
            <span
              v-if="historyData.upstream"
              class="wb-sync"
            >
              <span class="ins">↑{{ historyData.ahead }}</span>
              <span class="del">↓{{ historyData.behind }}</span>
            </span>
            <span
              v-else
              class="wb-sync muted"
            >{{ tr('chat.workbench_no_upstream') }}</span>
          </div>

          <div class="wb-delivery">
            <div class="wb-delivery-head">
              <span>{{ tr('chat.workbench_delivery_title') }}</span>
              <span class="wb-delivery-hint">{{ tr('chat.workbench_delivery_hint') }}</span>
            </div>
            <div
              v-if="!deliveryRemotes.length"
              class="wb-empty"
            >
              {{ tr('chat.workbench_delivery_no_remote') }}
            </div>
            <template v-else>
              <div class="wb-delivery-row">
                <button
                  type="button"
                  class="wb-btn wb-btn-primary"
                  :disabled="deliveryBusy"
                  @click="openPushDialog"
                >{{ tr('chat.workbench_delivery_push') }}</button>
                <span
                  v-if="selectedRemote"
                  class="wb-delivery-hint"
                >{{ selectedRemote.name }} · {{ selectedRemote.host }}</span>
              </div>
              <p
                v-if="!deliveryCredentials.length"
                class="wb-delivery-hint"
              >
                {{ tr('chat.workbench_delivery_no_credential') }}
              </p>
              <div
                v-if="deliveryError"
                class="wb-error"
              >{{ deliveryError }}</div>
              <div class="wb-pr">
                <div class="wb-delivery-row">
                  <label class="wb-delivery-field">
                    <span>{{ tr('chat.workbench_delivery_pr_base') }}</span>
                    <input
                      v-model="deliveryPRBase"
                      class="wb-branch-new"
                    >
                  </label>
                  <label class="wb-delivery-field wb-delivery-grow">
                    <span>{{ tr('chat.workbench_delivery_pr_title') }}</span>
                    <input v-model="deliveryPRTitle">
                  </label>
                </div>
                <textarea
                  v-model="deliveryPRBody"
                  rows="2"
                  :placeholder="tr('chat.workbench_delivery_pr_body')"
                />
                <div class="wb-delivery-row">
                  <button
                    type="button"
                    class="wb-btn"
                    :disabled="deliveryBusy"
                    @click="submitPullRequest"
                  >{{ tr('chat.workbench_delivery_pr') }}</button>
                  <button
                    type="button"
                    class="wb-btn"
                    :disabled="!deliveryPR"
                    @click="copyPRLink"
                  >{{ tr('chat.workbench_delivery_copy') }}</button>
                  <button
                    type="button"
                    class="wb-btn"
                    :disabled="deliveryBusy || !deliveryCredentialId || !deliveryPR?.created"
                    @click="refreshPRStatus"
                  >{{ tr('chat.workbench_delivery_pr_refresh') }}</button>
                  <a
                    v-if="deliveryPR?.pr_url"
                    class="wb-pr-link"
                    :href="deliveryPR.pr_url"
                    target="_blank"
                    rel="noopener"
                  >{{ deliveryPR.pr_url }}</a>
                  <a
                    v-else-if="deliveryPR?.compare_url"
                    class="wb-pr-link"
                    :href="deliveryPR.compare_url"
                    target="_blank"
                    rel="noopener"
                  >{{ deliveryPR.compare_url }}</a>
                </div>
                <p
                  v-if="deliveryPRStatus || deliveryPRChecks"
                  class="wb-delivery-hint"
                >
                  {{ tr('chat.workbench_delivery_pr_state', { state: deliveryPRStatus || '—' }) }}
                  <span v-if="deliveryPRChecks"> · {{ tr('chat.workbench_delivery_pr_checks', { state: deliveryPRChecks }) }}</span>
                </p>
                <p
                  v-if="deliveryPR?.reason"
                  class="wb-delivery-hint"
                >
                  {{ deliveryPR.reason }}
                </p>
              </div>
            </template>
          </div>

          <div
            v-if="!historyData.commits.length"
            class="wb-empty"
          >{{ tr('chat.workbench_history_empty') }}</div>
          <div
            v-for="commit in historyData.commits"
            :key="commit.sha"
            class="wb-row wb-commit-row"
            :class="{ active: selectedCommit?.sha === commit.sha }"
            role="treeitem"
            tabindex="0"
            :title="commit.sha"
            @click="openCommit(commit)"
            @keydown.enter.prevent="openCommit(commit)"
          >
            <span class="wb-commit-sha">{{ commit.short }}</span>
            <span class="wb-name">{{ commit.subject }}</span>
            <span class="wb-commit-author">{{ commit.author }}</span>
          </div>
        </template>
      </div>

      <div
        v-if="selectedCommit && activeTab === 'timeline' && timelineView === 'history'"
        class="wb-preview wb-diff-panel"
      >
        <div class="wb-preview-head">
          <span
            class="wb-preview-path"
            :title="`${selectedCommit.sha} ${selectedCommit.subject}`"
          >{{ selectedCommit.short }} · {{ selectedCommit.subject }}</span>
          <button
            type="button"
            class="wb-btn"
            :title="tr('common.close')"
            @click="closeCommitDiff"
          >×</button>
        </div>
        <div class="wb-preview-body">
          <div
            v-if="commitDiffLoading"
            class="wb-empty"
          >{{ tr('common.loading') }}</div>
          <div
            v-else-if="commitDiffError"
            class="wb-error"
          >{{ commitDiffError }}</div>
          <div
            v-else-if="commitDiff?.binary"
            class="wb-empty"
          >{{ tr('chat.workbench_diff_binary') }}</div>
          <div
            v-else-if="commitDiff && !commitDiffLines.length"
            class="wb-empty"
          >{{ tr('chat.workbench_diff_empty') }}</div>
          <template v-else-if="commitDiff">
            <pre class="wb-diff"><code><span
              v-for="(line, i) in commitDiffLines"
              :key="i"
              class="wb-diff-line"
              :class="line.cls"
            >{{ line.text || ' ' }}</span></code></pre>
            <div
              v-if="commitDiff.truncated"
              class="wb-empty"
            >{{ tr('chat.workbench_diff_truncated') }}</div>
          </template>
        </div>
      </div>

      <div
        v-if="activeTab === 'timeline' && timelineView === 'checkpoints'"
        class="wb-tree"
      >
        <CheckpointTimeline
          :project-id="projectId"
          :can-admin="canAdmin"
          @restored="onCheckpointRestored"
        />
      </div>

      <div
        v-if="selected && (activeTab === 'files' || activeTab === 'artifacts')"
        class="wb-preview"
      >
        <div class="wb-preview-head">
          <span
            class="wb-preview-path"
            :title="selected.path"
          >{{ selected.path }}</span>
          <button
            type="button"
            class="wb-btn"
            :title="tr('chat.workbench_copy_path')"
            @click="copyPath(selected)"
          >⧉</button>
          <button
            type="button"
            class="wb-btn"
            :title="tr('chat.workbench_open_system')"
            @click="openWithSystem(selected)"
          >↗</button>
          <button
            type="button"
            class="wb-btn wb-btn-primary"
            :title="tr('chat.workbench_reference_hint')"
            @click="referenceSelected"
          >{{ tr('chat.workbench_reference') }}</button>
        </div>
        <div class="wb-preview-body">
          <div
            v-if="previewLoading"
            class="wb-empty"
          >{{ tr('common.loading') }}</div>
          <div
            v-else-if="previewError"
            class="wb-error"
          >{{ previewError }}</div>
          <template v-else-if="activeObjectURL">
            <img
              v-if="isImagePath(selected.path)"
              class="wb-image"
              :src="activeObjectURL"
              :alt="selected.name"
            >
            <iframe
              v-else
              class="wb-frame"
              :src="activeObjectURL"
              :title="selected.name"
            />
          </template>
          <div
            v-else-if="previewBinary"
            class="wb-empty wb-empty-action"
          >
            <span>{{ tr('chat.workbench_binary_hint') }}</span>
            <button
              type="button"
              class="wb-btn"
              @click="openWithSystem(selected)"
            >{{ tr('chat.workbench_open_system') }}</button>
          </div>
          <template v-else>
            <div
              ref="previewHost"
              class="wb-code"
            >
              <pre
                v-for="(chunk, i) in previewChunks"
                :key="i"
                class="wb-code-chunk"
                :style="{ '--chunk-lines': previewChunkLines[i] || 1 }"
              ><code
                :data-lang="previewLang"
                :data-start-line="previewChunkStarts[i]"
              >{{ chunk }}</code></pre>
            </div>
            <div
              v-if="previewTruncatedLines > 0"
              class="wb-empty wb-empty-action"
            >
              <span>{{ tr('chat.workbench_preview_truncated', { n: previewTruncatedLines }) }}</span>
              <button
                v-if="!previewBinary"
                type="button"
                class="wb-btn"
                :disabled="previewLoadingMore"
                @click="loadMorePreview"
              >{{ previewLoadingMore ? tr('common.loading') : tr('chat.workbench_preview_load_more') }}</button>
              <button
                type="button"
                class="wb-btn"
                @click="openWithSystem(selected)"
              >{{ tr('chat.workbench_open_system') }}</button>
            </div>
          </template>
        </div>
      </div>
    </template>

    <DeliveryDialog
      v-model:open="pushModalOpen"
      v-model:remote="deliveryRemote"
      v-model:credential="deliveryCredentialId"
      :remotes="deliveryRemotes"
      :credentials="deliveryCredentials"
      :busy="deliveryBusy"
      :error="deliveryError"
      @remote-change="onDeliveryRemoteChange"
      @push="pushCurrentBranch"
    />
  </aside>
</template>

<style scoped>
.workbench-panel {
  position: relative;
  display: flex; flex-direction: column; min-width: 0; height: 100%;
  border-inline-end: var(--hairline-width) solid var(--border-subtle);
  overflow: hidden;
}
.workbench-panel.handle-left {
  border-inline-end: 0;
  border-inline-start: var(--hairline-width) solid var(--border-subtle);
}
.wb-head {
  flex: none; display: flex; align-items: center; gap: 6px; flex-wrap: wrap;
  padding: 6px 10px; border-bottom: var(--hairline-width) solid var(--border-subtle);
}
.wb-commit-row { gap: 8px; padding: 6px 10px; }
.wb-title {
  flex: 1; min-width: 0; font-size: var(--fs-sm); font-weight: var(--fw-semibold);
  overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
}
.wb-toggle { display: inline-flex; align-items: center; gap: 3px; font-size: var(--fs-xs); color: var(--text-tertiary); cursor: pointer; }
.wb-shadow-badge {
  flex: none; padding: 0 5px; border-radius: var(--radius-sm, 4px);
  font-size: var(--fs-xs); color: var(--color-warning, #b45309);
  border: 1px solid currentColor;
}
.wb-btn {
  flex: none; border: none; background: transparent; color: var(--text-tertiary);
  cursor: pointer; font-size: var(--fs-sm); padding: 0 5px; border-radius: var(--radius-sm);
}
.wb-btn:hover { color: var(--text-primary); }
.wb-btn-primary { color: var(--accent); font-size: var(--fs-sm); }
.wb-btn:focus-visible { outline: var(--focus-ring-width) solid var(--focus-ring-color); outline-offset: var(--focus-ring-offset); }
.wb-readonly {
  flex: none; padding: 4px 10px; font-size: var(--fs-xs); color: var(--text-tertiary);
  background: var(--bg-secondary); border-bottom: var(--hairline-width) solid var(--border-subtle);
}
.wb-tree { flex: 1; min-height: 0; overflow: auto; padding: 4px 0; }
.wb-row {
  display: flex; align-items: center; gap: 4px; padding: 2px 8px;
  font-size: var(--fs-sm); color: var(--text-secondary); cursor: pointer; white-space: nowrap;
}
.wb-row:hover { background: var(--bg-hover); }
.wb-row.active { background: var(--primary-bg); color: var(--text-primary); }
.wb-row:focus-visible { outline: var(--focus-ring-width) solid var(--focus-ring-color); outline-offset: -2px; }
.wb-caret { flex: none; width: 10px; color: var(--text-tertiary); font-size: var(--fs-xs); }
.wb-name { overflow: hidden; text-overflow: ellipsis; }
.wb-empty { padding: 10px 12px; font-size: var(--fs-sm); color: var(--text-tertiary); }
.wb-empty-action { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; }
.wb-empty-action > span { flex: 1; min-width: 0; }
.wb-error { padding: 10px 12px; font-size: var(--fs-sm); color: var(--danger); }
.wb-preview { flex: none; max-height: 55%; display: flex; flex-direction: column; border-top: var(--hairline-width) solid var(--border-subtle); }
.wb-preview-head {
  flex: none; display: flex; align-items: center; gap: 6px; padding: 4px 10px;
  border-bottom: var(--hairline-width) solid var(--border-subtle);
}
.wb-preview-path {
  flex: 1; min-width: 0; font-size: var(--fs-xs); color: var(--text-tertiary);
  overflow: hidden; text-overflow: ellipsis; white-space: nowrap; direction: ltr;
}
.wb-preview-body { flex: 1; min-height: 0; overflow: auto; padding: 6px 10px; }
.wb-text {
  margin: 0; font-family: var(--font-mono, monospace); font-size: var(--fs-sm); line-height: 1.5;
  color: var(--text-secondary); white-space: pre-wrap; word-break: break-word;
}
.wb-code {
  min-width: max-content;
}
.wb-code pre {
  margin: 0; font-family: var(--font-mono, monospace); font-size: var(--fs-sm); line-height: 1.5;
  color: var(--text-secondary); white-space: pre; tab-size: 4;
}
.wb-code code { font-family: inherit; }
.wb-code-chunk {
  content-visibility: auto;
  contain-intrinsic-size: auto calc(var(--chunk-lines, 1) * 18px);
}
.wb-code :deep(.code-line) { display: block; }
.wb-code :deep(.code-line-no) {
  display: inline-block; width: 3em; padding-inline-end: 12px;
  text-align: end; color: var(--text-tertiary); user-select: none;
}
.wb-code :deep(.code-line-body) { white-space: pre; }
.wb-code :deep(.code-fold-body[data-fold-state='collapsed']) { display: none; }
.wb-code :deep(.code-fold-head) { cursor: pointer; }
.wb-code :deep(.code-fold-head:hover .code-line-no) { color: var(--text-secondary); }
.wb-code :deep(.code-fold-head .code-line-body)::after {
  content: ' … (' attr(data-fold-hidden) ')';
  color: var(--text-tertiary);
  font-style: italic;
  user-select: none;
}
.wb-code :deep(.code-fold-head[data-fold-open='1'] .code-line-body)::after { content: ''; }
.wb-image { max-width: 100%; height: auto; }
.wb-frame { width: 100%; height: 320px; border: none; background: var(--bg-card); }

.wb-tabs {
  flex: none; display: flex; gap: 2px; padding: 0 8px;
  border-bottom: var(--hairline-width) solid var(--border-subtle);
}
.wb-tab {
  border: none; background: transparent; cursor: pointer;
  padding: 5px 8px; font-size: var(--fs-sm); color: var(--text-tertiary);
  border-bottom: 2px solid transparent; margin-bottom: calc(-1 * var(--hairline-width));
  display: inline-flex; align-items: center; gap: 4px;
}
.wb-tab:hover { color: var(--text-primary); }
.wb-tab.active { color: var(--text-primary); border-bottom-color: var(--primary); }
.wb-tab:focus-visible { outline: var(--focus-ring-width) solid var(--focus-ring-color); outline-offset: -2px; }
.wb-tab-count {
  font-size: var(--fs-xs); padding: 0 4px; border-radius: var(--radius-sm);
  background: var(--bg-secondary); color: var(--text-tertiary);
}
.wb-timeline-switch {
  flex: none;
  display: flex;
  gap: 2px;
  padding: 6px 10px 0;
}
.wb-seg {
  border: var(--hairline-width) solid var(--border-subtle);
  background: transparent;
  color: var(--text-tertiary);
  border-radius: var(--sig-radius-button);
  padding: 2px 10px;
  font-size: var(--fs-xs);
  cursor: pointer;
  transition: color var(--dur-fast) ease, background var(--dur-fast) ease,
    border-color var(--dur-fast) ease;
}
.wb-seg:hover { color: var(--text-primary); }
.wb-seg.active {
  color: var(--text-inverse);
  background: var(--primary);
  border-color: var(--primary);
}
.wb-seg:focus-visible {
  outline: var(--focus-ring-width) solid var(--focus-ring-color);
  outline-offset: 1px;
}

.wb-changes-head {
  padding: 4px 10px; font-size: var(--fs-xs); color: var(--text-tertiary);
  font-family: var(--font-mono, monospace); direction: ltr;
}
.wb-change { gap: 6px; }
.wb-status {
  flex: none; width: 12px; text-align: center;
  font-family: var(--font-mono, monospace); font-size: var(--fs-xs); color: var(--text-tertiary);
}
.wb-status.st-A, .wb-status.st-\? { color: var(--success); }
.wb-status.st-D { color: var(--danger); }
.wb-status.st-U { color: var(--warning); }
.wb-stat {
  flex: none; display: inline-flex; gap: 4px; font-size: var(--fs-xs);
  font-family: var(--font-mono, monospace); margin-inline-start: auto;
}
.wb-stat .ins { color: var(--success); }
.wb-stat .del { color: var(--danger); }
.wb-agent-dot { flex: none; color: var(--accent); font-size: var(--fs-xs); }
.wb-change.agent-only .wb-name { font-style: italic; }

.wb-diff-panel { max-height: 60%; }
.wb-diff {
  margin: 0; font-family: var(--font-mono, monospace); font-size: var(--fs-xs);
  line-height: 1.5; color: var(--text-secondary); direction: ltr;
}
.wb-diff-line { display: block; white-space: pre; }
.wb-diff-line.meta { color: var(--text-tertiary); }
.wb-diff-line.hunk { color: var(--accent); }
.wb-diff-line.add { color: var(--success); background: var(--success-bg); }
.wb-diff-line.del { color: var(--danger); background: var(--error-bg); }
.wb-diff-line.selectable { cursor: pointer; }
.wb-diff-line.selected {
  box-shadow: inset 2px 0 0 var(--primary);
  background: color-mix(in srgb, var(--primary) 12%, transparent);
}
.wb-review {
  margin: 6px 0 8px;
  padding: 8px;
  border: var(--hairline-width) solid var(--border-default);
  border-radius: var(--sig-radius-button);
  background: var(--panel-bg);
}
.wb-review-head { display: flex; align-items: center; justify-content: space-between; gap: 8px; font-size: var(--fs-sm); color: var(--text-secondary); }
.wb-review-box { display: flex; flex-direction: column; gap: 6px; margin-top: 8px; }
.wb-review-box textarea {
  width: 100%;
  resize: vertical;
  min-height: 44px;
  padding: 6px 8px;
  border: var(--hairline-width) solid var(--border-default);
  border-radius: 6px;
  background: var(--bg-page);
  color: var(--text-primary);
  font: inherit;
  font-size: var(--fs-sm);
}
.wb-review-box .wb-btn { align-self: flex-end; }
.wb-review-box .wb-btn:disabled { opacity: 0.5; cursor: not-allowed; }

.wb-review-tray {
  margin: 6px 0 8px;
  padding: 8px;
  border: var(--hairline-width) solid var(--border-default);
  border-radius: var(--sig-radius-button);
  background: var(--panel-bg);
}
.wb-review-tray-head { display: flex; align-items: center; justify-content: space-between; gap: 8px; font-size: var(--fs-sm); color: var(--text-secondary); }
.wb-review-tray-actions { display: inline-flex; gap: 6px; }
.wb-review-tray-list { list-style: none; margin: 6px 0 0; padding: 0; display: flex; flex-direction: column; gap: 4px; }
.wb-review-tray-list li { display: flex; align-items: center; gap: 6px; font-size: var(--fs-sm); }
.wb-review-tray-path { color: var(--text-primary); font-family: var(--font-mono, monospace); }
.wb-review-tray-comment { flex: 1; color: var(--text-secondary); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }

.wb-verify-badge {
  flex: 0 0 auto;
  padding: 1px 6px;
  border-radius: 999px;
  font-size: var(--fs-xs);
  border: var(--hairline-width) solid var(--border-default);
}
.wb-verify-badge.ok { color: var(--success); border-color: var(--success); }
.wb-verify-badge.warn { color: var(--warning); border-color: var(--warning); }

.wb-index-actions { display: flex; align-items: center; gap: 6px; padding: 6px 0; }
.wb-index-busy { font-size: var(--fs-sm); color: var(--text-tertiary); }
.wb-stage { display: inline-flex; align-items: center; }
.wb-stage input { cursor: pointer; }
.wb-stage input:disabled { cursor: progress; }
.wb-commit { display: flex; flex-direction: column; gap: 6px; padding: 8px; margin: 4px 0 8px; border: var(--hairline-width) solid var(--border-default); border-radius: var(--sig-radius-button); background: var(--panel-bg); }
.wb-commit textarea {
  width: 100%;
  resize: vertical;
  min-height: 44px;
  padding: 6px 8px;
  border: var(--hairline-width) solid var(--border-default);
  border-radius: 6px;
  background: var(--bg-page);
  color: var(--text-primary);
  font: inherit;
  font-size: var(--fs-sm);
}
.wb-commit-actions { display: flex; align-items: center; gap: 8px; }
.wb-commit-hint { font-size: var(--fs-sm); color: var(--text-secondary); }
.wb-commit-warn { font-size: var(--fs-sm); color: var(--warning); }
.wb-commit-actions .wb-btn-primary { margin-inline-start: auto; }
.wb-commit-actions .wb-btn:disabled { opacity: 0.5; cursor: not-allowed; }
.wb-branch-bar { display: flex; align-items: center; flex-wrap: wrap; gap: 6px; padding: 6px 0; font-size: var(--fs-sm); }
.wb-branch-current { color: var(--text-secondary); }
.wb-branch-bar select,
.wb-branch-new {
  padding: 3px 6px;
  border: var(--hairline-width) solid var(--border-default);
  border-radius: 6px;
  background: var(--bg-page);
  color: var(--text-primary);
  font: inherit;
  font-size: var(--fs-sm);
}
.wb-branch-new { width: 140px; }
.wb-branch-bar .wb-btn:disabled { opacity: 0.5; cursor: not-allowed; }

.wb-resize {
  position: absolute; top: 0; bottom: 0; width: 6px;
  z-index: var(--z-sticky);
  cursor: col-resize; background: transparent;
  transition: background-color var(--dur-fast) var(--ease-out);
  touch-action: none;
}
.wb-resize.handle-left { left: -3px; }
.wb-resize.handle-right { right: -3px; }
.wb-resize:hover,
.workbench-panel.resizing .wb-resize { background: var(--primary-bg); }
.wb-resize:focus-visible { outline: 2px solid var(--primary); outline-offset: -2px; }
.workbench-panel.resizing { user-select: none; }
.wb-history-head {
  display: flex; align-items: center; gap: 8px; padding: 6px 10px;
  font-size: var(--fs-xs); color: var(--text-tertiary);
  border-bottom: var(--hairline-width) solid var(--border-subtle);
}
.wb-branch { font-family: var(--font-mono, monospace); color: var(--text-secondary); }
.wb-sync { display: inline-flex; gap: 6px; }
.wb-sync.muted { font-style: italic; }
.wb-commit { gap: 8px; }
.wb-commit-sha {
  flex: none; font-family: var(--font-mono, monospace);
  font-size: var(--fs-xs); color: var(--text-tertiary);
}
.wb-commit-author {
  flex: none; margin-inline-start: auto;
  font-size: var(--fs-xs); color: var(--text-tertiary);
}
.wb-search {
  display: flex; align-items: center; gap: 4px; padding: 4px 8px;
  border-bottom: var(--hairline-width) solid var(--border-subtle);
}
.wb-search-input {
  flex: 1; min-width: 0; font-size: var(--fs-xs);
  padding: 3px 8px; border-radius: var(--radius-sm);
  border: var(--hairline-width) solid var(--border-subtle);
  background: var(--bg-card); color: var(--text-primary);
}
.wb-search-input:focus-visible { outline: var(--focus-ring-width) solid var(--focus-ring-color); outline-offset: 1px; }
.wb-hit { flex-direction: column; align-items: stretch; gap: 0; }
.wb-hit-path {
  font-family: var(--font-mono, monospace); font-size: var(--fs-xs);
  color: var(--text-tertiary); direction: ltr;
}
.wb-hit-text {
  font-size: var(--fs-xs); color: var(--text-secondary);
  overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
}
.wb-code :deep(.code-line.line-focus) { background: var(--warning-bg, var(--primary-bg)); }
.wb-turn { border-bottom: var(--hairline-width) solid var(--border-subtle); padding-bottom: 4px; }
.wb-turn-head {
  display: flex; align-items: center; gap: 6px; padding: 4px 10px;
  font-size: var(--fs-xs); color: var(--text-tertiary);
}
.wb-turn-head > span { flex: 1; min-width: 0; }

.wb-delivery {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  margin: var(--space-3) 0;
  padding: var(--space-3);
  border: var(--hairline-width) solid var(--border-card, var(--border));
  border-radius: var(--sig-radius-card);
  background: var(--bg-card);
}
.wb-delivery-head { display: flex; align-items: baseline; gap: var(--space-2); flex-wrap: wrap; font-weight: var(--fw-medium); color: var(--text-primary); }
.wb-delivery-hint { margin: 0; color: var(--text-tertiary); font-size: var(--fs-xs); line-height: 1.5; }
.wb-delivery-row { display: flex; align-items: flex-end; gap: var(--space-2); flex-wrap: wrap; }
.wb-delivery-field { display: flex; flex-direction: column; gap: 4px; color: var(--text-secondary); font-size: var(--fs-xs); }
.wb-delivery-field select,
.wb-delivery-field input { max-width: 220px; }
.wb-delivery-grow { flex: 1; min-width: 160px; }
.wb-delivery-grow input { max-width: none; width: 100%; }
.wb-pr { display: flex; flex-direction: column; gap: var(--space-2); padding-top: var(--space-2); border-top: var(--hairline-width) solid var(--border-card, var(--border)); }
.wb-pr textarea { width: 100%; resize: vertical; }
.wb-pr-link { color: var(--primary); font-size: var(--fs-xs); overflow-wrap: anywhere; }
</style>
