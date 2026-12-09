<script setup lang="ts">
import { copyTextOrThrow } from '../../utils/clipboard'
import { ref, watch, nextTick, computed, onErrorCaptured, onMounted, onUpdated, onBeforeUnmount } from 'vue'
import { ArrowDownOutlined } from '@ant-design/icons-vue'
import MessageItem from './MessageItem.vue'
import FoldHeader from './FoldHeader.vue'
import type { ChatItem, TextItem } from './chat-types'
import { throttleRaf } from './chat-types'
import { createTranscriptViewport } from './transcriptViewport'
import { captureAnchor, resolveRestoreOffset, type RowRect } from './transcriptAnchor'
import { createLedger } from './transcriptMeasurementLedger'
import {
  applyMeasurements,
  buildGeometry,
  computeWindowRange,
  coversViewport,
  toSegments,
  type WindowRange,
} from './transcriptWindow'
import {
  DEFAULT_RESIDENT_TAIL_TURNS,
  itemKey,
  projectTranscript,
  type FoldKey,
  type ProjectedRow,
  type TurnProjectionCache,
} from './transcriptProjection'
import { readFolds, writeFold } from './transcriptFolds'

import { useI18n } from 'vue-i18n'

const { t, locale } = useI18n()

const props = defineProps<{
  items: ChatItem[]
  loading: boolean
  focusIndex?: number | null
  focusToken?: number
  hasMore?: boolean
  loadingEarlier?: boolean
  earlierLoadFailed?: boolean
  initialLoading?: boolean
  measureRow?: (el: HTMLElement) => number
  viewportHeight?: number
  residentTailRows?: number
  residentTailTurns?: number
  sessionKey?: string
  projectId?: string
  canOpenSubagent?: boolean
  windowingMinRows?: number
}>()

const emit = defineEmits<{
  (e: 'load-earlier'): void
  (e: 'retry-from', itemId: string, text: string): void
  (e: 'regenerate', itemId: string): void
  (e: 'continue', itemId: string): void
  (e: 'retry-failed', itemId: string): void
  (e: 'quote-text', text: string): void
  (e: 'open-subagent', runId: string): void
  (e: 'rewind-to', messageId: string): void
}>()

const scrollRef = ref<HTMLDivElement | null>(null)
const stickToBottom = ref(true)
const highlightIndex = ref<number | null>(null)
const showBackToBottom = ref(false)
const unseenCount = ref(0)
const safeMode = ref(false)

const SCROLL_THRESHOLD = 120
const TOP_LOAD_THRESHOLD = 60
const DEFAULT_OVERSCAN_PX = 800
const DEFAULT_RESIDENT_TAIL_ROWS = 40
const RESIDENT_MAX_ROWS = 120
const DEFAULT_WINDOWING_MIN_ROWS = 150
const COVER_FAILURE_LIMIT = 2

const vp = createTranscriptViewport({ leaseMs: 1200, bottomThreshold: SCROLL_THRESHOLD })

const ledger = createLedger()
const measuredSizes = ref<ReadonlyMap<string, number>>(new Map())
const windowRange = ref<WindowRange>({ start: 0, end: 0, tailStart: 0, tailEnd: 0 })
const fullRender = ref(true)
let coverFailures = 0

const seenIds = new Set<string>(props.items.map(i => i.id).filter((x): x is string => !!x))
const SEEN_IDS_LIMIT = 4000
function trimSeenIds() {
  if (seenIds.size <= SEEN_IDS_LIMIT) return
  const drop = seenIds.size - SEEN_IDS_LIMIT
  let n = 0
  for (const id of seenIds) {
    seenIds.delete(id)
    if (++n >= drop) break
  }
}
trimSeenIds()
const enteringIds = ref<Set<string>>(new Set())
let enterTimer: ReturnType<typeof setTimeout> | null = null
function noteEnteringRows() {
  const fresh: string[] = []
  for (const it of props.items) {
    if (it.id && !seenIds.has(it.id)) fresh.push(it.id)
  }
  if (fresh.length === 0) return
  for (const id of fresh) seenIds.add(id)
  trimSeenIds()
  if (fresh.length > 3) return
  const next = new Set(enteringIds.value)
  for (const id of fresh) next.add(id)
  enteringIds.value = next
  if (enterTimer) clearTimeout(enterTimer)
  enterTimer = setTimeout(() => { enteringIds.value = new Set() }, 420)
}
watch(() => props.items.length, noteEnteringRows)
watch(() => props.items, noteEnteringRows)
onBeforeUnmount(() => {
  if (enterTimer) clearTimeout(enterTimer)
  railObserver?.disconnect()
  railObserver = null
})

function onUserInput() {
  vp.noteUserInput()
}

onErrorCaptured((err) => {
  if (!safeMode.value) {
    safeMode.value = true
    console.error(t('errors.messagelist_render_error_fell_back_to_full_static_render'), err)
  }
  return false
})

function isUserAnchor(item: ChatItem | undefined): boolean {
  return !!item && item.kind === 'text' && item.role === 'user'
}

const folds = ref<Map<FoldKey, boolean>>(readFolds(props.sessionKey ?? ''))
const projectionCache: TurnProjectionCache = new Map()
watch(() => props.sessionKey, key => {
  folds.value = readFolds(key ?? '')
  projectionCache.clear()
})
watch(locale, () => projectionCache.clear())

const projection = computed(() => projectTranscript({
  items: props.items,
  mode: 'grouped',
  folds: folds.value,
  residentTailTurns: props.residentTailTurns ?? DEFAULT_RESIDENT_TAIL_TURNS,
  cache: projectionCache,
  running: props.loading,
}))
const rows = computed(() => projection.value.rows)

const residentTailStart = computed(() => {
  const list = rows.value
  for (let i = 0; i < list.length; i++) if (list[i]?.resident) return i
  return Math.max(0, list.length - (props.residentTailRows ?? DEFAULT_RESIDENT_TAIL_ROWS))
})

async function toggleFold(fold: FoldKey) {
  const el = scrollRef.value
  const open = projection.value.folds.get(fold) ?? false
  const next = new Map(folds.value)
  next.set(fold, !open)
  projectionCache.clear()
  const anchor = el ? captureAnchor(collectRows(el)) : null
  folds.value = next
  writeFold(props.sessionKey ?? '', fold, !open)
  if (!el) return
  await nextTick()
  if (anchor) {
    const offset = resolveRestoreOffset(anchor, collectRows(el), el.scrollTop)
    if (offset !== null) vp.afterStructuralChange(el, offset)
  }
  measureMountedRows()
  recomputeWindow()
}

const measure = (el: HTMLElement): number =>
  props.measureRow ? props.measureRow(el) : el.offsetHeight

const viewportHeightOf = (el: HTMLElement): number =>
  props.viewportHeight ?? el.clientHeight

const rowSpecs = computed(() => rows.value.map(row => ({ key: row.key, kind: row.kind })))
const geometry = computed(() => buildGeometry(applyMeasurements(rowSpecs.value, measuredSizes.value)))

const windowingEnabled = computed(() =>
  !safeMode.value &&
  rows.value.length > (props.windowingMinRows ?? DEFAULT_WINDOWING_MIN_ROWS))

const renderSegments = computed(() =>
  fullRender.value
    ? [{ start: 0, end: rows.value.length }]
    : toSegments(windowRange.value))

const renderNodes = computed(() => {
  const geo = geometry.value
  const full = fullRender.value
  const nodes: Array<
    { kind: 'spacer'; height: number; key: string } |
    { kind: 'row'; row: ProjectedRow; key: string }
  > = []
  let cursor = 0
  renderSegments.value.forEach((seg, si) => {
    const gap = (geo.offsets[seg.start] ?? 0) - cursor
    if (!full && gap > 0) nodes.push({ kind: 'spacer', height: gap, key: `gap:${si}` })
    for (let i = seg.start; i < seg.end; i++) {
      const row = rows.value[i]
      if (!row) continue
      nodes.push({ kind: 'row', row, key: row.key })
    }
    cursor = geo.offsets[seg.end] ?? cursor
  })
  const tailGap = full ? 0 : Math.max(0, geo.total - cursor)
  if (tailGap > 0) nodes.push({ kind: 'spacer', height: tailGap, key: 'gap:tail' })
  return nodes
})

function setRange(next: WindowRange | { start: number; end: number }) {
  const cur = windowRange.value
  if (cur.start === next.start && cur.end === next.end) return
  const tailStart = 'tailStart' in next ? next.tailStart : 0
  const tailEnd = 'tailEnd' in next ? next.tailEnd : 0
  windowRange.value = { start: next.start, end: next.end, tailStart, tailEnd }
}

function recomputeWindow() {
  const el = scrollRef.value
  if (!el || !windowingEnabled.value) {
    fullRender.value = true
    setRange({ start: 0, end: rows.value.length })
    return
  }
  const n = rows.value.length
  const geo = geometry.value
  const scrollTop = el.scrollTop
  const viewportHeight = viewportHeightOf(el)
  const range = computeWindowRange(geo, n, scrollTop, viewportHeight, {
    overscanPx: DEFAULT_OVERSCAN_PX,
    residentTail: props.residentTailRows ?? DEFAULT_RESIDENT_TAIL_ROWS,
    residentTailStart: residentTailStart.value,
    residentMaxRows: RESIDENT_MAX_ROWS,
  })
  if (!coversViewport(geo, range, scrollTop, viewportHeight)) {
    if (++coverFailures >= COVER_FAILURE_LIMIT) {
      safeMode.value = true
      console.warn(t('errors.messagelist_windowing_failed_repeatedly_fell_back_to_full_render'))
    }
    fullRender.value = true
    setRange({ start: 0, end: n })
    return
  }
  coverFailures = 0
  fullRender.value = false
  setRange(range)
}

function measureMountedRows() {
  const el = scrollRef.value
  if (!el || !windowingEnabled.value || fullRender.value) return
  el.querySelectorAll<HTMLElement>('[data-item-key]').forEach((node) => {
    ledger.stage(node.dataset.itemKey as string, measure(node))
  })
  const snapshot = ledger.publish()
  if (snapshot) measuredSizes.value = snapshot
}

let windowRecomputePending = false
function scheduleWindowRecompute() {
  if (windowRecomputePending) return
  windowRecomputePending = true
  const run = () => {
    windowRecomputePending = false
    recomputeWindow()
  }
  if (typeof requestAnimationFrame === 'function') requestAnimationFrame(run)
  else setTimeout(run, 16)
}

onMounted(() => {
  measureMountedRows()
  recomputeWindow()
  syncActiveQuestion()
  syncRailMaxHeight()
  if (typeof ResizeObserver !== 'undefined' && scrollRef.value) {
    railObserver = new ResizeObserver(() => syncRailMaxHeight())
    railObserver.observe(scrollRef.value)
  }
})

const scheduleUpdateWork = throttleRaf(() => {
  measureMountedRows()
  recomputeWindow()
})

onUpdated(() => {
  scheduleUpdateWork()
  syncActiveQuestion()
})

const questions = computed(() => {
  const out: { rowIndex: number; key: string; preview: string }[] = []
  rows.value.forEach((row, rowIndex) => {
    if (!isUserAnchor(row.item)) return
    const content = (row.item as TextItem).content || ''
    out.push({
      rowIndex,
      key: row.key,
      preview: content.replace(/\s+/g, ' ').trim().slice(0, 60) || t('chat.empty_message_2'),
    })
  })
  return out
})
const questionKeys = computed(() => new Set(questions.value.map(q => q.key)))
const activeQuestionKey = ref<string | null>(null)

const railHoverIndex = ref<number | null>(null)

const railMaxHeight = ref('')
const railCapPx = ref(0)
let railObserver: ResizeObserver | null = null

function syncRailMaxHeight() {
  const el = scrollRef.value
  if (!el) return
  if (el.clientHeight <= 0) {
    railMaxHeight.value = ''
    railCapPx.value = 0
    return
  }
  const cap = el.clientHeight - 24
  railCapPx.value = cap
  railMaxHeight.value = `${Math.round(cap)}px`
}

const railStyle = computed<Record<string, string> | undefined>(() => {
  const style: Record<string, string> = {}
  if (railMaxHeight.value) style.maxHeight = railMaxHeight.value

  const n = questions.value.length
  const cap = railCapPx.value
  if (n < 2 || cap <= 0) return Object.keys(style).length ? style : undefined

  const PAD = 16
  const avail = Math.max(24, cap - PAD)
  const total = (h: number, gap: number): number => n * h + (n - 1) * gap

  let dotH = 3
  let gap = 6
  if (total(dotH, gap) > avail) {
    gap = Math.max(1, (avail - n * dotH) / (n - 1))
    if (total(dotH, gap) > avail) {
      gap = 1
      dotH = Math.max(1.5, (avail - (n - 1) * gap) / n)
    }
  }

  style.gap = `${gap.toFixed(2)}px`
  style['--rail-dot-h'] = `${dotH.toFixed(2)}px`
  return style
})

function railWidth(index: number, active: boolean): string {
  const base = active ? 16 : 10
  const hover = railHoverIndex.value
  if (hover === null) return `${base}px`
  const peak = active ? 26 : 24
  const d = Math.abs(index - hover)
  return `${Math.round(base + (peak - base) / (1 + d * 0.6))}px`
}

function syncActiveQuestion() {
  const el = scrollRef.value
  if (!el || questions.value.length < 2) {
    activeQuestionKey.value = null
    return
  }
  const cTop = el.getBoundingClientRect().top
  let active: string | null = null
  el.querySelectorAll<HTMLElement>('[data-item-key]').forEach((node) => {
    if (active) return
    const key = node.dataset.itemKey
    if (!key || !questionKeys.value.has(key)) return
    if (node.getBoundingClientRect().bottom > cTop) active = key
  })
  activeQuestionKey.value = active
}

function jumpToRow(rowIndex: number) {
  const el = scrollRef.value
  if (!el) return
  const offset = geometry.value.offsets[rowIndex]
  if (offset === undefined) return
  stickToBottom.value = false
  vp.release()
  vp.restore(el, Math.max(0, offset))
  recomputeWindow()
  syncActiveQuestion()
}

const selectionText = ref('')
const selectionAt = ref<{ x: number; y: number; below: boolean } | null>(null)

function closeSelectionMenu() {
  if (!selectionAt.value) return
  selectionText.value = ''
  selectionAt.value = null
}

function onSelectionUp() {
  const el = scrollRef.value
  const sel = typeof window === 'undefined' ? null : window.getSelection()
  const text = sel ? sel.toString().trim() : ''
  if (!el || !sel || !text || sel.rangeCount === 0) {
    closeSelectionMenu()
    return
  }
  const range = sel.getRangeAt(0)
  if (!el.contains(range.commonAncestorContainer)) {
    closeSelectionMenu()
    return
  }
  const rect = range.getBoundingClientRect()
  const host = el.getBoundingClientRect()
  const above = rect.top - host.top > 44
  selectionText.value = text
  selectionAt.value = {
    x: rect.left + rect.width / 2 - host.left,
    y: above ? rect.top - host.top + el.scrollTop - 8 : rect.bottom - host.top + el.scrollTop + 8,
    below: !above,
  }
}

async function copySelection() {
  const text = selectionText.value
  closeSelectionMenu()
  try {
    await copyTextOrThrow(text)
  } catch { }
}

function quoteSelection() {
  const text = selectionText.value
  closeSelectionMenu()
  if (text) emit('quote-text', text)
}

function onScroll() {
  const el = scrollRef.value
  if (!el) return
  vp.handleScroll(el)
  closeSelectionMenu()
  const atBottom = vp.isAtBottom(el)
  stickToBottom.value = atBottom
  if (atBottom) {
    showBackToBottom.value = false
    unseenCount.value = 0
  } else {
    showBackToBottom.value = true
  }
  if (props.hasMore && !props.loadingEarlier && !props.earlierLoadFailed && el.scrollTop <= TOP_LOAD_THRESHOLD) {
    emit('load-earlier')
  }
  syncActiveQuestion()
  scheduleWindowRecompute()
}

function collectRows(el: HTMLElement): RowRect[] {
  const cTop = el.getBoundingClientRect().top
  const out: RowRect[] = []
  el.querySelectorAll<HTMLElement>('[data-item-key]').forEach((n) => {
    const r = n.getBoundingClientRect()
    out.push({ key: n.dataset.itemKey as string, top: r.top - cTop, bottom: r.bottom - cTop })
  })
  return out
}

let lastHeadKey: string | null = null

watch(() => props.items.length, async (n, prev) => {
  const el = scrollRef.value
  const headKey = props.items.length ? itemKey(props.items[0], 0) : null
  const grew = typeof prev === 'number' && n > prev
  const prepended = grew && lastHeadKey !== null && headKey !== lastHeadKey
  lastHeadKey = headKey
  if (!el || safeMode.value) return

  if (prepended) {
    const anchor = captureAnchor(collectRows(el))
    await nextTick()
    if (anchor) {
      const offset = resolveRestoreOffset(anchor, collectRows(el), el.scrollTop)
      if (offset !== null) vp.restore(el, offset)
    }
    return
  }

  if (!stickToBottom.value) {
    if (grew) unseenCount.value += n - (prev as number)
    return
  }
  await nextTick()
  vp.follow(el)
})

function scrollToBottom() {
  const el = scrollRef.value
  if (!el) return
  vp.release()
  vp.follow(el)
  stickToBottom.value = true
  showBackToBottom.value = false
  unseenCount.value = 0
}

defineExpose({ scrollToBottom })

watch(() => props.focusToken, async () => {
  if (props.focusIndex == null) return
  await nextTick()
  const rowIndex = rows.value.findIndex(row => row.index === props.focusIndex && row.item?.kind === 'text')
  if (rowIndex >= 0) jumpToRow(rowIndex)
  highlightIndex.value = props.focusIndex
  setTimeout(() => { if (highlightIndex.value === props.focusIndex) highlightIndex.value = null }, 2000)
})

const badgeText = computed(() => (unseenCount.value > 99 ? '99+' : String(unseenCount.value)))
</script>

<template>
  <div class="message-list-wrap">
    <div
      ref="scrollRef"
      class="message-list scroll-fade-top"
      @scroll.passive="onScroll"
      @wheel.passive="onUserInput"
      @touchstart.passive="onUserInput"
      @mouseup="onSelectionUp"
    >
      <div
        v-if="initialLoading"
        class="skeleton-list"
      >
        <div
          v-for="n in 4"
          :key="n"
          class="skeleton-msg"
          :class="n % 2 === 0 ? 'user' : 'assistant'"
        >
          <div
            class="skeleton-avatar skeleton"
            data-motion="wave"
            :style="{ '--skel-i': 0 }"
          />
          <div class="skeleton-lines">
            <div
              class="skeleton-line skeleton"
              data-motion="wave"
              :style="{ width: 60 + (n * 7) % 30 + '%', '--skel-i': 1 }"
            />
            <div
              class="skeleton-line skeleton"
              data-motion="wave"
              :style="{ width: 80 + (n * 11) % 15 + '%', '--skel-i': 2 }"
            />
          </div>
        </div>
      </div>
      <div
        v-else-if="items.length === 0"
        class="list-empty-placeholder"
      />

      <div
        v-if="props.hasMore || props.loadingEarlier"
        class="earlier-loader"
      >
        <template v-if="props.loadingEarlier">
          <span class="loading-dots"><span /><span /><span /></span>
        </template>
        <button
          v-else-if="props.earlierLoadFailed"
          type="button"
          class="earlier-retry"
          @click="emit('load-earlier')"
        >
          {{ $t('chat.load_earlier_failed_retry') }}
        </button>
        <span v-else>{{ $t('chat.load_earlier_messages') }}</span>
      </div>

      <div class="message-container">
        <template
          v-for="node in renderNodes"
          :key="node.key"
        >
          <div
            v-if="node.kind === 'spacer'"
            class="window-spacer"
            :style="{ height: (node as any).height + 'px' }"
          />
          <div
            v-else
            class="chat-row"
            :data-item-key="node.key"
          >
            <FoldHeader
              v-if="(node as any).row.header"
              :header="(node as any).row.header"
              @toggle="toggleFold((node as any).row.header.fold)"
            />
            <MessageItem
              v-else-if="(node as any).row.item.kind !== 'kb_hits'"
              :item="(node as any).row.item"
              :session-id="props.sessionKey"
              :project-id="props.projectId"
              :anchor-key="isUserAnchor((node as any).row.item) ? (node as any).row.index : undefined"
              :highlighted="highlightIndex === (node as any).row.index"
              :entering="enteringIds.has((node as any).row.item.id ?? '')"
              :can-open-subagent="props.canOpenSubagent"
              can-rewind
              @retry-from="(id: string, text: string) => emit('retry-from', id, text)"
              @regenerate="(id: string) => emit('regenerate', id)"
              @continue="(id: string) => emit('continue', id)"
              @retry-failed="(id: string) => emit('retry-failed', id)"
              @quote="(text: string) => emit('quote-text', text)"
              @open-subagent="(runId: string) => emit('open-subagent', runId)"
              @rewind-to="(messageId: string) => emit('rewind-to', messageId)"
            />
            <div
              v-else
              class="kb-hits-tag"
            >
              <span class="kb-hits-text">{{ $t('knowledge.referenced_knowledge_base_n', { n: (node as any).row.item.count || 1 }) }}</span>
              <a
                v-if="(node as any).row.item.kb_id"
                class="kb-hits-link"
                href="#"
                :title="$t('knowledge.view_referenced_knowledge_base')"
                @click.prevent
              >{{ $t('knowledge.view_knowledge_base') }}</a>
            </div>
          </div>
        </template>
      </div>

      <div
        v-if="loading"
        class="loading-indicator"
      >
        <span class="loading-dots"><span /><span /><span /></span>
      </div>

      <Transition name="back-fade">
        <button
          v-if="showBackToBottom"
          class="back-to-bottom"
          type="button"
          :title="unseenCount ? $t('chat.back_to_bottom_n_new_messages', { n: unseenCount }) : $t('common.back_to_bottom')"
          @click="scrollToBottom"
        >
          <ArrowDownOutlined />
          <span
            v-if="unseenCount"
            class="back-badge"
          >{{ badgeText }}</span>
        </button>
      </Transition>

      <div
        v-if="selectionAt"
        class="selection-menu"
        :class="{ below: selectionAt.below }"
        :style="{ left: selectionAt.x + 'px', top: selectionAt.y + 'px' }"
        role="menu"
      >
        <button
          class="sel-btn"
          type="button"
          role="menuitem"
          @click="copySelection"
        >
          {{ $t('common.copy') }}
        </button>
        <button
          class="sel-btn"
          type="button"
          role="menuitem"
          @click="quoteSelection"
        >
          {{ $t('common.quote_to_input_box') }}
        </button>
      </div>
    </div>

    <div
      v-if="questions.length >= 2"
      class="question-rail-host"
    >
      <nav
        class="question-rail"
        :aria-label="$t('common.question_navigation')"
        :style="railStyle"
        @mouseleave="railHoverIndex = null"
        @focusout="railHoverIndex = null"
      >
        <button
          v-for="(q, i) in questions"
          :key="q.key"
          class="rail-dot"
          :class="{ active: q.key === activeQuestionKey }"
          type="button"
          :style="{ width: railWidth(i, q.key === activeQuestionKey) }"
          :title="q.preview"
          :aria-label="$t('common.jump_to_question_preview', { preview: q.preview })"
          @mouseenter="railHoverIndex = i"
          @focus="railHoverIndex = i"
          @click="jumpToRow(q.rowIndex)"
        />
      </nav>
    </div>
  </div>
</template>

<style scoped>
.message-list-wrap { flex: 1; min-height: 0; position: relative; display: flex; }
.message-list { flex: 1; min-width: 0; overflow-y: auto; position: relative; contain: layout style; }
.list-empty-placeholder { height: 24px; }

.skeleton-list { padding: 16px 24px; }
.skeleton-msg { display: flex; gap: 12px; margin-bottom: 24px; }
.skeleton-msg.user { flex-direction: row-reverse; }
.skeleton-avatar { width: 28px; height: 28px; border-radius: 50%; flex-shrink: 0; }
.skeleton-lines { flex: 1; display: flex; flex-direction: column; gap: 8px; max-width: 70%; }
.skeleton-msg.user .skeleton-lines { align-items: flex-end; }
.skeleton-line { height: 14px; border-radius: var(--radius-sm); }
.skeleton-line:nth-child(2) { animation-delay: var(--dur-normal); }
@media (prefers-reduced-motion: reduce) {
  .skeleton-avatar, .skeleton-line,
  .skeleton-avatar::after, .skeleton-line::after { animation: none; }
}
@media (max-width: 768px) {
  .skeleton-list { padding: 12px 16px; }
  .skeleton-msg { gap: 10px; margin-bottom: 18px; }
  .skeleton-avatar { width: 24px; height: 24px; }
  .skeleton-lines { max-width: 85%; }
}
@media (max-width: 576px) { .skeleton-list { padding: 10px 12px; } }
.earlier-loader { display: flex; align-items: center; justify-content: center; gap: 6px; height: 36px; font-size: var(--fs-xs); color: var(--text-tertiary); }
.earlier-retry { border: 0; background: none; padding: 0; font: inherit; color: var(--primary-color, inherit); cursor: pointer; }
.earlier-retry:hover { text-decoration: underline; }
.message-container { width: 100%; }
.chat-row { width: 100%; }
.window-spacer { width: 100%; flex: none; }
.loading-indicator { display: flex; justify-content: center; gap: 6px; padding: 14px 0; }
.back-to-bottom {
 position: sticky; bottom: 16px; left: calc(50% - 22px); width: 44px; height: 44px; border-radius: 50%; border: var(--hairline-width) solid var(--border); background: var(--bg-card); color: var(--text-secondary); cursor: pointer; box-shadow: var(--sig-shadow-card); display: flex; align-items: center; justify-content: center; z-index: var(--z-sticky); 
  transition: color var(--dur-fast) ease, background-color var(--dur-fast) ease, border-color var(--dur-fast) ease;
}
.back-to-bottom:hover { color: var(--primary); border-color: var(--primary); }
.back-badge { position: absolute; top: -4px; right: -4px; min-width: 18px; height: 18px; padding: 0 4px; border-radius: 9px; background: var(--primary); color: var(--on-solid); font-size: var(--fs-xs); line-height: 18px; text-align: center; }
.back-fade-enter-active, .back-fade-leave-active { transition: opacity var(--dur-normal), transform var(--dur-normal); }
.back-fade-enter-from, .back-fade-leave-to { opacity: 0; transform: translateY(8px); }

.question-rail-host {
  position: absolute; inset: 0;
  display: flex; align-items: center; justify-content: flex-end;
  pointer-events: none; z-index: var(--z-sticky);
}
.question-rail {
  pointer-events: auto;
  display: flex; flex-direction: column; align-items: center; gap: 6px;
  max-height: 100%;
  overflow-y: auto;
  margin-inline-end: 8px; padding: 8px 6px;
  border: var(--hairline-width) solid var(--border-card); border-radius: var(--radius-full);
  background: color-mix(in srgb, var(--bg-card) 88%, transparent);
  box-shadow: var(--sig-shadow-card);
  scrollbar-width: none;
  transition: opacity var(--dur-fast) var(--ease-out);
}
.question-rail:focus-within { background: var(--bg-card); }
.question-rail::-webkit-scrollbar { display: none; }
.rail-dot {
  flex: none; width: 10px; height: var(--rail-dot-h, 3px); padding: 0;
  border: none; border-radius: var(--radius-full);
  background: var(--text-disabled);
  cursor: pointer;
  transition: width var(--dur-fast) var(--ease-out),
              background var(--dur-fast) var(--ease-out);
}
.rail-dot:hover { background: var(--text-secondary); }
.rail-dot.active { background: var(--primary); }
.rail-dot:focus-visible { outline: var(--focus-ring-width) solid var(--focus-ring-color); outline-offset: var(--focus-ring-offset); }
@media (prefers-reduced-motion: reduce) { .rail-dot { transition: none; } }
@media (max-width: 768px) { .question-rail { display: none; } }

.selection-menu {
  position: absolute; z-index: var(--z-dropdown);
  display: flex; gap: 2px; padding: 3px;
  border: var(--hairline-width) solid var(--border-card); border-radius: var(--sig-radius-button);
  background: var(--bg-card); box-shadow: var(--sig-shadow-hover);
  transform: translate(-50%, -100%);
}
.selection-menu.below { transform: translate(-50%, 0); }
.sel-btn {
  border: none; background: none; color: var(--text-secondary);
  font-size: var(--fs-xs); line-height: 18px; padding: 3px 8px;
  border-radius: var(--radius-sm); cursor: pointer; white-space: nowrap;
  transition: color var(--dur-fast) ease, background-color var(--dur-fast) ease, border-color var(--dur-fast) ease;
}
.sel-btn:hover { background: var(--bg-hover); color: var(--text-primary); }
.sel-btn:focus-visible { outline: 2px solid var(--primary); outline-offset: -2px; }
</style>
