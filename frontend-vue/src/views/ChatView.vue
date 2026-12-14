<script setup lang="ts">
import { ref, computed, reactive, shallowRef, inject, onMounted, onUnmounted, nextTick, watch, h } from 'vue'
import { narrowSidebarQuery } from '../composables/layoutBreakpoints'
import { Button, Input, Modal, Checkbox, Alert, Dropdown, Menu, MenuItem, MenuDivider, SubMenu } from 'ant-design-vue'
import { MenuOutlined, CopyOutlined, LinkOutlined, CloseOutlined, PushpinOutlined } from '@ant-design/icons-vue'
import {
  PanelLeftClose, PanelLeftOpen, Clock, Columns2, FolderOpen, History,
  Map as MapIcon, Search, Ellipsis, LayoutGrid, Globe,
} from '@lucide/vue'
import {
  api, createSSEConnection, submitApproval, submitAnswer, steerRun,
  getChatSessionMessages, resolveMediaUrl, listModels,
  createAgent, interruptAgentRun, registerAuthScopedReset, SSE_SILENT_TIMEOUT_MS,
  getSessionIsolation, rewindConversation,
} from '../api'
import type { LlmModel, SSEHandle } from '../api'
import { requestTurnStop, type TurnRef, type TurnStopState } from '../composables/useTurnStop'
import { getSessionMetrics, getSessionRuntime, putSessionRuntime, type SessionRuntime } from '../api/sessionRuntime'
import { getProjectVcs, initProjectVcs } from '../api/projectVcs'
import { listPersonas, type Persona } from '../api/personas'
import FloatingPanel from '../components/common/FloatingPanel.vue'
import MarqueeText from '../components/common/MarqueeText.vue'
import { TOPBAR_SLOTS, type TopbarSlots } from '../components/shell/topbarSlots'
import SubAgentPane from '../components/chat/SubAgentPane.vue'
import {
  openSubagentDock,
  setSubagentDockOpen,
  subagentDockOpen,
  subagentFocusRequest,
  toggleSubagentDock,
} from '../components/chat/useSubAgentDock'
import SessionStatsPanel from '../components/chat/SessionStatsPanel.vue'
import ChatHealthPanel from '../components/chat/ChatHealthPanel.vue'
import { fetchComponentsHealth, isComponentUp, type ComponentsHealth } from '../api/systemHealth'
import { fetchBrowserRuntimeStatus } from '../api/systemHealth'
import ChatReferenceDock from '../components/chat/ChatReferenceDock.vue'
import BrowserViewPanel from '../components/chat/BrowserViewPanel.vue'
import { browserDockOpen, toggleBrowserDock } from '../components/chat/useBrowserDock'
import ZCodeSidebar from '../components/shell/ZCodeSidebar.vue'
import { useAuthStore } from '../stores/auth'
import { privateKey } from '../utils/privateStorage'
import { playUiSound } from '../utils/uiSounds'
import { planReconnect } from '../utils/streamReattach'
import { reportDiag } from '../utils/frontendDiagnostics'
import { shouldFinalizeStaleTurn } from '../components/chat/staleTurn'
import { notify } from '../utils/notify'
import { consumeQuickAsk, consumeQuickAskText, onQuickAsk, onQuickAskText } from '../utils/quickAsk'
import { useThemeStore } from '../stores/theme'
import { useChatSessionStore } from '../stores/chatSession'
import { useChatRunState } from '../composables/useChatRunState'
import { useBackgroundJobs } from '../composables/useBackgroundJobs'
import { isTerminalJob } from '../api/jobs'
import { useChatStreamText } from '../composables/useChatStreamText'
import { createSseDispatcher, type ContextSnapshot } from '../composables/useChatSse'
import { storeToRefs } from 'pinia'
import { useRoute, useRouter } from 'vue-router'
import type { LocationQuery } from 'vue-router'
import ChatSidePanel from '../components/chat/ChatSidePanel.vue'
import type { ZcodePluginCommand } from '../api/zcodeCommands'
import { expandPluginCommand, pluginSkillLabel } from '../components/chat/pluginCommands'
import { listZcodePlugins } from '../api/zcodePlugins'
import { pluginUiEntry, type PluginSurfaceInfo } from '../components/plugins/pluginEntry'
import type { SubagentEvent } from '../api/subagent'
import MessageList from '../components/chat/MessageList.vue'
import MessageItem from '../components/chat/MessageItem.vue'
import ToolCallCard from '../components/chat/ToolCallCard.vue'
import ToolResultBlock from '../components/chat/ToolResultBlock.vue'
import ChatEmptyHero from '../components/chat/ChatEmptyHero.vue'
import ChatInput from '../components/chat/ChatInput.vue'
import WorkbenchPanel from '../components/workbench/WorkbenchPanel.vue'
import { revealInWorkbench, setWorkbenchOpen, toggleWorkbench, workbenchOpen } from '../components/workbench/useWorkbench'
import { collectAgentWrittenPaths, normalizeForCompare, writePathOfToolCall } from '../components/workbench/agentTouched'
import {
  activateProjectTab,
  closeOtherProjectTabs,
  closeProjectTab,
  deactivateProjectTab,
  ensureProjectTab,
  forgetProjectSession,
  isProjectPinned,
  moveProjectTab,
  toggleProjectPinned,
  hasProjectWorkbench,
  lastProjectSession,
  loadProjectWorkspace,
  projectWorkbenchOpen,
  pruneProjectWorkspace,
  rememberProjectSession,
  setProjectWorkbench,
  useProjectWorkspace,
} from '../composables/useProjectWorkspace'
import { listProjects, listProjectSessions, listUnassignedSessions } from './sessionmap/projectsApi'
import type { ProjectSummary } from './sessionmap/types'
import SessionMapView from './sessionmap/SessionMapView.vue'
import { pickStreamPreview } from './sessionmap/streamPreview'
import ChatSetupTour from '../components/chat/ChatSetupTour.vue'
import OnboardingGuide from '../components/chat/OnboardingGuide.vue'
import { useNewUserOnboarding, markFirstMessageDone } from '../composables/useNewUserOnboarding'
import { TOUR_ANCHORS, type TourReason } from '../composables/useOnboardingTour'
import { useChatShare } from '../composables/useChatShare'
import { useApprovalEdit, type PendingApproval } from '../composables/useApprovalEdit'
import { usePlanApproval } from '../composables/usePlanApproval'
import {
  claimTicket,
  createInteractionScope,
  type ScopedApproval,
  type ScopedQuestion,
} from '../components/chat/interactionScope'
import {
  notifyInteractionsChanged,
  type LiveTicketRef,
} from '../components/chat/pendingReconcile'
import { useTranscriptSearch } from '../composables/useTranscriptSearch'
import { useTodoPanel } from '../composables/useTodoPanel'
import { boardFromHistory } from '../components/chat/todoProjection'
import TodoPanel from '../components/chat/TodoPanel.vue'
import { useSessionMeta } from '../composables/useSessionMeta'
import { usePanelCollapse } from '../composables/usePanelCollapse'
import { useSessionActivity } from '../composables/useSessionActivity'
import { useSubagentStream } from '../composables/useSubagentStream'
import { useComposerBridge } from '../composables/useComposerBridge'
import { useSessionSwitch, projectHistory, HISTORY_PAGE_SIZE } from '../composables/useSessionSwitch'
import { useMessageFailure } from '../composables/useMessageFailure'
import { useKeyboardShortcuts } from '../composables/useKeyboardShortcuts'
import { SHORTCUT_CATALOG, type ShortcutId } from '../config/shortcutCatalog'
import SaveToKnowledgeDialog from '../components/chat/SaveToKnowledgeDialog.vue'
import SaveToMemoryDialog from '../components/chat/SaveToMemoryDialog.vue'
import ShortcutsHelpModal from '../components/chat/ShortcutsHelpModal.vue'
import { CloudUploadOutlined } from '@ant-design/icons-vue'
import { sessionToMarkdown } from '../utils/sessionMarkdown'
import { sessionToAgent, agentBindingsFromContext } from '../utils/sessionAgent'
import ChatStatusBar from '../components/chat/ChatStatusBar.vue'
import ChatDisplaySettings from '../components/chat/ChatDisplaySettings.vue'
import AskCard from '../components/chat/AskCard.vue'
import ChatAttentionTray from '../components/chat/ChatAttentionTray.vue'
import PlanApprovalCard from '../components/chat/PlanApprovalCard.vue'
import InteractionInbox from '../components/chat/InteractionInbox.vue'
import InteractionBadge from '../components/chat/InteractionBadge.vue'
import SessionIsolationMenu from '../components/chat/SessionIsolationMenu.vue'
import CallChainTimeline from '../components/CallChainTimeline.vue'
import { ExportOutlined, BulbOutlined, BulbFilled, FontSizeOutlined, RobotOutlined, DatabaseOutlined, SwapOutlined } from '@ant-design/icons-vue'
import { effortLabelOf, normalizeEffort } from '../components/chat/effort'
import { splitThinking, stripUserInputTag, formatClock, formatSize, countItemsAfter, mergeTurnStats } from '../components/chat/chat-types'
import { normalizeMeta } from '../components/chat/chat-history'
import { describeApiError } from '../utils/apiError'
import { getUsageBudget } from '../api/usage'
import { evaluateBudget } from '../utils/budgetWarning'
import { buildWorkbenchContext, chipsFromWorkbenchContext, clampKbWeight, CONTEXT_QUERY_KEYS, DEFAULT_KB_WEIGHT, parseContextQuery, type ContextChip } from '../components/chat/contextChips'
import type { ChatItem, ChatSession, ChatAttachment, TurnStatsItem, TextItem } from '../components/chat/chat-types'

import { useI18n } from 'vue-i18n'
const { t } = useI18n()
const authStore = useAuthStore()
const themeStore = useThemeStore()
const route = useRoute()
const router = useRouter()

const topbarSlots = inject<TopbarSlots | null>(TOPBAR_SLOTS, null)

const toolbarMenuItems = computed(() => [
  { key: 'export', label: t('common.export_as_markdown'), icon: () => h(ExportOutlined), disabled: !items.value.length },
  { key: 'save_kb', label: t('knowledge.save_to_knowledge_base'), icon: () => h(CloudUploadOutlined), disabled: !hasSessionContent.value },
  { key: 'save_memory', label: t('common.remember_this'), icon: () => h(DatabaseOutlined), disabled: !hasSessionContent.value },
  { key: 'save_agent', label: t('agent.save_as_agent'), icon: () => h(RobotOutlined), disabled: !hasSessionContent.value || savingAgent.value },
  { type: 'divider' as const },
  { key: 'display', label: t('settings.display_settings'), icon: () => h(FontSizeOutlined) },
  { key: 'swap_layout', label: layoutSwapped.value ? t('common.layout_sidebar_on_right') : t('common.layout_sidebar_on_left'), icon: () => h(SwapOutlined) },
  { key: 'theme', label: themeStore.isDark ? t('common.switch_to_light_mode') : t('common.switch_to_dark_mode'), icon: () => h(themeStore.isDark ? BulbFilled : BulbOutlined) },
])

const displaySettingsOpen = ref(false)
const saveToKbOpen = ref(false)
const saveToMemoryOpen = ref(false)
const hasSessionContent = computed(
  () =>
    (activeSession.value?.title || '').trim() !== '' ||
    items.value.some(i => i.kind === 'text' && ((i as TextItem).content || '').trim() !== ''),
)
const sessionMarkdownForDialog = computed(() =>
  saveToKbOpen.value || saveToMemoryOpen.value
    ? sessionToMarkdown(items.value, activeSession.value?.title || '')
    : '',
)
const saveAgentOpen = ref(false)
const savingAgent = ref(false)
const agentDraft = ref({ name: '', description: '', system_prompt: '' })

function openSaveAsAgent() {
  const draft = sessionToAgent(items.value, activeSession.value?.title || '')
  if (!draft) {
    notify.warning(t('chat.this_session_has_no_text_worth_saving'))
    return
  }
  agentDraft.value = draft
  saveAgentOpen.value = true
}

async function saveAsAgent() {
  const draft = agentDraft.value
  const name = draft.name.trim()
  if (!name) {
    notify.warning(t('agent.please_enter_agent_name'))
    return
  }
  savingAgent.value = true
  try {
    const bindings = agentBindingsFromContext(buildContext())
    await createAgent({
      name,
      description: draft.description,
      system_prompt: draft.system_prompt,
      enabled: true,
      ...bindings,
    })
    const inherited = [
      bindings.kb_id ? t('knowledge.knowledge_base') : '',
      bindings.skills?.length ? t('agent.n_skills', { n: bindings.skills.length }) : '',
      bindings.plugins?.length ? t('common.n_plugins', { n: bindings.plugins.length }) : '',
    ].filter(Boolean)
    notify.success(
      inherited.length
        ? t('agent.created_agent_name_inheriting_this_conversation_s_list_adjust_on_the_agents_page', {
            name,
            list: inherited.join('、'),
          })
        : t('agent.created_agent_name_adjust_it_on_the_agents_page', { name }),
    )
    saveAgentOpen.value = false
  } catch (e) {
    notify.error(t('errors.failed_to_create_agent_error', { error: describeApiError(e) }))
  } finally {
    savingAgent.value = false
  }
}

const LAYOUT_SWAP_KEY = 'chiron.chat.swapLayout'
const layoutSwapped = ref(readLayoutSwap())

function readLayoutSwap(): boolean {
  try {
    return localStorage.getItem(LAYOUT_SWAP_KEY) === '1'
  } catch {
    return false
  }
}

function toggleLayout() {
  layoutSwapped.value = !layoutSwapped.value
  try {
    localStorage.setItem(LAYOUT_SWAP_KEY, layoutSwapped.value ? '1' : '0')
  } catch {
  }
}

function onToolbarMenu(info: { key: string | number }) {
  if (info.key === 'export') exportMarkdown()
  else if (info.key === 'save_kb') saveToKbOpen.value = true
  else if (info.key === 'save_memory') saveToMemoryOpen.value = true
  else if (info.key === 'save_agent') openSaveAsAgent()
  else if (info.key === 'display') displaySettingsOpen.value = true
  else if (info.key === 'theme') themeStore.toggleTheme()
  else if (info.key === 'swap_layout') toggleLayout()
}

const {
  searchOpen,
  searchQuery,
  searchCursor,
  searchInputRef,
  searchMatches,
  openSearch,
  closeSearch,
  gotoMatch,
} = useTranscriptSearch({
  items: () => items.value,
  focus: (index) => {
    trajectoryFocus.value = index
    trajectoryToken.value++
  },
})

const lastTurnStats = computed<TurnStatsItem | null>(() => {
  for (let i = items.value.length - 1; i >= 0; i--) {
    const item = items.value[i]
    if (item?.kind === 'turn_stats') return item
  }
  return null
})

const statsOpen = ref(false)

const SPLIT_SESSION_KEY = 'chiron:chat-split-session:v1'

function readSplitSession(): string {
  try {
    return globalThis.localStorage?.getItem(SPLIT_SESSION_KEY) || ''
  } catch {
    return ''
  }
}

const splitSessionId = ref(readSplitSession())
watch(splitSessionId, (id) => {
  try {
    if (id) globalThis.localStorage?.setItem(SPLIT_SESSION_KEY, id)
    else globalThis.localStorage?.removeItem(SPLIT_SESSION_KEY)
  } catch {
  }
})

const RIGHT_DOCK_TAB_KEY = 'chiron:chat-right-dock:v1'
function readRightDockTab(): 'reference' | 'subagent' {
  try {
    return globalThis.localStorage?.getItem(RIGHT_DOCK_TAB_KEY) === 'subagent' ? 'subagent' : 'reference'
  } catch {
    return 'reference'
  }
}
const rightDockTab = ref<'reference' | 'subagent'>(readRightDockTab())
watch(rightDockTab, (tab) => {
  try {
    globalThis.localStorage?.setItem(RIGHT_DOCK_TAB_KEY, tab)
  } catch {
  }
})
watch(splitSessionId, (id) => { if (id) rightDockTab.value = 'reference' })
watch(subagentDockOpen, (open) => { if (open) rightDockTab.value = 'subagent' })

function toggleSplit() {
  if (splitSessionId.value) {
    splitSessionId.value = ''
    return
  }
  const prev = sessions.value.find(s => s.id !== activeSessionId.value)
  if (!prev) {
    notify.info(t('chat.no_other_session_available_as_reference'))
    return
  }
  splitSessionId.value = prev.id
}

const splitTitle = computed(() => {
  const s = sessions.value.find(x => x.id === splitSessionId.value)
  return s?.title || splitSessionId.value.slice(0, 8)
})

interface SessionPickerGroup {
  id: string
  name: string
  sessions: ChatSession[]
}

const sessionPickerGroups = ref<SessionPickerGroup[] | null>(null)
const sessionPickerLoading = ref(false)

function toPickerSession(s: { id: string; title: string; updated_at: string }): ChatSession {
  return {
    id: s.id,
    title: s.title,
    created_at: s.updated_at,
    updated_at: s.updated_at,
  }
}

async function loadSessionPickerGroups(): Promise<void> {
  if (sessionPickerLoading.value) return
  sessionPickerLoading.value = true
  try {
    const projects = allProjects.value.length ? allProjects.value : await listProjects()
    if (!allProjects.value.length) allProjects.value = projects
    const results = await Promise.all([
      listUnassignedSessions().catch(() => []),
      ...projects.map(p => listProjectSessions(p.id).catch(() => [])),
    ])
    const unassigned = results[0]
    const groups: SessionPickerGroup[] = projects.map((p, i) => ({
      id: p.id,
      name: p.name || p.root_path || p.id,
      sessions: results[i + 1].map(toPickerSession),
    }))
    groups.push({
      id: '__unassigned__',
      name: t('chat.projects_unassigned'),
      sessions: unassigned.map(toPickerSession),
    })
    sessionPickerGroups.value = groups
  } finally {
    sessionPickerLoading.value = false
  }
}

const floatingBottomInset = 160


const availableModels = ref<LlmModel[]>([])
const contextWindow = computed(() => {
  const name = llmModel.value
  if (!name) return null
  return availableModels.value.find(m => m.name === name)?.context_window || null
})
listModels()
  .then(models => {
    availableModels.value = models
    if (!llmModel.value && models.length) {
      llmModel.value = models[0].name
    }
  })
  .catch(() => { availableModels.value = [] })

const chatSessionStore = useChatSessionStore()
const {
  sessions,
  activeSessionId,
  activeProject,
  activeProjectError,
  activeProjectResolved,
  activeSession,
} = storeToRefs(chatSessionStore)
const refreshActiveProject = chatSessionStore.refreshActiveProject

const {
  chatInputRef,
  onQuoteText,
  onWorkbenchReference,
  onMentionAdd,
  applyChatPrefill,
  outbox,
  outboxPreview,
  retrieveOutbox,
  retryOutbox,
  discardOutbox,
  queueFailedSend,
} = useComposerBridge({
  sessionId: () => activeSessionId.value,
  userId: () => authStore.user?.id,
  contextChips: () => contextChips.value,
  setContextChips: (chips) => { contextChips.value = chips },
  persistRuntime: (patch) => persistRuntime(patch),
  sendMessage: (text, attachments) => sendMessage(text, attachments),
})


const activeProjectId = computed(() => activeProject.value?.id || '')

const zcodeHeaderTitle = computed(() =>
  [activeProject.value?.name || '', activeSession.value?.title || '']
    .filter(Boolean)
    .join(' · '),
)

const ZCODE_SIDEBAR_OPEN_KEY = 'chiron-zcode-sidebar-open'
function readZcodeSidebarOpen(): boolean {
  try {
    return localStorage.getItem(ZCODE_SIDEBAR_OPEN_KEY) !== '0'
  } catch {
    return true
  }
}
const zcodeSidebarOpen = ref(readZcodeSidebarOpen())
const zcodeSidebarRef = ref<InstanceType<typeof ZCodeSidebar> | null>(null)
const zcodeSidebarEnabled = computed(() => themeStore.activeThemeId === 'zcode')
const zcodeSidebarVisible = computed(
  () => zcodeSidebarEnabled.value && zcodeSidebarOpen.value,
)
const zcodeSidebarNarrow = ref(false)
let zcodeSidebarMql: MediaQueryList | null = null
function syncZcodeSidebarNarrow() {
  zcodeSidebarNarrow.value = zcodeSidebarMql?.matches ?? false
}
onMounted(() => {
  zcodeSidebarMql = window.matchMedia(narrowSidebarQuery())
  syncZcodeSidebarNarrow()
  zcodeSidebarMql.addEventListener?.('change', syncZcodeSidebarNarrow)
})
onUnmounted(() => {
  zcodeSidebarMql?.removeEventListener?.('change', syncZcodeSidebarNarrow)
  zcodeSidebarMql = null
})

function toggleZcodeSidebar() {
  zcodeSidebarOpen.value = !zcodeSidebarOpen.value
  try {
    localStorage.setItem(ZCODE_SIDEBAR_OPEN_KEY, zcodeSidebarOpen.value ? '1' : '0')
  } catch {
  }
}

async function onZCodeOpenSession(id: string, projectId?: string) {
  if (projectId) ensureProjectTab(projectId)
  await switchSession(id)
}

async function onZCodeCreateSession(projectId?: string) {
  if (projectId) ensureProjectTab(projectId)
  await createSession(projectId)
  zcodeSidebarRef.value?.refresh()
}

async function onZCodeBindingChanged() {
  await refreshActiveProject()
  zcodeSidebarRef.value?.refresh()
}

function onZCodeOpenCanvas(projectId: string) {
  ensureProjectTab(projectId)
  synapseMapOpen.value = true
}

const projectWorkspace = useProjectWorkspace()
const allProjects = ref<ProjectSummary[]>([])
const projectNames = ref<Record<string, string>>({})
let pendingWorkbenchRestore = ''
let initialWorkbenchRestored = false
const projectTabsRef = ref<HTMLElement | null>(null)

const convTitle = computed(() =>
  unifiedMode.value ? t('workflow.unified_task') : (activeSession.value?.title || 'Chiron'),
)

const openProjectTabs = computed(() =>
  projectWorkspace.open.map((id) => {
    const name = projectNames.value[id] || id
    const merged = projectWorkspace.active === id && activeProjectId.value === id && convTitle.value
      ? `${name} · ${convTitle.value}`
      : name
    return { id, name, label: merged }
  }),
)
const projectPickerOptions = computed(() =>
  allProjects.value.filter(p => !projectWorkspace.open.includes(p.id)),
)

async function refreshProjectCatalogue(): Promise<boolean> {
  try {
    const list = await listProjects()
    allProjects.value = list
    projectNames.value = Object.fromEntries(
      list.map(p => [p.id, p.name || p.root_path || p.id]),
    )
    return true
  } catch {
    return false
  }
}

async function switchProjectTab(projectId: string): Promise<void> {
  if (!projectId) return
  activateProjectTab(projectId)
  pendingWorkbenchRestore = projectId

  let list: Awaited<ReturnType<typeof listProjectSessions>> | null = null
  let triedList = false
  const remembered = lastProjectSession(projectId)
  if (remembered && sessions.value.some(s => s.id === remembered)) {
    try {
      triedList = true
      list = await listProjectSessions(projectId)
    } catch {
      list = null
    }
    if (list && list.some(s => s.id === remembered)) {
      await switchSession(remembered)
      return
    }
  }
  if (!triedList) {
    try {
      list = await listProjectSessions(projectId)
    } catch {
      list = null
    }
  }
  const target = list?.[0]?.id || ''
  if (target) {
    await switchSession(target)
  } else if (list === null) {
    pendingWorkbenchRestore = ''
  } else {
    await createSession(projectId)
  }
}

function closeProjectTabAndMaybeSwitch(projectId: string): void {
  const wasActive = projectWorkspace.active === projectId
  const next = closeProjectTab(projectId)
  if (wasActive && next) void switchProjectTab(next)
}

function onProjectPickerOpenChange(open: boolean): void {
  if (open) void refreshProjectCatalogue()
}

function onProjectPickerClick(info: { key: string | number }): void {
  const id = String(info?.key || '')
  if (!id || id === '__empty') return
  void switchProjectTab(id)
}

const projectTabSessions = ref<Record<string, ChatSession[]>>({})
const draggingTabId = ref('')

async function refreshProjectSessions(projectId: string): Promise<void> {
  if (!projectId) return
  try {
    projectTabSessions.value = {
      ...projectTabSessions.value,
      [projectId]: (await listProjectSessions(projectId)).map(s => ({
        id: s.id,
        title: s.title || '',
      } as ChatSession)),
    }
  } catch {
    projectTabSessions.value = { ...projectTabSessions.value, [projectId]: [] }
  }
}

async function loadAllProjectSessions(): Promise<void> {
  await refreshProjectCatalogue()
  await Promise.all(allProjects.value.map(p => refreshProjectSessions(p.id)))
}

function openProjectSession(projectId: string, sessionId: string): void {
  if (!projectId || !sessionId) return
  ensureProjectTab(projectId)
  activateProjectTab(projectId)
  rememberProjectSession(projectId, sessionId)
  void switchSession(sessionId)
}

function onAddMenuOpen(open: boolean): void {
  if (open) void loadAllProjectSessions()
}

function onAddMenuClick(info: { key: string | number }): void {
  const key = String(info?.key || '')
  if (!key) return
  if (key === 'new') {
    void createSession()
    return
  }
  if (key.startsWith('new:')) {
    const pid = key.slice(4)
    ensureProjectTab(pid)
    activateProjectTab(pid)
    void createSession(pid)
    return
  }
  if (key.startsWith('open:')) {
    const rest = key.slice(5)
    const cut = rest.indexOf(':')
    if (cut > 0) openProjectSession(rest.slice(0, cut), rest.slice(cut + 1))
  }
}

async function refreshProjectTab(projectId: string): Promise<void> {
  await refreshProjectCatalogue()
  await refreshProjectSessions(projectId)
  if (projectWorkspace.active === projectId && activeSessionId.value) {
    await switchSession(activeSessionId.value, { force: true })
  }
}

function onTabContextOpen(open: boolean, projectId: string): void {
  if (open) void refreshProjectSessions(projectId)
}

function onTabMenuClick(info: { key: string | number }, projectId: string): void {
  const key = String(info?.key || '')
  if (key.startsWith('session:')) {
    openProjectSession(projectId, key.slice(8))
    return
  }
  switch (key) {
    case 'open':
      void switchProjectTab(projectId)
      break
    case 'refresh':
      void refreshProjectTab(projectId)
      break
    case 'pin':
      toggleProjectPinned(projectId)
      break
    case 'close':
      closeProjectTabAndMaybeSwitch(projectId)
      break
    case 'close-others': {
      const keep = closeOtherProjectTabs(projectId)
      if (keep) void switchProjectTab(keep)
      break
    }
  }
}

function onTabDragStart(event: DragEvent, projectId: string): void {
  draggingTabId.value = projectId
  if (event.dataTransfer) {
    event.dataTransfer.effectAllowed = 'move'
    event.dataTransfer.setData('text/plain', projectId)
  }
}

function onTabDrop(event: DragEvent, targetId: string): void {
  event.preventDefault()
  const source = draggingTabId.value
  draggingTabId.value = ''
  if (source) moveProjectTab(source, targetId)
}

async function focusAdjacentProjectTab(delta: number): Promise<void> {
  const ids = projectWorkspace.open
  if (ids.length < 2) return
  const current = Math.max(0, ids.indexOf(projectWorkspace.active))
  const next = ids[(current + delta + ids.length) % ids.length]
  if (next === projectWorkspace.active) return
  await switchProjectTab(next)
  await nextTick()
  const el = projectTabsRef.value?.querySelector<HTMLElement>(
    `[data-project-id="${next}"]`,
  )
  el?.focus()
  el?.scrollIntoView({ block: 'nearest', inline: 'nearest' })
}

watch(
  () => [activeProject.value?.id || '', activeSessionId.value, activeProjectResolved.value] as const,
  ([projectId, sessionId]) => {
    if (!projectId) {
      if (activeProjectResolved.value && !activeProjectError.value) {
        deactivateProjectTab()
        if (sessionId) forgetProjectSession(sessionId)
      }
      return
    }
    ensureProjectTab(projectId)
    activateProjectTab(projectId)
    if (sessionId) rememberProjectSession(projectId, sessionId)
    if (pendingWorkbenchRestore === projectId) {
      pendingWorkbenchRestore = ''
      workbenchOpen.value = projectWorkbenchOpen(projectId)
    } else if (!initialWorkbenchRestored) {
      initialWorkbenchRestored = true
      if (hasProjectWorkbench(projectId)) {
        workbenchOpen.value = projectWorkbenchOpen(projectId)
      }
    }
  },
)

watch(workbenchOpen, open => {
  if (activeProjectId.value) setProjectWorkbench(activeProjectId.value, open)
})

const workbenchRef = ref<InstanceType<typeof WorkbenchPanel> | null>(null)
let pendingDiffRefresh = false

function onWorkbenchFixRequest(payload: {
  items: Array<{ path: string; comment: string; lines: string[] }>
}) {
  const items = (payload?.items || []).filter(item => String(item.comment || '').trim())
  if (!items.length) return
  const prompt = items
    .map(item => t('chat.workbench_review_prompt', {
      path: item.path,
      comment: String(item.comment).trim(),
      diff: item.lines.join('\n').replaceAll('```', '`` `'),
    }))
    .join('\n\n')
  pendingDiffRefresh = true
  void sendMessage(prompt)
}

const todoPanel = useTodoPanel()
const todoBoard = computed(() => todoPanel.boardOf(activeSessionId.value))

const {
  runtimes,
  runOf,
  currentRun,
  liveRunSessionIds,
  writingRun,
  withRun,
  loading,
  items,
  streamState,
  contextSnapshot,
  budgetSnapshot,
  cacheSnapshot,
  lastCompaction,
  verificationSnapshot,
  sessionCostCents,
  turnStartedAt,
} = useChatRunState(() => activeSessionId.value)

watch(loading, (now, before) => {
  if (before && !now && pendingDiffRefresh) {
    pendingDiffRefresh = false
    void workbenchRef.value?.refreshDiff?.()
  }
})

const agentWrittenPaths = computed(() => collectAgentWrittenPaths(items.value))

const turnWrittenPaths = ref<string[]>([])

const activeNetworkPolicy = ref<'offline' | 'default' | 'inherit'>('inherit')

const browserUnavailableReason = ref('')
let browserStatusChecked = false

async function refreshBrowserRuntime(): Promise<void> {
  if (browserStatusChecked) return
  browserStatusChecked = true
  const status = await fetchBrowserRuntimeStatus()
  if (!status) return
  browserUnavailableReason.value = status.available ? '' : String(status.hint || '')
}

function pushNetworkPolicyToHost(policy: string): void {
  const host = (globalThis as {
    chironDesktop?: { browserView?: { setNetworkPolicy?: (p: string) => Promise<boolean> } }
  }).chironDesktop
  void host?.browserView?.setNetworkPolicy?.(policy)?.catch(() => false)
}

async function refreshActiveNetworkPolicy(): Promise<void> {
  const sid = activeSessionId.value
  if (!sid) {
    activeNetworkPolicy.value = 'inherit'
    return
  }
  try {
    const iso = await getSessionIsolation(sid)
    const effective = iso?.effective?.network_policy
    activeNetworkPolicy.value = effective === 'offline' ? 'offline' : 'default'
  } catch {
    activeNetworkPolicy.value = 'offline'
  }
  pushNetworkPolicyToHost(activeNetworkPolicy.value)
}
function noteTurnWrite(d: Record<string, unknown>): void {
  const path = writePathOfToolCall(String(d.name ?? ''), d.arguments)
  if (!path) return
  const key = normalizeForCompare(path)
  if (!key) return
  if (turnWrittenPaths.value.some(p => normalizeForCompare(p) === key)) return
  turnWrittenPaths.value = [...turnWrittenPaths.value, path]
}
const sseBySession = reactive(new Map<string, SSEHandle>())
const sseLastIdBySession = new Map<string, string>()
let unregisterAuthScopedReset: (() => void) | undefined
let unsubQuickAsk: (() => void) | undefined
let unsubQuickAskText: (() => void) | undefined

function hasSessionStream(sid: string): boolean {
  return !!sid && sseBySession.has(sid)
}

// ---- 静默收尾（桌面端专用兜底） ----
//
// 桌面模式走 Wails 事件桥，`openEventStream` 一旦走桥就直接 return，
// 外层的心跳看门狗 / autoReconnect / onError **全部被跳过**，桥本身也没有静默检测。
// 所以只要丢一帧终态事件（done / turn_done），`loading` 与 `item.streaming`
// 就永远不会翻转 —— 用户看到的就是「agent 答完了，但一直显示生成中，
// 而且这段文本一直是未渲染的纯文本」。这里按「静默时长」补一次收尾。
const lastFrameAtBySession = new Map<string, number>()
const STALE_TURN_TICK_MS = 2000
let staleTurnTimer: ReturnType<typeof setInterval> | null = null

function noteSessionFrame(sid: string): void {
  if (sid) lastFrameAtBySession.set(sid, Date.now())
}

function finalizeStaleTurns(): void {
  const now = Date.now()
  for (const [sid, run] of runtimes) {
    if (!run.loading) continue
    const runningTools = run.items.filter(
      item => item.kind === 'tool_call' && item.status === 'running',
    ).length
    const pendingInteractions =
      interactionScope.approvalsOf(sid).length + interactionScope.questionsOf(sid).length
    const silentMs = now - (lastFrameAtBySession.get(sid) ?? 0)
    if (!shouldFinalizeStaleTurn({
      loading: run.loading,
      lastFrameAt: lastFrameAtBySession.get(sid) ?? 0,
      now,
      runningTools,
      pendingInteractions,
    })) {
      continue
    }
    reportDiag('sse-watchdog', { action: 'finalize-stale', sid, silentMs })
    withRun(run, () => flushStreamingFlags())
    run.loading = false
    if (activeSessionId.value === sid) {
      loading.value = false
      stopTurnTimer()
    }
    closeSessionStream(sid)
  }
}

function startStaleTurnGuard(): void {
  if (staleTurnTimer !== null) return
  staleTurnTimer = setInterval(finalizeStaleTurns, STALE_TURN_TICK_MS)
}

function stopStaleTurnGuard(): void {
  if (staleTurnTimer === null) return
  clearInterval(staleTurnTimer)
  staleTurnTimer = null
}

onMounted(startStaleTurnGuard)
onUnmounted(stopStaleTurnGuard)

function attachSessionStream(
  sessionId: string,
  options: { sinceEventId?: string; userItemId?: string } = {},
): void {
  if (!sessionId) return
  closeSessionStream(sessionId)
  // 建流即视为「这一轮有活动」，否则静默守卫会因为没有基线时间戳而永远不动。
  noteSessionFrame(sessionId)
  const handle = createSSEConnection(
    sessionId,
    (raw, meta) => {
      noteSessionFrame(sessionId)
      withRun(runOf(sessionId), () => onSSEMessage(raw, sessionId, meta?.id))
    },
    () => {
      runOf(sessionId).loading = false
      if (activeSessionId.value === sessionId) {
        loading.value = false
        stopTurnTimer()
      }
      connectionLost.value = true
      closeSessionStream(sessionId)
      if (options.userItemId) markMessageFailed(options.userItemId, t('common.connection_lost'))
      playUiSound('disconnected')
    },
    {
      initialLastEventId:
        options.sinceEventId || sseLastIdBySession.get(sessionId) || '',
      autoReconnect: true,
      heartbeatTimeoutMs: SSE_SILENT_TIMEOUT_MS,
      onLastEventId: (id) => sseLastIdBySession.set(sessionId, id),
    },
  )
  sseBySession.set(sessionId, handle)
}

function closeSessionStream(sid: string): void {
  const handle = sid ? sseBySession.get(sid) : undefined
  if (!handle) return
  sseBySession.delete(sid)
  handle.close()
}

function closeAllSessionStreams(): void {
  for (const sid of [...sseBySession.keys()]) closeSessionStream(sid)
}

const { markMessageFailed, describeFailureMeta, repairSession } = useMessageFailure({
  items,
  activeSessionId,
})

const currentTraceId = ref('')

const interactionScope = createInteractionScope()

const pendingApprovals = computed<readonly ScopedApproval[]>(
  () => interactionScope.approvalsOf(activeSessionId.value),
)
const pendingQuestions = computed<readonly ScopedQuestion[]>(
  () => interactionScope.questionsOf(activeSessionId.value),
)
const liveInteractionTickets = computed<LiveTicketRef[]>(() => [
  ...interactionScope.approvalsOf(activeSessionId.value)
    .map(t => ({ id: t.id, kind: 'approval' as const, toolCallId: t.id })),
  ...interactionScope.questionsOf(activeSessionId.value)
    .map(t => ({ id: t.id, kind: 'question' as const, toolCallId: t.id })),
])
const livePendingIds = computed<string[]>(() => [...interactionScope.liveIds()])

watch(() => interactionScope.approvalCount(), (n, prev) => {
  if (n > prev) playUiSound('tool-pending')
})
const approvalTick = ref(0)
const APPROVAL_TIMEOUT_MS = 300_000
let approvalTimer: ReturnType<typeof setInterval> | null = null

function approvalRemain(a: PendingApproval): number {
  void approvalTick.value
  if (!a?.expiresAt) return 0
  return Math.max(0, Math.ceil((a.expiresAt - Date.now()) / 1000))
}

function ensureApprovalTimer() {
  if (approvalTimer) return
  approvalTimer = setInterval(() => {
    approvalTick.value++
    const remaining = interactionScope.sweepApprovals(Date.now())
    if (remaining === 0 && approvalTimer) {
      clearInterval(approvalTimer)
      approvalTimer = null
    }
  }, 1000)
}

async function resolveApproval(
  a: PendingApproval,
  approved: boolean,
  editedArguments?: string,
): Promise<boolean> {
  const ticket = a as ScopedApproval
  const ownerSession = String(ticket.sessionId || '')
  const claim = claimTicket(ticket, {
    sessionId: activeSessionId.value,
    gen: ownerSession ? runOf(ownerSession).gen : 0,
  })
  if (!claim.ok) {
    console.warn('[chat] approval submit rejected', {
      reason: claim.reason,
      id: ticket.id,
      owner: ownerSession,
      view: activeSessionId.value,
    })
    return false
  }
  interactionScope.setBusy('approval', ticket.id, true)
  let acknowledged = false
  try {
    acknowledged = await submitApproval({
      session_id: ownerSession,
      tool_call_id: ticket.id,
      approved: editedArguments ? true : approved,
      decision: editedArguments ? 'edit' : approved ? 'approve' : 'reject',
      ...(editedArguments ? { arguments: editedArguments } : {}),
    })
  } catch (e) {
    interactionScope.markFailed('approval', ticket.id, describeApiError(e))
    notify.error(t('errors.approval_submission_failed_please_retry'))
    return false
  }
  if (!acknowledged) {
    interactionScope.markFailed(
      'approval',
      ticket.id,
      t('errors.approval_not_effective_may_have_timed_out'),
    )
    return false
  }
  interactionScope.settle('approval', ticket.id)
  clearApprovalEdit(ticket.id)
  settleInteractionViews()
  return true
}

function settleInteractionViews() {
  notifyInteractionsChanged()
  void interactionInboxRef.value?.refresh()
}

const {
  approvalEdit,
  toggleApprovalEdit,
  onApprovalEditInput,
  clearApprovalEdit,
  submitApprovalEdit,
} = useApprovalEdit({ resolveApproval })

const {
  plan: currentPlan,
  diff: planDiff,
  busy: planBusy,
  load: loadPlan,
  decide: decidePlanAction,
  reset: resetPlan,
} = usePlanApproval()

async function onPlanDecide(action: 'approve' | 'reject') {
  const outcome = await decidePlanAction(action)
  if (outcome.kind === 'approved') {
    notify.success(t('chat.plan_approved_toast'))
    void refreshPlanPhase()
  } else if (outcome.kind === 'rejected') {
    notify.info(t('chat.plan_rejected_toast'))
    void refreshPlanPhase()
  } else if (outcome.kind === 'revised') {
    notify.info(t('chat.plan_revision_changed'))
  } else {
    const key = action === 'approve' ? 'chat.plan_approve_failed' : 'chat.plan_reject_failed'
    notify.error(t(key, { error: describeApiError(outcome.error) }))
  }
}

async function refreshPlanPhase() {
  const id = activeSessionId.value
  if (!id) return
  try {
    const rt = (await getSessionRuntime(id)).runtime
    if (activeSessionId.value !== id) return
    if (rt?.plan_phase === 'awaiting_approval') {
      await loadPlan(id)
    } else {
      resetPlan()
    }
  } catch { }
}



const ASK_TIMEOUT_MS = 300_000
let askTimer: ReturnType<typeof setInterval> | null = null

function stopAskTimer() {
  if (askTimer) {
    clearInterval(askTimer)
    askTimer = null
  }
}

function ensureAskTimer() {
  if (askTimer) return
  askTimer = setInterval(() => {
    if (!interactionScope.sweepQuestions(Date.now())) stopAskTimer()
  }, 1000)
}

async function submitQuestionTicket(
  question: ScopedQuestion,
  payload: { answer: string; declined?: boolean },
): Promise<boolean> {
  const ownerSession = String(question.sessionId || '')
  const claim = claimTicket(question, {
    sessionId: activeSessionId.value,
    gen: ownerSession ? runOf(ownerSession).gen : 0,
  })
  if (!claim.ok) {
    console.warn('[chat] question submit rejected', {
      reason: claim.reason,
      id: question.id,
      owner: ownerSession,
      view: activeSessionId.value,
    })
    return false
  }
  interactionScope.setBusy('question', question.id, true)
  let acknowledged = false
  try {
    acknowledged = await submitAnswer({
      session_id: ownerSession,
      tool_call_id: question.id,
      ...payload,
    })
  } catch (e) {
    interactionScope.markFailed('question', question.id, describeApiError(e))
    notify.error(t('errors.answer_submission_failed_please_retry'))
    return false
  }
  if (!acknowledged) {
    interactionScope.markFailed(
      'question',
      question.id,
      t('errors.answer_not_delivered_may_have_timed_out'),
    )
    return false
  }
  interactionScope.settle('question', question.id)
  if (interactionScope.questionCount() === 0) stopAskTimer()
  settleInteractionViews()
  return true
}

async function answerQuestion(question: ScopedQuestion, answer: string) {
  await submitQuestionTicket(question, { answer })
}

function persistContextSnapshot(sid: string, snapshot: unknown) {
  if (!sid) return
  void putSessionRuntime(sid, { context_snapshot: snapshot }).catch(() => {})
}

async function refreshSessionCost(targetSid?: string) {
  const sid = targetSid || activeSessionId.value
  if (!sid) return
  const run = runOf(sid)
  try {
    const m = await getSessionMetrics(sid)
    run.costCents = Number(m?.totals?.cost_cents ?? 0)
  } catch {
    run.costCents = null
  }
  void checkBudgetWarning()
}

let budgetCheckedAt = 0

function budgetWarnKey(scope: string, level: number): string {
  const day = new Date().toISOString().slice(0, 10)
  return `chiron:budget-warn:${day}:${scope}:${level}`
}

async function checkBudgetWarning(): Promise<void> {
  if (Date.now() - budgetCheckedAt < 5 * 60 * 1000) return
  budgetCheckedAt = Date.now()
  let b
  try {
    b = await getUsageBudget()
  } catch {
    return
  }
  for (const w of evaluateBudget(b)) {
    const key = budgetWarnKey(w.scope, w.level)
    try {
      if (localStorage.getItem(key)) continue
      localStorage.setItem(key, '1')
    } catch {
    }
    const scopeLabel = t(w.scope === 'user' ? 'billing.budget_scope_user' : 'billing.budget_scope_tenant')
    notify.warning(
      t(w.level >= 100 ? 'billing.budget_reached' : 'billing.budget_near', {
        scope: scopeLabel,
        pct: w.pct,
        used: (w.usedCents / 100).toFixed(2),
        limit: (w.limitCents / 100).toFixed(2),
      }),
    )
  }
}

async function declineQuestion(question: ScopedQuestion) {
  await submitQuestionTicket(question, { answer: '', declined: true })
}

const interactionInboxRef = ref<InstanceType<typeof InteractionInbox> | null>(null)
let wakingFromInbox = false

async function wakeFromInbox() {
  if (wakingFromInbox) return
  if (loading.value) {
    currentRun.value.pendingInboxWake = true
    return
  }
  wakingFromInbox = true
  try {
    await sendMessage(t('agent.interaction_continue_message'))
  } finally {
    wakingFromInbox = false
    void interactionInboxRef.value?.refresh()
  }
}

function flushPendingInboxWake() {
  const run = currentRun.value
  if (!run.pendingInboxWake) return
  if (loading.value) return
  run.pendingInboxWake = false
  void wakeFromInbox()
}

function clearPendingInboxWake() {
  currentRun.value.pendingInboxWake = false
}
// ---------- 会话级对话设置的本地持久化 ----------
//
// 这些值是本组件的局部 ref：切到别的页面会卸载 ChatView，回来就重置成
// 第一个选项（用户实测的"配置丢失"）。按会话 id 存进 localStorage，
// 页面往返和重启都不会丢；后端 runtime 只保存 model/effort/context，
// 这里补齐剩下的几项。
const chatSettingsKey = (sid: string) => `chiron.chatSettings.${sid}`

function saveChatSettings() {
  const sid = activeSessionId.value
  if (!sid) return
  try {
    localStorage.setItem(chatSettingsKey(sid), JSON.stringify({
      mode: mode.value,
      outputStyle: outputStyle.value,
      language: language.value,
      reasoningLanguage: reasoningLanguage.value,
      effort: effort.value,
    }))
  } catch {
    // 存储不可用（隐私模式/配额满）时静默降级：设置只是不跨页面保留。
  }
}

function restoreChatSettings(sid: string) {
  let raw: string | null = null
  try {
    raw = localStorage.getItem(chatSettingsKey(sid))
  } catch {
    return
  }
  if (!raw) return
  try {
    const saved = JSON.parse(raw) as Record<string, unknown>
    const pick = (value: unknown, fallback: string) =>
      typeof value === 'string' && value ? value : fallback
    mode.value = pick(saved.mode, DEFAULT_MODE) === 'minimal'
      ? 'normal'
      : pick(saved.mode, DEFAULT_MODE)
    outputStyle.value = pick(saved.outputStyle, 'default')
    language.value = pick(saved.language, 'auto')
    reasoningLanguage.value = pick(saved.reasoningLanguage, 'auto')
    effort.value = pick(saved.effort, '')
  } catch {
    // 坏数据按"没有配置"处理，不影响打开会话。
  }
}

const outputStyle = ref<string>('default')
const language = ref<string>('auto')
const reasoningLanguage = ref<string>('auto')

function onOutputStyleChange(v: unknown) {
  outputStyle.value = String(v) || 'default'
  saveChatSettings()
}
function onLanguageChange(v: unknown) {
  language.value = String(v) || 'auto'
  saveChatSettings()
}
function onReasoningLanguageChange(v: unknown) {
  reasoningLanguage.value = String(v) || 'auto'
  saveChatSettings()
}

const DEFAULT_MODE = 'normal'
const mode = ref(DEFAULT_MODE)

const llmModel = ref('')

const MODE_PRESETS = computed<Record<string, { temperature: number; note?: string; desc: string }>>(() => ({
  normal: { temperature: 0.6, desc: t('agent.general_assistant_12_core_tools_injects_memory_skill_knowledge_base_context') },
  code: { temperature: 0.1, desc: t('common.code_mode_desc') },
}))

const modeOptions = computed(() =>
  [
    { label: t('common.normal'), value: 'normal' },
    { label: t('common.code_mode'), value: 'code' },
  ].map(o => ({ ...o, desc: MODE_PRESETS.value[o.value]?.desc || '' })),
)

const effort = ref('')

function onEffortChange(v: string) {
  effort.value = normalizeEffort(v)
  persistRuntime({})
  saveChatSettings()
  notify.info(
    effort.value ? t('chat.reasoning_level_level', { level: effortLabelOf(t, effort.value) }) : t('auth.reasoning_level_reset_to_default'),
  )
}

function buildLlmConfig(base?: Record<string, unknown>): Record<string, unknown> {
  const cfg: Record<string, unknown> = { mode: mode.value, ...(base || {}) }
  if (effort.value) cfg.effort = effort.value
  if (llmModel.value) cfg.model = llmModel.value
  if (outputStyle.value && outputStyle.value !== 'default') cfg.output_style = outputStyle.value
  if (language.value && language.value !== 'auto') cfg.language = language.value
  if (reasoningLanguage.value && reasoningLanguage.value !== 'auto') cfg.reasoning_language = reasoningLanguage.value
  const preset = MODE_PRESETS.value[mode.value]
  if (preset && cfg.temperature === undefined) cfg.temperature = preset.temperature
  return cfg
}

function buildPersistLlmConfig(base?: Record<string, unknown>): Record<string, unknown> {
  const cfg = buildLlmConfig(base)
  delete cfg.mode
  return cfg
}

function ensureModel(): boolean {
  if (!llmModel.value) llmModel.value = availableModels.value[0]?.name || ''
  if (llmModel.value) return true
  offerSetupTour('no-model', t('chat.no_available_model_configure_a_model_provider_and_api_key_in_settings_first'))
  return false
}

const tourRef = ref<InstanceType<typeof ChatSetupTour> | null>(null)

const {
  open: onboardingOpen,
  status: onboardingStatus,
  maybeOpen: maybeOpenOnboarding,
  skipAll: skipOnboarding,
  close: closeOnboarding,
} = useNewUserOnboarding()

function offerSetupTour(reason: TourReason, fallback: string, tone: 'warning' | 'error' = 'warning'): void {
  const shown = tourRef.value?.offer?.(reason, false)
  if (shown) return
  if (tone === 'error') notify.error(fallback)
  else notify.warning(fallback)
}

function goConfigureModel(): void {
  router.push('/models')
}

function focusOnboardingTarget(target: 'model' | 'input'): void {
  const anchor = target === 'model' ? TOUR_ANCHORS.modelPicker : TOUR_ANCHORS.input
  const el = document.querySelector<HTMLElement>(`[data-tour="${anchor}"]`)
  if (!el) return
  el.scrollIntoView({ block: 'center', behavior: 'smooth' })
  el.focus?.()
}

function isProviderAuthError(raw: string): boolean {
  return /AuthenticationError|Invalid API key|\b401\b/i.test(raw)
}

function actionableStreamError(raw: string): string {
  if (isProviderAuthError(raw)) {
    return `${t('chat.model_provider_authentication_failed_check_the_provider_and_api_key_in_settings')}（${raw}）`
  }
  if (/Model is unavailable|\b404\b/i.test(raw)) {
    return `${t('chat.the_selected_model_is_unavailable_pick_another_model')}（${raw}）`
  }
  return raw
}

function persistRuntime(patch: Record<string, unknown>) {
  const sid = activeSessionId.value
  if (!sid) return
  void putSessionRuntime(sid, patch).catch(() => {})
}


function onModelChange(m: string) {
  if (m === llmModel.value) return
  llmModel.value = m
  notify.info(m ? t('agent.model_switched_model_affects_subsequent_messages_only', { model: m }) : t('auth.model_reset_to_default_backend_routing'))
  persistRuntime({ model: m || null })
}

function onModeChange(raw: string) {
  const m = raw === 'minimal' ? 'normal' : raw
  if (m === mode.value) return
  mode.value = m
  saveChatSettings()
  const opt = modeOptions.value.find(o => o.value === m)
  const preset = MODE_PRESETS.value[m]
  notify.info(
    preset?.desc
      ? t('chat.switched_to_mode_mode_desc_affects_subsequent_messages_only', { mode: opt?.label || m, desc: preset.desc })
      : t('chat.switched_to_mode_mode_affects_subsequent_messages_only', { mode: opt?.label || m }),
  )
}


const contextChips = ref<ContextChip[]>([])
const CHAT_PERSONA_KEY = 'chiron.chat.persona'
const personas = ref<Persona[]>([])
const personaId = ref<string>((() => {
  try {
    return (localStorage.getItem(CHAT_PERSONA_KEY) || '').trim()
  } catch {
    return ''
  }
})())
const personaOptions = computed(() =>
  personas.value.map(p => ({ label: p.name, value: p.id })),
)
async function loadPersonas() {
  try {
    personas.value = await listPersonas()
    if (personaId.value && !personas.value.some(p => p.id === personaId.value)) {
      personaId.value = ''
      localStorage.removeItem(CHAT_PERSONA_KEY)
    }
  } catch {
    personas.value = []
  }
}
function onPersonaChange(id: string) {
  personaId.value = (id || '').trim()
  try {
    if (personaId.value) localStorage.setItem(CHAT_PERSONA_KEY, personaId.value)
    else localStorage.removeItem(CHAT_PERSONA_KEY)
  } catch {
  }
}
const errorBanner = ref('')
const unifiedSessionId = ref('')
const unifiedSubmitMode = ref('auto')
const unifiedMode = computed(() => false)
const unifiedJustFinished = ref(false)
let unifiedDoneTimer: ReturnType<typeof setTimeout> | null = null
function flashUnifiedDone() {
  unifiedJustFinished.value = true
  if (unifiedDoneTimer) clearTimeout(unifiedDoneTimer)
  unifiedDoneTimer = setTimeout(() => { unifiedJustFinished.value = false }, 1600)
}
let appliedQueryKey = ''

async function applyRouteQuery() {
  const q = route.query
  const key = JSON.stringify(q)
  if (key === appliedQueryKey) return
  appliedQueryKey = key

  const task = typeof q.task === 'string' && q.task.trim() ? q.task.trim() : ''
  if (task !== unifiedSessionId.value) {
    unifiedSessionId.value = task
    items.value = []
    activeSessionId.value = ''
    currentTraceId.value = ''
    loading.value = false
    stopTurnTimer()
    closeAllSessionStreams()
    if (task) await loadUnifiedSession(task)
  }
  errorBanner.value = typeof q.error === 'string' && q.error ? q.error : ''
  const target = typeof q.session === 'string' ? q.session.trim() : ''
  if (target && !task && target !== activeSessionId.value) {
    try {
      await switchSession(target)
    } catch {
    }
  }
  await initContextChips(q)
  void applyChatPrefill()
}

async function initContextChips(q: Record<string, unknown>) {
  const chips = parseContextQuery(q)
  const knownWeights = new Map(
    contextChips.value
      .filter(c => c.type === 'kb' && c.weight !== undefined)
      .map(c => [c.value, c.weight as number]),
  )
  for (const chip of chips) {
    if (chip.type === 'kb' && knownWeights.has(chip.value)) chip.weight = knownWeights.get(chip.value)
  }
  const kb = chips.find(c => c.type === 'kb')?.value || ''
  const agent = chips.find(c => c.type === 'agent')?.value || ''
  const skill = chips.find(c => c.type === 'skill')?.value || ''
  contextChips.value = chips
  if (kb) {
    try {
      const res = await api.get(`/v1/kb/${encodeURIComponent(kb)}`)
      const d = res.data?.data || res.data
      if (d?.name) {
        const c = contextChips.value.find(x => x.type === 'kb')
        if (c) c.label = t('knowledge.knowledge_base_name', { name: d.name })
      }
    } catch { }
  }
  if (agent) {
    try {
      const res = await api.get('/v1/agents')
      const list = (Array.isArray(res.data?.data) ? res.data.data : []) as Array<{ id?: string; name?: string }>
      const a = list.find((x) => x.id === agent)
      if (a?.name) {
        const c = contextChips.value.find(x => x.type === 'agent')
        if (c) c.label = `Agent ${a.name}`
      }
    } catch { }
  }
}

function removeContextChip(type: ContextChip['type'], value: string) {
  contextChips.value = contextChips.value.filter(c => !(c.type === type && c.value === value))
  const remaining = contextChips.value.filter(c => c.type === type).map(c => c.value)
  const q: LocationQuery = { ...route.query }
  if (remaining.length === 0) {
    if (q[type] === undefined) return
    delete q[type]
  } else {
    q[type] = remaining.length === 1 ? remaining[0] : remaining
  }
  void router.replace({ path: '/chat', query: q })
  appliedQueryKey = JSON.stringify(q)
}

function setKbWeight(value: string, weight: number) {
  const chip = contextChips.value.find(c => c.type === 'kb' && c.value === value)
  if (!chip) return
  const next = clampKbWeight(weight)
  if ((chip.weight ?? DEFAULT_KB_WEIGHT) === next) return
  chip.weight = next
  persistRuntime({ context: buildWorkbenchContext(contextChips.value) })
}

function clearContext() {
  contextChips.value = []
  const q: LocationQuery = { ...route.query }
  let changed = false
  for (const key of CONTEXT_QUERY_KEYS) {
    if (q[key] !== undefined) { delete q[key]; changed = true }
  }
  if (changed) {
    void router.replace({ path: '/chat', query: q })
    appliedQueryKey = JSON.stringify(q)
  }
}

function clearUnifiedMessages() {
  items.value = []
  currentTraceId.value = ''
  notify.info(t('workflow.unified_task_messages_cleared'))
}

async function exitUnifiedMode() {
  const q: LocationQuery = { ...route.query }
  delete q.task
  delete q.error
  await router.replace({ path: '/chat', query: q })
}

function openKb(kbId: string) {
  if (kbId) void router.push(`/knowledge/${encodeURIComponent(kbId)}`)
}

function buildContext(): Record<string, unknown> | undefined {
  const ctx = buildWorkbenchContext(contextChips.value) || {}
  if (personaId.value) ctx.persona_id = personaId.value
  return Object.keys(ctx).length ? ctx : undefined
}

async function resolveAttachmentUrls(attachments?: ChatAttachment[]): Promise<ChatAttachment[]> {
  if (!attachments?.length) return []
  return Promise.all(attachments.map(async a => {
    if (!a.url || !a.url.startsWith('/media/')) return a
    const url = await resolveMediaUrl({ id: a.id, file_url: a.url })
    return url && url !== a.url ? { ...a, url } : a
  }))
}

const messageListRef = ref<InstanceType<typeof MessageList> | null>(null)

async function loadUnifiedSession(sessionId: string) {
  loading.value = true
  try {
    const res = await getChatSessionMessages(sessionId)
    const d = (res?.messages ? res : (res?.data || {})) as {
      messages?: unknown[]
      shared_context?: { mode?: unknown }
    }
    const list = Array.isArray(d.messages) ? d.messages : []
    const sharedMode = d.shared_context?.mode
    unifiedSubmitMode.value =
      (typeof sharedMode === 'string' && sharedMode) ||
      (typeof route.query.mode === 'string' && route.query.mode) ||
      'auto'
    items.value = buildUnifiedItems(list)
  } catch {
    errorBanner.value = errorBanner.value || t('errors.unified_session_failed_to_load_you_can_still_send_a_message_to_continue')
  } finally {
    loading.value = false
    await nextTick()
    messageListRef.value?.scrollToBottom()
  }
}

function buildUnifiedItems(list: readonly unknown[]): ChatItem[] {
  const out: ChatItem[] = []
  ;(list || []).forEach((raw, idx) => {
    const m = (raw ?? {}) as {
      role?: unknown; content?: unknown; timestamp?: unknown
      created_at?: unknown; source?: unknown; origin?: unknown; metadata?: unknown
    }
    if (m.role !== 'user' && m.role !== 'assistant') return
    const content = typeof m.content === 'string' ? m.content : ''
    if (!content) return
    const stamp = m.timestamp ?? m.created_at
    const time = formatClock(typeof stamp === 'string' ? stamp : undefined)
    if (m.role === 'user') {
      out.push({
        kind: 'text', role: 'user', content: stripUserInputTag(content), time, id: `uni_u_${idx}`,
        ...(typeof m.source === 'string' && m.source ? { source: m.source } : {}),
        ...(typeof m.origin === 'string' && m.origin ? { origin: m.origin } : {}),
      })
    } else {
      const { reasoning, body } = splitThinking(content, { loose: true })
      if (reasoning) out.push({ kind: 'reasoning', content: reasoning, time, id: `uni_r_${idx}` })
      if (body) {
        out.push({
          kind: 'text', role: 'assistant', content: body, time, id: `uni_a_${idx}`,
          ...(typeof m.origin === 'string' && m.origin ? { origin: m.origin } : {}),
          metadata: normalizeMeta(m.metadata),
        })
        const meta = normalizeMeta(m.metadata) || {}
        const kbId = typeof meta.kb_id === 'string' ? meta.kb_id : ''
        const n = typeof meta.kb_hits === 'number' ? meta.kb_hits : kbId ? 1 : 0
        if (kbId || n > 0) {
          out.push({ kind: 'kb_hits', count: n, kb_id: kbId, id: `uni_k_${idx}` } as unknown as ChatItem)
        }
      }
    }
  })
  return out
}

async function sendUnified(text: string, attachments?: ChatAttachment[]) {
  if (!unifiedSessionId.value) return
  if (!ensureModel()) return
  loading.value = true
  startTurnTimer()
  appendUserText(text, attachments)
  const userItemId = items.value[items.value.length - 1]?.id
  currentTraceId.value = ''
  try {
    const resolvedAtts = await resolveAttachmentUrls(attachments)
    const res = await api.post('/v1/chat/submit', {
      message: text,
      session_id: unifiedSessionId.value,
      mode: unifiedSubmitMode.value || 'auto',
      context: buildContext(),
      llm_config: { model: llmModel.value },
      ...(resolvedAtts.length
        ? { attachments: resolvedAtts.map(a => ({ id: a.id, name: a.name, mime_type: a.mimeType, url: a.url, is_image: a.isImage })) }
        : {}),
    })
    const d = res.data?.data !== undefined ? res.data.data : (res.data || {})
    if (d.success === false) throw new Error(d.error || t('errors.request_failed_2'))
    currentTraceId.value = d.trace_id || ''
    appendAssistantWithKb(d.output || '', d.metadata || {})
    flashUnifiedDone()
  } catch (e) {
    const reason = describeApiError(e)
    markMessageFailed(userItemId, reason, describeFailureMeta(e))
    notify.error(t('errors.send_failed') + reason)
  } finally {
    loading.value = false
    stopTurnTimer()
  }
}

function appendAssistantWithKb(content: string, meta: unknown) {
  const { reasoning, body } = splitThinking(String(content), { loose: true })
  if (reasoning) items.value.push({ kind: 'reasoning', content: reasoning, id: genItemId() })
  if (body) {
    items.value.push({
      kind: 'text', role: 'assistant', content: body, id: genItemId(),
      metadata: normalizeMeta(meta),
    })
    const m = (meta ?? {}) as { kb_hits?: unknown; kb_id?: unknown }
    const kbId = typeof m.kb_id === 'string' ? m.kb_id : ''
    const n = typeof m.kb_hits === 'number' ? m.kb_hits : kbId ? 1 : 0
    if (kbId || n > 0) {
      items.value.push({ kind: 'kb_hits', count: n, kb_id: kbId, id: genItemId() } as unknown as ChatItem)
    }
  }
}

watch(() => items.value.length, async () => {
  if (!unifiedMode.value) return
  await nextTick()
  const el = document.querySelector<HTMLElement>('.unified-list')
  if (el) el.scrollTop = el.scrollHeight
})

const { open: panelOpen } = usePanelCollapse({
  storageKey: 'chiron:chat-side-panel:v1',
  defaultOpen: () => window.matchMedia('(min-width: 1025px)').matches,
  narrowQuery: '(max-width: 1024px)',
})
const PANEL_VIEW_KEY = 'chiron:chat-panel-view:v1'
type PanelView = 'trajectory' | 'sessions' | 'jobs' | 'plugin'
function readPanelView(): PanelView {
  try {
    const raw = globalThis.localStorage?.getItem(PANEL_VIEW_KEY)
    return raw === 'sessions' || raw === 'jobs' || raw === 'plugin' ? raw : 'trajectory'
  } catch {
    return 'trajectory'
  }
}
const panelView = ref<PanelView>(readPanelView())
watch(panelView, (view) => {
  try {
    globalThis.localStorage?.setItem(PANEL_VIEW_KEY, view)
  } catch {
  }
})

const pluginSurfaces = ref<PluginSurfaceInfo[]>([])

async function loadPluginSurfaces() {
  try {
    const packages = await listZcodePlugins()
    pluginSurfaces.value = packages
      .filter(pkg => pkg.loadable && pkg.ui && pkg.ui_meta)
      .map(pkg => ({
        name: pkg.name,
        version: pkg.version,
        entry: pluginUiEntry(pkg.ui_meta),
        title: `${pkg.name} ${pkg.version}`,
      }))
  } catch {
    pluginSurfaces.value = []
  }
  if (!pluginSurfaces.value.length && panelView.value === 'plugin') {
    panelView.value = 'trajectory'
  }
}
onMounted(loadPluginSurfaces)

const backgroundJobs = useBackgroundJobs()
watch(browserDockOpen, (open) => {
  if (open) void refreshBrowserRuntime()
})

watch(activeSessionId, (id) => {
  if (id) void backgroundJobs.refresh(id)
  void refreshActiveNetworkPolicy()
}, { immediate: true })
const runningBackgroundJobs = computed(
  () => backgroundJobs.runningCount(activeSessionId.value),
)

const lastJobStatus = new Map<string, string>()
watch(
  () => backgroundJobs.jobsFor(activeSessionId.value)
    .map(j => `${j.job_id}:${j.status}`)
    .join('|'),
  () => {
    for (const job of backgroundJobs.jobsFor(activeSessionId.value)) {
      const prev = lastJobStatus.get(job.job_id)
      lastJobStatus.set(job.job_id, String(job.status))
      if (!prev || isTerminalJob(prev) || !isTerminalJob(String(job.status))) continue
      const command = job.command || job.job_id
      if (job.status === 'completed') {
        notify.success(t('chat.jobs_completed_toast', { command }))
      } else if (job.status === 'failed') {
        notify.error(t('chat.jobs_failed_toast', { command }))
      }
    }
  },
  { immediate: true },
)

let backgroundJobsPoll: ReturnType<typeof setInterval> | null = null
onMounted(() => {
  backgroundJobsPoll = setInterval(() => {
    if (document.visibilityState === 'visible' && activeSessionId.value) {
      void backgroundJobs.refresh(activeSessionId.value)
    }
  }, 8000)
})
onUnmounted(() => {
  if (backgroundJobsPoll) {
    clearInterval(backgroundJobsPoll)
    backgroundJobsPoll = null
  }
})

const narrowSidePanel = ref(false)
let narrowSideQuery: MediaQueryList | null = null
function syncNarrowSidePanel() {
  narrowSidePanel.value = narrowSideQuery?.matches ?? false
}

watch(zcodeSidebarVisible, (visible) => {
  if (visible && panelView.value === 'sessions') panelView.value = 'trajectory'
})

const synapseMapOpen = ref(false)

const mapStreamPreviews = computed<Record<string, string>>(() => {
  const out: Record<string, string> = {}
  for (const [sid, run] of runtimes) {
    if (sid === '__none__' || !run.loading) continue
    const text = pickStreamPreview(run.items)
    if (text) out[sid] = text
  }
  return out
})

const trajectoryFocus = ref<number | null>(null)
const trajectoryToken = ref(0)

const {
  subagentLiveEvents,
  pushSubagentEvent,
  disposeSubagentStream,
} = useSubagentStream({
  sessionId: () => activeSessionId.value,
  resolveRun: () => writingRun.value ?? currentRun.value,
  isTurnStreamOpen: (sid?: string) => hasSessionStream(sid || ''),
})

const { subagentActiveCount, sidebarRunningIds } = useSessionActivity({
  subagentLiveEvents: () => subagentLiveEvents.value,
  liveRunSessionIds: () => liveRunSessionIds.value,
})

const mapRunningSessionIds = computed<string[]>(() => [...sidebarRunningIds.value])

function onSubagentRetry(payload: { runId: string; text: string }) {
  const text = String(payload?.text || '').trim()
  if (!text) return
  chatInputRef.value?.setDraft?.(text)
}

function onArtifactPreview(path: string) {
  if (!activeProjectId.value) {
    notify.info(t('chat.workbench_no_project'))
    return
  }
  revealInWorkbench(path)
}

function onTrajectoryFocus(index: number) {
  trajectoryFocus.value = index
  trajectoryToken.value += 1
}

function openPanel(view: PanelView) {
  if (panelOpen.value && panelView.value === view) {
    panelOpen.value = false
    return
  }
  panelView.value = view
  panelOpen.value = true
}

function openContextPanel() {
  panelView.value = 'trajectory'
  panelOpen.value = true
}

const elapsedNow = ref(Date.now())
const connectionLost = ref(false)
let turnTimer: ReturnType<typeof setInterval> | null = null

const turnElapsed = computed(() => {
  const started = turnStartedAt.value
  if (!started) return 0
  return Math.max(0, Math.floor((elapsedNow.value - started) / 1000))
})

function runClock() {
  elapsedNow.value = Date.now()
  if (turnTimer) return
  turnTimer = setInterval(() => { elapsedNow.value = Date.now() }, 1000)
}

function startTurnTimer() {
  turnStartedAt.value = Date.now()
  runClock()
}

function stopTurnTimer() {
  if (turnTimer) { clearInterval(turnTimer); turnTimer = null }
  turnStartedAt.value = 0
}

watch(turnStartedAt, (started) => {
  if (started > 0) runClock()
  else if (turnTimer) { clearInterval(turnTimer); turnTimer = null }
})

const sessionsCacheKey = computed(() => privateKey('chat_sessions', authStore.user?.id))
function persistSessions() {
  try { localStorage.setItem(sessionsCacheKey.value, JSON.stringify(sessions.value)) } catch { }
}

const {
  sortSessions,
  togglePin,
  setSessionTag,
  renameTarget,
  renameDraft,
  renaming,
  openRename,
  confirmRename,
} = useSessionMeta({ sessions, persistSessions })

const shortcutsHelpOpen = ref(false)

function specOf(id: ShortcutId) {
  const spec = SHORTCUT_CATALOG.find(s => s.id === id)
  if (!spec) throw new Error(`shortcutCatalog is missing "${id}"`)
  return spec
}

useKeyboardShortcuts({
  userId: authStore.user?.id ?? null,
  bindings: [
    {
      ...specOf('close-shortcuts-help'),
      when: () => shortcutsHelpOpen.value,
      handler: () => { shortcutsHelpOpen.value = false },
    },
    {
      ...specOf('open-session-list'),
      handler: () => {
        panelOpen.value = true
        panelView.value = 'sessions'
        nextTick(() => {
          const searchInput = document.querySelector('.panel-search .search-input') as HTMLInputElement | null
          searchInput?.focus()
        })
      },
    },
    {
      ...specOf('find-in-transcript'),
      handler: () => {
        panelOpen.value = true
        panelView.value = 'trajectory'
        nextTick(() => {
          const input = document.querySelector('.panel-search .search-input') as HTMLInputElement | null
          input?.focus()
        })
      },
    },
    {
      ...specOf('show-shortcuts'),
      when: () => !synapseMapOpen.value && !statsOpen.value,
      handler: () => { shortcutsHelpOpen.value = true },
    },
    {
      ...specOf('close-session-map'),
      when: () => synapseMapOpen.value,
      handler: () => { synapseMapOpen.value = false },
    },
    {
      ...specOf('stop-generation'),
      when: () => loading.value,
      handler: () => stopGeneration(),
    },
    {
      ...specOf('close-overlays'),
      when: () => statsOpen.value || healthOpen.value,
      handler: () => { statsOpen.value = false; healthOpen.value = false },
      preventDefault: false,
    },
    {
      ...specOf('close-panel'),
      when: () =>
        panelOpen.value ||
        workbenchOpen.value ||
        !!splitSessionId.value ||
        subagentDockOpen.value ||
        browserDockOpen.value,
      handler: () => {
        if (subagentDockOpen.value) setSubagentDockOpen(false)
        else if (splitSessionId.value) splitSessionId.value = ''
        else if (workbenchOpen.value) setWorkbenchOpen(false)
        else if (browserDockOpen.value) toggleBrowserDock()
        else panelOpen.value = false
      },
      preventDefault: false,
    },
  ],
})

onMounted(async () => {
  unregisterAuthScopedReset?.()
  loadProjectWorkspace(authStore.user?.id || '')
  const focusComposer = () => { void nextTick(() => chatInputRef.value?.focus?.()) }
  if (consumeQuickAsk()) focusComposer()
  unsubQuickAsk = onQuickAsk(focusComposer)
  unsubQuickAskText = onQuickAskText(text => { void sendMessage(text) })
  unregisterAuthScopedReset = registerAuthScopedReset(() => {
    sseLastIdBySession.clear()
    closeAllSessionStreams()
    interactionScope.clear()
  })
  if (typeof window !== 'undefined' && typeof window.matchMedia === 'function') {
    narrowSideQuery = window.matchMedia(narrowSidebarQuery())
    syncNarrowSidePanel()
    narrowSideQuery.addEventListener('change', syncNarrowSidePanel)
  }
  await applyRouteQuery()
  void checkBudgetWarning()
  await loadSessions()
  if (splitSessionId.value && !sessions.value.some(s => s.id === splitSessionId.value)) {
    splitSessionId.value = ''
  }
  void loadPersonas()
  void refreshProjectCatalogue().then(ok => {
    if (ok) pruneProjectWorkspace(allProjects.value.map(p => p.id))
  })
  const rememberedSession = projectWorkspace.active ? lastProjectSession(projectWorkspace.active) : ''
  if (!unifiedMode.value && rememberedSession && sessions.value.some(s => s.id === rememberedSession)) {
    await switchSession(rememberedSession)
  } else if (!unifiedMode.value && sessions.value.length > 0) {
    await switchSession(sessions.value[0].id)
  }
  const pendingAsk = consumeQuickAskText()
  if (pendingAsk) void sendMessage(pendingAsk)
  watch(() => route.query, () => applyRouteQuery())
  window.addEventListener('online', onOnline)
  window.addEventListener('offline', onOffline)
  startHealthPolling()
  if (authStore.user?.id) void maybeOpenOnboarding()
})

onUnmounted(() => {
  unsubQuickAsk?.()
  unsubQuickAsk = undefined
  unsubQuickAskText?.()
  unsubQuickAskText = undefined
  unregisterAuthScopedReset?.()
  unregisterAuthScopedReset = undefined
  stopTurnTimer()
  closeAllSessionStreams()
  disposeSubagentStream()
  if (unifiedDoneTimer) { clearTimeout(unifiedDoneTimer); unifiedDoneTimer = null }
  if (reconnectTimer) { clearTimeout(reconnectTimer); reconnectTimer = null }
  if (healthTimer) { clearInterval(healthTimer); healthTimer = null }
  window.removeEventListener('online', onOnline)
  window.removeEventListener('offline', onOffline)
  narrowSideQuery?.removeEventListener('change', syncNarrowSidePanel)
})

const isOnline = ref(navigator.onLine)
let reconnectTimer: ReturnType<typeof setTimeout> | null = null
let reconnectAttempts = 0

const componentsHealth = ref<ComponentsHealth | null>(null)
const healthOpen = ref(false)
let healthTimer: ReturnType<typeof setInterval> | null = null
const HEALTH_FAST_INTERVAL_MS = 3000
const HEALTH_SLOW_INTERVAL_MS = 30000

const componentsUp = computed(() => {
  const c = componentsHealth.value
  if (!c) return true
  return isComponentUp(c.postgres) && isComponentUp(c.redis)
})

async function loadComponentsHealth() {
  const next = await fetchComponentsHealth()
  if (next) componentsHealth.value = next
}

function scheduleHealthPolling() {
  if (healthTimer) {
    clearInterval(healthTimer)
    healthTimer = null
  }
  const interval = healthOpen.value ? HEALTH_FAST_INTERVAL_MS : HEALTH_SLOW_INTERVAL_MS
  healthTimer = setInterval(() => { void loadComponentsHealth() }, interval)
}

function startHealthPolling() {
  void loadComponentsHealth()
  scheduleHealthPolling()
}

watch(healthOpen, (open) => {
  if (open) void loadComponentsHealth()
  scheduleHealthPolling()
})

function onOffline() {
  isOnline.value = false
  connectionLost.value = true
  if (reconnectTimer) { clearTimeout(reconnectTimer); reconnectTimer = null }
}

function onOnline() {
  isOnline.value = true
  if (reconnectTimer) clearTimeout(reconnectTimer)
  reconnectAttempts = 0
  for (const [sid, run] of runtimes) {
    if (!run.loading || sseBySession.has(sid)) continue
    attachSessionStream(sid, { sinceEventId: sseLastIdBySession.get(sid) || '' })
  }
  attemptReconnect()
}

async function attemptReconnect() {
  if (!isOnline.value) return
  reconnectAttempts++
  const delay = Math.min(1000 * Math.pow(2, reconnectAttempts - 1), 16000)
  if (reconnectAttempts > 1) {
    await new Promise(r => setTimeout(r, delay))
  }
  if (!isOnline.value) return
  try {
    await api.get('/health', { timeout: 5000 })
    connectionLost.value = false
    reconnectAttempts = 0
    const plan = planReconnect({
      sessionId: activeSessionId.value,
      wasLoading: Boolean(currentRun.value.loading),
      lastEventId: sseLastIdBySession.get(activeSessionId.value) || '',
    })
    if (plan.refreshHistory && activeSessionId.value) {
      await switchSession(activeSessionId.value, { force: true })
    }
    if (plan.reattachStream && activeSessionId.value) {
      attachSessionStream(activeSessionId.value, { sinceEventId: plan.sinceEventId })
    }
  } catch {
    if (reconnectAttempts < 5) {
      reconnectTimer = setTimeout(attemptReconnect, delay)
    }
  }
}

function exportMarkdown() {
  if (!items.value.length) {
    notify.warning(t('chat.no_messages_available_to_export'))
    return
  }
  const session = sessions.value.find(s => s.id === activeSessionId.value)
  const title = session?.title || t('chat.export_conversation')
  const lines: string[] = [`# ${title}`, '']
  for (const it of items.value) {
    if (it.kind !== 'text') continue
    const role = it.role === 'user' ? t('admin.user_3') : t('common.assistant_3')
    lines.push(`## ${role}`, '')
    lines.push(it.content || t('chat.empty_message'))
    if (it.attachments?.length) {
      lines.push('')
      for (const a of it.attachments) {
        if (a.isImage) lines.push(`![${a.name}](${a.url})`)
        else lines.push(`- 📎 [${a.name}](${a.url}) (${formatSize(a.size)})`)
      }
    }
    lines.push('')
  }
  const toolCalls = items.value.filter(i => i.kind === 'tool_call')
  if (toolCalls.length) {
    lines.push('---', '', t('agent.tool_calls'), '')
    for (const tc of toolCalls) {
      if (tc.kind !== 'tool_call') continue
      lines.push(`### ${tc.name || 'tool'}`, '```json', tc.arguments || '{}', '```', '')
    }
  }
  const md = lines.join('\n')
  const blob = new Blob([md], { type: 'text/markdown;charset=utf-8' })
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = `${title.replace(/[\\/:*?"<>|]/g, '_')}.md`
  document.body.appendChild(a)
  a.click()
  document.body.removeChild(a)
  URL.revokeObjectURL(url)
  notify.success(t('common.markdown_exported'))
}

function activatePluginSkills(names: readonly string[]) {
  const existing = new Set(
    contextChips.value.filter(c => c.type === 'skill').map(c => c.value),
  )
  const missing = Array.from(new Set(names.filter(name => name && !existing.has(name))))
  if (!missing.length) return
  contextChips.value = [
    ...contextChips.value,
    ...missing.map(name => ({ type: 'skill' as const, value: name, label: pluginSkillLabel(name) })),
  ]
  const q: LocationQuery = { ...route.query }
  const prev = Array.isArray(q.skill) ? q.skill.map(String) : q.skill ? [String(q.skill)] : []
  const next = Array.from(new Set([...prev, ...missing]))
  q.skill = next.length === 1 ? next[0] : next
  void router.replace({ path: '/chat', query: q })
  appliedQueryKey = JSON.stringify(q)
}

async function onPluginCommand(payload: { command: ZcodePluginCommand; args: string }) {
  const command = payload?.command
  if (!command || typeof command.template !== 'string') return
  const prompt = expandPluginCommand(command.template, payload.args)
  if (!prompt) return
  if (command.skills?.length) activatePluginSkills(command.skills)
  await sendMessage(prompt)
}

function onSlashCommand(cmd: string) {
  switch (cmd) {
    case '/clear':
      todoPanel.clear(activeSessionId.value)
      items.value = []
      activeSessionId.value = ''
      notify.info(t('chat.current_conversation_cleared'))
      break
    case '/export':
      exportMarkdown()
      break
    case '/new':
      todoPanel.clear(activeSessionId.value)
      items.value = []
      activeSessionId.value = ''
      panelOpen.value = false
      notify.info(t('chat.session_created'))
      break
    case '/theme':
      themeStore.toggleTheme()
      notify.success(themeStore.isDark ? t('common.switched_to_dark_mode') : t('common.switched_to_light_mode'))
      break
    case '/stop':
      stopGeneration()
      break
    case '/undo':
    case '/compact':
    case '/context':
    case '/cost':
    case '/help':
    case '/think':
    case '/act':
    case '/retry':
      void sendMessage(cmd)
      break
    case '/model':
    case '/temperature':
    case '/skill':
    case '/memory':
      chatInputRef.value?.setCommandDraft(cmd)
      break
    default:
      notify.warning(t('common.unknown_command_cmd', { cmd }))
  }
}

// 本地栈就绪后重新拉一次：启动期那次请求拿到的是空列表或直接失败，
// 不重试的话用户会一直看到"没有会话"。
window.addEventListener('chiron:backend-ready', () => { void loadSessions() })

async function loadSessions() {  try {
    const res = await api.get('/v1/conversations')
    const apiSessions = res.data?.data || res.data || []
    sessions.value = Array.isArray(apiSessions) ? apiSessions : []
    persistSessions()
  } catch {
    const raw = localStorage.getItem(sessionsCacheKey.value)
    if (raw) { try { sessions.value = JSON.parse(raw) } catch { sessions.value = [] } }
  }
  sortSessions()
}

async function createSession(projectId?: string) {
  let session: ChatSession | null = null
  try {
    const res = await api.post('/v1/conversations', { title: t('chat.new_conversation'), llm_config: buildPersistLlmConfig() })
    const data = res.data?.data || res.data
    if (data?.id) session = { id: data.id, title: data.title || t('chat.new_conversation'), created_at: data.created_at, updated_at: data.updated_at }
  } catch { }
  const persisted = Boolean(session)
  if (!session) {
    const id = crypto.randomUUID()
    session = { id, title: t('chat.new_conversation'), created_at: new Date().toISOString(), updated_at: new Date().toISOString() }
  }
  if (projectId && persisted) {
    try {
      const { bindSession } = await import('../views/sessionmap/projectsApi')
      await bindSession(projectId, session.id)
    } catch {
      notify.error(t('chat.projects_bind_failed'))
    }
  }
  sessions.value.unshift(session); persistSessions()
  panelView.value = 'trajectory'
  try { await switchSession(session.id) } catch { }
}

async function onMapSwitchSession(sessionId: string) {
  if (!sessionId) return
  if (!sessions.value.some(s => s.id === sessionId)) await loadSessions()
  synapseMapOpen.value = false
  await switchSession(sessionId)
}

async function switchSession(id: string, options: { force?: boolean } = {}) {
  if (unifiedMode.value && unifiedSessionId.value) {
    const q = { ...route.query }
    delete q.task
    delete q.error
    await router.replace({ path: '/chat', query: q })
    appliedQueryKey = JSON.stringify(q)
    unifiedSessionId.value = ''
  }
  if (id === activeSessionId.value && !options.force) return
  const mySeq = beginSwitch()
  activeSessionId.value = id
  ensureAskTimer()
  if (!currentRun.value.loading) closeSessionStream(id)
  let serverRunning = false
  try {
    const res = await api.get(`/v1/conversations/${id}?limit=${HISTORY_PAGE_SIZE}`)
    if (isStale(mySeq)) return
    const data = res.data?.data || res.data
    serverRunning = !!data?.running
    if (data?.messages) {
      const projected = projectHistory(currentRun.value, data.messages, data.tool_calls)
      if (projected) items.value = projected
      if (!todoPanel.hasTodos(id)) {
        const restored = boardFromHistory(data.tool_calls || [])
        todoPanel.setBoard(id, restored, 0)
      }
      applyPageMeta(data)
    }
    let cfg: unknown = (data as { llm_config?: unknown } | undefined)?.llm_config
    if (typeof cfg === 'string') { try { cfg = JSON.parse(cfg) } catch { cfg = undefined } }
    let rt: SessionRuntime | null = null
    try {
      rt = (await getSessionRuntime(id)).runtime
    } catch { }
    if (rt?.plan_phase === 'awaiting_approval') {
      void loadPlan(id).catch(() => { })
    } else {
      resetPlan()
    }
    if (rt?.context_snapshot && typeof rt.context_snapshot === 'object') {
      const run = runOf(id)
      if (!run.contextSnapshot) run.contextSnapshot = rt.context_snapshot as ContextSnapshot
    }
    // 会话设置必须在模型回填之前恢复：否则下面 `|| availableModels[0]` 之类的
    // 兜底会先写入默认值，用户配置看起来"被强制切回第一个选项"。
    restoreChatSettings(id)
    const cfgModel = (cfg && typeof cfg === 'object' && 'model' in cfg)
      ? (cfg as { model?: unknown }).model
      : undefined
    llmModel.value =
      (typeof rt?.model === 'string' && rt.model)
      || (typeof cfgModel === 'string' && cfgModel)
      || availableModels.value[0]?.name
      || ''
    const fromRuntime = chipsFromWorkbenchContext(rt?.context)
    if (fromRuntime.length) {
      const merged = [...contextChips.value]
      for (const chip of fromRuntime) {
        const existing = merged.find(c => c.type === chip.type && c.value === chip.value)
        if (!existing) {
          merged.push(chip)
        } else if (
          chip.type === 'kb' && chip.weight !== undefined && existing.weight === undefined
        ) {
          existing.weight = chip.weight
        }
      }
      contextChips.value = merged
    }
  } catch (e) {
    serverRunning = currentRun.value.loading
    const code = (e as { response?: { status?: number } })?.response?.status
    if (code === 404) {
      notify.info(t('errors.not_found'))
      sessions.value = sessions.value.filter(s => s.id !== id)
    } else if (code === 403) {
      notify.error(t('errors.forbidden'))
    }
  }
  if (!isStale(mySeq)) {
    if (serverRunning) {
      currentRun.value.loading = true
      if (!sseBySession.has(id)) attachSessionStream(id)
    } else {
      currentRun.value.loading = false
      closeSessionStream(id)
    }
    endSwitch(mySeq)
    await nextTick()
    messageListRef.value?.scrollToBottom()
  }
}

const {
  initialLoading,
  hasMore,
  loadingEarlier,
  earlierLoadFailed,
  beginSwitch,
  isStale,
  endSwitch,
  applyPageMeta,
  loadEarlier,
  scheduleGapResync,
  flushGapResync,
} = useSessionSwitch({
  sessionId: () => activeSessionId.value,
  items: () => items.value,
  setItems: (next) => { items.value = next },
  runOf: (sid: string) => runOf(sid),
  isActiveSession: (sid) => sid === activeSessionId.value,
  scrollToBottom: () => messageListRef.value?.scrollToBottom(),
})

async function deleteSession(id: string) {
  try { await api.delete(`/v1/conversations/${id}`) } catch { }
  sessions.value = sessions.value.filter(s => s.id !== id); persistSessions()
  todoPanel.clear(id)
  if (activeSessionId.value === id) {
    activeSessionId.value = ''; items.value = []
    if (sessions.value.length > 0) await switchSession(sessions.value[0].id)
  }
}

function requestDelete(id: string) {
  const s = sessions.value.find(x => x.id === id)
  Modal.confirm({
    title: t('chat.delete_conversation'),
    content: t('common.delete_title_this_cannot_be_undone', { title: s?.title || t('chat.new_conversation') }),
    okText: t('common.delete'),
    okButtonProps: { danger: true },
    cancelText: t('common.cancel'),
    onOk: () => deleteSession(id),
  })
}



const {
  shareOpen, shareTarget, shareInfo, shareLoading, shareRevoking, shareError,
  shareMessageIds, isGuest, shareCandidates, shareLinkUnavailable,
  openShare, toggleShareMessage, generateShare, revokeCurrentShare, shareUrl, copyShareLink,
} = useChatShare({ items, sessions, activeSessionId, switchSession })


const {
  genItemId,
  resetStreamState,
  appendUserText,
  onThinkingChunk,
  onTextChunk,
  flushStreamingFlags,
} = useChatStreamText({ items, streamState })

const onSSEMessage = createSseDispatcher({
  items,
  streamState,
  genItemId,
  runOf,
  onTextChunk,
  onThinkingChunk,
  onToolCall: noteTurnWrite,
  flushStreamingFlags,
  applyTodos: (sid, todos, revision) => {
    todoPanel.applyEvent(sid, todos as never, revision as never)
  },
  mergeStats: mergeTurnStats,
  loading,
  stopTurnTimer,
  closeSessionStream,
  refreshInbox: () => { void interactionInboxRef.value?.refresh() },
  flushPendingInboxWake,
  clearPendingInboxWake,
  scheduleGapResync,
  flushGapResync,
  refreshSessionCost: sid => { void refreshSessionCost(sid) },
  persistContextSnapshot: (sid, snapshot) => { persistContextSnapshot(sid, snapshot) },
  onSessionRenamed: () => { void loadSessions() },
  interactionScope: {
    addApproval: ticket => interactionScope.addApproval(ticket as never),
    addQuestion: ticket => interactionScope.addQuestion(ticket as never),
  },
  ensureApprovalTimer,
  ensureAskTimer,
  approvalTimeoutMs: APPROVAL_TIMEOUT_MS,
  askTimeoutMs: ASK_TIMEOUT_MS,
  currentTraceId,
  turnElapsed,
  lastCompaction,
  budgetSnapshot,
  contextSnapshot,
  cacheSnapshot,
  verificationSnapshot,
  pushJobEvent: (sid, event) => backgroundJobs.applyEvent(sid, event),
  pushSubagentEvent,
  notify,
  offerSetupTour,
  actionableStreamError,
  isProviderAuthError,
  t,
})

const VCS_PROMPT_KEY = 'chiron.vcs.prompted'

const vcsPromptedMemory = new Set<string>()

function vcsPrompted(): Set<string> {
  try {
    const raw = localStorage.getItem(VCS_PROMPT_KEY)
    const list = raw ? (JSON.parse(raw) as unknown) : []
    const stored = Array.isArray(list) ? list.filter((x): x is string => typeof x === 'string') : []
    return new Set([...stored, ...vcsPromptedMemory])
  } catch {
    return new Set(vcsPromptedMemory)
  }
}

function markVcsPrompted(projectId: string) {
  vcsPromptedMemory.add(projectId)
  try {
    localStorage.setItem(VCS_PROMPT_KEY, JSON.stringify([...vcsPrompted()]))
  } catch {
  }
}

let vcsCheckInFlight: Promise<void> | null = null

function ensureProjectVcs(): Promise<void> {
  if (vcsCheckInFlight) return vcsCheckInFlight
  vcsCheckInFlight = checkProjectVcs().finally(() => {
    vcsCheckInFlight = null
  })
  return vcsCheckInFlight
}

async function checkProjectVcs(): Promise<void> {
  const projectId = activeProjectId.value
  if (!projectId) return
  if (vcsPrompted().has(projectId)) return
  let state
  try {
    state = await getProjectVcs(projectId)
  } catch {
    return
  }
  if (state.repo) return
  if (state.git_missing) {
    markVcsPrompted(projectId)
    return
  }
  markVcsPrompted(projectId)
  const agreed = await new Promise<boolean>((resolve) => {
    Modal.confirm({
      title: t('chat.checkpoint_enable_vcs_title'),
      content: t('chat.checkpoint_vcs_ask_confirm'),
      okText: t('chat.checkpoint_enable_vcs_ok'),
      cancelText: t('chat.checkpoint_vcs_later'),
      onOk: () => resolve(true),
      onCancel: () => resolve(false),
    })
  })
  if (!agreed) return
  try {
    const next = await initProjectVcs(projectId)
    if (next.repo) notify.success(t('chat.checkpoint_enable_vcs_done'))
    else notify.error(t('chat.checkpoint_enable_vcs_failed'))
  } catch (e) {
    notify.error(describeApiError(e))
  }
}

async function sendMessage(
  text: string,
  attachments?: ChatAttachment[],
  opts?: { clientMsgId?: string },
): Promise<boolean> {
  void ensureProjectVcs().catch(() => {})
  if (unifiedMode.value && unifiedSessionId.value) {
    await sendUnified(text, attachments)
    return true
  }
  if (!activeSessionId.value) {
    if (!ensureModel()) return false
    await createSession()
    if (!activeSessionId.value) {
      notify.error(t('chat.failed_to_create_the_conversation_please_retry'))
      return false
    }
  } else if (!ensureModel()) {
    return false
  }
  loading.value = true
  startTurnTimer()
  resetStreamState()
  verificationSnapshot.value = null
  connectionLost.value = false
  appendUserText(text, attachments)
  const userItemId = items.value[items.value.length - 1]?.id
  const sessionId = activeSessionId.value
  runOf(sessionId).turnSeq += 1
  turnWrittenPaths.value = []
  currentTraceId.value = ''
  try {
    attachSessionStream(sessionId, { userItemId })
    const clientMsgId = opts?.clientMsgId || crypto.randomUUID()
    const body: Record<string, unknown> = {
      content: text,
      session_id: sessionId,
      llm_config: { ...buildLlmConfig(), client_msg_id: clientMsgId },
    }
    runOf(sessionId).turn = { sessionId, clientMsgId }
    runOf(sessionId).stop = undefined
    const ctx = buildContext()
    if (ctx) body.context = ctx
    const resolvedAtts = await resolveAttachmentUrls(attachments)
    if (resolvedAtts.length) {
      body.attachments = resolvedAtts.map(a => ({ id: a.id, name: a.name, mime_type: a.mimeType, url: a.url, is_image: a.isImage }))
    }
    await api.post('/submit', body, { __retainAcrossNavigation: true } as never)
    void markFirstMessageDone()
    return true
  } catch (e) {
    closeSessionStream(sessionId)
    loading.value = false
    stopTurnTimer()
    flushStreamingFlags()
    runOf(sessionId).turn = undefined
    runOf(sessionId).stop = undefined
    const reason = describeApiError(e)
    markMessageFailed(userItemId, reason, describeFailureMeta(e))
    notify.error(t('errors.send_failed') + reason)
    queueFailedSend(sessionId, text, attachments, opts?.clientMsgId)
    return false
  }
}




function truncateFrom(itemId: string): { text?: string; attachments?: ChatAttachment[] } {
  const idx = items.value.findIndex(i => i.id === itemId)
  if (idx < 0) return {}
  const removed = items.value.slice(idx)
  items.value = items.value.slice(0, idx)
  const userMsg = removed.find((i): i is TextItem => i.kind === 'text' && i.role === 'user')
  return userMsg ? { text: userMsg.content, attachments: userMsg.attachments } : {}
}

function messagesAfter(itemId: string): number {
  return countItemsAfter(items.value, itemId)
}

function truncateAfterItem(itemId: string) {
  const idx = items.value.findIndex(i => i.id === itemId)
  if (idx < 0) return
  items.value = items.value.slice(0, idx + 1)
}

async function rewindToUserMessage(messageId: string) {
  const sessionId = activeSessionId.value
  const idx = items.value.findIndex(i => i.messageId === messageId)
  if (!sessionId || idx < 0) return
  if (loading.value) {
    notify.warning(t('chat.rewind_wait_for_turn'))
    return
  }
  const itemId = items.value[idx].id
  const removeCount = items.value.length - idx - 1
  const rollback = { value: false }
  const confirmed = await new Promise<boolean>((resolve) => {
    Modal.confirm({
      title: t('chat.rewind_confirm_title'),
      content: h('div', [
        h('p', t('chat.rewind_confirm_body', { n: removeCount })),
        h(
          Checkbox,
          {
            defaultChecked: false,
            onChange: (e: { target?: { checked?: boolean } }) => {
              rollback.value = !!e?.target?.checked
            },
          },
          () => t('chat.rewind_rollback_workspace'),
        ),
        h('p', { class: 'rewind-hint' }, t('chat.rewind_rollback_hint')),
      ]),
      okText: t('chat.rewind_confirm_ok'),
      okType: 'danger',
      cancelText: t('common.cancel'),
      onOk: () => resolve(true),
      onCancel: () => resolve(false),
    })
  })
  if (!confirmed) return
  try {
    const res = await rewindConversation(sessionId, {
      up_to_message_id: messageId,
      rollback_checkpoint: rollback.value,
    })
    if (itemId) truncateAfterItem(itemId)
    if (res.already_at_or_after) {
      notify.info(t('chat.rewind_already_at_end'))
    } else {
      notify.success(t('chat.rewind_done', { n: res.deleted ?? removeCount }))
    }
    if (res.workspace?.degraded) {
      notify.warning(
        t('chat.rewind_workspace_degraded', { reason: res.workspace.reason || '' }),
      )
    }
  } catch (e) {
    notify.error(describeApiError(e))
  }
}

function confirmDestructive(removeCount: number, action: string, run: () => void) {
  if (removeCount <= 0) {
    run()
    return
  }
  Modal.confirm({
    title: t('chat.this_will_delete_the_following_n_messages', { n: removeCount }),
    content: t('chat.action_will_truncate_at_this_message_the_following_n_messages_including_assistant_replies_will_be_deleted_and_cannot_be_recovered', { action, n: removeCount }),
    okText: t('common.delete_and_continue'),
    okType: 'danger',
    cancelText: t('common.cancel'),
    onOk: () => { run() },
  })
}

function retryFromUserMessage(itemId: string, newText: string) {
  confirmDestructive(messagesAfter(itemId), t('common.resend'), () => {
    truncateFrom(itemId)
    sendMessage(newText)
  })
}

function regenerateAssistant(itemId: string) {
  const idx = items.value.findIndex(i => i.id === itemId)
  if (idx < 0) return
  let userMsg: TextItem | null = null
  for (let i = idx - 1; i >= 0; i--) {
    const it = items.value[i]
    if (it.kind === 'text' && it.role === 'user') { userMsg = it; break }
  }
  if (!userMsg) {
    notify.warning(t('errors.no_matching_user_message_found_cannot_regenerate'))
    return
  }
  confirmDestructive(messagesAfter(itemId), t('common.regenerate'), () => {
    truncateFrom(itemId)
    sendMessage(userMsg.content, userMsg.attachments)
  })
}

function retryFailedMessage(itemId: string) {
  const idx = items.value.findIndex(i => i.id === itemId)
  if (idx < 0) return
  const it = items.value[idx]
  if (it.kind !== 'text') return
  const text = it.content
  const attachments = it.attachments
  confirmDestructive(messagesAfter(itemId), t('common.retry'), () => {
    truncateFrom(itemId)
    sendMessage(text, attachments)
  })
}

async function onSteer(text: string): Promise<void> {
  const sid = activeSessionId.value
  if (!sid || !text.trim()) return
  try {
    const ok = await steerRun({ session_id: sid, text: text.trim() })
    if (!ok) {
      chatInputRef.value?.setDraft?.(text)
      notify.warning(t('chat.steer_failed', { error: t('errors.request_failed') }))
    }
  } catch (e) {
    const reason = describeApiError(e)
    chatInputRef.value?.setDraft?.(text)
    notify.warning(t('chat.steer_failed', { error: reason }))
  }
}

function stopGeneration() {
  return requestTurnStop({
    activeSessionId: () => activeSessionId.value,
    turnOf: (sid) => runOf(sid).turn,
    stopOf: (sid) => runOf(sid).stop,
    setStop: (sid, stop) => { runOf(sid).stop = stop },
    clearTurn: (sid) => { runOf(sid).turn = undefined },
    interrupt: (sessionId) => interruptAgentRun(sessionId),
    onStopped: (sid) => {
      const run = runOf(sid)
      stopTurnTimer()
      closeSessionStream(sid)
      run.loading = false
      withRun(run, () => flushStreamingFlags())
      run.pendingInboxWake = false
      const last = run.items[run.items.length - 1]
      if (last && last.kind === 'text' && last.role === 'assistant') {
        last.stopped = true
      }
    },
    onFailed: () => {
      notify.warning(t('errors.request_failed'))
    },
  })
}

function continueGeneration() {
  const last = items.value[items.value.length - 1]
  if (last && last.kind === 'text' && last.role === 'assistant' && last.stopped) {
    regenerateAssistant(last.id!)
  }
}
</script>

<template>
  <div
    class="chat-layout"
    :class="{ 'is-swapped': layoutSwapped, 'has-zcode-sidebar': zcodeSidebarVisible }"
  >
    <div
      v-if="zcodeSidebarVisible && zcodeSidebarNarrow"
      class="zcode-sidebar-overlay"
      aria-hidden="true"
      @click="toggleZcodeSidebar"
    />
    <ZCodeSidebar
      v-if="zcodeSidebarVisible"
      ref="zcodeSidebarRef"
      :narrow="zcodeSidebarNarrow"
      @close="toggleZcodeSidebar"
      @open-session="onZCodeOpenSession"
      @create-session="onZCodeCreateSession"
      @open-canvas="onZCodeOpenCanvas"
      @binding-changed="onZCodeBindingChanged"
    />
    <Transition name="panel-slide">
      <WorkbenchPanel
        v-if="workbenchOpen"
        id="workbench-panel"
        ref="workbenchRef"
        :project-id="activeProjectId"
        :project-name="activeProject?.name || ''"
        :project-error="activeProjectError"
        :agent-written-paths="agentWrittenPaths"
        :turn-written-paths="turnWrittenPaths"
        :verification="verificationSnapshot"
        :handle-side="layoutSwapped ? 'left' : 'right'"
        @close="toggleWorkbench()"
        @reference="onWorkbenchReference"
        @fix-request="onWorkbenchFixRequest"
        @retry-project="refreshActiveProject"
      />
    </Transition>
    <BrowserViewPanel
      v-if="browserDockOpen"
      class="browser-view-panel"
      :visible="browserDockOpen"
      :network-policy="activeNetworkPolicy"
      :unavailable-reason="browserUnavailableReason"
      @close="toggleBrowserDock()"
    />
    <ChatReferenceDock
      v-if="splitSessionId || subagentDockOpen"
      v-model:active="rightDockTab"
      :reference-open="!!splitSessionId"
      :subagent-open="subagentDockOpen"
      :session-id="activeSessionId"
      :reference-session-id="splitSessionId"
      :reference-title="splitTitle"
      :sessions="sessions"
      :session-groups="sessionPickerGroups"
      :session-groups-loading="sessionPickerLoading"
      :exclude-session-id="activeSessionId"
      :handle-side="layoutSwapped ? 'left' : 'right'"
      :live-events="subagentLiveEvents"
      :focus-run-id="subagentFocusRequest?.runId || ''"
      :focus-seq="subagentFocusRequest?.seq || 0"
      @load-groups="loadSessionPickerGroups"
      @update:session-id="splitSessionId = $event"
      @close-reference="splitSessionId = ''"
      @close-subagent="setSubagentDockOpen(false)"
      @retry-run="onSubagentRetry"
      @preview-artifact="onArtifactPreview"
    />
    <div
      class="chat-main"
      :inert="panelOpen && narrowSidePanel"
    >
      <Teleport
        :to="topbarSlots?.left?.value || 'body'"
        :disabled="!topbarSlots?.left?.value"
      >
        <div class="topbar-cluster">
          <Button
            v-if="zcodeSidebarEnabled"
            type="text"
            size="small"
            class="toolbar-btn"
            :class="{ active: zcodeSidebarVisible }"
            :title="zcodeSidebarVisible ? $t('common.collapse_sidebar') : $t('common.expand_sidebar')"
            :aria-label="zcodeSidebarVisible ? $t('common.collapse_sidebar') : $t('common.expand_sidebar')"
            :aria-pressed="zcodeSidebarVisible"
            @click="toggleZcodeSidebar"
          >
            <template #icon>
              <PanelLeftClose v-if="zcodeSidebarVisible" />
              <PanelLeftOpen v-else />
            </template>
          </Button>
          <span
            v-if="zcodeSidebarVisible && zcodeHeaderTitle"
            class="zcode-topbar-title"
            :title="zcodeHeaderTitle"
          >
            {{ zcodeHeaderTitle }}
          </span>
          <div
            v-if="openProjectTabs.length && !zcodeSidebarVisible"
            ref="projectTabsRef"
            class="project-tabs"
            role="tablist"
            :aria-label="$t('chat.project_tabs')"
          >
            <Dropdown
              v-for="tab in openProjectTabs"
              :key="tab.id"
              trigger="contextmenu"
              placement="bottomLeft"
              @open-change="(open: boolean) => onTabContextOpen(open, tab.id)"
            >
              <div
                class="project-tab"
                :class="{ active: projectWorkspace.active === tab.id, dragging: draggingTabId === tab.id }"
                role="tab"
                draggable="true"
                :data-project-id="tab.id"
                :aria-selected="projectWorkspace.active === tab.id"
                :title="tab.label"
                @click="switchProjectTab(tab.id)"
                @keydown.enter="switchProjectTab(tab.id)"
                @keydown.left.prevent="focusAdjacentProjectTab(-1)"
                @keydown.right.prevent="focusAdjacentProjectTab(1)"
                @dragstart="onTabDragStart($event, tab.id)"
                @dragover.prevent
                @drop="onTabDrop($event, tab.id)"
                @dragend="draggingTabId = ''"
                :tabindex="projectWorkspace.active === tab.id ? 0 : -1"
              >
                <PushpinOutlined
                  v-if="isProjectPinned(tab.id)"
                  class="project-tab-pin"
                />
                <MarqueeText
                  class="project-tab-name"
                  :text="tab.label"
                />
                <button
                  type="button"
                  class="project-tab-close"
                  :aria-label="$t('chat.close_project_tab')"
                  @click.stop="closeProjectTabAndMaybeSwitch(tab.id)"
                >×</button>
              </div>
              <template #overlay>
                <Menu @click="(info: any) => onTabMenuClick(info, tab.id)">
                  <MenuItem key="open">{{ $t('chat.tab_open') }}</MenuItem>
                  <MenuItem key="refresh">{{ $t('common.refresh') }}</MenuItem>
                  <SubMenu
                    key="sessions"
                    :title="$t('chat.open_another_session_in_this_project')"
                  >
                    <MenuItem
                      v-for="s in projectTabSessions[tab.id] || []"
                      :key="`session:${s.id}`"
                      :disabled="s.id === activeSessionId"
                    >
                      {{ s.title || s.id.slice(0, 8) }}
                    </MenuItem>
                    <MenuItem
                      v-if="!(projectTabSessions[tab.id] || []).length"
                      key="__no_session"
                      disabled
                    >
                      {{ $t('chat.no_other_session') }}
                    </MenuItem>
                  </SubMenu>
                  <MenuDivider />
                  <MenuItem key="pin">
                    {{ isProjectPinned(tab.id) ? $t('chat.unpin_tab') : $t('chat.pin_tab') }}
                  </MenuItem>
                  <MenuItem key="close">{{ $t('chat.close_project_tab') }}</MenuItem>
                  <MenuItem key="close-others">{{ $t('chat.close_other_tabs') }}</MenuItem>
                </Menu>
              </template>
            </Dropdown>
            <Dropdown
              trigger="click"
              placement="bottomLeft"
              @open-change="onAddMenuOpen"
            >
              <button
                type="button"
                class="project-tab-add"
                :aria-label="$t('chat.open_project_tab')"
                :title="$t('chat.open_project_tab')"
              >
                ＋
              </button>
              <template #overlay>
                <Menu @click="onAddMenuClick">
                  <SubMenu
                    key="open-session"
                    :title="$t('chat.open_session')"
                  >
                    <SubMenu
                      v-for="p in allProjects"
                      :key="p.id"
                      :title="p.name || p.root_path || p.id"
                    >
                      <MenuItem
                        v-for="s in projectTabSessions[p.id] || []"
                        :key="`open:${p.id}:${s.id}`"
                      >
                        {{ s.title || s.id.slice(0, 8) }}
                      </MenuItem>
                      <MenuItem
                        v-if="!(projectTabSessions[p.id] || []).length"
                        :key="`none:${p.id}`"
                        disabled
                      >
                        {{ $t('chat.no_other_session') }}
                      </MenuItem>
                    </SubMenu>
                  </SubMenu>
                  <MenuItem key="new">{{ $t('chat.new_conversation') }}</MenuItem>
                  <SubMenu
                    key="new-from-project"
                    :title="$t('chat.new_session_from_project')"
                  >
                    <MenuItem
                      v-for="p in allProjects"
                      :key="`new:${p.id}`"
                    >
                      {{ p.name || p.root_path || p.id }}
                    </MenuItem>
                  </SubMenu>
                </Menu>
              </template>
            </Dropdown>
          </div>
          <span
            v-else
            class="project-tab-solo"
            :title="convTitle"
          >
            <MarqueeText :text="convTitle" />
          </span>
        </div>
      </Teleport>
      <div
        v-if="connectionLost"
        class="connection-banner"
      >
        {{ isOnline ? $t('common.disconnected_from_server_attempting_to_reconnect') : $t('common.network_disconnected_please_check_your_connection') }}
      </div>
      <div class="chat-body">
        <Teleport
          :to="topbarSlots?.right?.value || 'body'"
          :disabled="!topbarSlots?.right?.value"
        >
          <div
            class="topbar-chat-actions"
            role="toolbar"
            :aria-label="$t('chat.session_actions')"
          >
            <InteractionBadge
              :live-ids="livePendingIds"
              @select="switchSession"
            />
            <SessionIsolationMenu
              :session-id="activeSessionId"
              :project-id="activeProjectId"
            />
            <Button
              type="text"
              size="small"
              class="toolbar-btn"
              :class="{ active: !!splitSessionId }"
              :title="$t('chat.side_by_side_reference_to_another_session_read_only')"
              :aria-label="splitSessionId ? $t('common.collapse_reference') : $t('common.split_view')"
              :aria-pressed="!!splitSessionId"
              @click="toggleSplit()"
            >
              <template #icon>
                <Columns2 />
              </template>
            </Button>
            <Button
              type="text"
              size="small"
              class="toolbar-btn"
              :class="{ active: workbenchOpen }"
              :title="$t('chat.workbench_title')"
              :aria-label="$t('chat.workbench_title')"
              :aria-expanded="workbenchOpen"
              aria-controls="workbench-panel"
              @click="toggleWorkbench()"
            >
              <template #icon>
                <FolderOpen />
              </template>
            </Button>
            <Button
              type="text"
              size="small"
              class="toolbar-btn"
              :class="{ active: browserDockOpen }"
              :title="$t('chat.browser_title')"
              :aria-label="$t('chat.browser_title')"
              :aria-expanded="browserDockOpen"
              @click="toggleBrowserDock()"
            >
              <template #icon>
                <Globe />
              </template>
            </Button>
            <span
              class="topbar-actions-divider"
              aria-hidden="true"
            />
            <Button
              v-if="!zcodeSidebarVisible"
              type="text"
              size="small"
              class="toolbar-btn"
              :class="{ active: panelOpen && panelView === 'sessions' }"
              :title="panelOpen && panelView === 'sessions' ? $t('chat.collapse_session_list') : $t('chat.conversation_history')"
              :aria-label="panelOpen && panelView === 'sessions' ? $t('chat.collapse_session_list') : $t('chat.conversation_history')"
              :aria-expanded="panelOpen && panelView === 'sessions'"
              aria-controls="chat-side-panel"
              @click="openPanel('sessions')"
            >
              <template #icon>
                <MenuOutlined />
              </template>
            </Button>
            <Button
              type="text"
              size="small"
              class="toolbar-btn"
              :class="{ active: panelOpen && panelView === 'jobs', 'has-running-jobs': runningBackgroundJobs > 0 }"
              :title="runningBackgroundJobs > 0 ? `${$t('chat.jobs_title')} (${runningBackgroundJobs})` : $t('chat.jobs_title')"
              :aria-label="runningBackgroundJobs > 0 ? `${$t('chat.jobs_title')} (${runningBackgroundJobs})` : $t('chat.jobs_title')"
              :aria-expanded="panelOpen && panelView === 'jobs'"
              aria-controls="chat-side-panel"
              @click="openPanel('jobs')"
            >
              <template #icon>
                <Clock />
              </template>
            </Button>
            <Button
              v-if="pluginSurfaces.length"
              type="text"
              size="small"
              class="toolbar-btn"
              :class="{ active: panelOpen && panelView === 'plugin' }"
              :title="panelOpen && panelView === 'plugin' ? $t('common.collapse_panel') : $t('common.plugin')"
              :aria-label="$t('common.plugin')"
              :aria-expanded="panelOpen && panelView === 'plugin'"
              aria-controls="chat-side-panel"
              @click="openPanel('plugin')"
            >
              <template #icon>
                <LayoutGrid />
              </template>
            </Button>
            <Button
              type="text"
              size="small"
              class="toolbar-btn"
              :class="{ active: panelOpen && panelView === 'trajectory' }"
              :title="panelOpen && panelView === 'trajectory' ? $t('common.collapse_trace') : $t('common.view_past_questions')"
              :aria-label="panelOpen && panelView === 'trajectory' ? $t('common.collapse_trace') : $t('common.view_past_questions')"
              :aria-expanded="panelOpen && panelView === 'trajectory'"
              aria-controls="chat-side-panel"
              @click="openPanel('trajectory')"
            >
              <template #icon>
                <History />
              </template>
            </Button>
            <Button
              type="text"
              size="small"
              class="toolbar-btn"
              :class="{ active: synapseMapOpen }"
              :title="$t('chat.open_session_map')"
              :aria-label="$t('chat.open_session_map')"
              @click="synapseMapOpen = true"
            >
              <template #icon>
                <MapIcon />
              </template>
            </Button>
            <Button
              type="text"
              size="small"
              class="toolbar-btn"
              :class="{ active: searchOpen }"
              :title="searchOpen ? $t('common.close_search') : $t('chat.search_in_this_session_text_and_reasoning')"
              :aria-label="searchOpen ? $t('common.close_search') : $t('chat.search_in_this_session_text_and_reasoning')"
              @click="searchOpen ? closeSearch() : openSearch()"
            >
              <template #icon>
                <Search />
              </template>
            </Button>
            <Dropdown
              trigger="click"
              placement="bottomRight"
            >
              <Button
                type="text"
                size="small"
                class="toolbar-btn"
                :title="$t('common.more_actions')"
                :aria-label="$t('common.more_actions')"
                @click.stop
              >
                <template #icon>
                  <Ellipsis />
                </template>
              </Button>
              <template #overlay>
                <Menu class="toolbar-menu">
                  <template
                    v-for="it in (toolbarMenuItems as any[])"
                    :key="String(it.key)"
                  >
                    <MenuDivider v-if="it.type === 'divider'" />
                    <MenuItem
                      v-else
                      :disabled="it.disabled"
                      @click="onToolbarMenu({ key: String(it.key) })"
                    >
                      <component :is="it.icon" />
                      <span class="menu-label">{{ it.label }}</span>
                    </MenuItem>
                  </template>
                </Menu>
              </template>
            </Dropdown>
          </div>
        </Teleport>

        <div
          v-if="searchOpen"
          class="chat-search"
        >
          <Search class="chat-search-icon" />
          <input
            ref="searchInputRef"
            v-model="searchQuery"
            class="chat-search-input"
            type="text"
            :placeholder="$t('chat.search_body_and_reasoning_in_this_session_enter_for_next_esc_to_close')"
            :aria-label="$t('chat.search_body_and_reasoning_in_this_session_enter_for_next_esc_to_close')"
            @keydown.enter.exact.prevent="gotoMatch(1)"
            @keydown.enter.shift.prevent="gotoMatch(-1)"
            @keydown.esc.prevent="closeSearch"
          >
          <span class="chat-search-count">
            {{ searchQuery.trim() ? (searchMatches.length ? `${searchCursor + 1} / ${searchMatches.length}` : $t('common.no_match')) : '' }}
          </span>
          <div class="chat-search-actions">
            <button
              class="chat-search-btn btn-xs"
              type="button"
              :title="$t('common.previous')"
              :disabled="!searchMatches.length"
              @click="gotoMatch(-1)"
            >
              ↑
            </button>
            <button
              class="chat-search-btn btn-xs"
              type="button"
              :title="$t('common.next')"
              :disabled="!searchMatches.length"
              @click="gotoMatch(1)"
            >
              ↓
            </button>
            <button
              class="chat-search-btn btn-xs"
              type="button"
              :title="$t('common.close')"
              @click="closeSearch"
            >
              ✕
            </button>
          </div>
        </div>

        <div
          v-if="errorBanner"
          class="unified-error-banner"
        >
          <span class="ueb-text">{{ errorBanner }}</span>
          <CloseOutlined
            class="ueb-close"
            :title="$t('common.close')"
            @click="errorBanner = ''"
          />
        </div>

        <template v-if="unifiedMode">
          <div class="unified-bar">
            <span
              class="ub-badge"
              :class="{ running: loading, done: unifiedJustFinished }"
            >
              {{ loading ? $t('workflow.orchestrating') : unifiedJustFinished ? $t('common.done_3') : $t('workflow.unified_task') }}
            </span>
            <span class="ub-mode">{{ unifiedSubmitMode || 'auto' }}</span>
            <span class="ub-spacer" />
            <button
              type="button"
              class="ub-btn btn-xs"
              :disabled="!items.length"
              @click="clearUnifiedMessages"
            >
              {{ $t('common.clear_2') }}
            </button>
            <button
              type="button"
              class="ub-btn exit"
              :title="$t('auth.exit_unified_task_mode')"
              @click="exitUnifiedMode"
            >
              {{ $t('auth.exit') }}
            </button>
          </div>
          <div
            v-if="loading"
            class="unified-exec-hint"
          >
            <span class="ueh-dot" />{{ $t('workflow.orchestrating_executing_subtasks') }}<template v-if="turnElapsed >= 2">
              &nbsp;·&nbsp;{{ turnElapsed }}s
            </template>
          </div>
          <div
            v-if="!items.length && !loading"
            class="unified-empty"
          >
            {{ $t('workflow.the_unified_task_session_is_ready_just_send_a_message_to_continue_asking') }}
          </div>
          <div class="unified-list">
            <template
              v-for="(it, i) in items"
              :key="it.id ?? i"
            >
              <MessageItem
                v-if="it.kind === 'text' || it.kind === 'reasoning'"
                :item="it"
                @retry-from="retryFromUserMessage"
                @regenerate="regenerateAssistant"
                @continue="continueGeneration"
                @retry-failed="retryFailedMessage"
                @repair-session="repairSession"
              />
              <div
                v-else-if="(it as any).kind === 'kb_hits'"
                class="kb-hits-tag"
              >
                <span class="kb-hits-text">{{ $t('knowledge.referenced_knowledge_base_n', { n: (it as any).count || 1 }) }}</span>
                <a
                  v-if="(it as any).kb_id"
                  class="kb-hits-link"
                  href="#"
                  :title="$t('knowledge.view_referenced_knowledge_base')"
                  @click.prevent="openKb((it as any).kb_id)"
                >{{ $t('knowledge.view_knowledge_base') }}</a>
              </div>
              <!--
                工具调用与结果：这里原本只有 text / reasoning / kb_hits 三个分支，
                `tool_call` / `tool_result` 会被**静默跳过** —— 统一任务视图下
                就完全看不到执行过程（编排明明是主场景）。补上这两个分支，
                与普通视图（MessageList → MessageItem）保持一致。
              -->
              <ToolCallCard
                v-else-if="it.kind === 'tool_call'"
                :item="it"
              />
              <ToolResultBlock
                v-else-if="it.kind === 'tool_result'"
                :item="it"
                :session-id="activeSessionId"
                :can-open-subagent="true"
                @open-subagent="openSubagentDock"
              />
            </template>
          </div>
          <CallChainTimeline
            v-if="currentTraceId && !loading"
            :trace-id="currentTraceId"
            :tenant-id="authStore.user?.tenant_id || ''"
          />
        </template>

        <ChatEmptyHero v-else-if="items.length === 0 && !loading" />
        <template v-else>
          <div
            v-if="loading"
            class="turn-status"
          >
            {{ $t('chat.reasoning_2') }}<template v-if="turnElapsed >= 2">
              &nbsp;·&nbsp;<span class="tnum-fixed">{{ turnElapsed }}s</span>
            </template>
          </div>
          <MessageList
            ref="messageListRef"
            :items="items"
            :loading="loading"
            :initial-loading="initialLoading"
            :focus-index="trajectoryFocus"
            :focus-token="trajectoryToken"
            :has-more="hasMore"
            :loading-earlier="loadingEarlier"
            :earlier-load-failed="earlierLoadFailed"
            :session-key="activeSessionId"
            :project-id="activeProjectId"
            can-open-subagent
            @load-earlier="loadEarlier"
            @quote-text="onQuoteText"
            @retry-from="retryFromUserMessage"
            @regenerate="regenerateAssistant"
            @continue="continueGeneration"
            @retry-failed="retryFailedMessage"
            @open-subagent="openSubagentDock"
            @rewind-to="rewindToUserMessage"
          />
          <CallChainTimeline
            v-if="currentTraceId && !loading"
            :trace-id="currentTraceId"
            :tenant-id="authStore.user?.tenant_id || ''"
          />
        </template>
      </div>

      <ChatAttentionTray
        :approvals="pendingApprovals"
        :questions="pendingQuestions"
        :remaining-of="approvalRemain"
        :edit-of="approvalEdit"
        @approve="(a) => resolveApproval(a, true)"
        @reject="(a) => resolveApproval(a, false)"
        @toggle-edit="toggleApprovalEdit"
        @edit-input="onApprovalEditInput"
        @submit-edit="submitApprovalEdit"
        @answer="answerQuestion"
        @decline="declineQuestion"
        @drafting="(q, active) => { q.drafting = active }"
      />

      <PlanApprovalCard
        v-if="currentPlan"
        :plan="currentPlan"
        :diff="planDiff"
        :busy="planBusy"
        @approve="onPlanDecide('approve')"
        @reject="onPlanDecide('reject')"
      />

      <InteractionInbox
        ref="interactionInboxRef"
        :session-id="activeSessionId"
        :live-tickets="liveInteractionTickets"
        @wake="wakeFromInbox"
      />

      <TodoPanel
        v-if="todoBoard.rows.length"
        class="chat-todo-panel"
        :board="todoBoard"
        :collapsed="todoPanel.collapsed.value"
        @toggle="todoPanel.toggleCollapsed()"
      />

      <ChatInput
        ref="chatInputRef"
        :loading="loading"
        :elapsed-seconds="turnElapsed"
        :mode="mode"
        :mode-options="modeOptions"
        :model="llmModel"
        :persona="personaId"
        :persona-options="personaOptions"
        :session-id="unifiedMode ? unifiedSessionId : activeSessionId"
        :output-style="outputStyle"
        :language="language"
        :reasoning-language="reasoningLanguage"
        :effort="effort"
        :context-chips="contextChips"
        :project-id="activeProjectId"
        @send="sendMessage"
        @stop="stopGeneration"
        @steer="onSteer"
        @update:mode="onModeChange"
        @model-change="onModelChange"
        @persona-change="onPersonaChange"
        @command="onSlashCommand"
        @plugin-command="onPluginCommand"
        @open-panel="openContextPanel"
        @mention-add="onMentionAdd"
        @update:outputStyle="onOutputStyleChange"
        @update:language="onLanguageChange"
        @update:reasoningLanguage="onReasoningLanguageChange"
        @update:effort="onEffortChange"
        @remove-context-chip="(c: ContextChip) => removeContextChip(c.type, c.value)"
        :failed-queue-count="outbox.length"
        :outbox-items="outboxPreview"
        @retry-outbox="retryOutbox"
        @discard-outbox="discardOutbox"
        @retrieve-outbox="retrieveOutbox"
      />

      <ChatStatusBar
        :model="llmModel"
        :stats="lastTurnStats"
        :context-used="contextSnapshot?.used ?? lastTurnStats?.inputTokens ?? null"
        :context-limit="contextWindow"
        :compact-ratio="contextSnapshot?.compact_ratio ?? null"
        :context-estimated="contextSnapshot?.estimated ?? false"
        :breakdown="contextSnapshot?.breakdown ?? null"
        :largest="contextSnapshot?.largest ?? null"
        :cache="cacheSnapshot"
        :compaction="lastCompaction"
        :budget="budgetSnapshot"
        :cost-cents="sessionCostCents"
        :subagent-active-count="subagentActiveCount"
        :online="isOnline && !connectionLost && componentsUp"
        @toggle-subagents="toggleSubagentDock()"
        @toggle-stats="statsOpen = !statsOpen"
        @toggle-health="healthOpen = !healthOpen"
      />

      <FloatingPanel
        :open="statsOpen"
        :title="$t('chat.session_stats')"
        :width="320"
        :bottom-inset="floatingBottomInset"
        @close="statsOpen = false"
      >
        <SessionStatsPanel :session-id="activeSessionId" />
      </FloatingPanel>

      <FloatingPanel
        :open="healthOpen"
        :title="$t('common.component_health_and_memory')"
        :width="380"
        :bottom-inset="floatingBottomInset"
        @close="healthOpen = false"
      >
        <ChatHealthPanel :components="componentsHealth" />
      </FloatingPanel>

      <ChatDisplaySettings v-model:open="displaySettingsOpen" />
      <SaveToKnowledgeDialog
        v-model:open="saveToKbOpen"
        :content="sessionMarkdownForDialog"
        :default-title="activeSession?.title || $t('chat.share.defaultTitle')"
      />
      <ChatSetupTour
        ref="tourRef"
        @go-configure="goConfigureModel"
      />
      <OnboardingGuide
        v-model:open="onboardingOpen"
        :status="onboardingStatus"
        @skip-all="skipOnboarding"
        @focus="focusOnboardingTarget"
      />
      <SaveToMemoryDialog
        v-model:open="saveToMemoryOpen"
        :content="sessionMarkdownForDialog"
        :default-key="activeSession?.title || ''"
      />

      <Modal
        :open="saveAgentOpen"
        :title="$t('agent.save_as_agent')"
        :confirm-loading="savingAgent"
        :ok-text="$t('common.create')"
        :cancel-text="$t('common.cancel')"
        @ok="saveAsAgent"
        @cancel="saveAgentOpen = false"
      >
        <div class="save-agent-form">
          <label class="save-agent-label">{{ $t('common.name') }}</label>
          <Input
            v-model:value="agentDraft.name"
            :maxlength="60"
            :placeholder="$t('common.e_g_tech_review')"
          />
          <label class="save-agent-label">{{ $t('common.description') }}</label>
          <Input
            v-model:value="agentDraft.description"
            :maxlength="200"
            :placeholder="$t('common.describe_the_responsibility_in_one_sentence_optional')"
          />
          <p class="save-agent-hint">
            {{ $t('chat.agent.createHint', { count: agentDraft.system_prompt.length }) }}
          </p>
        </div>
      </Modal>

    </div>

    <Transition name="overlay-fade">
      <div
        v-if="panelOpen"
        class="panel-overlay"
        aria-hidden="true"
        @click="panelOpen = false"
      />
    </Transition>
    <ChatSidePanel
      id="chat-side-panel"
      :open="panelOpen"
      :view="panelView"
      :items="items"
      :selected-index="trajectoryFocus"
      :sessions="sessions"
      :active-session-id="activeSessionId"
      :context-chips="contextChips"
      :running-session-ids="sidebarRunningIds"
      :plugin-surfaces="pluginSurfaces"
      @update:view="(v: 'trajectory' | 'sessions' | 'jobs' | 'plugin') => (panelView = v)"
      @open-map="synapseMapOpen = true"
      @focus="onTrajectoryFocus"
      @close="panelOpen = false"
      @create="createSession"
      @switch="switchSession"
      @delete="requestDelete"
      @rename="openRename"
      @pin="togglePin"
      @share="openShare"
      @tag="setSessionTag"
      @remove-context="removeContextChip"
      @kb-weight="setKbWeight"
      @clear-context="clearContext"
      @binding-changed="refreshActiveProject"
      @plugin-reference="onQuoteText"
    />

    <div
      v-if="synapseMapOpen"
      class="session-map-overlay"
    >
      <SessionMapView
        :sessions="sessions"
        :active-session-id="activeSessionId"
        :running-session-ids="mapRunningSessionIds"
        :stream-previews="mapStreamPreviews"
        :build-llm-config="buildLlmConfig"
        @close="synapseMapOpen = false"
        @switch-session="onMapSwitchSession"
        @refresh-sessions="loadSessions"
      />
    </div>

    <ShortcutsHelpModal
      :open="shortcutsHelpOpen"
      @update:open="shortcutsHelpOpen = $event"
    />

    <Modal
      :open="!!renameTarget"
      :title="$t('chat.rename_conversation')"
      :confirm-loading="renaming"
      :ok-text="$t('common.save')"
      :cancel-text="$t('common.cancel')"
      @ok="confirmRename"
      @cancel="renameTarget = null"
    >
      <Input
        v-model:value="renameDraft"
        :placeholder="$t('chat.enter_a_new_conversation_name')"
        :maxlength="120"
        @press-enter="confirmRename"
      />
    </Modal>

    <Modal
      :open="shareOpen"
      :title="$t('chat.share.title', { name: shareTarget?.title || $t('chat.share.newSession') })"
      :footer="null"
      width="520px"
      @cancel="shareOpen = false"
    >
      <Alert
        type="warning"
        show-icon
        class="share-risk"
        :message="$t('chat.share.visibilityHint')"
        :description="$t('errors.do_not_share_content_containing_sensitive_or_private_information_you_can_cancel_sharing_at_any_time_the_link_becomes_invalid_immediately')"
      />

      <template v-if="isGuest">
        <div class="share-guest-tip">
          {{ $t('auth.sign_in_to_generate_a_share_link') }}
        </div>
      </template>

      <template v-else-if="shareInfo">
        <div class="share-link-row">
          <Input
            :model-value="shareUrl()"
            :placeholder="shareLinkUnavailable ? $t('errors.share_link_unavailable_please_configure_public_base_url') : ''"
            readonly
            class="share-link-input"
          >
            <template #prefix>
              <LinkOutlined />
            </template>
          </Input>
          <Button
            type="primary"
            :disabled="shareLinkUnavailable"
            @click="copyShareLink"
          >
            <template #icon>
              <CopyOutlined />
            </template>
            {{ $t('common.copy_link') }}
          </Button>
        </div>
        <div v-if="shareLinkUnavailable" class="share-manage-hint">
          {{ $t('errors.share_link_unavailable_please_configure_public_base_url') }}
        </div>
        <div class="share-manage">
          <span class="share-manage-hint">{{ $t('common.link_is_public_anyone_with_the_link_can_view_it') }}</span>
          <Button
            danger
            :loading="shareRevoking"
            @click="revokeCurrentShare"
          >
            {{ $t('common.cancel_sharing') }}
          </Button>
        </div>
      </template>

      <template v-else>
        <div class="share-select-title">
          {{ $t('chat.share.selectMessages', { selected: shareMessageIds.length, total: shareCandidates.length }) }}
        </div>
        <div class="share-select-list">
          <label
            v-for="c in shareCandidates"
            :key="c.id"
            class="share-select-item"
            @click.prevent="toggleShareMessage(c.id)"
          >
            <Checkbox
              :checked="shareMessageIds.includes(c.id)"
              @click.stop
            />
            <span
              class="share-select-role"
              :class="c.role"
            >{{ c.role === 'user' ? $t('chat.share.roleUser') : 'AI' }}</span>
            <span class="share-select-preview">{{ c.preview || $t('chat.share.emptyMessage') }}</span>
          </label>
        </div>
        <div
          v-if="shareError"
          class="share-error"
        >
          {{ shareError }}
        </div>
        <div class="share-actions">
          <Button
            type="primary"
            :loading="shareLoading"
            @click="generateShare"
          >
            {{ $t('common.generate_share_link') }}
          </Button>
        </div>
      </template>
    </Modal>

  </div>
</template>

<style scoped>
.chat-layout { position: relative; display: flex; height: 100%; background: var(--bg-page); overflow: hidden; }
.zcode-sidebar-overlay {
  position: absolute;
  inset: 0;
  z-index: var(--z-drawer);
  background: color-mix(in srgb, var(--shadow-base) 55%, transparent);
}
.chat-main { position: relative; flex: 1; display: flex; flex-direction: column; min-width: 0; }
.project-tabs {
  display: flex;
  align-items: center;
  gap: 4px;
  min-width: 0;
  max-width: min(46vw, 560px);
  overflow-x: auto;
  scrollbar-width: none;
  flex: 0 1 auto;
}
.project-tabs::-webkit-scrollbar { display: none; }
.project-tab {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  flex: none;
  height: 24px;
  max-width: 200px;
  padding: 0 4px 0 8px;
  border: var(--hairline-width) solid var(--border-default);
  border-radius: var(--radius-md);
  background: transparent;
  color: var(--text-secondary);
  font-size: var(--fs-xs);
  cursor: pointer;
  user-select: none;
  white-space: nowrap;
  -webkit-app-region: no-drag;
}
.project-tab:hover { color: var(--text-primary); background: var(--bg-surface-hover); }
.project-tab:focus-visible {
  outline: var(--focus-ring-width) solid var(--focus-ring-color);
  outline-offset: var(--focus-ring-offset);
}
.project-tab.active {
  color: var(--primary);
  font-weight: var(--fw-semibold);
  border-color: var(--primary);
  background: var(--primary-bg);
}
.project-tab-name { flex: 0 1 auto; min-width: 0; }
.project-tab-pin { font-size: var(--fs-xs); color: var(--primary); flex: none; }
.project-tab.dragging { opacity: 0.5; }
.project-tab-close {
  flex: none;
  border: 0;
  background: transparent;
  color: inherit;
  opacity: 0;
  pointer-events: none;
  cursor: pointer;
  padding: 0 2px;
  line-height: 1;
  font-size: var(--fs-sm);
  transition: opacity var(--dur-fast) ease;
}
.project-tab:hover .project-tab-close,
.project-tab.active .project-tab-close,
.project-tab:focus-within .project-tab-pin { font-size: var(--fs-xs); color: var(--primary); flex: none; }
.project-tab.dragging { opacity: 0.5; }
.project-tab-close { opacity: 0.65; pointer-events: auto; }
.project-tab-close:hover { opacity: 1; }
.project-tab-close:focus-visible {
  outline: var(--focus-ring-width) solid var(--focus-ring-color);
  outline-offset: var(--focus-ring-offset);
}
.project-tab-add {
  flex: 0 0 auto;
  width: 22px;
  height: 22px;
  margin-inline-start: 2px;
  border: var(--hairline-width) dashed var(--border-default);
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--text-secondary);
  cursor: pointer;
  line-height: 1;
  -webkit-app-region: no-drag;
}
.project-tab-add:hover { color: var(--text-primary); border-color: var(--primary); }
.project-tab-solo {
  display: inline-flex;
  align-items: center;
  min-width: 0;
  max-width: min(32vw, 320px);
  height: 24px;
  padding-inline: 8px;
  border-radius: var(--radius-md);
  color: var(--text-secondary);
  font-size: var(--fs-xs);
  white-space: nowrap;
}
.topbar-cluster { display: flex; align-items: center; gap: 8px; min-width: 0; }

.topbar-chat-actions { display: flex; align-items: center; gap: 2px; }
.zcode-topbar-title {
  min-width: 0;
  max-width: 42vw;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  padding-inline: 4px;
  color: var(--text-secondary);
  font-size: var(--fs-base);
  font-weight: var(--fw-medium);
}
.topbar-actions-divider {
  flex: none;
  width: var(--hairline-width);
  height: 16px;
  margin-inline: 4px;
  background: var(--border);
}
.toolbar-btn.ant-btn {
  width: 26px;
  min-width: 26px;
  height: 26px;
  padding: 0;
  color: var(--text-secondary);
  border-radius: var(--radius-md);
}
.topbar-chat-actions :deep(.toolbar-btn) {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 26px;
  min-width: 26px;
  height: 26px;
  padding: 0;
  color: var(--text-secondary);
  border-radius: var(--radius-md);
}
.topbar-chat-actions :deep(.toolbar-btn:hover) {
  color: var(--text-primary);
  background: var(--bg-hover);
}
.toolbar-btn svg {
  width: 16px;
  height: 16px;
  flex: none;
}
.topbar-chat-actions :deep(.toolbar-btn svg) {
  width: 16px;
  height: 16px;
  flex: none;
}
.toolbar-btn:hover { color: var(--text-primary) !important; background: var(--bg-hover) !important; }
.toolbar-btn.has-running-jobs { position: relative; }
.toolbar-btn.has-running-jobs::after {
  content: '';
  position: absolute;
  top: 4px;
  inset-inline-end: 4px;
  width: 5px;
  height: 5px;
  border-radius: 50%;
  background: var(--warning);
}
.toolbar-btn.active { color: var(--primary); background: var(--primary-bg); }
.toolbar-btn:not(:disabled):active { transform: scale(0.94); }
.chat-layout.is-swapped :deep(.side-panel) { order: -1; }
.chat-layout.is-swapped :deep(.workbench-panel) { order: 2; }
.chat-layout.is-swapped :deep(.reference-dock) { order: 1; }

.chat-layout.has-zcode-sidebar :deep(.zcode-sidebar) { order: -1; }
.chat-layout.has-zcode-sidebar .chat-main { order: 0; }
.chat-layout.has-zcode-sidebar :deep(.workbench-panel),
.chat-layout.has-zcode-sidebar :deep(.reference-dock),
.chat-layout.has-zcode-sidebar :deep(.subagent-pane) { order: 2; }
.chat-layout.has-zcode-sidebar :deep(.side-panel) { order: 3; }

.chat-layout.has-zcode-sidebar .chat-main {
  margin: 8px;
  border: 0.5px solid var(--border-default);
  border-radius: var(--zcode-panel-radius, 6px);
  background: var(--bg-page);
  box-shadow: var(--shadow-xs);
  overflow: hidden;
}

.chat-layout.has-zcode-sidebar :deep(.side-panel),
.chat-layout.has-zcode-sidebar :deep(.workbench-panel),
.chat-layout.has-zcode-sidebar :deep(.reference-dock) {
  margin-block: 8px;
  margin-inline-end: 8px;
  border: 0.5px solid var(--border-default);
  border-radius: var(--zcode-panel-radius, 6px);
  background: var(--bg-page);
  box-shadow: var(--shadow-xs);
  overflow: hidden;
}

@media (max-width: 1024px) {
  .chat-layout.has-zcode-sidebar .chat-main {
    margin-inline-start: 0;
  }
}
.chat-body { position: relative; flex: 1; display: flex; flex-direction: column; min-height: 0; }
.chat-todo-panel { flex: none; margin: 0 16px 6px; }

.chat-search {
  flex: none;
  display: flex; align-items: center; gap: 8px;
  margin: 8px 16px 0; padding: 5px 10px;
  border: var(--hairline-width) solid var(--border); border-radius: var(--radius-lg);
  background: var(--bg-card);
}
.chat-search-icon { flex: none; width: 14px; height: 14px; color: var(--text-tertiary); }
.chat-search-input { flex: 1; min-width: 0; border: none; background: none; outline: none; color: var(--text-primary); font-size: var(--fs-sm); }
.chat-search:focus-within { box-shadow: 0 0 0 var(--focus-ring-width) var(--focus-ring-glow); }
.chat-search-input::placeholder { color: var(--text-quaternary); }
.chat-search-count { flex: none; font-size: var(--fs-xs); color: var(--text-tertiary); font-variant-numeric: tabular-nums; white-space: nowrap; }
.chat-search-actions { flex: none; display: flex; gap: 2px; }
.chat-search-btn { border: none; background: none; color: var(--text-secondary); }
.chat-search-btn:hover:not(:disabled) { background: var(--bg-hover); color: var(--text-primary); }
.chat-search-btn:disabled { opacity: 0.4; cursor: not-allowed; }
.chat-search-btn:focus-visible { outline: 2px solid var(--primary); outline-offset: -2px; }
@media (max-width: 576px) { .chat-search { margin: 6px 12px 0; } .chat-search-input { font-size: var(--fs-sm); } }
@media (max-width: 1280px) {
  .project-tabs { max-width: min(40vw, 420px); }
  .project-tab { max-width: 160px; }
  .project-tab-solo { max-width: 220px; }
}
@media (max-width: 1024px) {
  .project-tabs { max-width: 32vw; }
  .project-tab { max-width: 132px; }
  .project-tab-solo { max-width: 160px; }
}
@media (max-width: 768px) {
  .project-tabs { max-width: 28vw; }
  .project-tab { max-width: 112px; }
  .project-tab-solo { max-width: 132px; }
}
@media (max-width: 576px) {
  .project-tab-solo { display: none; }

  .turn-status { margin: 8px auto 0; padding: 0 12px; }
}
.connection-banner {
  position: fixed; top: var(--app-titlebar-h); left: 0; right: 0; z-index: var(--z-page-bar);
  padding: 4px 12px; text-align: center;
  font-size: var(--fs-sm); line-height: 18px;
  background: var(--error); color: var(--on-solid);
}
.share-risk { margin-bottom: 14px; }
.share-guest-tip { padding: 20px 0; text-align: center; color: var(--text-secondary); font-size: var(--fs-base); }
.share-link-row { display: flex; gap: 10px; margin-top: 14px; }
.share-link-input { flex: 1; }
.share-manage { display: flex; align-items: center; justify-content: space-between; gap: 12px; margin-top: 14px; }
.share-manage-hint { font-size: var(--fs-sm); color: var(--text-tertiary); }
.share-select-title { font-size: var(--fs-sm); font-weight: var(--fw-semibold); color: var(--text-primary); margin: 14px 0 8px; }
.share-select-list { display: flex; flex-direction: column; gap: 2px; max-height: 260px; overflow-y: auto; width: 100%; }
.share-select-item {
  display: flex; align-items: center; gap: 8px;
  padding: 7px 8px; border-radius: var(--radius-lg); cursor: pointer;
  transition: background var(--dur-fast) ease;
}
.share-select-item:hover { background: var(--bg-hover); }
.share-select-role { flex: none; font-size: var(--fs-xs); font-weight: var(--fw-semibold); padding: 1px 7px; border-radius: var(--sig-radius-button); }
.share-select-role.user { color: var(--primary); background: var(--primary-bg); }
.share-select-role.assistant { color: var(--text-secondary); background: var(--bg-secondary); }
.share-select-preview { flex: 1; min-width: 0; font-size: var(--fs-sm); color: var(--text-secondary); white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.share-error { margin-top: 10px; font-size: var(--fs-sm); color: var(--error); }
.share-actions { display: flex; justify-content: flex-end; margin-top: 14px; }
.turn-status {
  align-self: flex-start; margin: 10px auto 0; max-width: min(var(--chat-content-width), 92%); padding: 0 24px;
  height: 26px; display: inline-flex; align-items: center;
  font-size: var(--fs-sm); font-weight: var(--fw-semibold); white-space: nowrap;
  background: linear-gradient(90deg, var(--primary) 0%, var(--primary) 40%, var(--accent) 50%, var(--primary) 60%, var(--primary) 100%);
  background-position: 100% 0; background-size: 250% 100%; background-clip: text; -webkit-background-clip: text;
  color: transparent; -webkit-text-fill-color: transparent;
  animation: turnStatusShimmer var(--dur-pulse) linear infinite;
  font-variant-numeric: tabular-nums;
}
@keyframes turnStatusShimmer { to { background-position: 0 0; } }
@media (prefers-reduced-motion: reduce) {
  .turn-status { background-position: 0 0; background-size: 100% 100%; animation: none; }
}
.panel-overlay {
  position: fixed; inset: 0; z-index: var(--z-page-overlay);
  background: var(--bg-overlay);
}
@media (min-width: 1025px) { .panel-overlay { display: none; } }
.overlay-fade-enter-active, .overlay-fade-leave-active { transition: opacity var(--dur-normal) ease; }
.overlay-fade-enter-from, .overlay-fade-leave-to { opacity: 0; }

.unified-error-banner {
  flex: none; display: flex; align-items: center; gap: 8px;
  margin: 8px 20px 0; padding: 8px 12px;
  background: var(--error-bg); border: var(--hairline-width) solid var(--error);
  border-radius: var(--sig-radius-card); color: var(--danger, var(--error)); font-size: var(--fs-sm);
}
.ueb-text { flex: 1; min-width: 0; line-height: 1.5; }
.ueb-close {
 flex: none; cursor: pointer; opacity: 0.7; font-size: var(--fs-sm);
  transition: color var(--dur-fast) ease, background-color var(--dur-fast) ease, border-color var(--dur-fast) ease;
}
.ueb-close:hover { opacity: 1; }

.unified-bar {
  flex: none; display: flex; align-items: center; gap: 8px;
  margin: 8px 20px 0; padding: 6px 10px;
  border: var(--hairline-width) solid var(--border); border-radius: var(--sig-radius-card);
  background: var(--bg-card);
}
.ub-badge {
  flex: none; display: inline-flex; align-items: center; gap: 6px;
  padding: 1px 10px; border-radius: var(--sig-radius-button);
  background: var(--primary); color: var(--on-solid);
  font-size: var(--fs-xs); font-weight: var(--fw-semibold); line-height: 18px;
  transition: background var(--dur-normal) ease;
}
.ub-badge::before { content: ''; width: 6px; height: 6px; border-radius: 50%; background: var(--on-viewer-strong); }
.ub-badge.running::before {
  animation: uehPulse var(--dur-pulse) ease-in-out infinite;
  box-shadow: 0 0 0 0 var(--on-viewer-soft);
}
.ub-badge.running { animation: uehPulse var(--dur-pulse) ease-in-out infinite; }
.ub-badge.done { background: var(--success); }
.ub-badge.done::before { animation: none; }
.ub-mode {
  flex: none; font-size: var(--fs-xs); color: var(--text-secondary);
  background: var(--bg-secondary); padding: 1px 8px; border-radius: var(--sig-radius-button); line-height: 18px;
}
.ub-spacer { flex: 1; }
.ub-btn {
  flex: none;
  background: var(--bg-card); color: var(--text-secondary);
  box-shadow: inset 0 0 0 var(--hairline-width) var(--border);
  transition: box-shadow var(--dur-fast), color var(--dur-fast);
}
.ub-btn:focus-visible,
.ueb-close:focus-visible {
  outline: var(--focus-ring-width) solid var(--focus-ring-color);
  outline-offset: var(--focus-ring-offset);
}
.ueb-close:focus-visible { border-radius: var(--radius-sm); }
.ub-btn:hover:not(:disabled) { box-shadow: inset 0 0 0 var(--hairline-width) var(--primary); color: var(--primary); }
.ub-btn.exit:hover:not(:disabled) { box-shadow: inset 0 0 0 var(--hairline-width) var(--danger, var(--error)); color: var(--danger, var(--error)); }
.ub-btn:disabled { opacity: 0.4; cursor: not-allowed; }

.unified-exec-hint {
  flex: none; display: inline-flex; align-items: center; gap: 6px;
  align-self: center; margin: 10px auto 0;
  font-size: var(--fs-sm); color: var(--text-tertiary);
  font-variant-numeric: tabular-nums;
}
.ueh-dot {
  width: 6px; height: 6px; border-radius: 50%;
  background: var(--primary);
  animation: uehPulse var(--dur-pulse) ease-in-out infinite;
}
@keyframes uehPulse { 0%, 100% { opacity: 1; } 50% { opacity: 0.25; } }
@media (prefers-reduced-motion: reduce) { .ueh-dot { animation: none; } }
@media (prefers-reduced-motion: reduce) {
  .ub-badge.running,
  .ub-badge.running::before { animation: none; }
  .ub-badge { transition: none; }
}

.unified-list { flex: 1; overflow-y: auto; padding: 12px 0 24px; scrollbar-width: thin; scrollbar-color: var(--text-disabled) transparent; }
.unified-empty { padding: 40px 20px; text-align: center; color: var(--text-muted); font-size: var(--fs-sm); }
.kb-hits-tag {
  display: flex; align-items: center;
  max-width: min(var(--chat-content-width), 92%); margin: 2px auto 6px;
  padding: 2px 10px; border-radius: var(--sig-radius-button);
  background: var(--primary-bg); color: var(--primary);
  font-size: var(--fs-xs); line-height: 18px;
}
.kb-hits-text { flex: 1; min-width: 0; }
.kb-hits-link {
  flex: none; margin-inline-start: auto; padding-inline-start: 12px;
  color: var(--primary); font-weight: var(--fw-semibold); white-space: nowrap;
  text-decoration: none;
}
.kb-hits-link:hover { text-decoration: underline; }
@media (max-width: 576px) {
  .unified-error-banner { margin: 6px 12px 0; }
  .unified-bar { margin: 6px 12px 0; }
  .kb-hits-tag { max-width: 88%; }
}

.save-agent-form { display: flex; flex-direction: column; gap: 6px; }
.save-agent-label { font-size: var(--fs-sm); font-weight: var(--fw-semibold); color: var(--text-secondary); }
.save-agent-hint { margin: 8px 0 0; font-size: var(--fs-sm); line-height: 1.6; color: var(--text-secondary); }

@media (max-width: 768px) {
  .map-overlay {
    padding: 0;
  }

  .map-frame {
    border: none;
    border-radius: 0;
  }

  .map-sub {
    display: none;
  }
}

.session-map-overlay {
  position: fixed;
  inset-block-start: var(--app-titlebar-h);
  inset-inline: 0;
  inset-block-end: 0;
  z-index: var(--z-viewer);
  background: var(--bg-page);
}
</style>
<!-- 非 scoped：Transition 的类名挂在**子组件根元素**上（.workbench-panel / .side-panel），
     带 ChatView 的 data-v 作用域选择器永远匹配不到。与 CollapseTransition.vue 同样的
     处置（那里也是非 scoped，理由写在组件注释里）。 -->
<style>
.panel-slide-enter-active,
.panel-slide-leave-active {
  transition: opacity var(--dur-normal) ease, transform var(--dur-normal) ease;
  will-change: opacity, transform;
}

.panel-slide-enter-from,
.panel-slide-leave-to {
  opacity: 0;
  transform: translateX(-12px);
}

.panel-slide-enter-to,
.panel-slide-leave-from {
  opacity: 1;
  transform: translateX(0);
}

@media (prefers-reduced-motion: reduce) {
  .panel-slide-enter-active,
  .panel-slide-leave-active {
    transition: none;
  }
}
</style>
