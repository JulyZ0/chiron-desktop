<template>
  <Modal
    v-model:visible="modalVisible"
    :title="$t('knowledge.document_preview')"
    :footer="null"
    :style="{ maxWidth: '800px' }"
    :destroy-on-close="true"
    @cancel="close"
  >
    <Spin :spinning="loading">
      <div class="doc-preview">
        <div class="doc-meta">
          <span class="doc-name">{{ document?.name || $t('knowledge.unknown_document') }}</span>
          <span class="doc-type">{{ document?.file_type?.toUpperCase() }}</span>
          <span
            v-if="document?.file_size_bytes"
            class="doc-size"
          >{{ formatSize(document.file_size_bytes) }}</span>
          <Tag
            :color="docStatusColor"
            class="doc-status"
          >
            {{ document?.status }}
          </Tag>
        </div>

        <div
          v-if="content"
          class="doc-content"
        >
          <div class="content-header">
            <span class="content-label">{{ $t('knowledge.document_content_preview') }}</span>
            <span class="content-chunks">{{ $t('knowledge.n_pages', { n: pageCount }) }}</span>
          </div>
          <p
            v-if="truncated"
            class="content-truncated"
          >
            {{ $t('knowledge.preview_truncated_note', { n: content.length }) }}
          </p>
          <pre class="content-body">{{ content }}</pre>
          <div
            v-if="!eof || moreError"
            class="content-more"
          >
            <p
              v-if="moreError"
              class="content-more-error"
            >
              {{ moreError }}
            </p>
            <button
              type="button"
              class="content-more-btn"
              :disabled="loadingMore"
              @click="loadMore"
            >
              {{ $t('knowledge.load_more') }}
            </button>
            <span
              v-if="loadingMore"
              class="content-more-loading"
            >…</span>
          </div>
        </div>

        <EmptyState
          v-else-if="!loading"
          size="list"
          :description="$t('common.no_content_preview_yet')"
          :hint="note || $t('errors.the_document_may_be_processing_or_its_format_is_not_previewable_yet')"
        />

        <Alert
          v-if="error"
          type="error"
          :message="error"
          closable
          style="margin-top: 12px"
        />
      </div>
    </Spin>
  </Modal>
</template>

<script setup lang="ts">
import { ref, watch, computed } from 'vue'
import { Modal, Spin, Tag, Alert } from 'ant-design-vue'
import EmptyState from './common/EmptyState.vue'
import { previewDocument } from '../api/knowledge'
import { useI18n } from 'vue-i18n'
import { createKeyedGuard } from '../utils/staleGuard'

const { t } = useI18n()

interface Document {
  id: string
  name: string
  file_type: string
  file_size_bytes: number
  preview_truncated?: boolean
  status: string
  page_count?: number
  content?: string
  offset?: number
  next_offset?: number
  eof?: boolean
  total_chars?: number
  preview_note?: string
}

const props = withDefaults(defineProps<{
  visible: boolean
  documentId: string | null
  kbId: string
}>(), {
  visible: false,
  documentId: null,
})

const emit = defineEmits<{
  (e: 'update:visible', v: boolean): void
}>()

const modalVisible = computed({
  get: () => props.visible,
  set: (val: boolean) => emit('update:visible', val),
})

const loading = ref(false)
const content = ref('')
const note = ref('')
const truncated = ref(false)
const error = ref('')
const document = ref<Document | null>(null)
const pageCount = ref(0)

const PAGE_SIZE = 5000
const nextOffset = ref(0)
const eof = ref(true)
const loadingMore = ref(false)
const moreError = ref('')

const docStatusColor = computed(() => {
  const s = document.value?.status
  if (s === 'completed') return 'success'
  if (s === 'processing') return 'processing'
  if (s === 'error') return 'error'
  return 'default'
})

const previewGuard = createKeyedGuard(() => `${props.kbId}\u0000${props.documentId}`)

watch(
  () => [props.visible, props.documentId] as const,
  async ([visible, documentId]) => {
    if (visible && documentId) {
      await loadPreview()
    }
  },
  { immediate: true },
)


function errorMessage(e: unknown, fallback: string = t('errors.failed_to_load_preview')): string {
  const data = (e as { response?: { data?: { detail?: unknown; error?: unknown } } }).response?.data
  const detail = typeof data?.detail === 'string' ? data.detail : ''
  const summary = typeof data?.error === 'string' ? data.error : ''
  return detail || summary || fallback
}

function resetPaging(): void {
  content.value = ''
  nextOffset.value = 0
  eof.value = true
  loadingMore.value = false
  moreError.value = ''
  truncated.value = false
}

function applyPage(data: Document, append: boolean): void {
  const chunk = typeof data.content === 'string' ? data.content : ''
  content.value = append ? content.value + chunk : chunk
  const next = Number(data.next_offset)
  nextOffset.value = Number.isFinite(next) ? next : content.value.length
  eof.value = typeof data.eof === 'boolean' ? data.eof : true
  truncated.value = Boolean(data.preview_truncated)
}

async function loadPreview() {
  if (!props.documentId) return
  const ticket = previewGuard.ticket(`${props.kbId}\u0000${props.documentId}`)
  loading.value = true
  resetPaging()
  note.value = ''
  error.value = ''

  try {
    const data = await previewDocument(props.kbId, props.documentId, {
      offset: 0,
      limit: PAGE_SIZE,
    })
    if (!previewGuard.isValid(ticket)) return
    document.value = data
    applyPage(data, false)
    note.value = data.preview_note || ''
    pageCount.value = data.page_count || 0
  } catch (e) {
    if (!previewGuard.isValid(ticket)) return
    error.value = errorMessage(e)
  } finally {
    if (previewGuard.isValid(ticket)) loading.value = false
  }
}

async function loadMore() {
  if (!props.documentId || loadingMore.value) return
  const ticket = previewGuard.ticket(`${props.kbId}\u0000${props.documentId}`)
  loadingMore.value = true
  moreError.value = ''

  try {
    const data = await previewDocument(props.kbId, props.documentId, {
      offset: nextOffset.value,
      limit: PAGE_SIZE,
    })
    if (!previewGuard.isValid(ticket)) return
    applyPage(data, true)
    if (data.preview_note) note.value = data.preview_note
  } catch (e) {
    if (!previewGuard.isValid(ticket)) return
    moreError.value = errorMessage(e, t('knowledge.load_more_failed'))
  } finally {
    if (previewGuard.isValid(ticket)) loadingMore.value = false
  }
}

function close() {
  resetPaging()
  note.value = ''
  error.value = ''
  emit('update:visible', false)
}

function formatSize(bytes: number): string {
  if (!bytes) return '0 B'
  const k = 1024
  const sizes = ['B', 'KB', 'MB', 'GB']
  const i = Math.floor(Math.log(bytes) / Math.log(k))
  return parseFloat((bytes / Math.pow(k, i)).toFixed(1)) + ' ' + sizes[i]
}
</script>

<style scoped>
.doc-preview {
  padding: 4px 0;
}
.doc-meta {
  display: flex;
  align-items: center;
  gap: 10px;
  margin-bottom: 16px;
  flex-wrap: wrap;
}
.doc-name {
  font-weight: var(--fw-semibold);
  font-size: var(--fs-md);
  color: var(--text-primary);
}
.doc-type {
  padding: 2px 8px;
  font-size: var(--fs-xs);
  font-weight: var(--fw-semibold);
  background: var(--bg-secondary);
  border-radius: var(--radius-sm);
  color: var(--text-secondary);
}
.doc-size {
  font-size: var(--fs-sm);
  color: var(--text-tertiary);
}
.doc-content {
  border: var(--hairline-width) solid var(--border-card);
  border-radius: var(--radius-lg);
  overflow: hidden;
}
.content-header {
  display: flex;
  justify-content: space-between;
  align-items: center;
  padding: 10px 14px;
  background: var(--bg-secondary);
  border-bottom: var(--hairline-width) solid var(--border-card);
  font-size: var(--fs-sm);
}
.content-label {
  font-weight: var(--fw-medium);
  color: var(--text-primary);
}
.content-chunks {
  color: var(--text-tertiary);
  font-size: var(--fs-sm);
}
.content-truncated {
  margin: 6px 0 0;
  font-size: var(--fs-sm);
  color: var(--text-secondary, #8a8f98);
}

.content-body {
  margin: 0;
  padding: 14px;
  font-size: var(--fs-sm);
  line-height: 1.6;
  color: var(--text-primary);
  white-space: pre-wrap;
  word-break: break-word;
  max-height: 400px;
  overflow-y: auto;
  background: var(--bg-card);
}
.content-more {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 8px;
  padding: 10px 14px;
  border-block-start: var(--hairline-width) solid var(--border-card);
  background: var(--bg-secondary);
}
.content-more-error {
  margin: 0;
  font-size: var(--fs-sm);
  color: var(--color-danger, var(--text-secondary));
}
.content-more-btn {
  padding: 4px 14px;
  font-size: var(--fs-sm);
  font-weight: var(--fw-medium);
  color: var(--text-primary);
  background: var(--bg-card);
  border: var(--hairline-width) solid var(--border-card);
  border-radius: var(--radius-sm);
  cursor: pointer;
}
.content-more-btn:hover:not(:disabled) {
  border-color: var(--color-primary, var(--border-card));
}
.content-more-btn:disabled {
  cursor: progress;
  opacity: 0.6;
}
.content-more-loading {
  font-size: var(--fs-sm);
  color: var(--text-tertiary);
}
</style>