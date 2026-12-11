<script setup lang="ts">
import { copyTextOrThrow } from '../../utils/clipboard'
import MarkdownIt from 'markdown-it'
import DOMPurify from 'dompurify'
import 'katex/dist/katex.min.css'
import 'highlight.js/styles/github.css'
import texmath from 'markdown-it-texmath'
import katex from 'katex'
import { computed, ref, watch, onMounted, onUpdated, onBeforeUnmount } from 'vue'
import { Input } from 'ant-design-vue'
import { notify } from '../../utils/notify'
import { fileTypeBadge, splitFileName, type SplitName } from '../../utils/fileName'
import { CopyOutlined, CheckOutlined, EditOutlined, ReloadOutlined, LikeOutlined, DislikeOutlined, LikeFilled, DislikeFilled, CommentOutlined, BarChartOutlined, HistoryOutlined } from '@ant-design/icons-vue'
import ReasoningBlock from './ReasoningBlock.vue'
import { inkIndexFor, nextBaseChars, revealSlice } from './ink'
import ToolCallCard from './ToolCallCard.vue'
import ToolResultBlock from './ToolResultBlock.vue'
import { renderMermaidBlocks } from './mermaidRenderer'
import { highlightCodeBlocks } from './codeHighlighter'
import { isLikelyProjectPath } from './pathLink'
import { revealInWorkbench } from '../workbench/useWorkbench'
import { openLightboxFrom, openLightboxFromList } from '../common/lightboxTransition'
import type { ChatItem, ToolCallItem, ToolResultItem, TextItem, ChatAttachment } from './chat-types'
import { formatSize } from './chat-types'
import { resolveMediaUrl } from '../../api'
import { sanitizeAttachmentUrl } from '../../utils/safeAttachmentUrl'
import { useRouter } from 'vue-router'
import { buildKbCitationLink, kbCitationLabel, kbCitationViews, normalizeKbCitations, type KbCitationView } from '../../utils/kbCitation'

import { useI18n } from 'vue-i18n'
const { t } = useI18n()

const ATTACHMENT_URL_POLICY = {
  selfOrigin: typeof window !== 'undefined' ? window.location?.origin : '',
  trustedOrigins: String(import.meta.env.VITE_MEDIA_TRUSTED_ORIGINS || '')
    .split(',')
    .map(o => o.trim())
    .filter(Boolean),
}
const props = withDefaults(defineProps<{
  item: ChatItem
  anchorKey?: number
  highlighted?: boolean
  sessionId?: string
  projectId?: string
  entering?: boolean
  canOpenSubagent?: boolean
  showKnowledgeBadge?: boolean
  canRewind?: boolean
}>(), {
  showKnowledgeBadge: true,
})

const msgTextRef = ref<HTMLElement | null>(null)

const contentText = computed(() => ('content' in props.item ? props.item.content : '') || '')
const inkBaseChars = ref(0)
watch(contentText, (now, before) => {
  inkBaseChars.value = nextBaseChars(before, now)
})
const reveal = computed(() => revealSlice(contentText.value, inkBaseChars.value))
function inkIndex(i: number): number {
  return inkIndexFor(i)
}

const waitSeconds = computed(() => {
  const it = props.item
  if (!('errorCode' in it) || it.errorCode !== 'session_busy') return 0
  const sec = 'errorRetryAfterSec' in it ? Number(it.errorRetryAfterSec || 0) : 0
  return sec > 0 ? Math.ceil(sec) : 0
})

const kbBadgeText = computed(() => {
  const it = props.item
  if (it.kind !== 'knowledge') return ''
  if (it.errors.length) {
    return t('knowledge.badge_error', { kb: it.queried, errors: it.errors.length })
  }
  if (it.zeroHit) return t('knowledge.badge_zero_hit', { kb: it.queried })
  return t('knowledge.badge_retrieval', { kb: it.queried, hits: it.hits })
})

const kbBadgeTitle = computed(() => {
  const it = props.item
  if (it.kind !== 'knowledge') return ''
  const lines = [kbBadgeText.value]
  if (it.kbIds.length) lines.push(`kb: ${it.kbIds.join(', ')}`)
  if (it.citations) lines.push(`citations: ${it.citations}`)
  for (const err of it.errors) lines.push(`${err.kbId} · ${err.category}`)
  return lines.join('\n')
})

const canRetry = computed(() => {
  const it = props.item
  if (!('errorRetryable' in it)) return true
  return it.errorRetryable !== false
})

const waitLeft = ref(0)
let waitTimer: ReturnType<typeof setInterval> | null = null
function stopWaitTimer() {
  if (waitTimer) { clearInterval(waitTimer); waitTimer = null }
}
watch(
  waitSeconds,
  (sec) => {
    stopWaitTimer()
    waitLeft.value = sec
    if (sec <= 0) return
    waitTimer = setInterval(() => {
      waitLeft.value = Math.max(0, waitLeft.value - 1)
      if (waitLeft.value === 0) stopWaitTimer()
    }, 1000)
  },
  { immediate: true },
)
const waitLabel = computed(() => {
  const s = waitLeft.value
  if (s <= 0) return ''
  return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, '0')}`
})

const emit = defineEmits<{
  (e: 'retry-from', itemId: string, text: string): void
  (e: 'regenerate', itemId: string): void
  (e: 'continue', itemId: string): void
  (e: 'retry-failed', itemId: string): void
  (e: 'quote', text: string): void
  (e: 'repair-session', itemId: string): void
  (e: 'open-subagent', runId: string): void
  (e: 'rewind-to', messageId: string): void
}>()

const router = useRouter()

interface SourceChip {
  key: string
  kind: 'kb' | 'workflow' | 'agent' | 'trace'
  label: string
  title: string
  go: () => void
}

const sourceChips = computed<SourceChip[]>(() => {
  if (props.item.kind !== 'text' || props.item.role !== 'assistant') return []
  const meta: Record<string, unknown> = props.item.metadata || {}
  const chips: SourceChip[] = []
  const kbId = typeof meta.kb_id === 'string' && meta.kb_id ? meta.kb_id : ''
  if (kbId) {
    chips.push({
      key: 'kb', kind: 'kb', label: t('knowledge.knowledge_base'),
      title: t('knowledge.source_knowledge_base_id_click_to_open', { id: kbId }),
      go: () => router.push(`/knowledge/${encodeURIComponent(kbId)}`),
    })
  }
  const wfId = typeof meta.workflow_id === 'string' && meta.workflow_id ? meta.workflow_id : ''
  if (wfId) {
    chips.push({
      key: 'workflow', kind: 'workflow', label: t('workflow.workflow'),
      title: t('workflow.source_workflow_id_click_to_open', { id: wfId }),
      go: () => router.push({ path: '/workflow', query: { id: wfId } }),
    })
  }
  const agentId = typeof meta.agent_id === 'string' && meta.agent_id ? meta.agent_id : ''
  if (agentId) {
    chips.push({
      key: 'agent', kind: 'agent', label: 'Agent',
      title: t('agent.source_agent_id_click_to_open', { id: agentId }),
      go: () => router.push('/agents'),
    })
  }
  const traceId = typeof meta.trace_id === 'string' && meta.trace_id ? meta.trace_id : ''
  if (traceId) {
    chips.push({
      key: 'trace', kind: 'trace', label: t('common.trace_2'),
      title: t('common.trace_id_click_to_copy', { id: traceId }),
      go: () => {
        copyTextOrThrow(traceId)
          .then(() => notify.success(t('common.trace_id_copied')))
          .catch(() => notify.error(t('errors.copy_failed')))
      },
    })
  }
  return chips
})

const kbCitations = computed<KbCitationView[]>(() => {
  if (props.item.kind !== 'text' || props.item.role !== 'assistant') return []
  const meta: Record<string, unknown> = props.item.metadata || {}
  return kbCitationViews(meta.kb_citations)
})

function openKbCitation(to: string) {
  if (to) void router.push(to)
}

const attachmentResolved = ref<Record<string, string>>({})

const attachmentNameParts = computed<Record<string, SplitName>>(() => {
  const out: Record<string, SplitName> = {}
  if (props.item.kind !== 'text') return out
  for (const att of props.item.attachments ?? []) out[att.id] = splitFileName(att.name)
  return out
})

function attName(id: string): SplitName {
  return attachmentNameParts.value[id] ?? { head: '', tail: '' }
}

function attachmentUrl(att: ChatAttachment): string {
  return sanitizeAttachmentUrl(attachmentResolved.value[att.id] || att.url, ATTACHMENT_URL_POLICY)
}

async function resolveAttachmentUrls() {
  const item = props.item
  if (item.kind !== 'text' || !item.attachments?.length) return
  const targets = item.attachments.filter(a => a.url?.startsWith('/media/') && !attachmentResolved.value[a.id])
  if (!targets.length) return
  const results = await Promise.all(targets.map(async a => {
    const url = await resolveMediaUrl({ id: a.id, file_url: a.url })
    return [a.id, url] as const
  }))
  for (const [id, url] of results) {
    if (url) attachmentResolved.value[id] = url
  }
}

const attachmentUnwatch = watch(() => props.item, () => { void resolveAttachmentUrls() }, { immediate: true, deep: true })

onBeforeUnmount(() => {
  attachmentUnwatch()
  if (copiedTimer) clearTimeout(copiedTimer)
  stopWaitTimer()
})

function onAttachmentImgError(att: ChatAttachment) {
  if (attachmentResolved.value[att.id] && attachmentResolved.value[att.id] !== att.url) {
    attachmentResolved.value[att.id] = ''
  }
}

const timeLabel = computed(() => {
  if (props.item.time) return props.item.time
  const now = new Date()
  return `${now.getHours().toString().padStart(2, '0')}:${now.getMinutes().toString().padStart(2, '0')}`
})

const copied = ref(false)
let copiedTimer: ReturnType<typeof setTimeout> | null = null

async function copyMessage() {
  if (props.item.kind !== 'text') return
  try {
    await copyTextOrThrow(props.item.content)
    copied.value = true
    if (copiedTimer) clearTimeout(copiedTimer)
    copiedTimer = setTimeout(() => { copied.value = false }, 2500)
  } catch {
    notify.error(t('errors.copy_failed'))
  }
}

const editing = ref(false)
const editDraft = ref('')
const editInputRef = ref()

function startEdit() {
  if (props.item.kind !== 'text' || props.item.role !== 'user') return
  editDraft.value = props.item.content
  editing.value = true
  requestAnimationFrame(() => editInputRef.value?.focus?.())
}

function cancelEdit() {
  editing.value = false
  editDraft.value = ''
}

function confirmEdit() {
  if (props.item.kind !== 'text') return
  const text = editDraft.value.trim()
  if (!text) return
  editing.value = false
  emit('retry-from', props.item.id!, text)
}

function regenerate() {
  if (props.item.kind !== 'text' || props.item.role !== 'assistant') return
  emit('regenerate', props.item.id!)
}

function retryFailed() {
  if (props.item.kind !== 'text') return
  emit('retry-failed', props.item.id!)
}

function goBilling() {
  router.push('/billing')
}

const COLLAPSE_THRESHOLD = 2000
const collapsed = ref(true)
const isLongMessage = computed(() => {
  if (props.item.kind !== 'text' || props.item.role !== 'assistant') return false
  return props.item.content.length > COLLAPSE_THRESHOLD
})
const displayContent = computed(() => (props.item.kind === 'text' ? props.item.content : ''))

const feedback = ref<'up' | 'down' | null>(null)
function setFeedback(dir: 'up' | 'down') {
  feedback.value = feedback.value === dir ? null : dir
  if (feedback.value) notify.success(feedback.value === 'up' ? t('common.thanks_for_the_upvote') : t('common.your_feedback_has_been_recorded'))
}

const md = new MarkdownIt({ html: false, linkify: true, breaks: true })
md.use(texmath, { engine: katex, delimiters: 'dollars', katexOptions: { throwOnError: false, output: 'html' } })
const ICON_COPY = '<svg viewBox="0 0 16 16" width="12" height="12" aria-hidden="true" focusable="false"><path d="M6 2.75h5.25A1.75 1.75 0 0 1 13 4.5V10" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round"/><rect x="3" y="5.5" width="7.5" height="9" rx="1.75" fill="none" stroke="currentColor" stroke-width="1.5"/></svg>'
const ICON_CHECK = '<svg viewBox="0 0 16 16" width="12" height="12" aria-hidden="true" focusable="false"><path d="M3.2 8.6 6.4 11.8 12.8 5" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"/></svg>'
const copyTimers = new WeakMap<HTMLElement, ReturnType<typeof setTimeout>>()

md.renderer.rules.link_open = (tokens, idx, options, _env, self) => {
  const token = tokens[idx]
  const href = (token?.attrGet?.('href') as string | null) || ''
  if (/^https?:\/\//i.test(href)) {
    token.attrSet('target', '_blank')
    token.attrSet('rel', 'noopener noreferrer')
  }
  return self.renderToken(tokens, idx, options)
}
md.renderer.rules.fence = (tokens, idx) => {
  const token = tokens[idx]
  const lang = (token.info || '').trim().toLowerCase()
  const code = token.content
  if (lang === 'mermaid') {
    return `<div class="mermaid" data-code="${encodeURIComponent(code)}">${md.utils.escapeHtml(code)}</div>`
  }
  const safeLang = md.utils.escapeHtml(lang || 'code')
  const encoded = encodeURIComponent(code)
  const lineCount = code.replace(/\n$/, '').split('\n').length
  const collapsible = lineCount > CODE_COLLAPSE_LINES
  const header = `<div class="code-block-header"><span class="code-lang">${safeLang}</span><span class="code-lines">${t('common.n_lines', { n: lineCount })}</span><button class="code-copy-btn" type="button" data-code="${encoded}">${ICON_COPY}<span class="code-copy-label">${t('common.copy')}</span></button></div>`
  const body = `<pre><code class="language-${safeLang}" data-lang="${safeLang}">${md.utils.escapeHtml(code)}</code></pre>`
  const toggle = collapsible
    ? `<button class="code-expand-btn" type="button" data-lines="${lineCount}">${t('common.expand_all_n_lines_total', { n: lineCount })}</button>`
    : ''
  return `<div class="code-block-wrapper"${collapsible ? ' data-collapsed="1"' : ''}>${header}${body}${toggle}</div>`
}

const CODE_COLLAPSE_LINES = 28

md.renderer.rules.code_inline = (tokens, idx) => {
  const text = tokens[idx]?.content || ''
  const safe = md.utils.escapeHtml(text)
  if (!isLikelyProjectPath(text)) return `<code>${safe}</code>`
  return `<code class="msg-path" data-path="${md.utils.escapeHtml(text)}">${safe}</code>`
}

md.renderer.rules.image = (tokens, idx) => {
  const token = tokens[idx]
  const src = md.utils.escapeHtml(token.attrGet('src') || '')
  const alt = md.utils.escapeHtml(token.content || '')
  return `<img src="${src}" alt="${alt}" loading="lazy" decoding="async" />`
}

function renderMarkdown(src: string): string {
  const hit = mdCache.get(src)
  if (hit !== undefined) {
    // LRU touch: keep hot messages at the tail of the eviction order.
    mdCache.delete(src)
    mdCache.set(src, hit)
    return hit
  }
  let out: string
  try {
    out = DOMPurify.sanitize(md.render(src), {
      ALLOWED_TAGS: ['p', 'br', 'strong', 'em', 'code', 'pre', 'ul', 'ol', 'li', 'a', 'blockquote', 'h1', 'h2', 'h3', 'h4', 'h5', 'h6', 'span', 'div', 'table', 'thead', 'tbody', 'tr', 'th', 'td', 'hr', 'del', 'sup', 'sub', 'img', 'button'],
      ALLOWED_ATTR: ['href', 'target', 'rel', 'class', 'src', 'alt', 'loading', 'decoding', 'data-code'],
      ALLOW_DATA_ATTR: true,
      ADD_ATTR: ['target'],
      FORBID_TAGS: ['style', 'script', 'iframe', 'object', 'embed', 'form', 'input', 'textarea', 'select', 'marquee', 'link', 'meta'],
      FORBID_ATTR: ['style', 'onerror', 'onload', 'onclick', 'onmouseover', 'onfocus', 'onblur', 'onchange', 'onsubmit', 'onreset', 'onkeydown', 'onkeyup', 'onkeypress'],
    })
  } catch {
    out = md.utils.escapeHtml(src)
  }
  if (mdCache.size >= MD_CACHE_MAX) {
    const firstKey = mdCache.keys().next().value
    if (firstKey !== undefined) mdCache.delete(firstKey)
  }
  mdCache.set(src, out)
  return out
}

const mdCache = new Map<string, string>()
const MD_CACHE_MAX = 300

const LARGE_MESSAGE_CHARS = 30000
const renderedHtml = ref('')
const pendingLargeRender = ref(false)
let renderToken = 0

const isStreaming = computed(
  () => props.item.kind === 'text' && Boolean((props.item as TextItem).streaming),
)

function scheduleRender() {
  const src = displayContent.value
  const token = ++renderToken

  if (isStreaming.value) {
    pendingLargeRender.value = false
    return
  }

  if (!src) {
    renderedHtml.value = ''
    pendingLargeRender.value = false
    return
  }

  const cached = mdCache.get(src)
  if (cached !== undefined) {
    renderedHtml.value = cached
    pendingLargeRender.value = false
    return
  }

  if (src.length <= LARGE_MESSAGE_CHARS) {
    renderedHtml.value = renderMarkdown(src)
    pendingLargeRender.value = false
    return
  }

  pendingLargeRender.value = true
  const run = () => {
    if (token !== renderToken) return
    renderedHtml.value = renderMarkdown(src)
    pendingLargeRender.value = false
  }
  if (typeof requestIdleCallback === 'function') requestIdleCallback(run, { timeout: 400 })
  else setTimeout(run, 0)
}

watch([displayContent, isStreaming], scheduleRender, { immediate: true })

function handleMsgClick(e: MouseEvent) {
  const target = e.target as HTMLElement
  const toggle = target.closest('.code-expand-btn') as HTMLElement | null
  if (toggle) {
    const box = toggle.closest('.code-block-wrapper') as HTMLElement | null
    if (box) {
      const collapsed = box.dataset.collapsed === '1'
      box.dataset.collapsed = collapsed ? '0' : '1'
      const lines = toggle.dataset.lines || ''
      toggle.textContent = collapsed ? t('common.collapse_n_lines_total', { n: lines }) : t('common.expand_all_n_lines_total', { n: lines })
    }
    return
  }
  const btn = target.closest('.code-copy-btn') as HTMLElement | null
  if (btn) {
    const code = decodeURIComponent(btn.dataset.code || '')
    if (!code) return
    copyTextOrThrow(code).then(() => {
      const prev = copyTimers.get(btn)
      if (prev) clearTimeout(prev)
      btn.classList.add('copied')
      btn.innerHTML = `${ICON_CHECK}<span class="code-copy-label">${t('common.copied_2')}</span>`
      copyTimers.set(btn, setTimeout(() => {
        btn.classList.remove('copied')
        btn.innerHTML = `${ICON_COPY}<span class="code-copy-label">${t('common.copy')}</span>`
        copyTimers.delete(btn)
      }, 2500))
    }).catch(() => { })
    return
  }
  const pathEl = target.closest('.msg-path') as HTMLElement | null
  if (pathEl?.dataset.path) {
    if (props.projectId) revealInWorkbench(pathEl.dataset.path)
    return
  }
  const img = target.closest('img') as HTMLImageElement | null
  if (img?.src) {
    const scope = img.closest('.msg-text') ?? img.closest('.msg-row')
    const all = scope ? Array.from(scope.querySelectorAll('img')).filter(i => !!i.src) : []
    const at = all.indexOf(img)
    void openLightboxFromList(
      img,
      all.length > 1 ? all.map(i => ({ src: i.src, alt: i.alt })) : [{ src: img.src, alt: img.alt }],
      at > 0 ? at : 0,
    )
  }
}

function handleMsgKeydown(e: KeyboardEvent) {
  if (e.key !== 'Enter' && e.key !== ' ') return
  const pathEl = (e.target as HTMLElement | null)?.closest?.('.msg-path') as HTMLElement | null
  if (!pathEl?.dataset.path) return
  e.preventDefault()
  if (props.projectId) revealInWorkbench(pathEl.dataset.path)
}

function openAttachment(att: ChatAttachment, e: MouseEvent) {
  const el = e.currentTarget as HTMLElement
  const all = (props.item.kind === 'text' ? props.item.attachments : undefined)?.filter(a => a.isImage) ?? []
  const images = all.map(a => ({ src: attachmentUrl(a), alt: a.name }))
  const at = all.findIndex(a => a.id === att.id)
  if (images.length > 1) void openLightboxFromList(el, images, at > 0 ? at : 0)
  else void openLightboxFrom(el, { src: attachmentUrl(att), alt: att.name })
}

function enhanceContent() {
  const host = msgTextRef.value
  if (!host) return
  if (props.item.kind !== 'text' || (props.item as TextItem).streaming) return
  const dark = document.documentElement.classList.contains('dark')
  void renderMermaidBlocks(host, { dark })
  void highlightCodeBlocks(host)
  applyPathLinks(host)
}

function applyPathLinks(host: HTMLElement) {
  const clickable = Boolean(props.projectId)
  for (const el of Array.from(host.querySelectorAll<HTMLElement>('.msg-path'))) {
    if (clickable) {
      el.setAttribute('role', 'link')
      el.setAttribute('tabindex', '0')
    } else {
      el.removeAttribute('role')
      el.removeAttribute('tabindex')
    }
  }
}

onMounted(enhanceContent)
onUpdated(enhanceContent)

watch(
  () => props.projectId,
  () => {
    const host = msgTextRef.value
    if (host) applyPathLinks(host)
  },
)
</script>

<template>
  <div
    v-if="item.kind === 'text'"
    v-bind="$attrs"
    class="msg-row"
    :class="[item.role, { streaming: item.streaming, highlighted: highlighted, 'msg-error': (item as TextItem).error, 'msg-enter': entering }]"
    :data-chat-anchor-key="anchorKey"
    data-time-hover-root
    data-click-delegate
    @click="handleMsgClick"
    @keydown="handleMsgKeydown"
  >
    <div
      class="msg-content"
      :aria-live="item.streaming ? 'polite' : 'off'"
      :aria-busy="item.streaming"
    >
      <div
        v-if="editing"
        class="msg-edit"
      >
        <Input.TextArea
          ref="editInputRef"
          v-model:value="editDraft"
          :auto-size="{ minRows: 1, maxRows: 8 }"
          class="edit-textarea"
          @keydown.enter.exact.prevent="confirmEdit"
          @keydown.esc.prevent="cancelEdit"
        />
        <div class="edit-actions">
          <button
            class="edit-btn cancel"
            type="button"
            @click="cancelEdit"
          >
            {{ $t('common.cancel') }}
          </button>
          <button
            class="edit-btn save"
            type="button"
            @click="confirmEdit"
          >
            {{ $t('common.save_and_send') }}
          </button>
        </div>
      </div>
      <template v-else>
        <div
          v-if="item.streaming"
          class="msg-text streaming-text"
        >
          <template v-if="reveal.tail.length">
            <span v-if="reveal.prefix">{{ reveal.prefix }}</span>
            <span
              v-for="(ch, i) in reveal.tail"
              :key="`${inkBaseChars}-${i}`"
              class="ink"
              :style="{ '--i': inkIndex(i) }"
            >{{ ch }}</span>
          </template>
          <template v-else>{{ item.content }}</template>
        </div>
        <div
          v-else-if="pendingLargeRender"
          class="msg-text streaming-text"
          :class="{ collapsed: isLongMessage && collapsed }"
        >
          {{ displayContent }}
        </div>
        <div
          v-else
          ref="msgTextRef"
          class="msg-text"
          :class="{ collapsed: isLongMessage && collapsed }"
          v-html="renderedHtml"
        />
        <button
          v-if="isLongMessage"
          class="collapse-toggle btn-sm"
          type="button"
          @click.stop="collapsed = !collapsed"
        >
          {{ collapsed ? $t('common.expand_all') : $t('common.collapse') }}
        </button>
        <div
          v-if="(item as TextItem).attachments?.length"
          class="msg-attachments"
        >
          <template
            v-for="att in (item as TextItem).attachments"
            :key="att.id"
          >
            <img
              v-if="att.isImage"
              :src="attachmentUrl(att)"
              :alt="att.name"
              class="msg-attachment-img"
              loading="lazy"
              @error="onAttachmentImgError(att)"
              @click.stop="openAttachment(att, $event)"
            >
            <div
              v-else-if="att.isAudio"
              class="msg-attachment-audio"
            >
              <audio
                :src="attachmentUrl(att)"
                controls
                preload="metadata"
                class="msg-audio-player"
              >
                {{ $t('media.your_browser_does_not_support_audio_playback') }}
              </audio>
              <span class="att-audio-name">{{ att.name }}</span>
            </div>
            <a
              v-else
              :href="attachmentUrl(att)"
              :download="att.name"
              :title="att.name"
              class="msg-attachment-file"
            >
              <span class="file-type-badge">{{ fileTypeBadge(att.name) }}</span>
              <span class="att-name">
                <span class="att-name-head">{{ attName(att.id).head }}</span><span class="att-name-tail">{{ attName(att.id).tail }}</span>
              </span>
              <span class="att-size">{{ formatSize(att.size) }}</span>
            </a>
          </template>
        </div>
        <div
          v-if="item.role === 'user' && ((item as TextItem).source === 'subagent_followup' || (item as TextItem).source === 'job_followup')"
          class="followup-badge"
        >
          {{ (item as TextItem).source === 'job_followup'
            ? $t('workflow.job_finished_main_agent_auto_continues')
            : $t('workflow.subtask_complete_main_agent_auto_summarizes') }}
        </div>
        <div
          v-if="item.kind === 'text' && item.role === 'user' && (item as TextItem).source === 'superagent_takeover'"
          class="takeover-badge"
        >
          {{ $t('workflow.superagent_takeover_prompt') }}
        </div>
        <div
          v-if="item.kind === 'text' && item.role === 'assistant' && (item as TextItem).origin === 'superagent_takeover'"
          class="takeover-badge"
        >
          {{ $t('workflow.superagent_takeover_turn') }}
        </div>
        <div
          v-if="item.kind === 'text' && item.role === 'user' && (item as TextItem).source === 'watchdog'"
          class="watchdog-badge"
        >
          {{ $t('workflow.watchdog_nudge_prompt') }}
        </div>
        <div
          v-if="item.kind === 'text' && item.role === 'user' && (item as TextItem).source === 'goal_enforce'"
          class="takeover-badge"
        >
          {{ $t('workflow.goal_enforce_title') }}
        </div>
        <div
          v-if="item.role === 'assistant' && sourceChips.length"
          class="source-chips"
        >
          <a
            v-for="chip in sourceChips"
            :key="chip.key"
            class="source-chip"
            :class="chip.kind"
            :title="chip.title"
            href="#"
            @click.prevent="chip.go()"
          >
            {{ chip.label }}
          </a>
        </div>
        <div
          v-if="item.role === 'assistant' && kbCitations.length"
          class="kb-citations"
        >
          <span class="kb-citations-title">{{ $t('knowledge.citations') }}</span>
          <template
            v-for="c in kbCitations"
            :key="c.key"
          >
            <a
              v-if="c.to"
              class="kb-citation"
              :href="c.to"
              :title="c.snippet || c.label"
              @click.prevent="openKbCitation(c.to)"
            >{{ c.label }}</a>
            <span
              v-else
              class="kb-citation static"
              :title="c.snippet || c.label"
            >{{ c.label }}</span>
          </template>
        </div>
        <div
          v-if="(item as TextItem).error"
          class="msg-error-banner"
        >
          <span class="error-text">{{ $t('errors.send_failed_msg', { msg: (item as TextItem).errorMsg || $t('errors.network_error_2') }) }}</span>
          <button
            v-if="(item as TextItem).errorCode === 'session_busy'"
            class="retry-btn"
            type="button"
            @click.stop="emit('repair-session', String((item as TextItem).id || ''))"
          >
            {{ $t('errors.session_busy_repair') }}
          </button>
          <span
            v-if="waitLabel"
            class="repair-hint"
          >{{ $t('errors.session_busy_auto_recover_in', { time: waitLabel }) }}</span>
          <button
            v-if="(item as TextItem).errorCode === 'quota_exceeded'"
            class="retry-btn"
            type="button"
            @click.stop="goBilling"
          >
            <BarChartOutlined /> {{ $t('errors.quota_exceeded_action') }}
          </button>
          <button
            v-if="canRetry"
            class="retry-btn"
            type="button"
            @click.stop="retryFailed"
          >
            <ReloadOutlined /> {{ $t('common.retry') }}
          </button>
        </div>
        <div
          class="msg-actions"
          :class="item.role"
        >
          <span class="msg-time tnum">{{ timeLabel }}</span>
          <button
            class="msg-action"
            :class="{ copied }"
            type="button"
            :title="copied ? $t('common.copied_2') : $t('common.copy')"
            @click.stop="copyMessage"
          >
            <CheckOutlined v-if="copied" />
            <CopyOutlined v-else />
          </button>
          <button
            v-if="!item.streaming"
            class="msg-action"
            type="button"
            :title="$t('common.quote_to_input_box')"
            @click.stop="emit('quote', (item as TextItem).content || '')"
          >
            <CommentOutlined />
          </button>
          <button
            v-if="item.role === 'user' && !item.streaming && !(item as TextItem).error"
            class="msg-action"
            type="button"
            :title="$t('common.edit_and_resend')"
            @click.stop="startEdit"
          >
            <EditOutlined />
          </button>
          <button
            v-if="canRewind && item.role === 'user' && !item.streaming && !(item as TextItem).error && item.messageId"
            class="msg-action"
            type="button"
            :title="$t('chat.rewind_to_here')"
            @click.stop="emit('rewind-to', item.messageId!)"
          >
            <HistoryOutlined />
          </button>
          <button
            v-if="item.role === 'assistant' && !item.streaming && !(item as TextItem).error && !(item as TextItem).stopped"
            class="msg-action"
            type="button"
            :title="$t('common.regenerate')"
            @click.stop="regenerate"
          >
            <ReloadOutlined />
          </button>
          <button
            v-if="item.role === 'assistant' && (item as TextItem).stopped"
            class="msg-action continue-btn"
            type="button"
            :title="$t('common.continue_generating')"
            @click.stop="emit('continue', item.id!)"
          >
            <ReloadOutlined /> {{ $t('common.continue') }}
          </button>
          <template v-if="item.role === 'assistant' && !item.streaming && !(item as TextItem).error">
            <button
              class="msg-action"
              type="button"
              :class="{ active: feedback === 'up' }"
              :title="feedback === 'up' ? $t('common.cancel_upvote') : $t('common.upvote')"
              @click.stop="setFeedback('up')"
            >
              <LikeFilled
                v-if="feedback === 'up'"
                class="action-pop"
              />
              <LikeOutlined v-else />
            </button>
            <button
              class="msg-action"
              type="button"
              :class="{ active: feedback === 'down' }"
              :title="feedback === 'down' ? $t('common.cancel_downvote') : $t('common.downvote')"
              @click.stop="setFeedback('down')"
            >
              <DislikeFilled
                v-if="feedback === 'down'"
                class="action-pop action-pop-down"
              />
              <DislikeOutlined v-else />
            </button>
          </template>
        </div>
      </template>
    </div>
  </div>

  <ReasoningBlock
    v-else-if="item.kind === 'reasoning'"
    :content="item.content"
    :streaming="item.streaming"
  />
  <ToolCallCard
    v-else-if="item.kind === 'tool_call'"
    :item="item as ToolCallItem"
  />
  <ToolResultBlock
    v-else-if="item.kind === 'tool_result'"
    :item="item as ToolResultItem"
    :session-id="props.sessionId"
    :can-open-subagent="props.canOpenSubagent"
    @open-subagent="(runId: string) => emit('open-subagent', runId)"
  />
  <div
    v-else-if="item.kind === 'date_divider'"
    v-bind="$attrs"
    class="date-divider"
  >
    <span class="date-divider-line" /><span class="date-divider-text">{{ item.content }}</span><span class="date-divider-line" />
  </div>

  <div
    v-else-if="item.kind === 'turn_stats'"
    v-bind="$attrs"
    class="turn-stats"
  >
    <span
      v-if="item.inputTokens || item.outputTokens || item.durationSec"
      class="tnum"
    >
      <template v-if="item.durationSec">{{ $t('common.elapsed_n_s', { n: item.durationSec }) }} </template>
      tokens: {{ item.inputTokens }} in / {{ item.outputTokens }} out
    </span>
  </div>

  <div
    v-else-if="item.kind === 'knowledge' && showKnowledgeBadge"
    v-bind="$attrs"
    class="kb-badge-row"
  >
    <span
      class="kb-badge"
      :class="{ 'zero-hit': item.zeroHit, error: item.errors.length }"
      role="status"
      :title="kbBadgeTitle"
    >
      <span class="kb-badge-icon" aria-hidden="true">{{ item.errors.length ? '⚠' : '📚' }}</span>
      <span class="kb-badge-text">{{ kbBadgeText }}</span>
    </span>
    <span v-if="item.zeroHit" class="kb-badge-hint">{{ $t('knowledge.badge_zero_hit_hint') }}</span>
    <span v-else-if="item.errors.length" class="kb-badge-hint">
      {{ item.errors[0].category }}：{{ item.errors[0].message }}
    </span>
  </div>

  <div
    v-else-if="item.kind === 'notice'"
    v-bind="$attrs"
    class="notice-row"
    :class="item.tone"
    role="status"
  >
    <span class="notice-icon" aria-hidden="true">{{ item.tone === 'warning' ? '⚠' : 'ℹ' }}</span>
    <div class="notice-body">
      <span class="notice-text">{{ item.noticeKey ? $t(item.noticeKey, item.noticeParams || {}) : item.content }}</span>
      <ul v-if="item.unverified?.length" class="notice-unverified">
        <li v-for="target in item.unverified" :key="target">{{ target }}</li>
      </ul>
    </div>
  </div>
</template>

<style scoped>
.msg-row { padding: var(--chat-msg-gap, 6px) 0; max-width: min(var(--chat-content-width), 92%); margin: 0 auto; }
.notice-row {
  display: flex; align-items: flex-start; gap: 6px;
  max-width: min(var(--chat-content-width), 92%); margin: 6px auto;
  padding: 8px 12px; border-radius: var(--sig-radius-card, 8px);
  font-size: var(--fs-sm); line-height: 1.5;
  border: var(--hairline-width) solid var(--warning-border, var(--border-color));
  background: var(--warning-bg, var(--bg-secondary));
  color: var(--text-secondary, var(--text-primary));
}
.notice-row.info {
  border-color: var(--primary-border, var(--border-color));
  background: var(--primary-bg, var(--bg-secondary));
}
.notice-icon { flex: none; }
.notice-body { display: flex; flex-direction: column; gap: 4px; min-width: 0; }
.notice-unverified {
  margin: 0; padding-inline-start: 16px;
  font-family: var(--font-mono, ui-monospace, monospace);
  font-size: var(--fs-xs);
  word-break: break-all;
}
.notice-unverified li { margin: 2px 0; }
.kb-badge-row {
  display: flex; align-items: center; flex-wrap: wrap; gap: 6px;
  max-width: min(var(--chat-content-width), 92%); margin: 2px auto 4px;
  font-size: var(--fs-xs); line-height: 1.5;
  color: var(--text-tertiary, var(--text-secondary));
}
.kb-badge {
  display: inline-flex; align-items: center; gap: 4px;
  padding: 1px 8px; border-radius: 999px;
  border: var(--hairline-width) solid var(--border-color, var(--border));
  background: var(--bg-secondary);
  cursor: default;
}
.kb-badge.zero-hit {
  border-color: var(--warning-border, var(--border-color));
  background: var(--warning-bg, var(--bg-secondary));
}
.kb-badge.error {
  border-color: var(--danger-border, var(--warning-border, var(--border-color)));
  color: var(--danger, var(--text-secondary));
}
.kb-badge-icon { flex: none; font-size: var(--fs-xs); }
.kb-badge-hint { color: var(--text-tertiary, var(--text-secondary)); }
.msg-row.user { display: flex; justify-content: flex-end; }
.msg-row.user { padding-top: calc(var(--chat-msg-gap, 6px) * 2); }
.msg-row.msg-enter { animation: cdsMsgEnter var(--dur-slow) var(--ease-out); }
.msg-row.user.msg-enter {
  animation-name: cdsUserBubbleEnter;
  will-change: filter, transform, opacity;
}
@keyframes cdsMsgEnter {
  from { opacity: 0; transform: translateY(10px); }
  to { opacity: 1; transform: none; }
}
@keyframes cdsUserBubbleEnter {
  from { opacity: 0; transform: scale(0.92) translateY(6px); filter: blur(4px); }
  to { opacity: 1; transform: none; filter: blur(0); }
}
.msg-row.highlighted { background: var(--primary-bg); border-radius: var(--sig-radius-card); animation: trajectoryFlash var(--dur-slow) ease-out; }
@keyframes trajectoryFlash { 0% { background: var(--primary-bg); } 100% { background: transparent; } }
.msg-content { min-width: 0; }
.msg-text { font-size: var(--chat-text-size, 16px); line-height: var(--chat-text-leading, 1.75); color: var(--text-primary);
  text-wrap: pretty;
  overflow-wrap: anywhere;
}
.streaming-text { white-space: pre-wrap; word-break: break-word; }
.msg-text.collapsed {
  max-height: 300px;
  overflow: hidden;
  mask-image: linear-gradient(to bottom, black calc(100% - 3rem), transparent);
  -webkit-mask-image: linear-gradient(to bottom, black calc(100% - 3rem), transparent);
}
.ink {
  animation: inkIn var(--dur-ink) var(--ease-out) both;
  animation-delay: calc(var(--i, 0) * var(--dur-ink-stagger));
}
@keyframes inkIn {
  from { opacity: 0.35; }
  to { opacity: 1; }
}
.msg-text :is(svg, img) { vertical-align: -0.125em; }
@media (prefers-reduced-motion: reduce) {
  .ink { animation: none; }
  .action-pop { animation: none; }
}
.repair-hint {
  display: inline-flex; align-items: center; padding: 2px 8px;
  border-radius: var(--radius-full);
  background: var(--warning-bg); color: var(--warning);
  font-size: var(--fs-xs); font-variant-numeric: tabular-nums;
}
.streaming-text::after {
  content: '▍';
  display: inline-block;
  margin-inline-start: 2px;
  color: var(--primary);
  animation: streamCursor var(--dur-pulse) ease-in-out infinite;
}
@keyframes streamCursor { 0%, 100% { opacity: 1; } 50% { opacity: 0.2; } }
.date-divider { display: flex; align-items: center; gap: 12px; max-width: min(var(--chat-content-width), 92%); margin: 18px auto; padding: 0 20px; }
.date-divider-line { flex: 1; height: 1px; background: var(--border); opacity: 0.6; }
.date-divider-text { font-size: var(--fs-xs); color: var(--text-tertiary); white-space: nowrap; }
.msg-row.streaming.assistant .msg-text::after {
  content: ''; display: inline-block; width: 2px; height: 1em;
  margin-inline-start: 2px; vertical-align: -0.15em;
  background: var(--primary);
  animation: streamCursor var(--dur-pulse) step-end infinite;
}
@keyframes streamCursor { 0%, 100% { opacity: 1; } 50% { opacity: 0; } }
@media (prefers-reduced-motion: reduce) { .msg-row.streaming.assistant .msg-text::after { animation: none; } }
.msg-row.assistant .msg-text { padding: 2px 0; }
.msg-row.user .msg-text {
  display: inline-block; padding: 10px 16px;
  background: var(--bubble-user); color: var(--bubble-user-text);
  border-radius: var(--sig-radius-bubble); border-bottom-right-radius: var(--sig-radius-bubble-assistant); max-width: min(525px, 88%);
  line-height: calc(var(--chat-text-size, 16px) * 1.5);
  transition: box-shadow var(--dur-normal) ease;
}
.msg-row.user .msg-text:hover { box-shadow: var(--sig-shadow-hover); }
.turn-stats { max-width: min(var(--chat-content-width), 92%); margin: 0 auto; padding: 4px 0 10px; font-size: var(--fs-xs); color: var(--text-muted); text-align: end; }
.msg-text :deep(p) { margin: 16px 0; }
.msg-text :deep(p:first-child) { margin-top: 0; }
.msg-text :deep(h1) { font-size: var(--fs-3xl); line-height: 34px; font-weight: var(--fw-bold); margin: 32px 0 16px; }
.msg-text :deep(h2) { font-size: var(--fs-3xl); line-height: 32px; font-weight: var(--fw-bold); margin: 32px 0 16px; }
.msg-text :deep(h3) { font-size: var(--fs-2xl); line-height: 30px; font-weight: var(--fw-bold); margin: 32px 0 16px; }
.msg-text :deep(h4) { font-size: var(--fs-lg); line-height: 28px; font-weight: var(--fw-semibold); margin: 16px 0; }
.msg-text :deep(strong) { font-weight: var(--fw-semibold); }
.msg-text :deep(ul), .msg-text :deep(ol) { padding-inline-start: 24px; margin: 16px 0; }
.msg-text :deep(li) { margin: 4px 0; }
.msg-text :deep(blockquote) { margin: 16px 0; padding: 6px 12px; border-inline-start: 3px solid var(--primary); background: var(--bg-hover); border-radius: var(--sig-radius-button); }
.msg-text :deep(a) { color: var(--primary); text-decoration: none; }
.msg-text :deep(a:hover) { text-decoration: underline; }
.msg-text :deep(table) { border-collapse: collapse; margin: 16px 0; display: block; width: max-content; min-width: 100%; max-width: 100%; overflow-x: auto; -webkit-overflow-scrolling: touch; }
.msg-text :deep(th), .msg-text :deep(td) { border: var(--hairline-width) solid var(--border); padding: 8px 12px; text-align: start; }
.msg-text :deep(th) { background: var(--bg-secondary); font-weight: var(--fw-semibold); }
.msg-text :deep(img) { max-width: 100%; border-radius: var(--sig-radius-code); }
.msg-text :deep(code) { font-family: var(--font-mono); font-size: 0.9em; background: var(--bg-secondary); padding: 2px 6px; border-radius: var(--sig-radius-button); }
.msg-text :deep(.msg-path) {
  cursor: pointer;
  text-decoration: underline;
  text-decoration-style: dotted;
  text-underline-offset: 2px;
}
.msg-text :deep(.msg-path:hover) { background: var(--bg-surface-hover); }
.msg-text :deep(.msg-path:focus-visible) {
  outline: var(--focus-ring-width) solid var(--focus-ring-color);
  outline-offset: var(--focus-ring-offset);
}
.msg-text :deep(.code-block-wrapper) { margin: 16px 0; background: var(--bg-code); border-radius: var(--sig-radius-code); overflow: hidden; }
.msg-text :deep(.code-block-header) { display: flex; justify-content: space-between; align-items: center; gap: 12px; padding: 9px 14px; background: var(--bg-secondary); }
.msg-text :deep(.code-lang) { font-family: var(--font-mono); font-size: var(--fs-xs); line-height: 18px; color: var(--text-primary); }
.msg-text :deep(.code-lines) { flex: 1; min-width: 0; font-size: var(--fs-xs); color: var(--text-tertiary); font-variant-numeric: tabular-nums; }
.msg-text :deep(.code-copy-btn) { display: inline-flex; align-items: center; gap: 4px; background: none; border: none; color: var(--text-tertiary); cursor: pointer; font-size: var(--fs-xs); padding: 0; }
.msg-text :deep(.code-copy-btn:hover) { color: var(--primary); }
.msg-text :deep(.code-copy-btn.copied) { color: var(--success); animation: cdsCheckDecay var(--dur-check-decay) linear; }
.msg-text :deep(.code-copy-btn svg) { flex: none; }
.msg-text :deep(.code-block-wrapper[data-collapsed='1'] pre) { max-height: 460px; overflow: hidden; }
.msg-text :deep(.code-block-wrapper[data-collapsed='1']) { position: relative; }
.msg-text :deep(.code-block-wrapper[data-collapsed='1'])::after {
  content: ''; position: absolute; left: 0; right: 0; bottom: 31px; height: 56px;
  background: linear-gradient(to bottom, transparent, var(--bg-code));
  pointer-events: none;
}
.msg-text :deep(.code-expand-btn) {
  display: block; width: 100%; padding: 6px;
  border: none; border-top: var(--hairline-width) solid var(--border-subtle);
  background: var(--bg-secondary); color: var(--text-secondary);
  font-size: var(--fs-xs); cursor: pointer;
}
.msg-text :deep(.code-expand-btn:hover) { color: var(--primary); }
.msg-text :deep(.code-expand-btn:focus-visible) { outline: 2px solid var(--primary); outline-offset: -2px; }
.msg-text :deep(pre) { margin: 0 !important; padding: 16px; overflow-x: auto; white-space: pre-wrap; word-break: break-all; }
.msg-text :deep(pre code) { background: none; padding: 0; font-size: 0.9em; color: var(--text-code); }
.msg-text :deep(.code-line) { display: flex; }
.msg-text :deep(.code-line-no) {
  flex: none; width: 2.6em; padding-inline-end: 12px;
  text-align: end; color: var(--text-tertiary); user-select: none;
}
.msg-text :deep(.code-line-body) { flex: 1; min-width: 0; white-space: pre-wrap; word-break: break-all; }
.msg-text :deep(.code-fold-body[data-fold-state='collapsed']) { display: none; }
.msg-text :deep(.code-fold-head) { cursor: pointer; }
.msg-text :deep(.code-fold-head:hover .code-line-no) { color: var(--text-secondary); }
.msg-text :deep(.code-fold-head .code-line-body)::after {
  content: ' … (' attr(data-fold-hidden) ')';
  color: var(--text-tertiary);
  font-style: italic;
  user-select: none;
}
.msg-text :deep(.code-fold-head[data-fold-open='1'] .code-line-body)::after { content: ''; }
.msg-text :deep(.mermaid) {
  margin: 16px 0; padding: 12px;
  background: var(--bg-code); border-radius: var(--sig-radius-code);
  font-family: var(--font-mono); font-size: var(--fs-xs); line-height: 1.6;
  white-space: pre-wrap; word-break: break-all; color: var(--text-secondary);
}
.msg-text :deep(.mermaid-diagram) { display: flex; justify-content: center; overflow-x: auto; background: none; padding: 8px; }
.msg-text :deep(.mermaid-diagram svg) { max-width: 100%; height: auto; }
.msg-text :deep(.mermaid-error) { border-inline-start: 3px solid var(--error); }
.msg-text :deep(.mermaid-error)::before {
  content: attr(data-error); display: block; margin-bottom: 6px;
  color: var(--error); font-family: var(--font-sans); font-size: var(--fs-xs);
}
.msg-actions { display: flex; align-items: center; gap: 10px; height: 28px; margin-top: 4px; }
.msg-actions.user { justify-content: flex-end; }
.msg-time { padding-inline-end: 6px; font-size: var(--fs-xs); color: var(--text-tertiary); opacity: 0; transition: opacity var(--dur-fast) ease; }
[data-time-hover-root]:hover .msg-time, [data-time-hover-root]:focus-within .msg-time { opacity: 1; }
.msg-action { display: inline-flex; align-items: center; justify-content: center; width: 28px; height: 28px; border: none; border-radius: 50%; background: transparent; color: var(--text-tertiary); cursor: pointer; opacity: 0; transition: opacity var(--dur-fast) ease, background var(--dur-fast) ease, transform var(--spring-bouncy); }
.msg-action:hover { background: var(--bg-hover); color: var(--text-primary); }
.msg-action.active { color: var(--primary); opacity: 1; }
.msg-action.continue-btn { width: auto; padding: 0 10px; border-radius: var(--sig-radius-button); background: var(--primary); color: var(--on-solid); font-size: var(--fs-xs); gap: 4px; opacity: 1; }
.msg-action.continue-btn:hover { opacity: 0.9; background: var(--primary); color: var(--on-solid); }
.msg-action.copied { color: var(--success); animation: cdsCheckDecay var(--dur-check-decay) linear; }
.msg-action.copied :deep(svg) { animation: cdsCheckDraw var(--dur-normal) var(--ease-out); }


.collapse-toggle { margin-top: 8px; background: var(--bg-card); color: var(--text-secondary); box-shadow: inset 0 0 0 var(--hairline-width) var(--border); transition: box-shadow var(--dur-fast) ease, color var(--dur-fast) ease; }
.collapse-toggle:hover { box-shadow: inset 0 0 0 var(--hairline-width) var(--primary); color: var(--primary); }
.collapse-toggle:active { transform: scale(0.97); }
.msg-action:active {
  transform: scale(0.86);
  transition-duration: var(--dur-instant);
  transition-timing-function: var(--ease-snap);
}
@keyframes action-pop {
  0% { transform: scale(1); }
  45% { transform: scale(1.18); }
  100% { transform: scale(1); }
}
@keyframes action-pop-down {
  0% { transform: scale(1); }
  45% { transform: scale(1.09); }
  100% { transform: scale(1); }
}
.action-pop { animation: action-pop var(--spring-bouncy); }
.action-pop-down { animation-name: action-pop-down; }
.retry-btn:active { transform: scale(0.96); }
.edit-btn:active { transform: scale(0.97); }
[data-time-hover-root]:hover .msg-action, [data-time-hover-root]:focus-within .msg-action { opacity: 1; }
@media (hover: none) { .msg-time, .msg-action { opacity: 1; } }
@media (max-width: 768px) {
  .msg-row { padding: 4px 0; }
  .source-chip { min-height: 28px; }
  .msg-actions { gap: 4px; height: 40px; }
  .msg-time { opacity: 1; font-size: var(--fs-xs); padding-inline-end: 4px; }
  .msg-action { width: 40px; height: 40px; opacity: 1; }
  .msg-action.continue-btn { width: auto; height: 40px; padding: 0 14px; border-radius: var(--sig-radius-bubble); }
  .msg-text :deep(pre) { white-space: pre; overflow-x: auto; -webkit-overflow-scrolling: touch; }
  .msg-text :deep(p) { margin: 10px 0; }
  .msg-text :deep(ul), .msg-text :deep(ol) { padding-inline-start: 20px; margin: 10px 0; }
  .msg-text :deep(h1) { font-size: var(--fs-2xl); line-height: 28px; margin: 20px 0 10px; }
  .msg-text :deep(h2) { font-size: var(--fs-xl); line-height: 26px; margin: 18px 0 10px; }
  .msg-text :deep(h3) { font-size: var(--fs-lg); line-height: 24px; margin: 14px 0 8px; }
  .msg-text :deep(blockquote) { margin: 10px 0; }
  .msg-attachment-img { max-width: min(200px, 70vw); }
  .retry-btn { min-height: 40px; }
}
@media (max-width: 576px) {
  .msg-text { font-size: var(--fs-md); line-height: 25px; }
  .msg-row.user .msg-text { padding: 8px 12px; line-height: 22px; }
  .msg-error-banner { flex-wrap: wrap; }
}

.msg-edit { display: flex; flex-direction: column; gap: 8px; max-width: min(525px, 100%); margin-inline-start: auto; }
.edit-textarea { border-radius: var(--sig-radius-card) !important; border-color: var(--primary) !important; }
.edit-textarea :deep(textarea) { font-size: var(--fs-lg) !important; line-height: 24px !important; }
.edit-actions { display: flex; justify-content: flex-end; gap: 8px; }
.edit-btn { padding: 4px 12px; border-radius: var(--sig-radius-button); font-size: var(--fs-xs); cursor: pointer; border: var(--hairline-width) solid var(--border); background: var(--bg-card); color: var(--text-secondary); transition: transform var(--dur-fast), opacity var(--dur-fast), color var(--dur-fast), background-color var(--dur-fast); }
.edit-btn.save { background: var(--primary); color: var(--on-solid); border-color: var(--primary); }
.edit-btn.save:hover { opacity: 0.9; }
.edit-btn.cancel:hover { color: var(--text-primary); background: var(--bg-hover); }

.msg-attachments { display: flex; flex-wrap: wrap; gap: 8px; margin-top: 8px; }
.msg-attachment-img { max-width: 200px; max-height: 200px; border-radius: var(--sig-radius-card); border: var(--hairline-width) solid var(--border); object-fit: cover; }
.msg-attachment-file { display: inline-flex; align-items: center; gap: 8px; padding: 8px 12px; border-radius: var(--sig-radius-card); box-shadow: inset 0 0 0 var(--hairline-width) var(--border); background: var(--bg-card); color: var(--text-secondary); text-decoration: none; font-size: var(--fs-sm); transition: box-shadow var(--dur-fast) ease, color var(--dur-fast) ease; }
.msg-attachment-file:hover { box-shadow: inset 0 0 0 var(--hairline-width) var(--primary); color: var(--primary); }
.msg-attachment-file .att-name { display: flex; min-width: 0; max-width: 180px; }
.msg-attachment-file .att-name-head { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.msg-attachment-file .att-name-tail { flex: none; white-space: nowrap; }
.msg-attachment-file .att-size { color: var(--text-tertiary); font-size: var(--fs-xs); }
.msg-attachment-audio { display: flex; flex-direction: column; gap: 4px; width: 100%; max-width: 300px; padding: 8px; border-radius: var(--sig-radius-card); border: var(--hairline-width) solid var(--border); background: var(--bg-card); }
.msg-audio-player { width: 100%; height: 40px; border-radius: var(--radius-sm); }
.msg-audio-player::-webkit-media-controls-panel { background: var(--bg-card); }
.att-audio-name { font-size: var(--fs-xs); color: var(--text-tertiary); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }

.source-chips { display: flex; flex-wrap: wrap; gap: 6px; margin-top: 8px; }
.kb-citations { display: flex; flex-wrap: wrap; align-items: center; gap: 6px; margin-top: 8px; }
.kb-citations-title { font-size: var(--fs-xs); color: var(--text-tertiary); }
.kb-citation {
  display: inline-flex; align-items: center;
  padding: 2px 10px; min-height: 24px;
  font-size: var(--fs-xs); line-height: 1.6;
  color: var(--text-secondary); background: var(--bg-code);
  border: var(--hairline-width) solid var(--border-subtle);
  border-radius: var(--sig-radius-button);
  text-decoration: none; cursor: pointer;
  max-width: 100%; overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
  transition: color var(--dur-fast) ease, background-color var(--dur-fast) ease, border-color var(--dur-fast) ease;
}
.kb-citation:hover { color: var(--primary); background: var(--primary-bg); border-color: var(--primary); }
.kb-citation.static { cursor: default; }
.kb-citation.static:hover { color: var(--text-secondary); background: var(--bg-code); border-color: var(--border-subtle); }
@media (max-width: 768px) {
  .kb-citation { min-height: 32px; padding: 4px 10px; }
}
.followup-badge {
  display: inline-flex; align-items: center; gap: 4px;
  margin-top: 6px; padding: 2px 8px; font-size: var(--fs-xs);
  color: var(--text-tertiary); background: var(--bg-code);
  border: var(--hairline-width) solid var(--border-subtle); border-radius: var(--sig-radius-button);
}
.takeover-badge {
  display: inline-flex; align-items: center; gap: 4px;
  margin-top: 6px; padding: 2px 8px; font-size: var(--fs-xs);
  color: var(--primary); background: var(--primary-bg);
  border: var(--hairline-width) solid var(--primary); border-radius: var(--sig-radius-button);
}
.watchdog-badge {
  display: inline-flex; align-items: center; gap: 4px;
  margin-top: 6px; padding: 2px 8px; font-size: var(--fs-xs);
  color: var(--warning); background: var(--warning-bg);
  border: var(--hairline-width) solid var(--warning); border-radius: var(--sig-radius-button);
}
.source-chip {
  display: inline-flex; align-items: center; gap: 4px;
  padding: 2px 10px; border-radius: var(--sig-radius-button);
  font-size: var(--fs-xs); line-height: 18px; text-decoration: none; cursor: pointer;
  background: var(--bg-secondary); color: var(--text-secondary);
  box-shadow: inset 0 0 0 var(--hairline-width) var(--border);
  transition: box-shadow var(--dur-fast) ease, color var(--dur-fast) ease, background var(--dur-fast) ease;
}
.source-chip:hover { box-shadow: inset 0 0 0 var(--hairline-width) var(--primary); color: var(--primary); background: var(--primary-bg); }
.source-chip.kb { background: var(--primary-bg); color: var(--primary); box-shadow: none; }
.source-chip.kb:hover { background: var(--primary); color: var(--on-solid); box-shadow: inset 0 0 0 var(--hairline-width) var(--primary); }
.source-chip.agent { background: var(--bg-hover); color: var(--text-primary); }
.source-chip.trace { background: var(--bg-card); color: var(--text-secondary); box-shadow: inset 0 0 0 var(--hairline-width) var(--border); font-family: var(--font-mono); font-size: var(--fs-xs); }
.source-chip.trace:hover { box-shadow: inset 0 0 0 var(--hairline-width) var(--primary); color: var(--primary); background: var(--primary-bg); }

.msg-row.msg-error .msg-text { opacity: 0.6; }
.msg-error-banner { display: flex; align-items: center; gap: 12px; margin-top: 8px; padding: 8px 12px; border-radius: var(--sig-radius-card); background: var(--error-bg); border: var(--hairline-width) solid var(--error); }
.msg-error-banner .error-text { font-size: var(--fs-sm); color: var(--error); flex: 1; }
.retry-btn { display: inline-flex; align-items: center; gap: 4px; padding: 4px 12px; border-radius: var(--sig-radius-button); border: var(--hairline-width) solid var(--error); background: transparent; color: var(--error); font-size: var(--fs-xs); cursor: pointer; transition: background var(--dur-fast) ease, color var(--dur-fast) ease; }
.retry-btn:hover { background: var(--error); color: var(--on-solid); }
</style>
