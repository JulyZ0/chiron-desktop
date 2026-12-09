<script setup lang="ts">
import { ref, onMounted, onUnmounted, watch, computed, nextTick } from 'vue'
import { Input, Button, Select, Popover } from 'ant-design-vue'
import { CloseOutlined } from '@ant-design/icons-vue'
import { ArrowUp, Square, Paperclip, FolderOpen, Settings, GitBranch, Mic } from '@lucide/vue'
import api, { uploadFile, listModels } from '../../api'
import type { LlmModel } from '../../api'
import { serverErrorDetail } from '../../utils/apiError'
import type { ChatAttachment } from './chat-types'
import type { ContextChip } from './contextChips'
import type { ZcodePluginCommand } from '../../api/zcodeCommands'
import { pluginCommandSlash } from './pluginCommands'
import MediaPickerDialog from './MediaPickerDialog.vue'
import { useAuthStore } from '../../stores/auth'
import { privateKey } from '../../utils/privateStorage'
import { notify } from '../../utils/notify'
import { TOUR_ANCHORS } from '../../composables/useOnboardingTour'
import { classifyEnter } from './ime'
import { fileTypeBadge } from '../../utils/fileName'
import { desktopHost } from '../../stores/device'
import { EFFORT_DEFAULT, effortFromSelect, effortSelectOptions } from './effort'

import { useI18n } from 'vue-i18n'
const { t: tr } = useI18n()

const VISIBLE_CONTEXT_CHIPS = 3
const visibleContextChips = computed(() => (props.contextChips ?? []).slice(0, VISIBLE_CONTEXT_CHIPS))
const hiddenContextChips = computed(() => (props.contextChips ?? []).slice(VISIBLE_CONTEXT_CHIPS))
const effortOptions = computed(() => effortSelectOptions(tr))
const props = defineProps<{
  loading: boolean
  elapsedSeconds?: number
  mode: string
  modeOptions: { label: string; value: string; desc?: string }[]
  disabled?: boolean
  sessionId?: string
  model?: string
  persona?: string
  personaOptions?: { label: string; value: string }[]
  outputStyle?: string
  language?: string
  reasoningLanguage?: string
  effort?: string
  contextChips?: ContextChip[]
  projectId?: string
  failedQueueCount?: number
  outboxItems?: { id: string; preview: string; attachmentCount: number }[]
}>()

const emit = defineEmits<{
  (e: 'send', text: string, attachments?: ChatAttachment[]): void
  (e: 'stop'): void
  (e: 'mention-add', payload: { type: string; id: string; name: string }): void
  (e: 'update:mode', mode: string): void
  (e: 'model-change', model: string): void
  (e: 'persona-change', personaId: string): void
  (e: 'update:outputStyle', style: string): void
  (e: 'update:language', lang: string): void
  (e: 'update:reasoningLanguage', lang: string): void
  (e: 'update:effort', level: string): void
  (e: 'remove-context-chip', chip: ContextChip): void
  (e: 'retry-outbox'): void
  (e: 'discard-outbox'): void
  (e: 'retrieve-outbox', id: string): void
  (e: 'command', cmd: string): void
  (e: 'plugin-command', payload: { command: ZcodePluginCommand; args: string }): void
  (e: 'open-panel'): void
  (e: 'steer', text: string): void
}>()

const input = ref('')
const textareaRef = ref()
const composerFocused = ref(false)
const fileInputRef = ref<HTMLInputElement | null>(null)
const dragOver = ref(false)

const pendingAttachments = ref<ChatAttachment[]>([])
const uploading = ref(false)

const outboxOpen = ref(false)

const showMediaPicker = ref(false)

function onMediaPicked(atts: ChatAttachment[]) {
  const existing = new Set(pendingAttachments.value.map(a => a.id))
  for (const a of atts) {
    if (!existing.has(a.id)) pendingAttachments.value.push(a)
  }
}

const IMAGE_TYPES = ['image/png', 'image/jpeg', 'image/gif', 'image/webp', 'image/svg+xml']
const AUDIO_TYPES = ['audio/mpeg', 'audio/wav', 'audio/ogg', 'audio/flac', 'audio/webm', 'audio/mp4', 'audio/x-m4a', 'audio/aac']
const MAX_FILE_SIZE = 50 * 1024 * 1024
const CHUNK_UPLOAD_LIMIT = 2 * 1024 * 1024 * 1024

const voiceBusy = ref(false)
const isDesktopShell = computed(() => Boolean(desktopHost()?.isDesktop))

async function toggleVoice() {
  if (voiceBusy.value) return
  const host = desktopHost()
  if (!host?.voiceStatus || !host?.voiceListen) {
    notify.error(tr('chat.voice_input_is_unavailable_on_this_machine'))
    return
  }
  voiceBusy.value = true
  try {
    const status = await host.voiceStatus()
    if (!status?.available) {
      notify.error(tr('chat.voice_input_is_unavailable_on_this_machine'))
      return
    }
    const result = await host.voiceListen({ seconds: 15 })
    if (result?.text) {
      const needsSpace = modelValue.value && !/\s$/.test(modelValue.value)
      modelValue.value = modelValue.value + (needsSpace ? ' ' : '') + result.text
      emit('model-change', modelValue.value)
    } else if (result?.error === 'silence') {
      notify.error(tr('chat.no_speech_was_detected_please_speak_closer_to_the_microphone'))
    } else {
      notify.error(tr('chat.voice_input_is_unavailable_on_this_machine'))
    }
  } catch {
    notify.error(tr('chat.voice_input_is_unavailable_on_this_machine'))
  } finally {
    voiceBusy.value = false
  }
}

const models = ref<LlmModel[]>([])
const modelsLoading = ref(false)
const modelValue = ref('')
const modelOptions = computed(() =>
  models.value.map(m => ({
    label: m.display_name ? `${m.provider} ${m.display_name}` : `${m.provider} ${m.name}`,
    value: m.name,
  })),
)

function onModelChange(v: unknown) {
  modelValue.value = String(v || '')
  emit('model-change', modelValue.value)
}

const modeEffect = computed(
  () => props.modeOptions.find(o => o.value === props.mode)?.desc || '',
)

const OUTPUT_STYLE_META = [
  { value: 'default', label: tr('chat.style_default') },
  { value: 'concise', label: tr('chat.style_concise') },
  { value: 'detailed', label: tr('chat.style_detailed') },
  { value: 'teaching', label: tr('chat.style_teaching') },
  { value: 'code', label: tr('chat.style_code') },
] as const
const outputStyleOptions = computed(() => OUTPUT_STYLE_META.map(o => ({ value: o.value, label: o.label })))

const LANGUAGE_META = [
  { value: 'auto', label: tr('chat.lang_auto') },
  { value: 'zh-CN', label: tr('chat.lang_zh') },
  { value: 'en-US', label: tr('chat.lang_en') },
  { value: 'ar', label: tr('chat.lang_ar') },
] as const
const languageOptions = computed(() => LANGUAGE_META.map(o => ({ value: o.value, label: o.label })))

const THINK_LANGUAGE_META = [
  { value: 'auto', label: tr('chat.think_lang_auto') },
  { value: 'zh-CN', label: tr('chat.think_lang_zh') },
  { value: 'en-US', label: tr('chat.think_lang_en') },
  { value: 'ar', label: tr('chat.think_lang_ar') },
] as const
const thinkLanguageOptions = computed(() => THINK_LANGUAGE_META.map(o => ({ value: o.value, label: o.label })))

const inputPlaceholder = computed(() => {
  if (dragOver.value) return tr('media.release_to_upload_file')
  if (props.loading) return tr('common.generating_press_enter_to_interrupt_and_send')
  if (props.disabled) return tr('chat.this_session_does_not_accept_input')
  return tr('chat.send_message_for_commands_for_history')
})

const elapsed = computed(() => Math.max(0, Math.floor(props.elapsedSeconds ?? 0)))

watch(() => props.model, (v) => { modelValue.value = v || '' }, { immediate: true })

onMounted(async () => {
  textareaRef.value?.focus?.()
  try {
    modelsLoading.value = true
    models.value = await listModels()
    if (!modelValue.value && models.value.length) {
      modelValue.value = models.value[0].name
      emit('model-change', modelValue.value)
    }
  } catch {
    models.value = []
  } finally {
    modelsLoading.value = false
  }
})

function readLocal(key: string): string | null {
  try { return localStorage.getItem(key) } catch { return null }
}
function writeLocal(key: string, value: string | null): void {
  try {
    if (value === null) localStorage.removeItem(key)
    else localStorage.setItem(key, value)
  } catch { }
}

const HISTORY_KEY_BASE = 'chiron:composer-history:v1'
const HISTORY_LIMIT = 50
const auth = useAuthStore()
const historyKey = computed(() => privateKey(HISTORY_KEY_BASE, auth.user?.id))
const history = ref<string[]>([])
const historyCursor = ref<number | null>(null)
let draftBeforeRecall = ''

function readHistory(): string[] {
  const raw = readLocal(historyKey.value)
  if (!raw) return []
  try {
    const parsed: unknown = JSON.parse(raw)
    return Array.isArray(parsed) ? parsed.filter((v): v is string => typeof v === 'string') : []
  } catch {
    return []
  }
}

function loadHistory() {
  history.value = readHistory()
  historyCursor.value = null
}

onMounted(loadHistory)
onMounted(loadPluginCommands)
watch(historyKey, loadHistory)

function pushHistory(text: string) {
  const next = history.value.filter(v => v !== text)
  next.push(text)
  history.value = next.slice(-HISTORY_LIMIT)
  writeLocal(historyKey.value, JSON.stringify(history.value))
}

function recalledText(): string | null {
  const cursor = historyCursor.value
  return cursor === null ? null : history.value[cursor] ?? null
}

function recallHistory(delta: 1 | -1): boolean {
  if (!history.value.length) return false
  const cursor = historyCursor.value
  if (cursor === null) {
    if (delta === 1) return false
    draftBeforeRecall = input.value
    historyCursor.value = history.value.length - 1
  } else {
    const next = cursor + delta
    if (next >= history.value.length) {
      historyCursor.value = null
      input.value = draftBeforeRecall
      return true
    }
    if (next < 0) return true
    historyCursor.value = next
  }
  input.value = history.value[historyCursor.value!] ?? ''
  return true
}

function cancelRecall(): boolean {
  if (historyCursor.value === null) return false
  historyCursor.value = null
  input.value = draftBeforeRecall
  return true
}

function caretOnFirstLine(el: HTMLTextAreaElement): boolean {
  const caret = el.selectionStart ?? 0
  return !el.value.slice(0, caret).includes('\n')
}

const DRAFT_PREFIX = 'chiron:draft:'
function draftKey(sid?: string) { return sid ? DRAFT_PREFIX + sid : '' }
function loadDraft() {
  const key = draftKey(props.sessionId)
  input.value = key ? (readLocal(key) || '') : ''
  historyCursor.value = null
}
function saveDraft() {
  const key = draftKey(props.sessionId)
  if (!key) return
  writeLocal(key, input.value || null)
}
watch(() => props.sessionId, () => loadDraft(), { immediate: true })
let saveTimer: ReturnType<typeof setTimeout> | null = null
watch(input, value => {
  if (value !== recalledText()) historyCursor.value = null
  if (saveTimer) clearTimeout(saveTimer)
  saveTimer = setTimeout(saveDraft, 300)
})

const mentionOpen = ref(false)
const mentionQuery = ref('')
const mentionIndex = ref(0)
const mentionLoading = ref(false)
const mentionItems = ref<{ type: string; id: string; name: string }[]>([])

const fileMentionItems = ref<{ type: string; id: string; name: string }[]>([])
const fileMentionLoading = ref(false)
let fileSearchTimer: ReturnType<typeof setTimeout> | null = null
let fileSearchSeq = 0
let fileSearchAbort: AbortController | null = null

function mentionLabel(type: string): string {
  const map: Record<string, string> = {
    kb: tr('knowledge.knowledge_base'), agent: 'Agent', skill: tr('agent.skill'), workflow: tr('workflow.workflow'), plugin: tr('common.plugin'),
    file: tr('media.file'),
  }
  return map[type] || type
}

const filteredMentions = computed(() => {
  const q = mentionQuery.value.trim().toLowerCase()
  const list = q
    ? mentionItems.value.filter(m => `${m.name} ${m.id}`.toLowerCase().includes(q))
    : mentionItems.value
  const CAP = 20
  const head = list.slice(0, CAP)
  return [...head, ...fileMentionItems.value.slice(0, Math.max(0, CAP - head.length))]
})

const MENTION_TYPE_ORDER = ['kb', 'agent', 'skill', 'workflow', 'plugin', 'file']

const groupedMentions = computed(() => {
  const flat = filteredMentions.value
  const byType = new Map<string, { item: (typeof flat)[number]; flatIndex: number }[]>()
  flat.forEach((item, flatIndex) => {
    const list = byType.get(item.type) ?? []
    list.push({ item, flatIndex })
    byType.set(item.type, list)
  })
  const ordered = [
    ...MENTION_TYPE_ORDER,
    ...[...byType.keys()].filter(t => !MENTION_TYPE_ORDER.includes(t)),
  ]
  return ordered
    .filter(type => byType.has(type))
    .map(type => ({ type, label: mentionLabel(type), entries: byType.get(type)! }))
})

async function loadMentionItems() {
  if (mentionItems.value.length || mentionLoading.value) return
  mentionLoading.value = true
  try {
    const api = await import('../../api')
    const toItems = async (loading: Promise<unknown>, type: string) => {
      try {
        const list = (await loading) as Array<{ id?: string; name?: string }> | undefined
        return (list || []).map(x => ({ type, id: String(x?.id ?? ''), name: String(x?.name ?? x?.id ?? '') }))
          .filter(x => x.id)
      } catch {
        return []
      }
    }
    const groups = await Promise.all([
      toItems(api.listKnowledgeBases(), 'kb'),
      toItems(api.listAgents(), 'agent'),
      toItems(api.listSkillResources(), 'skill'),
      toItems(api.listPlugins(), 'plugin'),
    ])
    mentionItems.value = groups.flat()
  } finally {
    mentionLoading.value = false
  }
}

function scheduleFileSearch(query: string) {
  if (fileSearchTimer) clearTimeout(fileSearchTimer)
  fileSearchAbort?.abort()
  fileSearchAbort = null
  const pid = props.projectId
  if (!pid) {
    fileMentionItems.value = []
    return
  }
  const seq = ++fileSearchSeq
  fileSearchTimer = setTimeout(async () => {
    const controller = new AbortController()
    fileSearchAbort = controller
    fileMentionLoading.value = true
    try {
      const { searchProjectFiles } = await import('../../api/projectFiles')
      const { files } = await searchProjectFiles(pid, query, 12, controller.signal)
      if (seq !== fileSearchSeq) return
      fileMentionItems.value = files.map(f => ({ type: 'file', id: f.path, name: f.path }))
    } catch {
      if (seq === fileSearchSeq) fileMentionItems.value = []
    } finally {
      if (fileSearchAbort === controller) fileSearchAbort = null
      if (seq === fileSearchSeq) fileMentionLoading.value = false
    }
  }, 180)
}

const TRAILING_PUNCT = /[.,;:!?'"、。，；：！？…]+$/

function syncMention() {
  const caret = textareaRef.value?.selectionStart ?? input.value.length
  const before = input.value.slice(0, caret)
  const at = before.lastIndexOf('@')
  if (at < 0) {
    mentionOpen.value = false
    return
  }
  if ((before.match(/`/g) || []).length % 2 === 1) {
    mentionOpen.value = false
    return
  }
  const prev = at > 0 ? before[at - 1] : ' '
  const query = before.slice(at + 1)
  if (/[A-Za-z0-9_.+-]/.test(prev) || /\s/.test(query) || TRAILING_PUNCT.test(query)) {
    mentionOpen.value = false
    return
  }
  mentionQuery.value = query
  mentionIndex.value = 0
  mentionOpen.value = true
  void loadMentionItems()
  scheduleFileSearch(query)
}

function pickMention(item: { type: string; id: string; name: string }) {
  const caret = textareaRef.value?.selectionStart ?? input.value.length
  const before = input.value.slice(0, caret)
  const at = before.lastIndexOf('@')
  if (at >= 0) input.value = input.value.slice(0, at) + input.value.slice(caret)
  mentionOpen.value = false
  saveDraft()
  if (item.type === 'file') {
    insertFileRefToken(item.id, at)
    return
  }
  emit('mention-add', { type: item.type, id: item.id, name: item.name })
  nextTick(() => textareaRef.value?.focus?.())
}

function escapeFileRefPath(path: string): string {
  return /[ \t]/.test(path) ? path.replace(/[ \t]/g, m => `\\${m}`) : path
}

function insertFileRefToken(relPath: string, at = -1) {
  if (!relPath) return
  const token = `@${escapeFileRefPath(relPath)} `
  if (at >= 0 && at <= input.value.length) {
    input.value = input.value.slice(0, at) + token + input.value.slice(at)
  } else {
    const sep = input.value && !/\s$/.test(input.value) ? ' ' : ''
    input.value = `${input.value}${sep}${token}`
  }
  mentionOpen.value = false
  saveDraft()
  nextTick(() => textareaRef.value?.focus?.())
}

function attachFileReference(relPath: string, _name: string) {
  insertFileRefToken(relPath)
}

function onComposerInput() {
  syncMention()
  onSlashInput()
  if (!input.value.trim()) manualHeight.value = 0
}

const manualHeight = ref(0)

function composerTextarea(): HTMLTextAreaElement | null {
  const direct = textareaRef.value as HTMLTextAreaElement | undefined
  if (direct && typeof direct.scrollHeight === 'number') return direct
  return document.querySelector<HTMLTextAreaElement>('textarea.input-field')
}

function captureManualHeight() {
  const el = composerTextarea()
  if (!el) return
  if (el.offsetHeight > el.scrollHeight + 2) manualHeight.value = el.offsetHeight
}

onMounted(() => document.addEventListener('pointerup', captureManualHeight))
onUnmounted(() => document.removeEventListener('pointerup', captureManualHeight))

const lastCompositionEndAt = ref(0)

function onCompositionEnd() {
  lastCompositionEndAt.value = performance.now()
}

function onKeydown(e: KeyboardEvent) {
  if (e.key === 'Enter' && !e.shiftKey) {
    const { ghost, nextTimestamp } = classifyEnter(lastCompositionEndAt.value, performance.now())
    if (ghost) {
      lastCompositionEndAt.value = nextTimestamp
      e.preventDefault()
      return
    }
  }
  if (mentionOpen.value) {
    if (e.key === 'ArrowDown') {
      e.preventDefault()
      mentionIndex.value = Math.min(mentionIndex.value + 1, filteredMentions.value.length - 1)
      return
    }
    if (e.key === 'ArrowUp') {
      e.preventDefault()
      mentionIndex.value = Math.max(mentionIndex.value - 1, 0)
      return
    }
    if (e.key === 'Escape') {
      mentionOpen.value = false
      return
    }
    if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) {
      const item = filteredMentions.value[mentionIndex.value]
      if (item) {
        e.preventDefault()
        pickMention(item)
        return
      }
    }
  }
  if (showSlashMenu.value) {
    if (e.key === 'ArrowDown') {
      e.preventDefault()
      slashIndex.value = Math.min(slashIndex.value + 1, filteredCommands.value.length - 1)
      return
    }
    if (e.key === 'ArrowUp') {
      e.preventDefault()
      slashIndex.value = Math.max(slashIndex.value - 1, 0)
      return
    }
    if (e.key === 'Escape') {
      showSlashMenu.value = false
      return
    }
  }
  if (!showSlashMenu.value && !e.altKey && !e.ctrlKey && !e.metaKey
    && (e.key === 'ArrowUp' || e.key === 'ArrowDown')
    && caretOnFirstLine(e.target as HTMLTextAreaElement)) {
    if (recallHistory(e.key === 'ArrowUp' ? -1 : 1)) {
      e.preventDefault()
      return
    }
  }
  if (e.key === 'Escape' && cancelRecall()) return
  if (e.key === 'Enter' && !e.shiftKey && (e.ctrlKey || e.metaKey) && props.loading) {
    e.preventDefault()
    steerSubmit()
    return
  }
  if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) {
    e.preventDefault()
    if (showSlashMenu.value && filteredCommands.value[slashIndex.value]) {
      runSlashEntry(filteredCommands.value[slashIndex.value])
      return
    }
    submit()
  }
}

function submit() {
  if (consumePendingPluginCommand()) return
  const text = input.value.trim()
  if (!text && !pendingAttachments.value.length) return
  const atts = pendingAttachments.value.length ? [...pendingAttachments.value] : undefined
  if (text) pushHistory(text)
  historyCursor.value = null
  input.value = ''
  pendingAttachments.value = []
  saveDraft()
  if (props.loading) emit('stop')
  emit('send', text, atts)
}

function steerSubmit() {
  const text = input.value.trim()
  if (!text || !props.loading) return
  input.value = ''
  pendingAttachments.value = []
  saveDraft()
  emit('steer', text)
}

function triggerFilePick() {
  fileInputRef.value?.click()
}

async function handleFiles(files: FileList | File[]) {
  const arr = Array.from(files)
  if (!arr.length) return
  uploading.value = true
  try {
    for (const file of arr) {
      if (file.size > CHUNK_UPLOAD_LIMIT) {
        notify.error(tr('errors.name_exceeds_the_50mb_limit', { name: file.name }))
        continue
      }
      const result = await uploadFile(file)
      pendingAttachments.value.push({
        id: result.id,
        name: result.name,
        size: result.size,
        mimeType: result.mimeType,
        url: result.url,
        isImage: IMAGE_TYPES.includes(result.mimeType),
        isAudio: AUDIO_TYPES.includes(result.mimeType),
      })
    }
  } catch (e) {
    const detail = e instanceof Error ? e.message : ''
    notify.error(tr('errors.file_upload_failed_error', { error: detail || tr('errors.network_error_2') }))
  } finally {
    uploading.value = false
    if (fileInputRef.value) fileInputRef.value.value = ''
  }
}

function onFileChange(e: Event) {
  const target = e.target as HTMLInputElement
  if (target.files?.length) handleFiles(target.files)
}

function onDragOver(e: DragEvent) {
  e.preventDefault()
  dragOver.value = true
}
function onDragLeave(e: DragEvent) {
  e.preventDefault()
  dragOver.value = false
}
function onDrop(e: DragEvent) {
  e.preventDefault()
  dragOver.value = false
  if (e.dataTransfer?.files?.length) handleFiles(e.dataTransfer.files)
}

function onPaste(e: ClipboardEvent) {
  const items = e.clipboardData?.items
  if (!items) return
  const files: File[] = []
  for (const it of items) {
    if (it.kind === 'file') {
      const f = it.getAsFile()
      if (f) files.push(f)
    }
  }
  if (files.length) handleFiles(files)
  const text = e.clipboardData?.getData('text')
  if (text && text.length > 1000) {
    e.preventDefault()
    pastedLargeText.value = text
  }
}

const pastedLargeText = ref('')
const PASTE_PREVIEW = 200
function acceptPastedText() {
  input.value += pastedLargeText.value
  pastedLargeText.value = ''
  nextTick(() => textareaRef.value?.focus?.())
}
function discardPastedText() {
  pastedLargeText.value = ''
}

function removeAttachment(id: string) {
  const idx = pendingAttachments.value.findIndex(a => a.id === id)
  if (idx >= 0) pendingAttachments.value.splice(idx, 1)
}

interface SlashEntry {
  cmd: string
  desc: string
  plugin?: ZcodePluginCommand
}

const SLASH_COMMANDS = computed<SlashEntry[]>(() => [
  { cmd: '/clear', desc: tr('chat.clear_current_conversation') },
  { cmd: '/export', desc: tr('chat.export_current_session_as_markdown') },
  { cmd: '/new', desc: tr('chat.new_session') },
  { cmd: '/theme', desc: tr('common.toggle_dark_light_mode') },
  { cmd: '/stop', desc: tr('common.stop_generating') },
  { cmd: '/undo', desc: tr('chat.undo_last_file_write') },
  { cmd: '/compact', desc: tr('chat.compress_conversation_context') },
  { cmd: '/context', desc: tr('chat.show_current_context') },
  { cmd: '/cost', desc: tr('chat.show_token_usage_and_cost') },
  { cmd: '/help', desc: tr('chat.list_available_commands') },
  { cmd: '/model', desc: tr('chat.switch_llm_model') },
  { cmd: '/temperature', desc: tr('chat.adjust_temperature') },
  { cmd: '/skill', desc: tr('chat.load_a_skill') },
  { cmd: '/memory', desc: tr('chat.search_or_list_memories') },
  { cmd: '/think', desc: tr('chat.enter_planning_mode') },
  { cmd: '/act', desc: tr('chat.exit_planning_mode') },
  { cmd: '/retry', desc: tr('chat.retry_last_agent_response') },
])

const pluginCommands = ref<ZcodePluginCommand[]>([])
const pendingPluginCommand = ref<ZcodePluginCommand | null>(null)

async function loadPluginCommands() {
  try {
    const mod = await import('../../api/zcodeCommands')
    pluginCommands.value = await mod.listZcodeCommands()
  } catch {
    pluginCommands.value = []
  }
}

const pluginSlashEntries = computed<SlashEntry[]>(() => {
  const seen = new Set(SLASH_COMMANDS.value.map(c => c.cmd))
  const out: SlashEntry[] = []
  for (const command of pluginCommands.value) {
    const cmd = pluginCommandSlash(command)
    if (!command?.name || seen.has(cmd)) continue
    seen.add(cmd)
    const hint = command.argument_hint ? ` ${command.argument_hint}` : ''
    out.push({ cmd, desc: `${command.description || command.plugin}${hint}`, plugin: command })
  }
  return out
})

const showSlashMenu = ref(false)
const slashIndex = ref(0)
const filteredCommands = computed(() => {
  const q = input.value.trim().toLowerCase()
  if (!q.startsWith('/')) return []
  return [...SLASH_COMMANDS.value, ...pluginSlashEntries.value].filter(c => c.cmd.startsWith(q))
})
const pluginGroupStart = computed(() => filteredCommands.value.findIndex(c => c.plugin))
function onSlashInput() {
  showSlashMenu.value = filteredCommands.value.length > 0
  slashIndex.value = 0
}

function runSlashEntry(entry: SlashEntry) {
  if (entry.plugin) {
    pendingPluginCommand.value = entry.plugin
    input.value = `${entry.cmd} `
    historyCursor.value = null
    showSlashMenu.value = false
    nextTick(() => textareaRef.value?.focus?.())
    return
  }
  input.value = ''
  pendingPluginCommand.value = null
  showSlashMenu.value = false
  emit('command', entry.cmd)
}

function consumePendingPluginCommand(): boolean {
  const command = pendingPluginCommand.value
  if (!command) return false
  pendingPluginCommand.value = null
  const raw = input.value.trim()
  if (!raw) return true
  const slash = pluginCommandSlash(command)
  if (!raw.toLowerCase().startsWith(slash.toLowerCase())) return false
  const args = raw.slice(slash.length).trim()
  pushHistory(raw)
  input.value = ''
  saveDraft()
  emit('plugin-command', { command, args })
  return true
}

function insertText(text: string) {
  const quoted = text.split('\n').map(line => `> ${line}`).join('\n')
  input.value = input.value ? `${input.value}\n\n${quoted}\n\n` : `${quoted}\n\n`
  historyCursor.value = null
  nextTick(() => textareaRef.value?.focus?.())
}

function setCommandDraft(cmd: string) {
  input.value = `${cmd} `
  historyCursor.value = null
  showSlashMenu.value = false
  nextTick(() => textareaRef.value?.focus?.())
}

function setDraft(text: string) {
  input.value = text
  historyCursor.value = null
  saveDraft()
  nextTick(() => textareaRef.value?.focus?.())
}

function restoreDraft(text: string, attachments?: ChatAttachment[]) {
  const cur = input.value.trimEnd()
  input.value = cur ? `${cur}\n\n${text}` : text
  if (attachments?.length) {
    const existing = new Set(pendingAttachments.value.map(a => a.id))
    for (const a of attachments) {
      if (!existing.has(a.id)) pendingAttachments.value.push(a)
    }
  }
  historyCursor.value = null
  saveDraft()
  nextTick(() => textareaRef.value?.focus?.())
}

function focus(): void {
  nextTick(() => textareaRef.value?.focus?.())
}

defineExpose({ focus, insertText, setCommandDraft, setDraft, restoreDraft, attachProjectFile: attachFileReference })
</script>

<template>
  <div
    class="input-area"
    @dragover="onDragOver"
    @dragleave="onDragLeave"
    @drop="onDrop"
  >
    <div
      class="input-card"
      :class="{ 'drag-active': dragOver }"
    >
      <div
        v-if="pastedLargeText"
        class="paste-preview"
      >
        <div class="paste-preview-text">
          {{ pastedLargeText.slice(0, PASTE_PREVIEW) }}<span v-if="pastedLargeText.length > PASTE_PREVIEW">…</span>
        </div>
        <div class="paste-preview-meta">
          {{ $t('common.pasted_n_characters', { n: pastedLargeText.length }) }}
        </div>
        <div class="paste-preview-actions">
          <button
            class="paste-btn discard"
            type="button"
            @click="discardPastedText"
          >
            {{ $t('common.discard') }}
          </button>
          <button
            class="paste-btn accept"
            type="button"
            @click="acceptPastedText"
          >
            {{ $t('common.insert') }}
          </button>
        </div>
      </div>
      <div
        v-if="mentionOpen"
        id="chat-mention-listbox"
        class="slash-menu mention-menu"
        role="listbox"
        :aria-label="$t('common.reference_resource')"
      >
        <div
          v-if="mentionLoading || fileMentionLoading"
          class="slash-item"
        >
          {{ $t('common.loading') }}
        </div>
        <div
          v-else-if="!filteredMentions.length"
          class="slash-item"
        >
          {{ $t('workflow.no_matching_resources_knowledge_base_agent_skill_workflow_plugin') }}
        </div>
        <template v-else>
          <template
            v-for="group in groupedMentions"
            :key="group.type"
          >
            <div class="slash-group">
              {{ $t(group.label) }}
            </div>
            <div
              v-for="entry in group.entries"
              :key="`${entry.item.type}:${entry.item.id}`"
              :id="`chat-mention-option-${entry.flatIndex}`"
              class="slash-item"
              :class="{ active: entry.flatIndex === mentionIndex }"
              role="option"
              :aria-selected="entry.flatIndex === mentionIndex"
              @mouseenter="mentionIndex = entry.flatIndex"
              @click="pickMention(entry.item)"
            >
              <span class="slash-desc">{{ entry.item.name }}</span>
            </div>
          </template>
        </template>
      </div>

      <div
        v-if="showSlashMenu"
        id="chat-slash-listbox"
        class="slash-menu"
        role="listbox"
      >
        <template
          v-for="(c, i) in filteredCommands"
          :key="c.cmd"
        >
          <div
            v-if="i === pluginGroupStart"
            class="slash-group"
          >
            {{ $t('common.plugin_commands') }}
          </div>
          <div
            :id="`chat-slash-option-${i}`"
            class="slash-item"
            :class="{ active: i === slashIndex }"
            role="option"
            :aria-selected="i === slashIndex"
            @mouseenter="slashIndex = i"
            @click="runSlashEntry(c)"
          >
            <span class="slash-cmd">{{ c.cmd }}</span>
            <span class="slash-desc">{{ c.desc }}</span>
          </div>
        </template>
      </div>
      <div
        v-if="contextChips?.length"
        class="context-chips"
        :aria-label="$t('chat.context_of_this_conversation')"
      >
        <span
          v-for="chip in visibleContextChips"
          :key="`${chip.type}:${chip.value}`"
          class="context-chip"
        >
          <span class="context-chip__label">{{ chip.label }}</span>
          <button
            type="button"
            class="context-chip__x"
            :title="$t('common.remove')"
            :aria-label="`${$t('common.remove')} ${chip.label}`"
            @click="emit('remove-context-chip', chip)"
          >
            <CloseOutlined />
          </button>
        </span>
        <Popover
          v-if="hiddenContextChips.length"
          trigger="click"
          placement="topLeft"
        >
          <template #content>
            <div class="context-pop">
              <div
                v-for="chip in hiddenContextChips"
                :key="`${chip.type}:${chip.value}`"
                class="context-pop__row"
              >
                <span class="context-pop__label">{{ chip.label }}</span>
                <button
                  type="button"
                  class="context-chip__x"
                  :title="$t('common.remove')"
                  :aria-label="`${$t('common.remove')} ${chip.label}`"
                  @click="emit('remove-context-chip', chip)"
                >
                  <CloseOutlined />
                </button>
              </div>
            </div>
          </template>
          <button
            type="button"
            class="context-chip context-chip--more"
            :aria-label="$t('chat.context_of_this_conversation')"
          >
            +{{ hiddenContextChips.length }}
          </button>
        </Popover>
      </div>
      <div
        v-if="pendingAttachments.length"
        class="attachment-preview"
      >
        <div
          v-for="att in pendingAttachments"
          :key="att.id"
          class="att-thumb"
        >
          <img
            v-if="att.isImage"
            :src="att.url"
            :alt="att.name"
            class="att-thumb-img"
          >
          <div
            v-else
            class="att-thumb-file"
          >
            <span class="file-type-badge">{{ fileTypeBadge(att.name) }}</span>
            <span class="att-thumb-name">{{ att.name }}</span>
          </div>
          <button
            class="att-remove"
            type="button"
            :title="$t('common.remove')"
            @click="removeAttachment(att.id)"
          >
            <CloseOutlined />
          </button>
        </div>
      </div>
      <Input.TextArea
        role="combobox"
        aria-autocomplete="list"
        :aria-expanded="mentionOpen || showSlashMenu"
        :aria-controls="mentionOpen ? 'chat-mention-listbox' : showSlashMenu ? 'chat-slash-listbox' : undefined"
        :aria-activedescendant="
          mentionOpen
            ? `chat-mention-option-${mentionIndex}`
            : showSlashMenu
              ? `chat-slash-option-${slashIndex}`
              : undefined
        "
        @focus="composerFocused = true"
        @blur="composerFocused = false"
        ref="textareaRef"
        v-model:value="input"
        :data-tour="TOUR_ANCHORS.input"
        :rows="3"
        :auto-size="{ minRows: 3, maxRows: 8 }"
        :placeholder="inputPlaceholder"
        class="input-field"
        :class="{ 'is-manual-height': manualHeight > 0 }"
        :style="manualHeight ? { '--manual-h': `${manualHeight}px` } : undefined"
        :disabled="disabled"
        :aria-label="$t('chat.message_input_box')"
        @keydown="onKeydown"
        @input="onComposerInput"
        @compositionend="onCompositionEnd"
        @paste="onPaste"
      />
      <input
        ref="fileInputRef"
        type="file"
        multiple
        style="display: none"
        @change="onFileChange"
      >
      <div
        v-if="failedQueueCount"
        class="outbox-banner"
        role="status"
      >
        <span
          class="outbox-dot"
          aria-hidden
        />
        <span class="outbox-text">{{ $t('chat.n_messages_not_delivered_staged_locally', { n: failedQueueCount }) }}</span>
        <button
          v-if="outboxItems?.length"
          type="button"
          class="outbox-action outbox-toggle"
          :aria-expanded="outboxOpen"
          @click="outboxOpen = !outboxOpen"
        >
          {{ outboxOpen ? $t('chat.outbox_hide_preview') : $t('chat.outbox_show_preview') }}
        </button>
        <button
          type="button"
          class="outbox-action outbox-retry"
          @click="emit('retry-outbox')"
        >
          {{ $t('chat.retry_now') }}
        </button>
        <button
          type="button"
          class="outbox-action"
          @click="emit('discard-outbox')"
        >
          {{ $t('chat.discard_all') }}
        </button>
      </div>
      <ul
        v-if="failedQueueCount && outboxOpen && outboxItems?.length"
        class="outbox-list"
      >
        <li
          v-for="item in outboxItems"
          :key="item.id"
          class="outbox-item"
        >
          <div class="outbox-item-text">
            {{ item.preview }}
          </div>
          <div class="outbox-item-foot">
            <span
              v-if="item.attachmentCount"
              class="outbox-item-atts"
            >{{ $t('chat.outbox_attachment_count', { n: item.attachmentCount }) }}</span>
            <button
              type="button"
              class="outbox-action outbox-retrieve"
              @click="emit('retrieve-outbox', item.id)"
            >
              {{ $t('chat.outbox_retrieve_to_input') }}
            </button>
          </div>
        </li>
      </ul>
      <div class="input-actions">
        <div class="input-left">
          <Button
            type="text"
            size="small"
            class="attach-btn"
            :loading="uploading"
            :title="$t('media.upload_file')"
            @click="triggerFilePick"
          >
            <template #icon>
              <Paperclip />
            </template>
          </Button>
          <Button
            type="text"
            size="small"
            class="attach-btn"
            :title="$t('common.pick_from_media_library')"
            @click="showMediaPicker = true"
          >
            <template #icon>
              <FolderOpen />
            </template>
          </Button>
          <Button
            v-if="isDesktopShell"
            type="text"
            size="small"
            class="attach-btn"
            :loading="voiceBusy"
            :title="$t('chat.voice_input')"
            :aria-label="$t('chat.voice_input')"
            @click="toggleVoice"
          >
            <template #icon>
              <Mic />
            </template>
          </Button>
          <Popover
            trigger="click"
            placement="topLeft"
            :title="$t('chat.conversation_settings')"
          >
            <template #content>
              <div class="settings-pop">
                <label class="settings-pop__row">
                  <span class="settings-pop__label">{{ $t('common.mode') }}</span>
                  <Select
                    :value="mode"
                    :options="modeOptions"
                    size="small"
                    style="width: 150px"
                    @update:value="(v: any) => emit('update:mode', String(v))"
                  />
                </label>
                <p
                  v-if="modeEffect"
                  class="settings-pop__effect"
                >
                  <span class="settings-pop__effect-tag">{{ $t('chat.mode_effect_now') }}</span>
                  {{ modeEffect }}
                </p>
                <label class="settings-pop__row">
                  <span class="settings-pop__label">{{ $t('chat.output_style') }}</span>
                  <Select
                    :value="outputStyle || 'default'"
                    :options="outputStyleOptions"
                    size="small"
                    style="width: 150px"
                    @update:value="(v: any) => emit('update:outputStyle', String(v))"
                  />
                </label>
                <label class="settings-pop__row">
                  <span class="settings-pop__label">{{ $t('chat.language_preference') }}</span>
                  <Select
                    :value="language || 'auto'"
                    :options="languageOptions"
                    size="small"
                    style="width: 150px"
                    @update:value="(v: any) => emit('update:language', String(v))"
                  />
                </label>
                <label class="settings-pop__row">
                  <span class="settings-pop__label">{{ $t('chat.reasoning_language') }}</span>
                  <Select
                    :value="reasoningLanguage || 'auto'"
                    :options="thinkLanguageOptions"
                    size="small"
                    style="width: 150px"
                    @update:value="(v: any) => emit('update:reasoningLanguage', String(v))"
                  />
                </label>
                <label class="settings-pop__row">
                  <span class="settings-pop__label">{{ $t('chat.reasoning') }}</span>
                  <Select
                    :value="effort || EFFORT_DEFAULT"
                    :options="effortOptions"
                    size="small"
                    style="width: 150px"
                    @update:value="(v: any) => emit('update:effort', effortFromSelect(v))"
                  />
                </label>
                <label
                  v-if="personaOptions?.length"
                  class="settings-pop__row"
                >
                  <span class="settings-pop__label">{{ $t('chat.persona') }}</span>
                  <Select
                    :value="persona || ''"
                    :options="[{ label: $t('chat.persona_default'), value: '' }, ...personaOptions]"
                    size="small"
                    style="width: 150px"
                    :title="$t('chat.persona_title')"
                    @change="(v: any) => emit('persona-change', String(v ?? ''))"
                  />
                </label>
              </div>
            </template>
            <Button
              type="text"
              size="small"
              class="context-btn settings-btn"
              :title="$t('chat.conversation_settings')"
            >
              <template #icon>
                <Settings />
              </template>
              <span class="context-label">{{ $t('settings.settings') }}</span>
            </Button>
          </Popover>
          <span class="input-divider" />
          <span class="mode-label">{{ $t('agent.model') }}</span>
          <Select
            class="model-select"
            :data-tour="TOUR_ANCHORS.modelPicker"
            :value="modelValue"
            :options="modelOptions"
            :loading="modelsLoading"
            size="small"
            allow-clear
            :placeholder="$t('agent.default_model')"
            :title="$t('chat.input.modelTitle', { model: modelValue || $t('chat.input.modelDefault') })"
            @update:value="onModelChange"
          />
        </div>
        <div class="input-left">
          <span
            v-if="loading"
            class="run-hint"
          >
            <span class="run-dot" />
            {{ $t('common.generating') }}<span class="tnum-fixed">{{ elapsed }}s</span>
          </span>
          <span
            v-if="composerFocused && !input.trim()"
            class="input-hint"
          >{{ $t('common.enter_to_send_shift_enter_for_newline') }}</span>
          <Button
            v-if="loading && input.trim()"
            class="steer-btn"
            size="small"
            :title="$t('chat.steer_tooltip')"
            @click="steerSubmit"
          >
            <template #icon>
              <GitBranch />
            </template>
          </Button>
          <Button
            class="send-btn"
            :type="loading ? 'default' : 'primary'"
            :class="{ 'send-btn--stop': loading }"
            :disabled="(!input.trim() && !pendingAttachments.length && !loading) || disabled"
            :title="loading ? $t('chat.input.stopSend') : $t('chat.input.send')"
            @click="loading ? emit('stop') : submit()"
          >
            <template #icon>
              <Square v-if="loading" />
              <ArrowUp v-else />
            </template>
          </Button>
        </div>
      </div>
    </div>
  </div>
  <MediaPickerDialog
    v-model:open="showMediaPicker"
    @select="onMediaPicked"
  />
</template>

<style scoped>
.input-area { padding: 0 16px 12px; }
.input-card {
  container-type: inline-size;
  position: relative;
  display: flex; flex-direction: column; gap: 2px;
  width: 100%; max-width: var(--chat-content-width); margin: 0 auto;
  --input-card-r: 16px;
  --input-card-pad: 12px;
  --input-card-inner-r: max(0px, calc(var(--input-card-r) - var(--input-card-pad)));
  padding: 12px 14px 10px;
  border: 0; border-radius: var(--input-card-r);
  background: var(--bg-input);
  box-shadow: var(--composer-shadow);
  font-size: var(--fs-lg); line-height: 24px;
  transition: box-shadow var(--dur-normal) var(--ease-out);
}
.input-card:hover { box-shadow: var(--composer-shadow-hover); }
.input-card:focus-within {
  box-shadow: var(--composer-shadow-focus);
}
.input-field { background: transparent !important; }
.input-field :deep(textarea) { color: var(--text-primary) !important; font-size: var(--fs-lg) !important; line-height: 24px !important; }
.input-field :deep(textarea) {
  scrollbar-width: none;
}
.input-field :deep(textarea)::-webkit-scrollbar {
  display: none;
}
.outbox-banner {
  display: flex; align-items: center; gap: 8px;
  margin: 0 2px 8px; padding: 6px 10px;
  border-radius: var(--sig-radius-card);
  background: var(--warning-bg); color: var(--warning);
  font-size: var(--fs-xs);
}
.outbox-dot { flex: none; width: 6px; height: 6px; border-radius: 50%; background: currentColor; }
.outbox-text { flex: 1; min-width: 0; }
.outbox-action {
  flex: none; padding: 2px 6px; border: none; background: transparent;
  color: inherit; font-size: var(--fs-xs); font-weight: var(--fw-semibold);
  border-radius: var(--sig-radius-button); cursor: pointer;
  transition: color var(--dur-fast) ease, background-color var(--dur-fast) ease, border-color var(--dur-fast) ease;
}
.outbox-action:hover { background: var(--bg-hover); }
.outbox-retry { text-decoration: underline; }
.outbox-list {
  list-style: none; margin: 0 2px 8px; padding: 0;
  display: flex; flex-direction: column; gap: 6px;
  max-height: 180px; overflow-y: auto;
}
.outbox-item {
  padding: 6px 10px; border-radius: var(--sig-radius-card);
  background: var(--bg-secondary); border: var(--hairline-width) solid var(--border);
}
.outbox-item-text {
  font-size: var(--fs-xs); color: var(--text-secondary); line-height: 1.5;
  display: -webkit-box; -webkit-line-clamp: 3; -webkit-box-orient: vertical;
  overflow: hidden; white-space: pre-wrap; word-break: break-word;
}
.outbox-item-foot { display: flex; align-items: center; justify-content: flex-end; gap: 8px; margin-top: 4px; }
.outbox-item-atts { margin-inline-end: auto; font-size: var(--fs-xs); color: var(--text-tertiary); }
.outbox-retrieve { text-decoration: underline; }

.input-actions {
  display: flex; align-items: center; justify-content: space-between;
  gap: 8px; flex-wrap: wrap;
  padding-top: 8px; margin-top: 6px;
  border-top: var(--hairline-width) solid var(--border-soft, var(--border));
}
.input-actions svg,
.send-btn svg {
  width: 16px;
  height: 16px;
}
.input-left { display: flex; align-items: center; gap: 2px; }
.input-divider {
  flex: none; width: 1px; height: 18px; margin: 0 6px;
  background: var(--border-soft, var(--border));
}
@container (max-width: 620px) { .input-divider { display: none; } }
.input-hint { font-size: var(--fs-xs); color: var(--text-tertiary); }
.steer-btn { color: var(--primary); border-color: var(--primary); }
.steer-btn:hover { color: var(--primary) !important; border-color: var(--primary) !important; background: var(--primary-bg) !important; }
.input-actions .ant-btn:not(.send-btn) { height: 32px; min-width: 32px; border-radius: var(--input-card-inner-r, 8px); }
.input-actions .ant-select-single .ant-select-selector { border-radius: var(--input-card-inner-r, 8px); }
.run-hint {
  display: inline-flex; align-items: center; gap: 6px;
  font-size: var(--fs-xs); color: var(--text-secondary);
  font-variant-numeric: tabular-nums;
}
.run-dot {
  width: 6px; height: 6px; border-radius: 50%; background: var(--primary, #1677ff);
  animation: run-pulse var(--dur-pulse) ease-in-out infinite;
}
@keyframes run-pulse { 0%, 100% { opacity: 1; } 50% { opacity: 0.25; } }
.mode-label { flex: none; font-size: var(--fs-xs); color: var(--text-tertiary); }
.model-select { width: 170px; }
.model-select :deep(.ant-select-selector) { font-size: var(--fs-xs); }
.persona-select { width: 130px; }
.context-btn { color: var(--text-tertiary); display: inline-flex; align-items: center; gap: 4px; border-radius: var(--input-card-inner-r, 8px); }
.context-btn:hover { color: var(--primary) !important; background: var(--primary-bg) !important; }
.settings-pop { display: flex; flex-direction: column; gap: 10px; min-width: 230px; }
.settings-pop__row { display: flex; align-items: center; justify-content: space-between; gap: 12px; }
.settings-pop__label { font-size: var(--fs-xs); color: var(--text-secondary); flex: none; }
.settings-pop__effect {
  margin: -4px 0 0;
  padding-inline-start: 2px;
  font-size: var(--fs-xs);
  line-height: 1.5;
  color: var(--text-tertiary);
  max-width: 230px;
}
.settings-pop__effect-tag {
  margin-inline-end: 4px;
  color: var(--text-secondary);
  font-weight: var(--fw-medium);
}
.context-label { font-size: var(--fs-xs); }
.send-btn.ant-btn { width: 36px; height: 36px; min-width: 36px; }
.send-btn { transition: transform var(--dur-fast) ease, box-shadow var(--dur-fast) ease, opacity var(--dur-fast) ease; }
.send-btn:not(:disabled):hover { transform: scale(1.06); box-shadow: 0 4px 12px var(--primary-bg); filter: brightness(1.05); }
.send-btn:disabled { opacity: 0.45; }
.send-btn--stop { border-radius: var(--input-card-inner-r, var(--radius-lg)) !important; }
.send-btn--stop:not(:disabled):hover { transform: none; box-shadow: none; filter: none; }

@container (max-width: 560px) {
  .input-hint { display: none; }
  .model-select { width: 140px; }
}
@container (max-width: 420px) {
  .mode-label { display: none; }
  .model-select { width: 118px; }
}
@container (max-width: 320px) {
  .model-select { width: min(92px, 28cqw); }
  .input-actions { gap: 4px; }
  .run-hint { display: none; }
}
@media (max-width: 768px) {
  .input-area { padding: 0 12px calc(12px + env(safe-area-inset-bottom)); }
  .input-card { --input-card-r: 14px; --input-card-pad: 10px; border-radius: var(--input-card-r); padding: 10px 12px 8px; }
  .input-actions { gap: 6px; row-gap: 4px; }
}
@media (max-width: 576px) {
  .input-area { padding: 0 8px calc(10px + env(safe-area-inset-bottom)); }
  .input-card { --input-card-r: 12px; --input-card-pad: 10px; border-radius: var(--input-card-r); padding: 10px 10px 8px; }
  .context-label { display: none; }
  .input-actions .ant-btn:not(.send-btn) { height: 40px; min-width: 40px; border-radius: var(--input-card-inner-r, 10px); }
  .send-btn.ant-btn { width: 40px; height: 40px; min-width: 40px; }
  .input-left:last-child { margin-inline-start: auto; }
  .paste-btn { min-height: 36px; }
}

.attachment-preview { display: flex; flex-wrap: wrap; gap: 8px; padding: 4px 0 8px; }
.context-chip--more { cursor: pointer; }
.context-pop { display: flex; flex-direction: column; gap: 6px; max-width: 280px; }
.context-pop__row { display: flex; align-items: center; gap: 8px; }
.context-pop__label { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-size: var(--fs-xs); }
.context-chips { display: flex; flex-wrap: wrap; gap: 6px; padding: 2px 0 8px; }
.context-chip {
  display: inline-flex; align-items: center; gap: 4px; max-width: 220px;
  padding: 2px 4px 2px 8px; border: var(--hairline-width) solid var(--border); border-radius: var(--radius-full);
  background: var(--bg-hover, rgba(127, 127, 127, 0.08));
  font-size: var(--fs-xs); color: var(--text-secondary);
}
.context-chip__label { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.context-chip__x {
  display: inline-flex; align-items: center; justify-content: center;
  border: none; background: transparent; cursor: pointer; line-height: 1;
  color: var(--text-tertiary); font-size: var(--fs-xs); padding: 0 2px;
  transition: color var(--dur-fast) ease, background-color var(--dur-fast) ease, border-color var(--dur-fast) ease;
}
.context-chip__x:hover { color: var(--danger, var(--error)); }
.att-thumb { position: relative; width: 120px; height: 120px; border-radius: var(--sig-radius-card); border: var(--hairline-width) solid var(--border); background: var(--bg-card); overflow: hidden; }
.att-thumb-img { width: 100%; height: 100%; object-fit: cover; }
.att-thumb-file { width: 100%; height: 100%; display: flex; flex-direction: column; align-items: center; justify-content: center; gap: 6px; padding: 8px; color: var(--text-tertiary); font-size: var(--fs-xs); }
.att-thumb-name { max-width: 100px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.att-remove { position: absolute; top: 4px; right: 4px; width: 20px; height: 20px; border-radius: 50%; border: none; background: var(--bg-overlay); color: var(--on-solid); display: flex; align-items: center; justify-content: center; cursor: pointer; font-size: var(--fs-xs); transition: background var(--dur-fast) ease, transform var(--dur-fast) var(--ease-out); }
.att-remove:hover { background: var(--error); }
.att-remove:active { transform: scale(0.9); }
@media (max-width: 768px) {
  .att-thumb { width: 88px; height: 88px; }
  .att-thumb-file { gap: 4px; padding: 4px; }
  .att-thumb-name { max-width: 72px; }
}
@media (max-width: 576px) {
  .att-thumb { width: 72px; height: 72px; }
  .att-thumb-name { max-width: 58px; }
}
.input-field { resize: vertical; }
.input-field.is-manual-height { height: var(--manual-h) !important; }
.attach-btn { color: var(--text-tertiary); display: inline-flex; align-items: center; justify-content: center; }
.attach-btn:hover { color: var(--primary); }
.input-card.drag-active {
  transition: none;
  background: var(--primary-bg);
  box-shadow: var(--composer-shadow-hover), 0 0 0 3px var(--ring-outer);
}

.slash-menu { position: absolute; bottom: 100%; left: 0; right: 0; margin-bottom: 4px; background: var(--bg-card); border: var(--hairline-width) solid var(--border); border-radius: var(--sig-radius-card); box-shadow: var(--shadow-lg); overflow: hidden; z-index: var(--z-sticky); }
.slash-group {
  position: sticky; top: 0; z-index: var(--z-content);
  padding: 4px 12px;
  background: var(--bg-card);
  color: var(--text-tertiary); font-size: var(--fs-xs); font-weight: var(--fw-semibold);
  border-bottom: var(--hairline-width) solid var(--border);
}
.slash-item { display: flex; justify-content: space-between; align-items: center; padding: 8px 12px; cursor: pointer; transition: background var(--dur-fast) ease; }
.slash-item:hover { background: var(--bg-hover); }
.slash-item.active { background: var(--bg-hover); }
.slash-cmd { font-weight: var(--fw-semibold); color: var(--primary); font-size: var(--fs-sm); }
.slash-desc { color: var(--text-tertiary); font-size: var(--fs-xs); }

.paste-preview {
  --paste-preview-r: var(--sig-radius-card);
  --paste-preview-pad: 8px;
  --paste-preview-inner-r: max(0px, calc(var(--paste-preview-r) - var(--paste-preview-pad)));
  border: var(--hairline-width) solid var(--border); border-radius: var(--paste-preview-r); padding: 8px 12px; background: var(--bg-secondary); margin-bottom: 4px;
}
.paste-preview-text { font-size: var(--fs-xs); color: var(--text-secondary); line-height: 1.5; max-height: 80px; overflow: hidden; white-space: pre-wrap; word-break: break-all; }
.paste-preview-meta { font-size: var(--fs-xs); color: var(--text-tertiary); margin: 4px 0; }
.paste-preview-actions { display: flex; justify-content: flex-end; gap: 8px; }
.paste-btn {
 min-height: 36px; 
  transition: color var(--dur-fast) ease, background-color var(--dur-fast) ease, border-color var(--dur-fast) ease;
}
.paste-btn.accept { background: var(--primary); color: var(--on-solid); border-color: var(--primary); }
.paste-btn.accept:hover { opacity: 0.9; }
.paste-btn.discard:hover { color: var(--error); border-color: var(--error); }
</style>