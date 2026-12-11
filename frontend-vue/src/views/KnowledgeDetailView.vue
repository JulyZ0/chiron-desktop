<script setup lang="ts">
import { ref, onMounted, onUnmounted, computed, markRaw, nextTick } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import {
  Card, Button, Upload, Table, Spin, Empty, Tag, Space, Switch,
  Progress, message, Modal, Input, Checkbox, Popconfirm,
} from 'ant-design-vue'
import {
  ArrowLeftOutlined, CloudUploadOutlined,
  FolderOpenOutlined, DeleteOutlined, FolderOutlined,
  PlayCircleOutlined, PictureOutlined, SearchOutlined,
  MessageOutlined, EyeOutlined, ReloadOutlined,
} from '@ant-design/icons-vue'
import { api, resolveMediaUrl } from '../api'
import {
  buildKnowledgeBase as requestBuildIndex,
  getKnowledgeIndexStatus,
  getKnowledgeStats,
  isKbBuilding,
  isKbTerminal,
  reindexKnowledgeBase,
  type KbIndexStatus,
  type KbStats,
  type KnowledgeBase,
} from '../api/knowledge'
import { errorDetail } from '../utils/apiError'
import { createChunkUpload } from '../utils/uploader'
import { kbAcceptAttr, isSupportedKbFile } from '../config/kbFileTypes'
import type { UploadProps } from 'ant-design-vue'
import EmptyState from '../components/common/EmptyState.vue'
import KBDocumentPreview from '../components/KBDocumentPreview.vue'
import AttachToAgentDialog from '../components/common/AttachToAgentDialog.vue'

import { useI18n } from 'vue-i18n'
const { t } = useI18n()
const API_URL = import.meta.env.VITE_API_URL || ''

function absUrl(url: string): string {
  if (!url) return ''
  if (url.startsWith('http://') || url.startsWith('https://') || url.startsWith('data:')) return url
  return `${API_URL}${url.startsWith('/') ? '' : '/'}${url}`
}

function kbErrorText(err: unknown, fallback: string): string {
  const e = (err ?? {}) as { response?: { data?: { detail?: unknown; error?: unknown } } }
  const detail = e.response?.data?.detail
  if (typeof detail === 'string' && detail) return detail
  const error = e.response?.data?.error
  if (typeof error === 'string' && error) return error
  return fallback
}

const KNOWN_KB_STATUSES = new Set(['disabled', 'indexing', 'ready', 'error'])

function kbStatusColor(status?: string): string {
  if (status === 'ready') return 'green'
  if (status === 'indexing') return 'processing'
  if (status === 'error') return 'red'
  if (status && !KNOWN_KB_STATUSES.has(status)) return 'red'
  return 'default'
}

function kbStatusLabel(status?: string): string {
  const safe = status && KNOWN_KB_STATUSES.has(status) ? status : status ? 'error' : 'disabled'
  return t(`knowledge.status_${safe}`)
}

function docStatusColor(status?: string): string {
  if (status === 'ready') return 'success'
  if (status === 'indexing') return 'processing'
  if (status === 'error') return 'error'
  return 'default'
}

function docStatusLabel(status?: string): string {
  if (status === 'indexing') return t('knowledge.status_indexing')
  if (status === 'ready') return t('knowledge.status_ready')
  if (status === 'error') return t('knowledge.status_error')
  return t('common.pending')
}


interface KnowledgeDocument {
  id: string
  name?: string
  file_type?: string
  file_size_bytes?: number
  status?: string
  page_count?: number
  pageindex_doc_id?: string
  created_at?: string
}

interface MediaFileItem {
  id: string
  name: string
  type?: string
  size: number
  file_url: string
  mime_type?: string
}

function isMediaFolder(item: MediaFileItem): boolean {
  return item.type === 'folder'
}

const MEDIA_PICKER_PAGE_SIZE = 200

type UploadRequestOptions = Parameters<NonNullable<UploadProps['customRequest']>>[0]

const route = useRoute()
const router = useRouter()
const loading = ref(true)
const building = ref(false)
const kb = ref<KnowledgeBase | null>(null)
const documents = ref<KnowledgeDocument[]>([])
const buildProgress = ref(0)

const docColumns = [
  { title: t('media.file_name'), dataIndex: 'name', ellipsis: true },
  { title: t('common.type'), dataIndex: 'file_type', width: 80 },
  {
    title: t('common.size'), dataIndex: 'file_size_bytes', width: 100,
    customRender: ({ text }: { text: number }) => formatSize(text),
  },
  {
    title: t('common.status'), dataIndex: 'status', width: 100,
  },
  { title: t('knowledge.page_count'), dataIndex: 'page_count', width: 80 },
  {
    title: t('common.upload_time'), dataIndex: 'created_at', width: 160,
    customRender: ({ text }: { text: string }) => {
      if (!text) return ''
      const d = new Date(text)
      return isNaN(d.getTime()) ? '' : d.toLocaleDateString('zh-CN', { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' })
    },
  },
  {
    title: t('common.action'), key: 'action', width: 90,
  },
]

const docSearch = ref('')
const selectedDocIds = ref<string[]>([])
const deletingDocs = ref(false)

const previewDocId = ref<string | null>(null)
const showPreview = ref(false)

const reindexingIds = ref<string[]>([])
const showReindexBtn = ref(false)

const filteredDocs = computed(() => {
  const q = docSearch.value.trim().toLowerCase()
  if (!q) return documents.value
  return documents.value.filter(d => (d.name || '').toLowerCase().includes(q) || (d.file_type || '').toLowerCase().includes(q))
})

const kbProvider = computed(() => kb.value?.provider)

const kbAccept = computed(() => kbAcceptAttr(kbProvider.value))

const beforeKbUpload: NonNullable<UploadProps['beforeUpload']> = (file) => {
  const name = typeof file === 'string' ? file : file.name
  if (isSupportedKbFile(kbProvider.value, name)) return true
  message.error(t('knowledge.unsupported_file_type', {
    name,
    supported: kbAccept.value.replace(/,/g, ' '),
  }))
  return false
}

async function deleteDoc(id: string) {
  try {
    await api.delete(`/v1/kb/${kbId}/documents`, { params: { doc_id: id } })
    message.success(t('common.deleted'))
    await loadDocuments()
    await loadKnowledgeBase()
  } catch (e) {
    message.error(kbErrorText(e, t('errors.delete_failed')))
  }
}

async function batchDeleteDocs() {
  const ids = [...selectedDocIds.value]
  if (!ids.length) { message.warning(t('knowledge.please_select_a_document_first')); return }
  deletingDocs.value = true
  try {
    for (const id of ids) {
      await api.delete(`/v1/kb/${kbId}/documents`, { params: { doc_id: id } })
    }
    message.success(t('knowledge.deleted_n_documents', { n: ids.length }))
    selectedDocIds.value = []
    await loadDocuments()
    await loadKnowledgeBase()
  } catch (e) {
    message.error(kbErrorText(e, t('errors.delete_failed')))
  } finally {
    deletingDocs.value = false
  }
}

function openPreview(docId: string) {
  previewDocId.value = docId
  showPreview.value = true
}

async function batchReindexDocs() {
  const ids = [...selectedDocIds.value]
  if (!ids.length) { message.warning(t('knowledge.please_select_a_document_first')); return }
  reindexingIds.value = ids
  try {
    await requestBuildIndex(kbId)
    message.success(t('knowledge.index_build_started'))
  } catch (e) {
    message.error(kbErrorText(e, t('errors.re_index_failed')))
  } finally {
    reindexingIds.value = []
  }
}

const showMediaModal = ref(false)
const mediaFiles = ref<MediaFileItem[]>([])
const selectedMediaIds = ref<string[]>([])
const loadingMedia = ref(false)
const importingMedia = ref(false)
const mediaSearchQuery = ref('')

const mediaBreadcrumbs = ref<{ id: string; name: string }[]>([{ id: '', name: '' }])
// 空数组会让 `[length - 1]` 取到 undefined，再 `.id` 就是渲染期 TypeError
// （整页被 ErrorBoundary 兜成"页面渲染出错"）。虽然当前所有调用方都保证非空，
// 但面包屑是"可被任意导航操作改写"的状态，这里不做假设。
const mediaParentId = computed(
  () => mediaBreadcrumbs.value.at(-1)?.id ?? '',
)

const pickedMedia = ref<Record<string, MediaFileItem>>({})

const kbId = route.params.id as string

const stats = ref<KbStats | null>(null)
const statsLoading = ref(false)

async function loadStats() {
  statsLoading.value = true
  try {
    const raw = await getKnowledgeStats(kbId)
    stats.value = raw && raw.window_hours_24 && raw.window_days_7 ? raw : null
  } catch {
    stats.value = null
  } finally {
    statsLoading.value = false
  }
}

function pct(value?: number): string {
  return `${Math.round((Number(value) || 0) * 100)}%`
}

onMounted(async () => {
  await loadKnowledgeBase()
  await loadDocuments()
  const active = await loadIndexStatus()
  if (active) startIndexPolling()
  void loadStats()
  await focusTargetDocument()
})

onUnmounted(() => {
  pollStopped = true
  stopIndexPolling()
})

async function loadKnowledgeBase() {
  try {
    const res = await api.get(`/v1/kb/${kbId}`)
    kb.value = res.data?.data || res.data
  } catch {
    message.error(t('errors.failed_to_load_knowledge_base'))
    router.push('/knowledge')
  } finally {
    loading.value = false
  }
}

async function loadDocuments() {
  try {
    const res = await api.get(`/v1/kb/${kbId}/documents`)
    documents.value = res.data?.data?.documents || []
  } catch {
  }
}

const enabledToggling = ref(false)

async function toggleEnabled(next: boolean) {
  enabledToggling.value = true
  try {
    await api.put(`/v1/kb/${kbId}/status`, { enabled: next })
    if (kb.value) kb.value.enabled = next
    message.success(next ? t('knowledge.kb_enabled') : t('knowledge.kb_disabled'))
  } catch (e) {
    message.error(kbErrorText(e, t('knowledge.can_only_operate_knowledge_bases_you_created')))
    await loadKnowledgeBase()
  } finally {
    enabledToggling.value = false
  }
}

function isImportableMedia(item: MediaFileItem): boolean {
  return !isMediaFolder(item) && isSupportedKbFile(kbProvider.value, item.name)
}

const filteredMediaFiles = computed(() => {
  if (!mediaSearchQuery.value.trim()) return mediaFiles.value
  const query = mediaSearchQuery.value.toLowerCase()
  return mediaFiles.value.filter((f) =>
    (f.name || '').toLowerCase().includes(query) ||
    (f.type || '').toLowerCase().includes(query)
  )
})

const MAX_PARALLEL_UPLOADS = 3
let activeUploads = 0
const uploadQueue: Array<() => void> = []

function acquireUploadSlot(): Promise<void> {
  if (activeUploads < MAX_PARALLEL_UPLOADS) {
    activeUploads++
    return Promise.resolve()
  }
  return new Promise<void>((resolve) => {
    uploadQueue.push(() => {
      activeUploads++
      resolve()
    })
  })
}

function releaseUploadSlot(): void {
  activeUploads--
  uploadQueue.shift()?.()
}

const uploadBatch = { inFlight: 0, ok: 0, failed: 0, skipped: 0 }
const batchSeenFiles = new Set<string>()

async function handleUpload(info: UploadRequestOptions) {
  const { file } = info
  if (!(file instanceof File)) return

  const batchKey = `${file.name}:${file.size}:${file.lastModified}`
  if (batchSeenFiles.has(batchKey)) {
    uploadBatch.skipped++
    info.onSuccess?.({})
    return
  }
  batchSeenFiles.add(batchKey)

  uploadBatch.inFlight++
  await acquireUploadSlot()
  try {
    const handle = await createChunkUpload(file, { purpose: 'kb_doc', parentId: kbId })
    const result = await handle.done
    if (result?.duplicate) uploadBatch.skipped++
    else uploadBatch.ok++
    info.onSuccess?.({})
  } catch (error) {
    uploadBatch.failed++
    const reason = kbErrorText(error, '') || errorDetail(error, t('errors.upload_failed'))
    message.error(`${file.name}：${reason}`)
    info.onError?.(error instanceof Error ? error : new Error(String(error)))
  } finally {
    releaseUploadSlot()
    uploadBatch.inFlight--
    if (uploadBatch.inFlight === 0) await flushUploadBatch()
  }
}

async function flushUploadBatch() {
  const { ok, failed, skipped } = uploadBatch
  uploadBatch.ok = 0
  uploadBatch.failed = 0
  uploadBatch.skipped = 0
  batchSeenFiles.clear()
  if (ok > 0) {
    message.success(t('knowledge.uploaded_n_files_to_the_knowledge_base', { n: ok }))
    await loadKnowledgeBase()
    await loadDocuments()
  }
  if (failed > 0) {
    message.error(t('errors.n_files_failed_to_upload', { n: failed }))
  }
  if (skipped > 0) {
    message.info(t('knowledge.skipped_n_duplicate_files', { n: skipped }))
  }
}

async function openMediaModal() {
  showMediaModal.value = true
  selectedMediaIds.value = []
  pickedMedia.value = {}
  mediaSearchQuery.value = ''
  mediaBreadcrumbs.value = [{ id: '', name: '' }]
  await loadMediaFiles()
}

async function loadMediaFiles() {
  loadingMedia.value = true
  try {
    const res = await api.get('/v1/media', {
      params: { parent_id: mediaParentId.value, page_size: MEDIA_PICKER_PAGE_SIZE },
    })
    mediaFiles.value = res.data?.data?.items || []
  } catch {
    mediaFiles.value = []
    message.error(t('errors.failed_to_load_media_library'))
  } finally {
    loadingMedia.value = false
  }
}

async function enterMediaFolder(item: MediaFileItem) {
  mediaBreadcrumbs.value.push({ id: item.id, name: item.name })
  await loadMediaFiles()
}

async function goMediaBreadcrumb(idx: number) {
  // idx 为 -1 时 slice(0, 0) 会得到空数组，之后 mediaParentId 就炸。
  // 面包屑至少要保留根节点（id 为空串表示根）。
  const end = Math.max(0, idx) + 1
  mediaBreadcrumbs.value = mediaBreadcrumbs.value.slice(0, end)
  if (mediaBreadcrumbs.value.length === 0) {
    mediaBreadcrumbs.value = [{ id: '', name: '' }]
  }
  await loadMediaFiles()
}

async function importFromMedia() {
  if (selectedMediaIds.value.length === 0) {
    message.warning(t('media.please_select_the_file_to_import'))
    return
  }

  importingMedia.value = true
  let successCount = 0
  const failures: string[] = []

  for (const fileId of selectedMediaIds.value) {
    const file = pickedMedia.value[fileId]
    if (!file) continue

    try {
      const signed = await resolveMediaUrl({ id: file.id, file_url: file.file_url })
      const sourceUrl = absUrl(signed || file.file_url)
      if (!sourceUrl) throw new Error(t('knowledge.media_file_has_no_url'))

      const response = await fetch(sourceUrl)
      if (!response.ok) {
        throw new Error(t('knowledge.media_download_failed', {
          status: response.status,
          statusText: response.statusText || '',
        }))
      }
      const blob = await response.blob()
      if (blob.size === 0) throw new Error(t('knowledge.media_file_is_empty'))

      const mediaFile = new File([blob], file.name, { type: file.mime_type || '' })
      const handle = await createChunkUpload(mediaFile, { purpose: 'kb_doc', parentId: kbId })
      await handle.done
      successCount++
    } catch (error) {
      const reason = kbErrorText(error, '') || errorDetail(error, t('errors.upload_failed'))
      failures.push(`${file.name}：${reason}`)
    }
  }

  importingMedia.value = false
  showMediaModal.value = false
  selectedMediaIds.value = []

  if (successCount > 0) {
    message.success(t('media.imported_n_files', { n: successCount }))
    await loadKnowledgeBase()
    await loadDocuments()
  }
  if (failures.length > 0) {
    message.error(`${t('errors.n_files_failed_to_import', { n: failures.length })}：${failures.slice(0, 3).join('；')}`)
  }
}

function toggleMediaSelection(item: MediaFileItem) {
  const index = selectedMediaIds.value.indexOf(item.id)
  if (index === -1) {
    if (!isImportableMedia(item)) {
      message.warning(t('knowledge.unsupported_file_type', {
        name: item.name,
        supported: kbAccept.value.replace(/,/g, ' '),
      }))
      return
    }
    selectedMediaIds.value.push(item.id)
    pickedMedia.value[item.id] = item
  } else {
    selectedMediaIds.value.splice(index, 1)
    delete pickedMedia.value[item.id]
  }
}

function selectAllMedia() {
  const files = filteredMediaFiles.value.filter(isImportableMedia)
  for (const f of files) pickedMedia.value[f.id] = f
  selectedMediaIds.value = files.map((f) => f.id)
}

function deselectAllMedia() {
  selectedMediaIds.value = []
  pickedMedia.value = {}
}

const hasSelectableMedia = computed(() =>
  filteredMediaFiles.value.some(isImportableMedia),
)

const selectableMediaCount = computed(
  () => filteredMediaFiles.value.filter(isImportableMedia).length,
)

function kbErrorMessage(): string {
  return kb.value?.error_message || ''
}

const INDEX_POLL_INTERVAL_MS = 3000
const indexStatus = ref<KbIndexStatus | null>(null)
const INDEX_POLL_MAX_ERRORS = 3
let pollTimer: ReturnType<typeof setTimeout> | null = null
let pollErrors = 0
let pollStopped = false

async function loadIndexStatus(): Promise<boolean> {
  try {
    indexStatus.value = await getKnowledgeIndexStatus(kbId)
    pollErrors = 0
    return Boolean(indexStatus.value?.active)
  } catch {
    pollErrors += 1
    if (pollErrors >= INDEX_POLL_MAX_ERRORS) pollStopped = true
    return false
  }
}

function stopIndexPolling() {
  if (pollTimer) {
    clearTimeout(pollTimer)
    pollTimer = null
  }
}

function startIndexPolling() {
  stopIndexPolling()
  pollStopped = false
  pollErrors = 0
  const tick = async () => {
    pollTimer = null
    if (pollStopped) return
    const active = await loadIndexStatus()
    if (!active) {
      if (indexStatus.value?.total !== undefined) {
        await loadDocuments()
        await loadKnowledgeBase()
      }
      return
    }
    pollTimer = setTimeout(tick, INDEX_POLL_INTERVAL_MS)
  }
  pollTimer = setTimeout(tick, INDEX_POLL_INTERVAL_MS)
}

async function reindex(scope: 'failed' | 'all' | 'doc', docId?: string) {
  if (scope === 'doc' && !docId) return
  rebuilding.value = scope
  retryingDocId.value = scope === 'doc' ? docId || '' : ''
  try {
    const res = await reindexKnowledgeBase(kbId, scope, docId)
    if (res.enqueued) {
      message.success(t('knowledge.index_build_started'))
    } else if (res.reason === 'no failed documents') {
      message.info(t('knowledge.no_failed_documents'))
    } else {
      message.info(t('knowledge.index_already_running'))
    }
    await loadIndexStatus()
    startIndexPolling()
  } catch (e) {
    message.error(kbErrorText(e, t('errors.re_index_failed')))
  } finally {
    rebuilding.value = null
    retryingDocId.value = ''
  }
}

function confirmReindexAll() {
  Modal.confirm({
    title: t('knowledge.reindex_all_confirm_title'),
    content: t('knowledge.reindex_all_confirm_content', { n: indexStatus.value?.total ?? kb.value?.document_count ?? 0 }),
    okText: t('knowledge.reindex_all'),
    okType: 'danger',
    cancelText: t('common.cancel'),
    onOk: () => reindex('all'),
  })
}

const rebuilding = ref<'failed' | 'all' | 'doc' | null>(null)
const retryingDocId = ref('')

const failedDocuments = computed(() => indexStatus.value?.failed_documents ?? [])

const workerDown = computed(() => indexStatus.value?.worker_alive === false)
const showWorkerDown = computed(
  () => workerDown.value && !String(indexStatus.value?.error_message || '').includes('pageindex-worker'),
)

const showIndexCard = computed(() => {
  const st = indexStatus.value
  if (!st) return false
  return (
    st.active || st.failed > 0 || st.pending > 0 || st.status === 'error'
    || !!st.error_message || st.worker_alive === false
  )
})

const targetDocId = ref<string>(typeof route?.query?.doc === 'string' ? route.query.doc : '')
const targetPage = ref<number>(0)
{
  const rawPage = Number(route?.query?.page)
  if (Number.isFinite(rawPage) && rawPage > 0) targetPage.value = Math.floor(rawPage)
}
const docTableRef = ref<HTMLElement | null>(null)

async function focusTargetDocument() {
  const docId = targetDocId.value
  if (!docId) return
  await nextTick()
  const row = docTableRef.value?.querySelector<HTMLElement>(`tr[data-row-key="${CSS.escape(docId)}"]`)
  if (!row) return
  row.scrollIntoView({ block: 'center', behavior: 'smooth' })
}

function docRowClassName(record: KnowledgeDocument): string {
  return record.id && record.id === targetDocId.value ? 'doc-row-target' : ''
}

function clearTargetDocument() {
  targetDocId.value = ''
  targetPage.value = 0
  const q = { ...route.query }
  delete q.doc
  delete q.page
  void router.replace({ path: route.path, query: q })
}

async function waitForBuildToSettle(
  baseline?: string | null,
  attempts = 30,
  intervalMs = 500,
): Promise<'ready' | 'error' | 'pending'> {
  let sawBuilding = false
  for (let i = 0; i < attempts; i++) {
    await new Promise(resolve => setTimeout(resolve, intervalMs))
    buildProgress.value = Math.min(90, Math.round(((i + 1) / attempts) * 90))
    await loadKnowledgeBase()
    const status = kb.value?.status
    if (isKbBuilding(status)) {
      sawBuilding = true
      continue
    }
    if (isKbTerminal(status) && (sawBuilding || status !== baseline)) {
      if (status === 'ready') buildProgress.value = 100
      return status === 'ready' ? 'ready' : 'error'
    }
  }
  return 'pending'
}

async function buildKnowledgeBase() {
  try {
    building.value = true
    buildProgress.value = 0

    const baseline = kb.value?.status ?? null

    await requestBuildIndex(kbId)
    message.success(t('knowledge.index_build_started'))

    const outcome = await waitForBuildToSettle(baseline)
    if (outcome === 'ready') {
      message.success(t('common.build_complete'))
    } else if (outcome === 'error') {
      message.error(kbErrorMessage() || t('errors.build_failed'))
    } else {
      message.info(t('knowledge.index_still_running'))
    }
    await loadDocuments()
  } catch (error) {
    message.error(kbErrorText(error, t('errors.build_failed')))
  } finally {
    building.value = false
    buildProgress.value = 0
    await loadIndexStatus()
    startIndexPolling()
  }
}

function askInChat() {
  router.push({ path: '/chat', query: { kb: kbId } })
}

const attachOpen = ref(false)

function openAttach() {
  attachOpen.value = true
}

function formatSize(bytes: number): string {
  if (bytes === 0) return '0 B'
  const k = 1024
  const sizes = ['B', 'KB', 'MB', 'GB']
  const i = Math.floor(Math.log(bytes) / Math.log(k))
  return parseFloat((bytes / Math.pow(k, i)).toFixed(1)) + ' ' + sizes[i]
}
</script>

<template>
  <div class="kb-detail-container">
    <div class="kb-detail-header">
      <Button
        type="text"
        @click="router.push('/knowledge')"
      >
        <template #icon>
          <ArrowLeftOutlined />
        </template>
        {{ $t('common.back') }}
      </Button>
      <h1>{{ kb?.name || $t('knowledge.knowledge_base') }}</h1>
      <Space>
        <Button
          :title="$t('knowledge.ask_based_on_this_knowledge_base_in_the_conversation')"
          @click="askInChat"
        >
          <template #icon>
            <MessageOutlined />
          </template>
          {{ $t('common.ask_about_this') }}
        </Button>
        <Button
          :title="$t('agent.assemble_this_knowledge_base_as_an_agent_s_default_knowledge_base_persistent_binding')"
          @click="openAttach"
        >
          {{ $t('agent.assemble_to_agent') }}
        </Button>
        <Button
          v-if="!isKbBuilding(kb?.status)"
          type="primary"
          :loading="building"
          :disabled="building || kb?.enabled === false"
          :title="kb?.enabled === false ? $t('knowledge.kb_disabled_hint') : undefined"
          @click="buildKnowledgeBase"
        >
          <template #icon>
            <PlayCircleOutlined />
          </template>
          {{ $t('common.build_index') }}
        </Button>
        <Button
          v-else
          disabled
        >
          {{ $t('common.building') }}
        </Button>
        <Button
          data-testid="kb-reindex-all"
          :loading="rebuilding === 'all'"
          :disabled="rebuilding !== null || kb?.enabled === false"
          :title="kb?.enabled === false ? $t('knowledge.kb_disabled_hint') : $t('knowledge.reindex_all_hint')"
          @click="confirmReindexAll"
        >
          <template #icon>
            <ReloadOutlined />
          </template>
          {{ $t('knowledge.reindex_all') }}
        </Button>
      </Space>
    </div>

    <Spin :spinning="loading">
      <div
        v-if="kb"
        class="kb-info"
      >
        <Card>
          <div class="info-grid">
            <div class="info-item">
              <span class="label">{{ $t('knowledge.provider') }}</span>
              <Tag :color="kb.provider === 'cloud' ? 'geekblue' : 'cyan'">
                {{ kb.provider === 'cloud' ? 'PageIndex Cloud' : $t('knowledge.provider_selfhosted_short') }}
              </Tag>
            </div>
            <div class="info-item">
              <span class="label">{{ $t('common.visibility') }}</span>
              <Tag :color="kb.visibility === 'public' ? 'warning' : 'default'">
                {{ kb.visibility === 'public' ? $t('common.public') : $t('common.private') }}
              </Tag>
            </div>
            <div class="info-item">
              <span class="label">{{ $t('common.status') }}</span>
              <Tag :color="kbStatusColor(kb.status)">
                {{ kbStatusLabel(kb.status) }}
              </Tag>
            </div>
            <div class="info-item">
              <span class="label">{{ $t('knowledge.enabled') }}</span>
              <span
                class="enabled-toggle"
                :title="kb.enabled === false ? $t('knowledge.kb_disabled_hint') : $t('knowledge.kb_enabled_hint')"
              >
                <Switch
                  :checked="kb.enabled !== false"
                  :loading="enabledToggling"
                  size="small"
                  @change="(v: any) => toggleEnabled(Boolean(v))"
                />
              </span>
            </div>
            <div class="info-item">
              <span class="label">{{ $t('knowledge.documents') }}</span>
              <span>{{ kb.document_count }}</span>
            </div>
            <div class="info-item">
              <span class="label">{{ $t('common.total_size') }}</span>
              <span>{{ formatSize(kb.total_size_bytes ?? 0) }}</span>
            </div>
            <div class="info-item">
              <span class="label">{{ $t('common.consumed') }}</span>
              <span>{{ kb.credits_consumed }} credits</span>
            </div>
          </div>
          <p
            v-if="kb.description"
            class="kb-description"
          >
            {{ kb.description }}
          </p>
        </Card>

        <Card
          v-if="showIndexCard"
          data-testid="kb-index-card"
          :title="$t('common.build_progress')"
          style="margin-top: 16px"
        >
          <Progress
            :percent="indexStatus?.percent ?? 0"
            :status="indexStatus?.status === 'error' ? 'exception' : indexStatus?.active ? 'active' : 'success'"
          />
          <div class="index-summary">
            <span>{{ $t('knowledge.index_progress_n_of_m', { done: indexStatus?.indexed ?? 0, total: indexStatus?.total ?? 0 }) }}</span>
            <span v-if="(indexStatus?.indexing ?? 0) > 0">{{ $t('knowledge.status_indexing') }} {{ indexStatus?.indexing }}</span>
            <span v-if="(indexStatus?.pending ?? 0) > 0">{{ $t('common.pending') }} {{ indexStatus?.pending }}</span>
            <span v-if="(indexStatus?.failed ?? 0) > 0" class="index-failed-count">{{ $t('errors.failed') }} {{ indexStatus?.failed }}</span>
          </div>
          <div
            v-if="showWorkerDown"
            class="index-worker-banner"
            data-testid="kb-worker-down"
          >
            {{ $t('knowledge.index_worker_down') }}
          </div>
          <div
            v-if="indexStatus?.error_message"
            class="index-error-banner"
            data-testid="kb-index-error"
          >
            <strong>{{ $t('knowledge.status_error') }}</strong>：{{ indexStatus.error_message }}
          </div>
          <div
            v-if="failedDocuments.length"
            class="index-failures"
          >
            <div class="index-failures-title">{{ $t('knowledge.index_failed_documents') }}</div>
            <ul>
              <li
                v-for="doc in failedDocuments"
                :key="doc.id"
                class="index-failure-row"
              >
                <span class="index-failure-text">
                  <strong>{{ doc.name }}</strong>
                  <span v-if="doc.error_message">：{{ doc.error_message }}</span>
                </span>
                <Button
                  size="small"
                  type="link"
                  data-testid="retry-document"
                  :loading="retryingDocId === doc.id"
                  :disabled="rebuilding !== null"
                  @click="reindex('doc', doc.id)"
                >
                  {{ $t('knowledge.retry_this_document') }}
                </Button>
              </li>
            </ul>
            <Button
              size="small"
              :loading="rebuilding === 'failed'"
              :disabled="rebuilding !== null"
              @click="reindex('failed')"
            >
              <template #icon>
                <ReloadOutlined />
              </template>
              {{ $t('knowledge.retry_failed_documents') }}
            </Button>
          </div>
        </Card>

        <Card
          :title="$t('knowledge.stats_title')"
          style="margin-top: 16px"
        >
          <template #extra>
            <Button
              size="small"
              :loading="statsLoading"
              @click="loadStats"
            >
              <template #icon>
                <ReloadOutlined />
              </template>
              {{ $t('knowledge.stats_refresh') }}
            </Button>
          </template>
          <Spin :spinning="statsLoading">
            <div
              v-if="stats && stats.available === false"
              class="kb-stats-unavailable"
            >
              {{ $t('knowledge.stats_unavailable') }}
            </div>
            <div
              v-else-if="stats"
              class="kb-stats"
              data-testid="kb-stats"
            >
              <div class="kb-stats-windows">
                <div class="kb-stats-window">
                  <div class="kb-stats-window-title">{{ $t('knowledge.stats_24h') }}</div>
                  <div class="kb-stats-grid">
                    <span>{{ $t('knowledge.stats_queries') }}</span><strong data-testid="kb-stats-queries-24h">{{ stats.window_hours_24.queries }}</strong>
                    <span>{{ $t('knowledge.stats_hits') }}</span><strong>{{ stats.window_hours_24.hits }}</strong>
                    <span>{{ $t('knowledge.stats_zero_hit') }}</span><strong>{{ stats.window_hours_24.zero_hit }}</strong>
                    <span>{{ $t('knowledge.stats_errors') }}</span><strong>{{ stats.window_hours_24.errors }}</strong>
                    <span>{{ $t('knowledge.stats_avg_latency') }}</span><strong>{{ stats.window_hours_24.avg_latency_ms }} ms</strong>
                  </div>
                </div>
                <div class="kb-stats-window">
                  <div class="kb-stats-window-title">{{ $t('knowledge.stats_7d') }}</div>
                  <div class="kb-stats-grid">
                    <span>{{ $t('knowledge.stats_queries') }}</span><strong>{{ stats.window_days_7.queries }}</strong>
                    <span>{{ $t('knowledge.stats_hits') }}</span><strong>{{ stats.window_days_7.hits }}</strong>
                    <span>{{ $t('knowledge.stats_zero_hit') }}</span><strong>{{ stats.window_days_7.zero_hit }}（{{ pct(stats.window_days_7.zero_hit_rate) }}）</strong>
                    <span>{{ $t('knowledge.stats_errors') }}</span><strong>{{ stats.window_days_7.errors }}</strong>
                    <span>{{ $t('knowledge.stats_avg_latency') }}</span><strong>{{ stats.window_days_7.avg_latency_ms }} ms</strong>
                  </div>
                </div>
              </div>
              <ul class="kb-stats-diagnosis">
                <li
                  v-for="(hint, i) in stats.diagnosis"
                  :key="i"
                >
                  {{ hint }}
                </li>
              </ul>
              <div class="kb-stats-failures">
                <div class="kb-stats-failures-title">{{ $t('knowledge.stats_recent_failures') }}</div>
                <p
                  v-if="!stats.recent_failures.length"
                  class="kb-stats-empty"
                >
                  {{ $t('knowledge.stats_no_failures') }}
                </p>
                <ul v-else>
                  <li
                    v-for="(f, i) in stats.recent_failures"
                    :key="i"
                  >
                    <Tag>{{ f.category }}</Tag>
                    <span class="kb-stats-failure-msg">{{ f.message }}</span>
                    <span class="kb-stats-failure-count">×{{ f.count }}</span>
                  </li>
                </ul>
              </div>
            </div>
          </Spin>
        </Card>


        <Card
          :title="$t('knowledge.document_management')"
          style="margin-top: 16px"
        >
          <template #extra>
            <Space>
              <Input
                v-model:value="docSearch"
                :placeholder="$t('knowledge.search_documents')"
                allow-clear
                size="small"
                style="width: 180px"
              >
                <template #prefix>
                  <SearchOutlined />
                </template>
              </Input>
              <Button
                v-if="selectedDocIds.length > 0"
                size="small"
                danger
                :loading="deletingDocs"
                @click="batchDeleteDocs"
              >
                <template #icon>
                  <DeleteOutlined />
                </template>
                {{ $t('common.batch_delete_n', { n: selectedDocIds.length }) }}
              </Button>
              <Button
                v-if="selectedDocIds.length > 0"
                size="small"
                :loading="reindexingIds.length > 0"
                @click="batchReindexDocs"
              >
                <template #icon>
                  <ReloadOutlined />
                </template>
                {{ $t('common.batch_reindex_n', { n: selectedDocIds.length }) }}
              </Button>
              <Button
                size="small"
                @click="openMediaModal"
              >
                <template #icon>
                  <PictureOutlined />
                </template>
                {{ $t('common.pick_from_media_library') }}
              </Button>
              <Upload
                multiple
                :show-upload-list="false"
                :custom-request="handleUpload"
                :before-upload="beforeKbUpload"
                :accept="kbAccept"
              >
                <Button
                  type="primary"
                  size="small"
                >
                  <template #icon>
                    <CloudUploadOutlined />
                  </template>
                  {{ $t('knowledge.upload_document') }}
                </Button>
              </Upload>
              <Upload
                multiple
                directory
                :show-upload-list="false"
                :custom-request="handleUpload"
                :before-upload="beforeKbUpload"
                :accept="kbAccept"
              >
                <Button size="small">
                  <template #icon>
                    <FolderOpenOutlined />
                  </template>
                  {{ $t('knowledge.import_folder') }}
                </Button>
              </Upload>
            </Space>
          </template>

          <EmptyState
            v-if="filteredDocs.length === 0"
            size="list"
            :icon="markRaw(CloudUploadOutlined)"
            :description="$t('knowledge.no_documents_yet')"
            :hint="$t('knowledge.upload_documents_or_pick_from_the_media_library_they_become_searchable_after_indexing')"
          />
          <div
            v-else
            ref="docTableRef"
          >
            <div
              v-if="targetDocId"
              class="doc-target-hint"
            >
              <span>
                {{ targetPage
                  ? $t('knowledge.located_referenced_document_page', { page: targetPage })
                  : $t('knowledge.located_referenced_document') }}
              </span>
              <Button
                type="link"
                size="small"
                @click="clearTargetDocument"
              >
                {{ $t('knowledge.clear_located_document') }}
              </Button>
            </div>
            <Table
              :columns="docColumns"
              :data-source="filteredDocs"
              :pagination="false"
              :row-selection="{ selectedRowKeys: selectedDocIds, onChange: (keys: any[]) => (selectedDocIds = keys) }"
              :row-class-name="docRowClassName"
              row-key="id"
            >
            <template #bodyCell="{ column, text, record }">
              <template v-if="column.dataIndex === 'name'">
                <a
                  class="doc-name-link"
                  role="button"
                  tabindex="0"
                  @click="openPreview(record.id)"
                  @keydown.enter.prevent="openPreview(record.id)"
                  @keydown.space.prevent="openPreview(record.id)"
                >{{ text }}</a>
              </template>
              <template v-else-if="column.dataIndex === 'file_size_bytes'">
                {{ formatSize(text) }}
              </template>
              <template v-else-if="column.dataIndex === 'status'">
                <Tag :color="docStatusColor(text)">
                  {{ docStatusLabel(text) }}
                </Tag>
              </template>
              <template v-else-if="column.dataIndex === 'created_at'">
                {{ text ? new Date(text).toLocaleDateString('zh-CN', { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' }) : '' }}
              </template>
              <template v-else-if="column.key === 'action'">
                <Space>
                  <Button
                    type="text"
                    size="small"
                    :title="$t('knowledge.preview_document')"
                    @click="openPreview(record.id)"
                  >
                    <template #icon>
                      <EyeOutlined />
                    </template>
                  </Button>
                  <Popconfirm
                    :title="$t('knowledge.confirm_deleting_this_document')"
                    @confirm="deleteDoc(record.id)"
                  >
                    <Button
                      type="text"
                      danger
                      size="small"
                      :title="$t('knowledge.delete_document')"
                    >
                      <template #icon>
                        <DeleteOutlined />
                      </template>
                    </Button>
                  </Popconfirm>
                </Space>
              </template>
            </template>
            </Table>
          </div>
        </Card>
      </div>
    </Spin>

    <Modal
      v-model:visible="showMediaModal"
      :title="$t('common.pick_from_media_library')"
      :footer="null"
      :style="{ maxWidth: '700px' }"
    >
      <div class="media-search-bar">
        <Input
          v-model:value="mediaSearchQuery"
          :placeholder="$t('media.search_files_2')"
          allow-clear
        >
          <template #prefix>
            <SearchOutlined />
          </template>
        </Input>
        <div class="media-actions">
          <span class="selected-count">{{ $t('common.selected_sel_total_items', { sel: selectedMediaIds.length, total: selectableMediaCount }) }}</span>
          <Button
            size="small"
            :disabled="!hasSelectableMedia"
            @click="selectAllMedia"
          >
            {{ $t('common.select_all') }}
          </Button>
          <Button
            size="small"
            @click="deselectAllMedia"
          >
            {{ $t('common.clear_selection') }}
          </Button>
        </div>
      </div>

      <div class="media-breadcrumb">
        <template
          v-for="(cr, i) in mediaBreadcrumbs"
          :key="cr.id || 'root'"
        >
          <span
            class="crumb"
            :class="{ active: i === mediaBreadcrumbs.length - 1 }"
            :role="i === mediaBreadcrumbs.length - 1 ? undefined : 'button'"
            :tabindex="i === mediaBreadcrumbs.length - 1 ? undefined : 0"
            :aria-current="i === mediaBreadcrumbs.length - 1 ? 'page' : undefined"
            @click="i < mediaBreadcrumbs.length - 1 && goMediaBreadcrumb(i)"
            @keydown.enter.prevent="i < mediaBreadcrumbs.length - 1 && goMediaBreadcrumb(i)"
          >{{ cr.name || $t('media.all_files') }}</span>
          <span
            v-if="i < mediaBreadcrumbs.length - 1"
            class="crumb-sep"
            aria-hidden="true"
          >/</span>
        </template>
      </div>

      <Spin :spinning="loadingMedia">
        <div
          v-if="filteredMediaFiles.length === 0 && !loadingMedia"
          class="media-empty"
        >
          <Empty :description="mediaSearchQuery ? $t('media.no_matching_files') : $t('media.no_files_yet')" />
        </div>
        <div
          v-else
          class="media-list"
        >
          <div
            v-for="item in filteredMediaFiles"
            :key="item.id"
            :class="['media-item', { selected: !isMediaFolder(item) && selectedMediaIds.includes(item.id), 'not-importable': !isMediaFolder(item) && !isImportableMedia(item) }]"
            :role="isMediaFolder(item) ? 'button' : 'checkbox'"
            :aria-checked="isMediaFolder(item) ? undefined : selectedMediaIds.includes(item.id)"
            tabindex="0"
            @click="isMediaFolder(item) ? enterMediaFolder(item) : toggleMediaSelection(item)"
            @keydown.enter.prevent="isMediaFolder(item) ? enterMediaFolder(item) : toggleMediaSelection(item)"
            @keydown.space.prevent="isMediaFolder(item) ? enterMediaFolder(item) : toggleMediaSelection(item)"
          >
            <FolderOutlined
              v-if="isMediaFolder(item)"
              class="media-folder-icon"
              aria-hidden="true"
            />
            <Checkbox
              v-else
              :checked="selectedMediaIds.includes(item.id)"
              :tabindex="-1"
              aria-hidden="true"
            />
            <div class="media-info">
              <span class="media-name">{{ item.name }}</span>
              <span class="media-meta">
                <span
                  v-if="!isMediaFolder(item)"
                  class="media-type"
                >{{ item.type }}</span>
                <span
                  v-if="!isMediaFolder(item)"
                  class="media-size"
                >{{ formatSize(item.size) }}</span>
              </span>
            </div>
          </div>
        </div>
      </Spin>

      <div class="modal-footer">
        <Button @click="showMediaModal = false">
          {{ $t('common.cancel') }}
        </Button>
        <Button
          type="primary"
          :loading="importingMedia"
          :disabled="selectedMediaIds.length === 0"
          @click="importFromMedia"
        >
          {{ $t('media.import_selected_files_n', { n: selectedMediaIds.length }) }}
        </Button>
      </div>
    </Modal>

    <KBDocumentPreview
      v-model:visible="showPreview"
      :document-id="previewDocId"
      :kb-id="kbId"
    />

    <AttachToAgentDialog
      v-model:open="attachOpen"
      kind="kb"
      :value="kbId"
      :label="kb?.name || $t('knowledge.knowledge_base')"
    />
  </div>
</template>

<style scoped>
.kb-detail-container { padding: 24px; max-width: 1200px; margin: 0 auto; }
.kb-detail-header { display: flex; align-items: center; gap: 16px; margin-bottom: 24px; }
.kb-detail-header h1 { flex: 1; margin: 0; font-size: var(--fs-3xl); font-weight: var(--fw-semibold); color: var(--text-primary); }
.info-grid { display: grid; grid-template-columns: repeat(auto-fill, minmax(150px, 1fr)); gap: 16px; }
.info-item { display: flex; flex-direction: column; gap: 4px; }
.enabled-toggle { display: inline-flex; align-items: center; }
.info-item .label { font-size: var(--fs-sm); color: var(--text-tertiary); }
.info-item .value { color: var(--text-primary); }
.kb-description { margin-top: 16px; padding-top: 16px; border-top: var(--hairline-width) solid var(--border-card); color: var(--text-secondary); line-height: 1.6; }
.modal-footer { display: flex; justify-content: flex-end; gap: 8px; margin-top: 16px; }

.query-results { margin-top: 16px; padding-top: 16px; border-top: var(--hairline-width) solid var(--border-card); }
.query-results h3 { margin: 0 0 12px; font-size: var(--fs-lg); color: var(--text-primary); }
.query-result-item { padding: 12px; background: var(--bg-secondary, rgba(0,0,0,0.02)); border-radius: var(--radius-lg); margin-bottom: 8px; }
.result-source { font-size: var(--fs-sm); color: var(--text-tertiary); }
.result-header { margin-bottom: 8px; }
.result-content { margin: 0; font-size: var(--fs-base); line-height: 1.6; color: var(--text-primary); }
.search-highlight { background: var(--highlight-bg); color: var(--highlight-fg); padding: 1px 2px; border-radius: var(--radius-xs); }
.doc-name-link {
 color: var(--primary-color, #1890ff); cursor: pointer; font-weight: var(--fw-medium); 
  transition: color var(--dur-fast) ease, background-color var(--dur-fast) ease, border-color var(--dur-fast) ease;
}
.doc-name-link:hover { text-decoration: underline; }

.index-summary { display: flex; flex-wrap: wrap; gap: 16px; margin-top: 8px; font-size: var(--fs-sm); color: var(--text-secondary); }
.index-failed-count { color: var(--error); }
.index-error-banner { margin-top: 10px; padding: 8px 10px; font-size: var(--fs-sm); line-height: 1.5; color: var(--error); background: var(--error-bg); border-radius: var(--radius-sm); word-break: break-word; }
.index-worker-banner { margin-top: 10px; padding: 8px 10px; font-size: var(--fs-sm); line-height: 1.5; color: var(--warning); background: var(--warning-bg); border-radius: var(--radius-sm); word-break: break-word; }
.index-failures { margin-top: 12px; padding-top: 12px; border-top: var(--hairline-width) solid var(--border-card); }
.index-failures-title { font-size: var(--fs-sm); font-weight: var(--fw-medium); color: var(--text-primary); margin-bottom: 6px; }
.index-failures ul { margin: 0 0 10px; padding-inline-start: 18px; font-size: var(--fs-sm); color: var(--text-secondary); }
.index-failures li { margin: 2px 0; word-break: break-word; }
.index-failure-row { display: flex; align-items: flex-start; gap: 8px; justify-content: space-between; }
.index-failure-text { flex: 1 1 auto; min-width: 0; }

.doc-target-hint { display: flex; align-items: center; gap: 8px; margin-bottom: 8px; font-size: var(--fs-sm); color: var(--text-secondary); }
:deep(tr.doc-row-target > td) { background: var(--primary-bg); }

.media-search-bar { display: flex; gap: 12px; align-items: center; margin-bottom: 16px; }
.media-actions { display: flex; align-items: center; gap: 8px; white-space: nowrap; }
.selected-count { font-size: var(--fs-sm); color: var(--text-secondary); }
.media-empty { padding: 40px 0; }
.media-breadcrumb { display: flex; align-items: center; gap: 4px; flex-wrap: wrap; min-width: 0; margin-bottom: 10px; font-size: var(--fs-sm); }
.media-breadcrumb .crumb { color: var(--text-secondary); border-radius: var(--radius-sm, 4px); padding: 2px 4px; }
.media-breadcrumb .crumb[role="button"] { cursor: pointer; }
.media-breadcrumb .crumb[role="button"]:hover { color: var(--primary-color, #1677ff); background: var(--bg-hover, rgba(0,0,0,0.03)); }
.media-breadcrumb .crumb.active { color: var(--text-primary); font-weight: var(--fw-medium); }
.media-breadcrumb .crumb-sep { color: var(--text-tertiary); }
.media-folder-icon { font-size: var(--fs-base); color: var(--warning-color, #faad14); flex: none; }
.media-list { border: var(--hairline-width) solid var(--border-card); border-radius: var(--radius-lg); overflow: hidden; max-height: 400px; overflow-y: auto; -webkit-overflow-scrolling: touch; }
.media-item { display: flex; align-items: center; gap: 12px; padding: 12px 16px; border-bottom: var(--hairline-width) solid var(--border-card); cursor: pointer; transition: background var(--dur-normal); }
.media-item:last-child { border-bottom: none; }
.media-item:hover { background: var(--bg-hover, rgba(0,0,0,0.03)); }
.media-item.selected { background: var(--primary-bg, #e6f7ff); }
.media-item.not-importable { opacity: 0.55; }
.media-item.not-importable .media-name { color: var(--text-tertiary); text-decoration: line-through; }
.media-info { display: flex; flex-direction: column; gap: 2px; flex: 1; min-width: 0; }
.media-name { font-weight: var(--fw-medium); font-size: var(--fs-base); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; color: var(--text-primary); }
.media-meta { display: flex; gap: 12px; font-size: var(--fs-sm); color: var(--text-tertiary); }
.media-type { text-transform: uppercase; }

@media (max-width: 768px) {
  .kb-detail-container { padding: 16px 12px; }
  .kb-detail-header { flex-direction: column; align-items: flex-start; gap: 10px; }
  .kb-detail-header h1 { font-size: var(--fs-2xl); }
  .media-search-bar { flex-direction: column; align-items: stretch; gap: 8px; }
  .media-actions { justify-content: flex-end; }
  .info-grid { grid-template-columns: repeat(2, 1fr); }
  .media-item { padding: 10px 12px; }
  :deep(.ant-card-head) { flex-wrap: wrap; row-gap: 8px; }
  :deep(.ant-card-head-wrapper) { flex-wrap: wrap; row-gap: 8px; }
  :deep(.ant-card-extra) { margin-inline-start: 0; width: 100%; }
  :deep(.ant-card-extra .ant-space) { flex-wrap: wrap; row-gap: 8px; }
  :deep(.ant-table-wrapper) { overflow-x: auto; -webkit-overflow-scrolling: touch; }
  :deep(.ant-table-wrapper .ant-table) { min-width: 640px; }
}

@media (prefers-reduced-motion: reduce) {
  .media-item { transition: none; }
}

.kb-stats-windows { display: flex; gap: 32px; flex-wrap: wrap; }
.kb-stats-window-title { font-weight: var(--fw-semibold); margin-bottom: 8px; }
.kb-stats-grid { display: grid; grid-template-columns: auto 1fr; gap: 4px 12px; font-size: var(--fs-sm); }
.kb-stats-diagnosis { margin: 12px 0 0; padding-inline-start: 18px; color: var(--text-secondary); font-size: var(--fs-sm); }
.kb-stats-failures { margin-top: 12px; }
.kb-stats-failures-title { font-weight: var(--fw-semibold); margin-bottom: 6px; }
.kb-stats-failures ul { margin: 0; padding-inline-start: 0; list-style: none; display: flex; flex-direction: column; gap: 4px; }
.kb-stats-failure-msg { margin: 0 8px; color: var(--text-secondary); font-size: var(--fs-sm); }
.kb-stats-failure-count { color: var(--text-tertiary); font-size: var(--fs-sm); }
.kb-stats-empty { color: var(--text-secondary); font-size: var(--fs-sm); margin: 0; }
.kb-stats-unavailable { color: var(--warning, var(--text-secondary)); font-size: var(--fs-sm); }
.kb-model-hint { color: var(--text-secondary); font-size: var(--fs-sm); margin: 0 0 12px; }
.kb-model-form { display: flex; gap: 16px; align-items: flex-end; flex-wrap: wrap; }
.kb-model-field { display: flex; flex-direction: column; gap: 4px; min-width: 220px; }
.kb-model-warn { color: var(--warning, var(--text-secondary)); font-size: var(--fs-sm); margin: 8px 0 0; }
</style>
