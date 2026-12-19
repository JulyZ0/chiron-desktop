<script setup lang="ts">
import { copyTextOrThrow } from '../utils/clipboard'
import { ref, computed, onMounted, watch, onUnmounted, onBeforeUnmount, markRaw } from 'vue'
import {
  Button, Input, Select, Segmented, Pagination, Table, message,
  Drawer, Modal, Popconfirm, Upload, Checkbox, Tree, Tag, Progress, Spin,
} from 'ant-design-vue'
import {
  SearchOutlined, CloudUploadOutlined, FolderOutlined, FileOutlined,
  FolderAddOutlined, LeftOutlined, RightOutlined, TagOutlined, PictureOutlined,
} from '@ant-design/icons-vue'
import { api, resolveMediaUrl, invalidateMediaUrl, isMediaUrlExpired, API_URL, fetchMediaFile } from '../api'
import {
  classifyMediaFailure,
  mediaUnavailableKey,
  nextMediaAction,
  recordMediaFailure,
  type MediaFailureKind,
  type MediaRetryState,
} from '../utils/mediaUrlRetry'
import { serverErrorMessage } from '../utils/apiError'
import { previewFileName, urlExtension } from '../utils/previewSource'
import { createChunkUpload } from '../utils/uploader'
import { useMediaUpload } from '../composables/useMediaUpload'
import { FileViewer } from '@file-viewer/vue3'
import allPreset from '@file-viewer/preset-all'
import PageSkeleton from '../components/common/PageSkeleton.vue'
import EmptyState from '../components/common/EmptyState.vue'

import { useI18n } from 'vue-i18n'

const { t } = useI18n()
import { documentDir, nextRovingIndex, resolveRovingIntent, rovingTabIndex } from '../composables/useRovingFocus'
import { splitFileName, type SplitName } from '../utils/fileName'
import { useAuthStore } from '../stores/auth'
import { useMediaClipboard } from '../composables/useMediaClipboard'
import MediaContextMenu from './media/MediaContextMenu.vue'
import MediaDeleteConfirm from './media/MediaDeleteConfirm.vue'
import MediaProperties from './media/MediaProperties.vue'
import {
  clickSelect,
  clearSelection,
  EMPTY_SELECTION,
  invertSelection as invertSel,
  modifierOf,
  selectAll as selectAllOf,
  selectedItems as selectedItemsOf,
  type SelectionState,
} from './media/selection'
import {
  buildMenuModel,
  type MenuAction,
} from './media/menuModel'
import { pasteBlockedReason } from './media/clipboard'
import {
  collectDroppedEntries,
  dirKey,
  dragHasFiles,
  ensureDropFolders,
  MAX_DROP_DEPTH,
  planDrop,
  runWithConcurrency,
  type DroppedEntry,
  type ExistingFolder,
} from './media/dropUpload'
import type { DeleteScopeDetail } from './media/dialogs'
import type { PropertySource } from './media/properties'
import {
  isEditableTarget,
  resolveShortcut,
  shouldPreventDefault,
} from './media/shortcuts'
import { createKeyedGuard } from '../utils/staleGuard'
import { parsePdfSummary, type PdfSummary } from '../utils/pdfWorker'
const { t: tr } = useI18n()

interface MediaItem {
  id: string
  type: string
  name: string
  size: number
  file_url: string
  mime_type?: string
  tags?: string[]
  created_at: string
}

const loading = ref(true)
const error = ref(false)
const items = ref<MediaItem[]>([])
const total = ref(0)
const page = ref(1)
const pageSize = ref(50)
const searchQuery = ref('')
const fetchSeq = ref(0)
const typeFilter = ref('')
const viewMode = ref<'grid' | 'list'>(localStorage.getItem('media-view') === 'list' ? 'list' : 'grid')
const breadcrumbs = ref<{ id: string; name: string }[]>([{ id: '', name: tr('media.all_files') }])
const selectedIds = ref<Set<string>>(new Set())

const selection = ref<SelectionState>(EMPTY_SELECTION)


const detailItem = ref<MediaItem | null>(null)
const showUpload = ref(false)

const currentParentId = computed(() => breadcrumbs.value[breadcrumbs.value.length - 1].id)

const typeOptions = [
  { label: tr('common.all_types'), value: '' },
  { label: tr('media.image'), value: 'image' },
  { label: tr('knowledge.document'), value: 'document' },
  { label: tr('media.video'), value: 'video' },
  { label: tr('media.audio'), value: 'audio' },
  { label: tr('media.file'), value: 'file' },
  { label: tr('common.text'), value: 'text' },
  { label: tr('common.code'), value: 'code' },
]

const listColumns = [
  { title: tr('common.name'), dataIndex: 'name', ellipsis: true },
  { title: tr('common.type'), dataIndex: 'type', width: 100 },
  { title: tr('common.size'), dataIndex: 'size', width: 110, customRender: ({ text }: { text: number }) => formatSize(text) },
  { title: tr('common.upload_time'), dataIndex: 'created_at', width: 180 },
]

function formatSize(bytes: number): string {
  if (!bytes) return ''
  const k = 1024
  const sizes = ['B', 'KB', 'MB', 'GB']
  const i = Math.floor(Math.log(bytes) / Math.log(k))
  return parseFloat((bytes / Math.pow(k, i)).toFixed(1)) + ' ' + sizes[i]
}

const namePartsCache = new Map<string, SplitName>()
function nameParts(id: string, name: string): SplitName {
  let p = namePartsCache.get(id)
  if (!p) {
    p = splitFileName(name)
    namePartsCache.set(id, p)
  }
  return p
}

function isFolder(item: MediaItem) { return item.type === 'folder' }
function isImage(item: MediaItem) { return (item.mime_type || '').startsWith('image/') || item.type === 'image' }

function absUrl(url: string): string {
  if (!url) return ''
  if (url.startsWith('http://') || url.startsWith('https://')) return url
  return `${API_URL}${url.startsWith('/') ? '' : '/'}${url}`
}

const resolvedUrls = ref<Record<string, string>>({})
const resolvingIds = new Set<string>()
const mediaRetryStates = ref<Record<string, MediaRetryState>>({})
const mediaUnavailable = ref<Record<string, MediaFailureKind>>({})
function mediaUnavailableLabel(kind: MediaFailureKind | undefined): string {
  const key = mediaUnavailableKey(kind)
  return key ? t(key) : ''
}
const retryTimers = new Map<string, Set<number>>()

function normalizeResolved(url: string, item: MediaItem): string {
  if (!url) return absUrl(item.file_url)
  if (url.startsWith('/') && !url.startsWith('//')) {
    return `${API_URL}${url}`
  }
  return url
}

const urlGuard = createKeyedGuard(() => 'media')

// 媒体地址有两个来源：签名直链（浏览器/远程模式）与 blob: URL
// （桌面进程内桥，见 api/index.ts 的 fetchMediaBlobUrl）。
function isRenderableMediaUrl(url: string): boolean {
  if (!url) return false
  if (url.startsWith('blob:') || url.startsWith('data:')) return true
  return url.includes('/media/s/')
}

// ---- 预览用的文件名 / 扩展名 ----
//
// @file-viewer 按**扩展名**选渲染器（core 的 registry 就是一张 extension → renderer
// 的表，没有 MIME 嗅探）。我们这两条媒体地址都不带文件名：
//   - 桌面模式：进程内桥返回 `blob:http://…/<uuid>`，永远没有扩展名
//   - 远程模式：签名直链的扩展名来自**存储键**，不可依赖
// 拿不到扩展名时 viewer 会退化成 `preview.bin`，格式矩阵一条都不命中。
// 所以这里先判断地址里有没有扩展名，没有就按官方建议取字节包成带文件名的 File。
// 判断与命名逻辑在 utils/previewSource.ts（纯函数，有单测覆盖）。

async function resolveItemUrl(item: MediaItem, force = false) {
  if (resolvingIds.has(item.id)) return
  resolvingIds.add(item.id)
  const ticket = urlGuard.ticket(String(item.id))
  try {
    const url = await resolveMediaUrl({ id: item.id, file_url: item.file_url }, force)
    if (!urlGuard.isValid(ticket)) return
    const needsSignature = (item.file_url || '').startsWith('/media/')
    if (url && (!needsSignature || isRenderableMediaUrl(url))) {
      resolvedUrls.value[item.id] = normalizeResolved(url, item)
    }
  } catch {
    if (urlGuard.isValid(ticket)) resolvedUrls.value[item.id] = ''
  } finally {
    resolvingIds.delete(item.id)
  }
}

function resolveAllUrls() {
  for (const i of items.value) {
    if (!isFolder(i) && (i.file_url || '').startsWith('/media/')) void resolveItemUrl(i)
  }
}

function itemUrl(item: MediaItem): string {
  const resolved = resolvedUrls.value[item.id]
  if (resolved) return resolved
  if ((item.file_url || '').startsWith('/media/')) {
    void resolveItemUrl(item)
    return ''
  }
  return absUrl(item.file_url)
}

async function handleMediaFailure(item: MediaItem, failedUrl: string, status = 0, body = '') {
  const now = Date.now()
  const kind = classifyMediaFailure({ status, body, url: failedUrl, now })
  const decision = nextMediaAction(mediaRetryStates.value[item.id], kind, now)

  if (decision.action === 'unavailable') {
    mediaRetryStates.value[item.id] = recordMediaFailure(mediaRetryStates.value[item.id], kind, now)
    mediaUnavailable.value[item.id] = kind
    resolvedUrls.value[item.id] = ''
    return false
  }

  if (decision.action === 'wait') {
    mediaRetryStates.value[item.id] = recordMediaFailure(mediaRetryStates.value[item.id], kind, now)
    mediaUnavailable.value[item.id] = kind
    const delay = Math.max(0, decision.until - now)
    const timers = retryTimers.get(item.id) ?? new Set<number>()
    const handle = window.setTimeout(() => {
      timers.delete(handle)
      retryTimers.set(item.id, timers)
      void retryItem(item)
    }, delay)
    timers.add(handle)
    retryTimers.set(item.id, timers)
    return false
  }

  mediaRetryStates.value[item.id] = recordMediaFailure(mediaRetryStates.value[item.id], kind, now)
  invalidateMediaUrl(item.id)
  resolvedUrls.value[item.id] = ''
  delete mediaUnavailable.value[item.id]
  await resolveItemUrl(item, true)
  return !!resolvedUrls.value[item.id]
}

async function retryItem(item: MediaItem) {
  if (mediaUnavailable.value[item.id] === 'gone') return
  delete mediaUnavailable.value[item.id]
  invalidateMediaUrl(item.id)
  resolvedUrls.value[item.id] = ''
  await resolveItemUrl(item, true)
}

async function reSignExpiredUrl(item: MediaItem, failedUrl: string): Promise<boolean> {
  const kind = classifyMediaFailure({ status: 0, url: failedUrl })
  if (kind === 'expired') return handleMediaFailure(item, failedUrl, 403, 'link expired')
  return false
}

async function onImgError(e: Event, item: MediaItem) {
  const el = e.target as HTMLImageElement
  const failedUrl = resolvedUrls.value[item.id] || ''
  let status = 0
  let body = ''
  if (failedUrl && !isMediaUrlExpired(failedUrl)) {
    try {
      const response = await fetch(failedUrl, {
        cache: 'no-store',
        credentials: 'omit',
        headers: { Range: 'bytes=0-0' },
      })
      status = response.status
      body = status === 403 || status === 404 || status === 410 ? await response.text() : ''
    } catch {
      status = 0
    }
  } else if (failedUrl) {
    status = 403
    body = 'link expired'
  }
  if (await handleMediaFailure(item, failedUrl, status, body)) {
    el.style.display = ''
    return
  }
  el.style.display = 'none'
}


onBeforeUnmount(() => {
  for (const handles of retryTimers.values()) {
    for (const handle of handles) window.clearTimeout(handle)
  }
  retryTimers.clear()
})

async function fetchItems() {
  const mySeq = ++fetchSeq.value
  loading.value = true
  error.value = false
  try {
    const params: Record<string, string | number> = {
      page: page.value,
      page_size: pageSize.value,
      parent_id: currentParentId.value,
    }
    if (searchQuery.value.trim()) params.search = searchQuery.value.trim()
    if (typeFilter.value) params.type = typeFilter.value
    if (tagFilter.value.length > 0) params.tags = tagFilter.value.join(',')
    const res = await api.get('/v1/media', { params })
    if (mySeq !== fetchSeq.value) return
    const data = res.data?.data || { items: [], total: 0 }
    items.value = data.items || []
    total.value = data.total || 0
    applySelection(clearSelection())
    resolveAllUrls()
  } catch {
    if (mySeq !== fetchSeq.value) return
    items.value = []
    total.value = 0
    error.value = true
    message.error(tr('errors.failed_to_load_media_library'))
  } finally {
    if (mySeq === fetchSeq.value) loading.value = false
  }
}

function enterFolder(id: string, name: string) {
  breadcrumbs.value.push({ id, name })
  page.value = 1
  fetchItems()
}

function goBreadcrumb(idx: number) {
  breadcrumbs.value = breadcrumbs.value.slice(0, idx + 1)
  page.value = 1
  fetchItems()
}

function toggleView(mode: 'grid' | 'list') {
  viewMode.value = mode
  localStorage.setItem('media-view', mode)
}

const gridRef = ref<HTMLElement | null>(null)
const cardActiveIndex = ref(0)

function onCardKeydown(e: KeyboardEvent, i: number, item: MediaItem) {
  if (e.key === 'Enter' || e.key === ' ') {
    e.preventDefault()
    onCardClick(item, e)
    return
  }
  if (e.key === 'Tab') return
  if (e.metaKey || e.ctrlKey || e.altKey) return
  const intent = resolveRovingIntent(e.key, documentDir())
  if (!intent) return
  const cards = Array.from(gridRef.value?.querySelectorAll<HTMLElement>('.file-card') ?? [])
  const next = nextRovingIndex(i, cards.length, intent, true)
  if (next < 0) return
  e.preventDefault()
  cardActiveIndex.value = next
  cards[next]?.focus({ preventScroll: true })
}

watch(() => items.value.length, (n) => {
  if (cardActiveIndex.value >= n) cardActiveIndex.value = Math.max(0, n - 1)
})

const showPreview = ref(false)
const previewItem = ref<MediaItem | null>(null)
const showRename = ref(false)
const renameName = ref('')
const showMove = ref(false)
const moveParentId = ref('')
const showShare = ref(false)
const shareUrl = ref('')
const shareExpires = ref('')
const shareLoading = ref(false)

const previewUrl = ref('')
// 拿不到扩展名时改走这条：带文件名的 File（见 previewFileName 上方的注释）。
const previewFile = ref<File | null>(null)
const previewFailed = ref(false)
const previewOptions = {
  preset: allPreset,
  rendererMode: 'replace' as const,
  theme: 'light' as const,
  toolbar: { position: 'auto' as const },
}
const showPreviewViewer = computed(
  () => !previewFailed.value && (previewFile.value !== null || previewUrl.value !== ''),
)

const previewPdfSummary = ref<PdfSummary | null>(null)
let previewSummarySeq = 0
const PREVIEW_PDF_PARSE_MAX_BYTES = 32 * 1024 * 1024

function isPdfItem(item: MediaItem): boolean {
  if ((item.mime_type || '').toLowerCase() === 'application/pdf') return true
  return /\.pdf$/i.test(item.name || '')
}

async function loadPdfSummary(item: MediaItem, url: string): Promise<PdfSummary | null> {
  if (!isPdfItem(item) || !url) return null
  if (item.size > PREVIEW_PDF_PARSE_MAX_BYTES) return null
  try {
    const response = await fetch(url)
    if (!response.ok) return null
    const bytes = await response.arrayBuffer()
    return await parsePdfSummary(bytes)
  } catch {
    return null
  }
}

async function openPreview(item: MediaItem) {
  previewItem.value = item
  showPreview.value = true
  previewFailed.value = false
  previewPdfSummary.value = null
  const summarySeq = ++previewSummarySeq
  previewUrl.value = ''
  previewFile.value = null
  const url = await resolveMediaUrl({ id: item.id, file_url: item.file_url })
  const resolved = normalizeResolved(url, item)
  const needsSignature = (item.file_url || '').startsWith('/media/')
  if (!resolved || (needsSignature && !isRenderableMediaUrl(url))) {
    previewFailed.value = true
    return
  }

  // 地址带扩展名就直接交给 viewer（保留 Range 流式加载）；
  // 不带扩展名（桌面 blob: 必然如此）就取字节包成带文件名的 File，
  // 否则 viewer 认不出格式，格式矩阵全部落空。
  if (urlExtension(resolved)) {
    previewUrl.value = resolved
  } else {
    try {
      previewFile.value = await fetchMediaFile(
        item.id,
        previewFileName(item.name, item.mime_type, item.id),
        item.mime_type,
      )
    } catch {
      previewFailed.value = true
      return
    }
  }

  const summary = await loadPdfSummary(
    item,
    previewUrl.value || resolved,
  )
  if (summarySeq === previewSummarySeq) previewPdfSummary.value = summary
}

function closePreview() {
  showPreview.value = false
  // 预览用的 File 可能装着几十 MB 的字节，关掉就放掉。
  previewFile.value = null
  previewUrl.value = ''
  previewPdfSummary.value = null
}

async function downloadItem(item: MediaItem) {
  const url = await resolveMediaUrl({ id: item.id, file_url: item.file_url })
  window.open(normalizeResolved(url, item), '_blank')
}

async function copyUrl(item: MediaItem) {
  const url = await resolveMediaUrl({ id: item.id, file_url: item.file_url })
  try {
    await copyTextOrThrow(normalizeResolved(url, item))
    message.success(tr('common.url_copied'))
  } catch {
    message.error(tr('errors.copy_failed'))
  }
}

async function shareItem() {
  if (!detailItem.value) return
  shareLoading.value = true
  try {
    const res = await api.post(`/v1/media/${detailItem.value.id}/share`, { expires_in_seconds: 900 })
    const data = res.data?.data || {}
    shareUrl.value = data.url ? normalizeResolved(String(data.url), detailItem.value) : ''
    shareExpires.value = data.expires_at || ''
    showShare.value = true
    if (!shareUrl.value) message.error(tr('common.the_current_storage_backend_does_not_support_sharing'))
  } catch (e) {
    message.error(serverErrorMessage(e, tr('errors.failed_to_generate_share_link')))
  } finally {
    shareLoading.value = false
  }
}

function openRename() {
  if (!detailItem.value) return
  renameName.value = detailItem.value.name
  showRename.value = true
}

async function submitRename() {
  if (!detailItem.value || !renameName.value.trim()) return
  try {
    await api.put(`/v1/media/${detailItem.value.id}`, { name: renameName.value.trim() })
    message.success(tr('common.renamed'))
    showRename.value = false
    detailItem.value = null
    fetchItems()
  } catch (e) {
    message.error(serverErrorMessage(e, tr('errors.rename_failed')))
  }
}

async function openMove() {
  moveParentId.value = currentParentId.value
  try {
    const res = await api.get('/v1/media/folders')
    const folders: { id: string; name: string; parent_id: string }[] = res.data?.data || []
    moveTreeData.value = buildMoveTree(folders)
  } catch {
    moveTreeData.value = []
  }
  showMove.value = true
}

interface MoveTreeNode {
  key: string
  title: string
  children: MoveTreeNode[]
}

const moveTreeData = ref<MoveTreeNode[]>([])

function buildMoveTree(folders: { id: string; name: string; parent_id: string }[]): MoveTreeNode[] {
  const map = new Map<string, MoveTreeNode>()
  for (const f of folders) map.set(f.id, { key: f.id, title: f.name, children: [] })
  const roots: MoveTreeNode[] = []
  for (const f of folders) {
    const node = map.get(f.id)
    if (!node) continue
    const parent = f.parent_id ? map.get(f.parent_id) : undefined
    if (parent) parent.children.push(node)
    else roots.push(node)
  }
  return roots
}

const newFolderOpen = ref(false)
const newFolderName = ref('')
const folderCreating = ref(false)

async function createFolder() {
  const name = newFolderName.value.trim()
  if (!name) { message.warning(tr('media.please_enter_a_folder_name')); return }
  folderCreating.value = true
  try {
    await api.post('/v1/media/folders', { name, parent_id: currentParentId.value })
    message.success(tr('media.folder_created'))
    newFolderOpen.value = false
    newFolderName.value = ''
    fetchItems()
  } catch (e) {
    message.error(serverErrorMessage(e, tr('errors.creation_failed')))
  } finally {
    folderCreating.value = false
  }
}

const lightboxOpen = ref(false)
const lightboxList = ref<MediaItem[]>([])
const lightboxIndex = ref(0)
const lightboxItem = computed(() => lightboxList.value[lightboxIndex.value])

function openLightbox(item: MediaItem) {
  lightboxList.value = items.value.filter(i => !isFolder(i) && isImage(i))
  const idx = lightboxList.value.findIndex(i => i.id === item.id)
  lightboxIndex.value = Math.max(0, idx)
  lightboxOpen.value = true
}

function lbPrev() {
  if (lightboxList.value.length) lightboxIndex.value = (lightboxIndex.value - 1 + lightboxList.value.length) % lightboxList.value.length
}

function lbNext() {
  if (lightboxList.value.length) lightboxIndex.value = (lightboxIndex.value + 1) % lightboxList.value.length
}

function onLightboxKey(e: KeyboardEvent) {
  if (!lightboxOpen.value) return
  if (e.key === 'Escape') lightboxOpen.value = false
  else if (e.key === 'ArrowLeft') lbPrev()
  else if (e.key === 'ArrowRight') lbNext()
}

const tagFilter = ref<string[]>([])
const tagInput = ref('')

const allTags = computed(() => {
  const set = new Set<string>()
  for (const i of items.value) for (const t of i.tags || []) set.add(t)
  return Array.from(set)
})

async function addTag() {
  if (!detailItem.value) return
  const t = tagInput.value.trim()
  if (!t) return
  const next = Array.from(new Set([...(detailItem.value.tags || []), t]))
  try {
    await api.put(`/v1/media/${detailItem.value.id}`, { tags: next })
    detailItem.value = { ...detailItem.value, tags: next }
    tagInput.value = ''
    fetchItems()
  } catch (e) {
    message.error(serverErrorMessage(e, tr('errors.failed_to_add_tag')))
  }
}

async function removeTag(t: string) {
  if (!detailItem.value) return
  const next = (detailItem.value.tags || []).filter(x => x !== t)
  try {
    await api.put(`/v1/media/${detailItem.value.id}`, { tags: next })
    detailItem.value = { ...detailItem.value, tags: next }
    fetchItems()
  } catch {
    message.error(tr('errors.failed_to_remove_tag'))
  }
}

async function submitMove() {
  if (!detailItem.value) return
  try {
    await api.put(`/v1/media/${detailItem.value.id}`, { parent_id: moveParentId.value })
    message.success(tr('common.moved'))
    showMove.value = false
    detailItem.value = null
    fetchItems()
  } catch (e) {
    message.error(serverErrorMessage(e, tr('errors.move_failed')))
  }
}

async function deleteItem(id: string) {
  try {
    await api.delete(`/v1/media/${id}`)
    message.success(tr('common.deleted'))
    detailItem.value = null
    fetchItems()
  } catch (e) {
    message.error(serverErrorMessage(e, tr('errors.delete_failed')))
  }
}

async function copyShareUrl() {
  try {
    await copyTextOrThrow(shareUrl.value)
    message.success(tr('common.share_link_copied'))
  } catch {
    message.error(tr('errors.copy_failed'))
  }
}

const {
  uploadFileList,
  uploadingFiles,
  handleUploadRequest,
  uploadOne,
  pauseAllUploads,
  retryFailedUploads,
  clearCompletedUploads,
} = useMediaUpload({ parentId: currentParentId, onUploaded: fetchItems })

function applySelection(next: SelectionState) {
  selection.value = next
  selectedIds.value = new Set(next.selected)
}

function toggleSelect(item: MediaItem, e: Event) {
  e.stopPropagation()
  applySelection(clickSelect(items.value, selection.value, item.id, 'ctrl'))
}

function onCardClick(item: MediaItem, e?: Event) {
  const modifier = e ? modifierOf(e as MouseEvent) : 'none'
  applySelection(clickSelect(items.value, selection.value, item.id, modifier))
}

function onCardOpen(item: MediaItem, e?: Event) {
  if (e && modifierOf(e as MouseEvent) !== 'none') return
  if (isFolder(item)) {
    enterFolder(item.id, item.name)
  } else {
    detailItem.value = item
  }
}

function selectAll() {
  applySelection(selectAllOf(items.value, selection.value))
}

function deselectAll() {
  applySelection(clearSelection())
}

function invertSelection() {
  applySelection(invertSel(items.value, selection.value))
}

const batchDeleting = ref(false)

async function batchDelete() {
  const ids = Array.from(selectedIds.value)
  if (ids.length === 0) return
  batchDeleting.value = true
  try {
    const res = await api.post('/v1/media/batch-delete', { ids })
    message.success(tr('common.deleted_n_items', { n: res.data?.data?.deleted || ids.length }))
    fetchItems()
  } catch (e) {
    message.error(serverErrorMessage(e, tr('errors.batch_delete_failed')))
  } finally {
    batchDeleting.value = false
  }
}

const showBatchMove = ref(false)
const batchMoveParentId = ref('')
const batchMoving = ref(false)

async function openBatchMove() {
  if (selectedIds.value.size === 0) { message.warning(tr('media.please_select_a_file_first')); return }
  batchMoveParentId.value = currentParentId.value
  try {
    const res = await api.get('/v1/media/folders')
    const folders: { id: string; name: string; parent_id: string }[] = res.data?.data || []
    moveTreeData.value = buildMoveTree(folders)
  } catch {
    moveTreeData.value = []
  }
  showBatchMove.value = true
}

async function submitBatchMove() {
  if (selectedIds.value.size === 0) return
  batchMoving.value = true
  let successCount = 0
  let failCount = 0
  const ids = Array.from(selectedIds.value)
  
  for (const id of ids) {
    try {
      await api.put(`/v1/media/${id}`, { parent_id: batchMoveParentId.value })
      successCount++
    } catch {
      failCount++
    }
  }
  
  batchMoving.value = false
  showBatchMove.value = false
  
  if (successCount > 0) {
    message.success(tr('media.moved_n_files', { n: successCount }))
  }
  if (failCount > 0) {
    message.error(tr('errors.n_files_failed_to_move', { n: failCount }))
  }
  fetchItems()
}

const showBatchRename = ref(false)
const renamePrefix = ref('')
const renameSuffix = ref('')
const renameFindText = ref('')
const renameReplaceText = ref('')
const batchRenaming = ref(false)

function openBatchRename() {
  if (selectedIds.value.size === 0) { message.warning(tr('media.please_select_a_file_first')); return }
  renamePrefix.value = ''
  renameSuffix.value = ''
  renameFindText.value = ''
  renameReplaceText.value = ''
  showBatchRename.value = true
}

async function submitBatchRename() {
  if (selectedIds.value.size === 0) return
  batchRenaming.value = true
  let successCount = 0
  let failCount = 0
  const ids = Array.from(selectedIds.value)
  
  for (const id of ids) {
    const item = items.value.find(i => i.id === id)
    if (!item) continue
    
    let newName = item.name
    if (renameFindText.value) {
      newName = newName.replace(new RegExp(renameFindText.value, 'g'), renameReplaceText.value)
    }
    newName = `${renamePrefix.value}${newName}${renameSuffix.value}`
    
    try {
      await api.put(`/v1/media/${id}`, { name: newName })
      successCount++
    } catch {
      failCount++
    }
  }
  
  batchRenaming.value = false
  showBatchRename.value = false
  
  if (successCount > 0) {
    message.success(tr('media.renamed_n_files', { n: successCount }))
  }
  if (failCount > 0) {
    message.error(tr('errors.n_files_failed_to_rename', { n: failCount }))
  }
  fetchItems()
}

const showBatchTags = ref(false)
const batchTagInput = ref('')
const batchTagging = ref(false)

function openBatchTags() {
  if (selectedIds.value.size === 0) { message.warning(tr('media.please_select_a_file_first')); return }
  batchTagInput.value = ''
  showBatchTags.value = true
}

async function submitBatchTags() {
  if (selectedIds.value.size === 0 || !batchTagInput.value.trim()) return
  batchTagging.value = true
  let successCount = 0
  let failCount = 0
  const tagToAdd = batchTagInput.value.trim()
  const ids = Array.from(selectedIds.value)
  
  for (const id of ids) {
    const item = items.value.find(i => i.id === id)
    if (!item) continue
    
    const currentTags = item.tags || []
    if (currentTags.includes(tagToAdd)) continue
    
    const newTags = [...currentTags, tagToAdd]
    try {
      await api.put(`/v1/media/${id}`, { tags: newTags })
      successCount++
    } catch {
      failCount++
    }
  }
  
  batchTagging.value = false
  showBatchTags.value = false
  
  if (successCount > 0) {
    message.success(tr('media.tagged_n_files', { n: successCount }))
  }
  if (failCount > 0) {
    message.error(tr('errors.n_files_failed_to_add_tags', { n: failCount }))
  }
  fetchItems()
}

async function batchDownload() {
  const ids = Array.from(selectedIds.value)
  if (ids.length === 0) return
  
  const files = items.value.filter(i => selectedIds.value.has(i.id) && !isFolder(i))
  if (files.length === 0) {
    message.warning(tr('media.no_downloadable_files_in_the_selected_items'))
    return
  }
  
  let successCount = 0
  let failCount = 0
  
  for (const file of files) {
    try {
      const url = await resolveMediaUrl({ id: file.id, file_url: file.file_url })
      const link = document.createElement('a')
      link.href = normalizeResolved(url, file)
      link.download = file.name
      link.click()
      successCount++
      await new Promise(resolve => setTimeout(resolve, 200))
    } catch {
      failCount++
    }
  }
  
  if (successCount > 0) {
    message.success(tr('media.start_downloading_n_files', { n: successCount }))
  }
  if (failCount > 0) {
    message.error(tr('errors.n_files_failed_to_download', { n: failCount }))
  }
}

const authStore = useAuthStore()
const clipboard = useMediaClipboard()
watch(
  () => [String(authStore.user?.tenant_id ?? ''), authStore.user?.id ?? ''] as const,
  ([tenantId, userId]) => clipboard.syncKey(tenantId, userId),
  { immediate: true },
)

function copySelection(mode: 'copy' | 'cut') {
  const ids = Array.from(selectedIds.value)
  if (ids.length === 0) return
  clipboard.write({ mode, ids, fromParentId: currentParentId.value })
}

const pasting = ref(false)

async function pasteSelection() {
  const blocked = pasteBlockedReason(clipboard.payload.value, currentParentId.value)
  if (blocked === 'empty') { message.warning(tr('media.menu_clipboard_empty')); return }
  if (blocked === 'same-directory') { message.info(tr('media.paste_same_directory')); return }

  const payload = clipboard.payload.value
  pasting.value = true
  let ok = 0
  let fail = 0

  if (payload.mode === 'copy') {
    try {
      const res = await api.post('/v1/media/copy', {
        ids: payload.ids,
        parent_id: currentParentId.value,
      })
      // 响应统一在 envelope.data 里（{success, data:{count, ids, failed}}）。
      const data = res.data?.data || {}
      ok = Number(data.count ?? payload.ids.length) || 0
      fail = Number(data.failed ?? 0) || 0
    } catch {
      fail = payload.ids.length
    }
  } else {
    for (const id of payload.ids) {
      try {
        await api.put(`/v1/media/${id}`, { parent_id: currentParentId.value })
        ok += 1
      } catch {
        fail += 1
      }
    }
  }
  pasting.value = false

  if (payload.mode === 'cut' && ok > 0) clipboard.clear()
  if (ok > 0) {
    message.success(tr(payload.mode === 'copy' ? 'media.copied_n_files' : 'media.moved_n_files', { n: ok }))
  }
  if (fail > 0) {
    message.error(
      tr(payload.mode === 'copy' ? 'errors.n_files_failed_to_copy' : 'errors.n_files_failed_to_move', { n: fail }),
    )
  }
  fetchItems()
}

const menuTargetParent = ref('')

const menuModel = computed(() =>
  buildMenuModel({
    selectedCount: selectedIds.value.size,
    hasFolder: selectedItemsOf(items.value, selection.value).some((i) => isFolder(i)),
    hasFile: selectedItemsOf(items.value, selection.value).some((i) => !isFolder(i)),
    clipboard: {
      count: clipboard.payload.value.ids.length,
      mode: clipboard.payload.value.mode,
    },
    copySupported: true,
    moveSupported: true,
  }),
)

function onContextMenu(item?: MediaItem) {
  if (item && !selectedIds.value.has(item.id)) {
    applySelection(clickSelect(items.value, selection.value, item.id, 'none'))
  }
  menuTargetParent.value = currentParentId.value
}

async function onMenuAction(action: MenuAction) {
  switch (action) {
    case 'open': {
      const one = selectedItemsOf(items.value, selection.value)[0]
      if (one) onCardOpen(one)
      break
    }
    case 'copy':
      copySelection('copy')
      break
    case 'cut':
      copySelection('cut')
      break
    case 'paste':
      await pasteSelection()
      break
    case 'rename': {
      const one = selectedItemsOf(items.value, selection.value)[0]
      if (one) { detailItem.value = one; openRename() }
      break
    }
    case 'delete':
      askDelete()
      break
    case 'refresh':
      await fetchItems()
      break
    case 'properties': {
      const one = selectedItemsOf(items.value, selection.value)[0]
      if (one) {
        propertyItem.value = one
        showProperties.value = true
      }
      break
    }
    case 'new-folder':
      newFolderOpen.value = true
      break
    case 'upload':
      showUpload.value = true
      break
    case 'select-all':
      selectAll()
      break
  }
}

const showDeleteConfirm = ref(false)

const showProperties = ref(false)
const propertyItem = ref<MediaItem | null>(null)

const propertySource = computed<PropertySource | null>(() => {
  const item = propertyItem.value
  if (!item) return null
  return {
    id: item.id,
    name: item.name,
    type: item.type,
    size: item.size,
    mime_type: item.mime_type,
    file_url: item.file_url,
    created_at: item.created_at,
    tags: item.tags,
    parentPath: breadcrumbs.value.slice(1).map((b) => b.name),
  }
})

function onPropertyAction(action: MenuAction) {
  showProperties.value = false
  void onMenuAction(action)
}

const deleteScope = computed<DeleteScopeDetail>(() => {
  const picked = selectedItemsOf(items.value, selection.value)
  const folders = picked.filter((i) => isFolder(i)).length
  return {
    selectedCount: picked.length,
    folderCount: folders,
    fileCount: picked.length - folders,
    descendantCount: null,
  }
})

function askDelete() {
  if (selectedIds.value.size === 0) return
  showDeleteConfirm.value = true
}

async function confirmDelete() {
  await batchDelete()
  showDeleteConfirm.value = false
}

function handleKeyboardShortcut(e: KeyboardEvent) {
  const result = resolveShortcut(
    {
      key: e.key,
      ctrlKey: e.ctrlKey,
      metaKey: e.metaKey,
      shiftKey: e.shiftKey,
      altKey: e.altKey,
    },
    {
      inEditable: isEditableTarget(document.activeElement as HTMLElement | null),
      modalOpen:
        showDeleteConfirm.value ||
        showRename.value ||
        showMove.value ||
        showBatchMove.value ||
        showBatchRename.value ||
        showShare.value ||
        showPreview.value ||
        showKbModal.value ||
        newFolderOpen.value ||
        showUpload.value ||
        lightboxOpen.value,
      model: menuModel.value,
      hasSelection: selectedIds.value.size > 0,
    },
  )

  if (shouldPreventDefault(result)) e.preventDefault()

  switch (result.kind) {
    case 'escape':
      deselectAll()
      break
    case 'action':
      void onMenuAction(result.action)
      break
    case 'blocked':
      message.info(tr('media.shortcut_unavailable'))
      break
    case 'none':
      break
  }
}

const showKbModal = ref(false)
const selectedKbId = ref<string | undefined>(undefined)
const knowledgeBases = ref<{ id: string; name: string; type: string }[]>([])
const uploadingToKb = ref(false)
const kbOptions = computed(() => knowledgeBases.value.map(kb => ({ label: `${kb.name} (${kb.type.toUpperCase()})`, value: kb.id })))

async function openKbModal() {
  if (selectedIds.value.size === 0) { message.warning(tr('media.please_select_a_file_first')); return }
  try {
    const res = await api.get('/v1/kb')
    knowledgeBases.value = res.data?.data?.knowledge_bases || []
  } catch {
    knowledgeBases.value = []
  }
  selectedKbId.value = undefined
  showKbModal.value = true
}

async function uploadToKnowledgeBase() {
  if (!selectedKbId.value || selectedIds.value.size === 0) return
  uploadingToKb.value = true
  let ok = 0, fail = 0
  const files = items.value.filter(i => selectedIds.value.has(i.id) && !isFolder(i))
  for (const file of files) {
    try {
      const url = await resolveMediaUrl({ id: file.id, file_url: file.file_url })
      const resp = await fetch(normalizeResolved(url, file))
      const blob = await resp.blob()
      const mediaFile = new File([blob], file.name, { type: file.mime_type || '' })
      const handle = await createChunkUpload(mediaFile, { purpose: 'kb_doc', parentId: selectedKbId.value })
      await handle.done
      ok++
    } catch {
      fail++
    }
  }
  uploadingToKb.value = false
  showKbModal.value = false
  if (ok > 0) message.success(tr('knowledge.uploaded_n_files_to_the_knowledge_base', { n: ok }))
  if (fail > 0) message.error(tr('errors.n_files_failed_to_upload', { n: fail }))
}

const dropActive = ref(false)
const dropping = ref(false)
const dropTotal = ref(0)
const dropDone = ref(0)

let dragDepth = 0

function onPageDragEnter(e: DragEvent) {
  if (!dragHasFiles(e.dataTransfer)) return
  dragDepth++
  dropActive.value = true
}

function onPageDragOver(e: DragEvent) {
  if (!dragHasFiles(e.dataTransfer)) return
  e.preventDefault()
  if (e.dataTransfer) e.dataTransfer.dropEffect = 'copy'
}

function onPageDragLeave() {
  if (dragDepth === 0) return
  dragDepth = Math.max(0, dragDepth - 1)
  if (dragDepth === 0) dropActive.value = false
}

function resetDropState() {
  dragDepth = 0
  dropActive.value = false
}

function onWindowDragLeave(e: DragEvent) {
  if (e.relatedTarget) return
  resetDropState()
}

async function onPageDrop(e: DragEvent) {
  if (!dragHasFiles(e.dataTransfer)) return
  e.preventDefault()
  resetDropState()
  if (!e.dataTransfer) return
  if (dropping.value) {
    message.warning(tr('media.drop_busy_please_wait'))
    return
  }
  const entries = await collectDroppedEntries(e.dataTransfer)
  await uploadDroppedEntries(entries)
}

const DROP_CONCURRENCY = 3

async function uploadDroppedEntries(entries: DroppedEntry[]) {
  if (entries.length === 0) {
    message.info(tr('media.drop_no_uploadable_files'))
    return
  }

  const baseParentId = currentParentId.value
  const baseDepth = breadcrumbs.value.length - 1

  dropping.value = true
  dropTotal.value = entries.length
  dropDone.value = 0

  try {
    const { entries: kept, folders, droppedDeep } = planDrop(entries, baseDepth)
    if (droppedDeep > 0) {
      message.warning(tr('media.drop_too_deep', { n: droppedDeep, max: MAX_DROP_DEPTH }))
    }
    if (kept.length === 0) return

    const existingRes = await api.get('/v1/media/folders').catch(() => null)
    const existing: ExistingFolder[] = existingRes?.data?.data || []

    const created = await ensureDropFolders(
      folders,
      existing,
      async (name, parentId) => {
        const res = await api
          .post('/v1/media/folders', { name, parent_id: parentId })
          .catch(() => null)
        const d = res?.data?.data
        if (!d?.id) {
          const fresh = await api.get('/v1/media/folders').catch(() => null)
          const list: ExistingFolder[] = fresh?.data?.data || []
          const hit = list.find(
            (f) => (f.parent_id || '') === parentId && f.name === name,
          )
          return hit || null
        }
        return { id: d.id as string, name, parent_id: parentId }
      },
      baseParentId,
    )

    if (created.failed.length > 0) {
      message.warning(
        tr('media.drop_folders_failed', {
          n: created.failed.length,
          names: created.failed.slice(0, 3).join(' / '),
        }),
      )
    }

    const uploadable = kept.filter(
      (entry) => entry.dirs.length === 0 || created.ids.has(dirKey(entry.dirs)),
    )
    const skipped = kept.length - uploadable.length

    const results = await runWithConcurrency(uploadable, DROP_CONCURRENCY, async (entry) => {
      const parentId = entry.dirs.length === 0
        ? baseParentId
        : (created.ids.get(dirKey(entry.dirs)) as string)
      await uploadOne(entry.file, { parentId, notify: false, refresh: false })
      dropDone.value++
    })

    const failed = results.filter((r) => !r.ok).length + skipped
    const okCount = uploadable.length - results.filter((r) => !r.ok).length

    if (okCount > 0) {
      message.success(tr('media.drop_uploaded_n_files', { n: okCount }))
    }
    if (failed > 0) {
      message.error(tr('errors.n_files_failed_to_upload', { n: failed }))
    }
  } finally {
    dropping.value = false
    dropTotal.value = 0
    dropDone.value = 0
    await fetchItems()
  }
}

let searchTimer: ReturnType<typeof setTimeout> | undefined
watch([searchQuery, typeFilter, tagFilter], () => {
  page.value = 1
  clearTimeout(searchTimer)
  searchTimer = setTimeout(() => fetchItems(), 300)
})
watch([page, pageSize], () => { fetchItems() })

onMounted(() => {
  fetchItems()
  window.addEventListener('keydown', onLightboxKey)
  window.addEventListener('keydown', handleKeyboardShortcut)
  window.addEventListener('dragleave', onWindowDragLeave)
})

onUnmounted(() => {
  window.removeEventListener('keydown', onLightboxKey)
  window.removeEventListener('keydown', handleKeyboardShortcut)
  window.removeEventListener('dragleave', onWindowDragLeave)
})
</script>

<template>
  <div
    class="media-page"
    @dragenter="onPageDragEnter"
    @dragover="onPageDragOver"
    @dragleave="onPageDragLeave"
    @drop="onPageDrop"
  >
    <div
      v-if="dropActive || dropping"
      class="drop-overlay"
      aria-live="polite"
    >
      <div class="drop-overlay-card">
        <CloudUploadOutlined class="drop-overlay-icon" />
        <div class="drop-overlay-title">
          {{ dropping
            ? $t('media.drop_uploading_progress', { done: dropDone, total: dropTotal })
            : $t('media.drop_release_to_upload_files_and_folders') }}
        </div>
        <div class="drop-overlay-hint">
          {{ $t('media.drop_into_current_folder') }}
        </div>
      </div>
    </div>
    <div class="media-toolbar">
      <div class="breadcrumb">
        <template
          v-for="(cr, i) in breadcrumbs"
          :key="cr.id || 'root'"
        >
          <span
            class="crumb"
            :class="{ active: i === breadcrumbs.length - 1 }"
            :role="i === breadcrumbs.length - 1 ? undefined : 'button'"
            :tabindex="i === breadcrumbs.length - 1 ? undefined : 0"
            :aria-current="i === breadcrumbs.length - 1 ? 'page' : undefined"
            @click="i < breadcrumbs.length - 1 && goBreadcrumb(i)"
            @keydown.enter.prevent="i < breadcrumbs.length - 1 && goBreadcrumb(i)"
          >{{ cr.name }}</span>
          <span
            v-if="i < breadcrumbs.length - 1"
            class="crumb-sep"
            aria-hidden="true"
          >/</span>
        </template>
      </div>
      <div class="toolbar-actions">
        <Input
          v-model:value="searchQuery"
          :placeholder="$t('media.search_files')"
          allow-clear
          style="width: 180px"
          size="small"
        >
          <template #prefix>
            <SearchOutlined />
          </template>
        </Input>
        <Select
          v-model:value="typeFilter"
          :options="typeOptions"
          size="small"
          style="width: 110px"
        />
        <Select
          v-if="allTags.length > 0 || tagFilter.length > 0"
          v-model:value="tagFilter"
          :options="allTags.map(t => ({ value: t, label: t }))"
          size="small"
          mode="multiple"
          allow-clear
          :placeholder="$t('common.tag')"
          style="min-width: 120px"
        />
        <Segmented
          :value="viewMode"
          :options="[{ label: $t('common.grid'), value: 'grid' }, { label: $t('common.list'), value: 'list' }]"
          size="small"
          @change="toggleView(($event as any) as 'grid' | 'list')"
        />
        <Button
          size="small"
          @click="newFolderOpen = true"
        >
          <template #icon>
            <FolderAddOutlined />
          </template>{{ $t('media.new_folder') }}
        </Button>
        <Button
          type="primary"
          size="small"
          @click="showUpload = true"
        >
          <template #icon>
            <CloudUploadOutlined />
          </template>{{ $t('common.upload') }}
        </Button>
      </div>
      <div
        v-if="total > 0"
        class="media-total"
      >
        {{ $t('common.n_total', { n: total }) }}
      </div>
    </div>

    <div
      v-if="selectedIds.size > 0"
      class="batch-bar"
    >
      <span class="batch-count">{{ $t('common.selected_sel_total_items', { sel: selectedIds.size, total: items.length }) }}</span>
      <Button
        size="small"
        @click="selectAll"
      >
        {{ $t('common.select_all') }}
      </Button>
      <Button
        size="small"
        @click="deselectAll"
      >
        {{ $t('common.deselect') }}
      </Button>
      <Button
        size="small"
        @click="invertSelection"
      >
        {{ $t('common.invert_selection') }}
      </Button>
      <Button
        size="small"
        danger
        :loading="batchDeleting"
        @click="batchDelete"
      >
        {{ $t('common.batch_delete') }}
      </Button>
      <Button
        size="small"
        @click="openBatchMove"
      >
        {{ $t('common.batch_move') }}
      </Button>
      <Button
        size="small"
        @click="openBatchRename"
      >
        {{ $t('common.batch_rename') }}
      </Button>
      <Button
        size="small"
        @click="openBatchTags"
      >
        {{ $t('common.batch_tags') }}
      </Button>
      <Button
        size="small"
        @click="batchDownload"
      >
        {{ $t('common.batch_download') }}
      </Button>
      <Button
        size="small"
        @click="openKbModal"
      >
        {{ $t('knowledge.add_to_knowledge_base') }}
      </Button>
    </div>

    <PageSkeleton
      v-if="loading"
      :variant="viewMode === 'grid' ? 'cards' : 'table'"
      :columns="4"
      :rows="8"
      :header="false"
    />

    <EmptyState
      v-else-if="error"
      size="page"
      :icon="markRaw(CloudUploadOutlined)"
      :description="$t('errors.failed_to_load')"
      :hint="$t('common.unable_to_connect_to_media_service_please_check_your_network_and_retry')"
    >
      <Button
        type="primary"
        @click="fetchItems"
      >
        {{ $t('common.retry') }}
      </Button>
    </EmptyState>

    <EmptyState
      v-else-if="items.length === 0"
      size="page"
      :icon="markRaw(PictureOutlined)"
      :description="$t('media.no_files_yet')"
      :hint="$t('media.drag_files_here_or_click_to_upload_to_start_managing_your_media_library')"
    >
      <Button
        type="primary"
        @click="showUpload = true"
      >
        <template #icon>
          <CloudUploadOutlined />
        </template>
        {{ $t('media.upload_file') }}
      </Button>
    </EmptyState>

    <template v-else>
      <MediaContextMenu
        :model="menuModel"
        @select="onMenuAction"
      >
        <div
          v-if="viewMode === 'grid'"
          ref="gridRef"
          class="file-grid"
        >
          <div
            v-for="(item, i) in items"
            :key="item.id"
            class="file-card"
            :class="{ selected: selectedIds.has(item.id) }"
            role="button"
            :tabindex="rovingTabIndex(i, cardActiveIndex)"
            @click="onCardClick(item, $event)"
            @dblclick="onCardOpen(item, $event)"
            @contextmenu.prevent="onContextMenu(item)"
            @keydown="onCardKeydown($event, i, item)"
            @focus="cardActiveIndex = i"
          >
            <Checkbox
              class="card-check"
              :checked="selectedIds.has(item.id)"
              @click="toggleSelect(item, $event)"
            />
            <div class="card-thumb">
              <img
                v-if="isImage(item) && !isFolder(item) && itemUrl(item)"
                :src="itemUrl(item)"
                :alt="item.name"
                loading="lazy"
                @error="onImgError($event, item)"
              >
              <FolderOutlined
                v-else-if="isFolder(item)"
                class="thumb-icon folder"
              />
              <FileOutlined
                v-else
                class="thumb-icon"
              />
              <span
                v-if="mediaUnavailable[item.id]"
                class="thumb-error"
                :title="mediaUnavailableLabel(mediaUnavailable[item.id])"
              >
                {{ mediaUnavailableLabel(mediaUnavailable[item.id]) }}
                <button
                  v-if="mediaUnavailable[item.id] !== 'gone'"
                  type="button"
                  class="thumb-retry"
                  @click.stop="retryItem(item)"
                >
                  {{ $t('common.retry') }}
                </button>
              </span>
            </div>
            <div
              class="card-name"
              :title="item.name"
            >
              <span class="card-name-head">{{ nameParts(item.id, item.name).head }}</span><span class="card-name-tail">{{ nameParts(item.id, item.name).tail }}</span>
            </div>
            <div
              v-if="!isFolder(item)"
              class="card-meta"
            >
              {{ formatSize(item.size) }}
            </div>
          </div>
        </div>
        <Table
          v-else
          :columns="listColumns"
          :data-source="items"
          :row-key="'id'"
          :pagination="false"
          :scroll="{ x: 640 }"
          size="small"
          :row-class-name="(record: MediaItem) => (selectedIds.has(record.id) ? 'row-selected' : '')"
          @row-click="(record: MediaItem, e: Event) => onCardClick(record, e)"
          @row-dblclick="(record: MediaItem, e: Event) => onCardOpen(record, e)"
        />
      </MediaContextMenu>
    </template>

    <MediaDeleteConfirm
      v-model:open="showDeleteConfirm"
      :scope="deleteScope"
      :loading="batchDeleting"
      @confirm="confirmDelete"
    />

    <Modal
      v-model:open="showProperties"
      :title="$t('media.menu_properties')"
      :width="520"
      :footer="null"
    >
      <MediaProperties
        v-if="propertySource"
        :source="propertySource"
        :model="menuModel"
        @action="onPropertyAction"
      />
    </Modal>

    <div
      v-if="total > pageSize"
      class="pagination-bar"
    >
      <Pagination
        v-model:current="page"
        v-model:page-size="pageSize"
        :total="total"
        :page-size-options="['20', '50', '100', '200']"
        show-size-changer
      />
    </div>

    <Drawer
      :open="!!detailItem"
      :width="360"
      :title="detailItem?.name || $t('media.file_details')"
      @close="detailItem = null"
    >
      <template v-if="detailItem">
        <div class="detail-thumb">
          <img
            v-if="isImage(detailItem) && !isFolder(detailItem) && itemUrl(detailItem)"
            :src="itemUrl(detailItem)"
            :alt="detailItem.name"
            @error="onImgError($event, detailItem)"
          >
          <FolderOutlined
            v-else-if="isFolder(detailItem)"
            class="thumb-icon folder"
          />
          <FileOutlined
            v-else
            class="thumb-icon"
          />
        </div>
        <div class="detail-info">
          <div
            v-if="detailItem && mediaUnavailable[detailItem.id]"
            class="detail-row detail-error"
          >
            <span class="label">{{ $t('common.status') }}</span>
            <span>
              {{ mediaUnavailableLabel(mediaUnavailable[detailItem.id]) }}
              <button
                v-if="mediaUnavailable[detailItem.id] !== 'gone'"
                type="button"
                class="thumb-retry"
                @click.stop="retryItem(detailItem)"
              >
                {{ $t('common.retry') }}
              </button>
            </span>
          </div>
          <div class="detail-row">
            <span class="label">{{ $t('common.type') }}</span><span>{{ detailItem.type }}</span>
          </div>
          <div class="detail-row">
            <span class="label">{{ $t('common.size') }}</span><span>{{ formatSize(detailItem.size) }}</span>
          </div>
          <div class="detail-row">
            <span class="label">MIME</span><span>{{ detailItem.mime_type || '—' }}</span>
          </div>
          <div class="detail-row">
            <span class="label">{{ $t('common.upload_time') }}</span><span>{{ detailItem.created_at }}</span>
          </div>
          <div class="detail-row">
            <span class="label">URL</span><span class="url-text">{{ itemUrl(detailItem) }}</span>
          </div>
          <div class="detail-row">
            <span class="label"><TagOutlined /> {{ $t('common.tag') }}</span>
            <div class="tag-list">
              <Tag
                v-for="t in detailItem.tags || []"
                :key="t"
                closable
                @close="removeTag(t)"
              >
                {{ t }}
              </Tag>
              <span
                v-if="!(detailItem.tags || []).length"
                class="no-tags"
              >{{ $t('common.no_tags_yet') }}</span>
            </div>
            <div class="tag-add">
              <Input
                v-model:value="tagInput"
                size="small"
                :placeholder="$t('common.add_a_tag_and_press_enter_to_confirm')"
                style="width: 100%"
                @press-enter="addTag"
              />
            </div>
          </div>
          <div
            v-if="shareUrl"
            class="detail-row"
          >
            <span class="label">{{ $t('common.share_link') }}</span>
            <span class="url-text">{{ shareUrl }}</span>
            <div
              v-if="shareExpires"
              class="share-expires"
            >
              {{ $t('common.valid_until_time', { time: shareExpires }) }}
            </div>
          </div>
        </div>
        <div class="detail-actions">
          <Button
            v-if="!isFolder(detailItem) && isImage(detailItem)"
            block
            @click="openLightbox(detailItem)"
          >
            {{ $t('media.view_large_image') }}
          </Button>
          <Button
            v-if="!isFolder(detailItem)"
            block
            @click="openPreview(detailItem)"
          >
            {{ $t('common.preview') }}
          </Button>
          <Button
            v-if="!isFolder(detailItem)"
            block
            @click="downloadItem(detailItem)"
          >
            {{ $t('common.download') }}
          </Button>
          <Button
            v-if="!isFolder(detailItem)"
            block
            @click="copyUrl(detailItem)"
          >
            {{ $t('common.copy_url') }}
          </Button>
          <Button
            v-if="!isFolder(detailItem)"
            block
            :loading="shareLoading"
            @click="shareItem"
          >
            {{ $t('common.generate_share_link') }}
          </Button>
          <Button
            block
            @click="openRename"
          >
            {{ $t('common.rename') }}
          </Button>
          <Button
            block
            @click="openMove"
          >
            {{ $t('common.move_to') }}
          </Button>
          <Popconfirm
            :title="$t('media.confirm_delete_the_folder_and_its_children_will_be_deleted_together')"
            @confirm="detailItem && deleteItem(detailItem.id)"
          >
            <Button
              block
              danger
            >
              {{ $t('common.delete') }}
            </Button>
          </Popconfirm>
        </div>
      </template>
    </Drawer>

    <Modal
      v-model:open="showRename"
      :title="$t('common.rename')"
      :width="400"
      @ok="submitRename"
    >
      <Input
        v-model:value="renameName"
        @press-enter="submitRename"
      />
    </Modal>

    <Modal
      v-model:open="showMove"
      :title="$t('common.move_to')"
      :width="400"
      @ok="submitMove"
    >
      <div class="move-tree">
        <Tree
          :tree-data="[{ key: '', title: $t('common.root_directory'), children: moveTreeData }]"
          :default-expand-all="false"
          :selected-keys="moveParentId ? [moveParentId] : ['']"
          @select="(keys: any[]) => { if (keys.length) moveParentId = String(keys[0]) }"
        />
      </div>
    </Modal>

    <Modal
      v-model:open="newFolderOpen"
      :title="$t('media.new_folder')"
      :width="400"
      :confirm-loading="folderCreating"
      @ok="createFolder"
    >
      <Input
        v-model:value="newFolderName"
        :placeholder="$t('media.folder_name')"
        @press-enter="createFolder"
      />
      <div class="folder-hint">
        {{ $t('common.will_be_created_in_the_current_directory_dir', { dir: breadcrumbs[breadcrumbs.length - 1]?.name || $t('common.root_directory') }) }}
      </div>
    </Modal>

    <Modal
      v-model:open="lightboxOpen"
      :footer="null"
      :closable="false"
      :width="'90vw'"
      wrap-class-name="lightbox-modal"
    >
      <div
        v-if="lightboxItem"
        class="lightbox"
      >
        <button
          type="button"
          class="lb-btn lb-prev"
          :title="$t('media.previous_image')"
          @click="lbPrev"
        >
          <LeftOutlined />
        </button>
        <img
          v-if="itemUrl(lightboxItem)"
          :src="itemUrl(lightboxItem)"
          :alt="lightboxItem.name"
          class="lb-img"
          @error="onImgError($event, lightboxItem)"
        >
        <button
          type="button"
          class="lb-btn lb-next"
          :title="$t('media.next_image')"
          @click="lbNext"
        >
          <RightOutlined />
        </button>
        <div class="lb-meta">
          <span class="lb-name">{{ lightboxItem.name }}</span>
          <span class="lb-count">{{ lightboxIndex + 1 }} / {{ lightboxList.length }}</span>
        </div>
        <button
          type="button"
          class="lb-close"
          :title="$t('common.close')"
          :aria-label="$t('common.close')"
          @click="lightboxOpen = false"
        >
          ✕
        </button>
      </div>
    </Modal>

    <Modal
      v-model:open="showShare"
      :title="$t('common.share_link')"
      :width="520"
      :footer="null"
    >
      <div class="share-row">
        <Input
          :value="shareUrl"
          read-only
        />
        <Button @click="copyShareUrl">
          {{ $t('common.copy') }}
        </Button>
      </div>
      <div
        v-if="shareExpires"
        class="share-expires"
      >
        {{ $t('common.valid_until_time', { time: shareExpires }) }}
      </div>
    </Modal>

    <Modal
      v-model:open="showPreview"
      :title="previewItem?.name"
      :width="'90vw'"
      :style="{ maxWidth: '1200px' }"
      :footer="null"
      @cancel="closePreview"
    >
      <div
        v-if="previewItem"
        class="preview-shell"
        :data-pdf-pages="previewPdfSummary?.pages"
      >
        <file-viewer
          v-if="showPreviewViewer"
          :url="previewFile ? undefined : previewUrl"
          :file="previewFile || undefined"
          :options="previewOptions"
        />
        <EmptyState
          v-else-if="previewFailed"
          :description="$t('errors.failed_to_load_preview')"
        />
        <div
          v-else
          class="preview-loading"
        >
          <Spin />
        </div>
      </div>
    </Modal>
    <Modal
      v-model:open="showUpload"
      :title="$t('media.upload_file')"
      :width="720"
      :footer="null"
      destroy-on-close
    >
      <div class="upload-container">
        <Upload
          :file-list="uploadFileList"
          :multiple="true"
          :custom-request="handleUploadRequest"
          drag
          style="width: 100%"
        >
          <p class="ant-upload-drag-icon">
            <CloudUploadOutlined />
          </p>
          <p class="ant-upload-text">
            {{ $t('media.drag_files_here_or_click_to_select') }}
          </p>
          <p class="ant-upload-hint">
            {{ $t('media.multi_file_upload_supported_up_to_50mb_per_file') }}
          </p>
        </Upload>
        
        <div
          v-if="uploadingFiles.size > 0"
          class="upload-progress-list"
        >
          <h4 style="margin: 16px 0 8px; font-size: var(--fs-base);">
            {{ $t('common.upload_progress') }}
          </h4>
          <div 
            v-for="[fileId, state] in uploadingFiles" 
            :key="fileId"
            class="upload-item"
          >
            <div class="upload-item-header">
              <span class="upload-filename">{{ state.name || fileId }}</span>
              <span 
                class="upload-status" 
                :class="state.status"
              >
                {{ state.status === 'uploading' ? `${state.progress}%` : 
                  state.status === 'success' ? $t('common.done_2') : 
                  `✗ ${state.error}` }}
              </span>
            </div>
            <Progress 
              v-if="state.status === 'uploading'"
              :percent="state.progress" 
              :stroke-color="state.progress < 30 ? 'var(--error)' : state.progress < 70 ? 'var(--warning)' : 'var(--success)'"
              size="small"
            />
            <div
              v-else-if="state.status === 'error'"
              class="upload-error-detail"
            >
              {{ state.error }}
            </div>
          </div>
          
          <div
            class="upload-actions"
            style="margin-top: 12px; display: flex; gap: 8px; justify-content: flex-end;"
          >
            <Button
              size="small"
              @click="clearCompletedUploads"
            >
              {{ $t('common.clear_completed') }}
            </Button>
            <Button
              size="small"
              type="primary"
              @click="retryFailedUploads"
            >
              {{ $t('errors.retry_failed') }}
            </Button>
          </div>
        </div>
      </div>
    </Modal>

    <Modal
      v-model:open="showKbModal"
      :title="$t('knowledge.add_to_knowledge_base')"
      :width="400"
      :footer="null"
    >
      <p>{{ $t('common.selected') }} <strong>{{ selectedIds.size }}</strong> {{ $t('media.files') }}</p>
      <Select
        v-model:value="selectedKbId"
        :options="kbOptions"
        :placeholder="$t('knowledge.please_select_a_knowledge_base')"
        show-search
        style="width: 100%; margin-top: 12px"
      />
      <div class="modal-footer">
        <Button @click="showKbModal = false">
          {{ $t('common.cancel') }}
        </Button>
        <Button
          type="primary"
          :loading="uploadingToKb"
          :disabled="!selectedKbId"
          @click="uploadToKnowledgeBase"
        >
          {{ $t('common.start_upload') }}
        </Button>
      </div>
    </Modal>

    <Modal
      v-model:open="showBatchMove"
      :title="$t('common.batch_move_to')"
      :width="400"
      :confirm-loading="batchMoving"
      @ok="submitBatchMove"
    >
      <p>{{ $t('common.will_move') }} <strong>{{ selectedIds.size }}</strong> {{ $t('common.selected_items') }}</p>
      <div class="move-tree">
        <Tree
          :tree-data="[{ key: '', title: $t('common.root_directory'), children: moveTreeData }]"
          :default-expand-all="false"
          :selected-keys="batchMoveParentId ? [batchMoveParentId] : ['']"
          @select="(keys: any[]) => { if (keys.length) batchMoveParentId = String(keys[0]) }"
        />
      </div>
    </Modal>

    <Modal
      v-model:open="showBatchRename"
      :title="$t('common.batch_rename')"
      :width="520"
      :confirm-loading="batchRenaming"
      @ok="submitBatchRename"
    >
      <p>{{ $t('common.will_be') }} <strong>{{ selectedIds.size }}</strong> {{ $t('media.files_with_the_following_rules') }}</p>
      <div style="margin-top: 16px; display: flex; flex-direction: column; gap: 12px;">
        <div>
          <label style="display: block; margin-bottom: 4px; font-size: var(--fs-sm); color: var(--text-muted);">{{ $t('common.prefix') }}</label>
          <Input
            v-model:value="renamePrefix"
            :placeholder="$t('common.e_g_project_a')"
          />
        </div>
        <div>
          <label style="display: block; margin-bottom: 4px; font-size: var(--fs-sm); color: var(--text-muted);">{{ $t('common.suffix') }}</label>
          <Input
            v-model:value="renameSuffix"
            :placeholder="$t('common.e_g_v2')"
          />
        </div>
        <div>
          <label style="display: block; margin-bottom: 4px; font-size: var(--fs-sm); color: var(--text-muted);">{{ $t('common.find_text') }}</label>
          <Input
            v-model:value="renameFindText"
            :placeholder="$t('common.text_to_replace_regex_supported')"
          />
        </div>
        <div>
          <label style="display: block; margin-bottom: 4px; font-size: var(--fs-sm); color: var(--text-muted);">{{ $t('common.replace_with') }}</label>
          <Input
            v-model:value="renameReplaceText"
            :placeholder="$t('common.replaced_text')"
          />
        </div>
      </div>
      <div style="margin-top: 12px; padding: 8px; background: var(--bg-secondary); border-radius: var(--radius-sm); font-size: var(--fs-sm); color: var(--text-tertiary);">
        <strong>{{ $t('common.example') }}</strong>{{ $t('media.original_report_pdf_prefix_2024_suffix_final_2024_report_final_pdf') }}
      </div>
    </Modal>

    <Modal
      v-model:open="showBatchTags"
      :title="$t('common.batch_add_tags')"
      :width="400"
      :confirm-loading="batchTagging"
      @ok="submitBatchTags"
    >
      <p>{{ $t('common.will_be') }} <strong>{{ selectedIds.size }}</strong> {{ $t('media.files_tagged') }}</p>
      <div style="margin-top: 16px;">
        <Input
          v-model:value="batchTagInput"
          :placeholder="$t('common.enter_tag_name_and_press_enter_to_confirm')"
          @press-enter="submitBatchTags"
        />
      </div>
      <div style="margin-top: 8px; font-size: var(--fs-sm); color: var(--text-tertiary);">
        {{ $t('media.tip_if_the_file_already_has_this_tag_it_will_be_skipped_automatically') }}
      </div>
    </Modal>
  </div>
</template>

<style scoped>
.thumb-error {
  position: absolute;
  inset: auto 4px 4px 4px;
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 6px;
  padding: 2px 6px;
  font-size: var(--fs-xs);
  line-height: 16px;
  color: var(--scrim-text, var(--text-inverse));
  background: var(--bg-overlay);
  border-radius: 4px;
  pointer-events: auto;
}
.thumb-retry {
  padding: 0 4px;
  font-size: var(--fs-xs);
  color: inherit;
  background: transparent;
  border: 1px solid currentColor;
  border-radius: 3px;
  cursor: pointer;
}
.detail-error {
  color: var(--color-warning);
}
.media-page { padding: 72px 24px 16px; display: flex; flex-direction: column; gap: 12px; height: 100%; overflow: hidden; }
.media-toolbar { display: flex; align-items: center; gap: 12px; flex-wrap: wrap; }
.breadcrumb { display: flex; align-items: center; gap: 4px; min-width: 0; }
.crumb {
 font-size: var(--fs-base); color: var(--text-secondary); cursor: pointer; white-space: nowrap;
  transition: color var(--dur-fast) ease, background-color var(--dur-fast) ease, border-color var(--dur-fast) ease;
}
.crumb:hover { color: var(--primary); }
.crumb.active { color: var(--text-primary); font-weight: var(--fw-semibold); cursor: default; }
.crumb-sep { margin-inline-start: 4px; color: var(--text-muted); }
.toolbar-actions { margin-inline-start: auto; display: flex; gap: 8px; align-items: center; flex-wrap: wrap; }
.file-grid { display: grid; grid-template-columns: repeat(auto-fill, minmax(140px, 1fr)); gap: 12px; overflow-y: auto; padding-bottom: 24px; }
.file-card { box-shadow: inset 0 0 0 var(--hairline-width) var(--border-card); border-radius: var(--radius-lg); background: var(--bg-card); padding: 10px; cursor: pointer; transition: box-shadow var(--dur-fast), transform var(--dur-fast); display: flex; flex-direction: column; gap: 6px; }
.file-card:hover { box-shadow: inset 0 0 0 var(--hairline-width) var(--primary), var(--shadow-md); transform: translateY(-2px); }
.file-card:focus-visible,
.lb-btn:focus-visible,
.lb-close:focus-visible {
  outline: var(--focus-ring-width) solid var(--focus-ring-color);
  outline-offset: var(--focus-ring-offset);
}
.file-card.selected { box-shadow: inset 0 0 0 2px var(--primary); background: var(--primary-bg); }
.card-thumb { height: 84px; display: flex; align-items: center; justify-content: center; border-radius: var(--radius-md); background: var(--bg-secondary); overflow: hidden; }
.card-thumb img { max-width: 100%; max-height: 100%; object-fit: cover; }
.thumb-icon { font-size: var(--fs-5xl); color: var(--text-tertiary); }
.thumb-icon.folder { color: var(--primary); }
.card-name { font-size: var(--fs-sm); color: var(--text-primary); display: flex; min-width: 0; }
.card-name-head { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.card-name-tail { flex: none; }
.card-meta { font-size: var(--fs-xs); color: var(--text-muted); font-variant-numeric: tabular-nums; }
.pagination-bar { display: flex; justify-content: flex-end; padding-top: 8px; border-top: var(--hairline-width) solid var(--border); }
:deep(.row-selected) { background: var(--primary-bg) !important; }
.batch-bar { position: sticky; top: 0; z-index: var(--z-sticky); display: flex; align-items: center; gap: 12px; padding: 8px 12px; background: var(--bg-card); border: var(--hairline-width) solid var(--primary); border-radius: var(--radius-md); box-shadow: var(--shadow-md); }
.batch-count { font-size: var(--fs-sm); color: var(--text-primary); }
.card-check { position: absolute; top: 6px; left: 6px; }
.file-card { position: relative; }
.detail-thumb { height: 160px; display: flex; align-items: center; justify-content: center; background: var(--bg-secondary); border-radius: var(--radius-lg); margin-bottom: 16px; overflow: hidden; }
.detail-thumb img { max-width: 100%; max-height: 100%; object-fit: contain; }
.detail-info { display: flex; flex-direction: column; gap: 8px; margin-bottom: 16px; }
.detail-row { display: flex; justify-content: space-between; gap: 12px; font-size: var(--fs-sm); }
.detail-row .label { color: var(--text-muted); flex-shrink: 0; }
.url-text { word-break: break-all; color: var(--text-secondary); }
.detail-actions { display: flex; flex-direction: column; gap: 8px; }
.share-row { display: flex; gap: 8px; }
.share-expires { margin-top: 8px; font-size: var(--fs-sm); color: var(--text-muted); }
.preview-shell { height: 75vh; min-height: 400px; border-radius: var(--radius-sm); overflow: hidden; }
.media-total { margin-inline-start: auto; font-size: var(--fs-sm); color: var(--text-tertiary); white-space: nowrap; }
.tag-list { display: flex; flex-wrap: wrap; gap: 4px; margin-top: 4px; }
.no-tags { font-size: var(--fs-sm); color: var(--text-muted); }
.tag-add { margin-top: 6px; }
.move-tree { max-height: 320px; overflow-y: auto; border: var(--hairline-width) solid var(--border); border-radius: var(--radius-lg); padding: 8px; }
.folder-hint { margin-top: 8px; font-size: var(--fs-sm); color: var(--text-tertiary); }
.lightbox { position: relative; display: flex; align-items: center; justify-content: center; min-height: 60vh; }
.lb-img { max-width: 82%; max-height: 72vh; object-fit: contain; border-radius: var(--radius-lg); box-shadow: var(--shadow-lg); }
.lb-btn {
 position: absolute; top: 50%; transform: translateY(-50%); width: 40px; height: 40px; border: var(--hairline-width) solid var(--border); border-radius: 50%; background: var(--bg-card); color: var(--text-primary); cursor: pointer; display: inline-flex; align-items: center; justify-content: center; box-shadow: var(--shadow-md); 
  transition: color var(--dur-fast) ease, background-color var(--dur-fast) ease, border-color var(--dur-fast) ease;
}
.lb-prev { left: 8px; }
.lb-next { right: 8px; }
.lb-btn:hover { color: var(--primary); border-color: var(--primary); }
.lb-meta { position: absolute; bottom: 8px; left: 50%; transform: translateX(-50%); display: flex; align-items: center; gap: 10px; padding: 4px 12px; border-radius: var(--radius-full); background: var(--bg-overlay); color: var(--on-solid); font-size: var(--fs-sm); }
.lb-name { max-width: 40vw; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.lb-count { color: var(--on-viewer-strong); }
.lb-close {
 position: absolute; top: 8px; right: 8px; width: 30px; height: 30px; border: none; border-radius: 50%; background: var(--bg-overlay); color: var(--on-solid); cursor: pointer; 
  transition: color var(--dur-fast) ease, background-color var(--dur-fast) ease, border-color var(--dur-fast) ease;
}
.lb-close:hover { background: var(--bg-overlay); }
@media (max-width: 768px) {
  .media-page { padding: 12px; height: auto; min-height: 100%; overflow: visible; }
  .file-grid { grid-template-columns: repeat(auto-fill, minmax(110px, 1fr)); gap: 8px; overflow: visible; padding-bottom: 16px; }
  :deep(.ant-drawer-content-wrapper) { width: 100vw !important; }
  .toolbar-actions { margin-inline-start: 0; width: 100%; }
  .toolbar-actions :deep(.ant-input-affix-wrapper) { width: 100% !important; }
  .toolbar-actions :deep(.ant-select) { width: 100% !important; min-width: 0; }
  .toolbar-actions :deep(.ant-segmented) { width: 100%; }
  .toolbar-actions :deep(.ant-segmented-group) { width: 100%; display: flex; }
  .toolbar-actions :deep(.ant-segmented-item) { flex: 1; text-align: center; }
  .batch-bar { position: fixed; left: 12px; right: 12px; bottom: 12px; top: auto; flex-wrap: wrap; }
  .media-total { margin-inline-start: 0; }
}
.modal-footer { display: flex; justify-content: flex-end; gap: 8px; margin-top: 16px; }

.drop-overlay {
  position: fixed;
  inset: 0;
  z-index: var(--z-modal, 1000);
  display: flex;
  align-items: center;
  justify-content: center;
  pointer-events: none;
  background: color-mix(in srgb, var(--bg-primary) 72%, transparent);
  border: 2px dashed var(--primary);
  border-radius: var(--radius-lg);
}
.drop-overlay-card {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 8px;
  padding: 28px 36px;
  border-radius: var(--radius-xl);
  background: var(--bg-card);
  box-shadow: var(--shadow-lg);
  text-align: center;
}
.drop-overlay-icon { font-size: 40px; color: var(--primary); }
.drop-overlay-title { font-size: var(--fs-lg); font-weight: var(--fw-semibold); color: var(--text-primary); }
.drop-overlay-hint { font-size: var(--fs-sm); color: var(--text-tertiary); }

.upload-container { display: flex; flex-direction: column; gap: 12px; }
.upload-progress-list { max-height: 400px; overflow-y: auto; }
.upload-item { 
  padding: 10px; 
  margin-bottom: 8px; 
  border: var(--hairline-width) solid var(--border);
  border-radius: var(--radius-md); 
  background: var(--bg-secondary);
}
.upload-item-header { 
  display: flex; 
  justify-content: space-between; 
  align-items: center; 
  margin-bottom: 6px; 
}
.upload-filename { 
  font-size: var(--fs-sm);
  color: var(--text-primary); 
  white-space: nowrap; 
  overflow: hidden; 
  text-overflow: ellipsis; 
  max-width: 70%;
}
.upload-status { 
  font-size: var(--fs-sm);
  font-weight: var(--fw-medium);
}
.upload-status.uploading { color: var(--primary); }
.upload-status.success { color: var(--success); }
.upload-status.error { color: var(--error); }
.upload-error-detail { 
  margin-top: 6px; 
  font-size: var(--fs-sm);
  color: var(--error); 
  padding: 4px 8px; 
  background: var(--error-bg); 
  border-radius: var(--radius-sm);
}
.upload-actions { 
  margin-top: 12px; 
  display: flex; 
  gap: 8px; 
  justify-content: flex-end; 
}
</style>
