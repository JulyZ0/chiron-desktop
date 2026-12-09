<script setup lang="ts">
import { computed, nextTick, onMounted, onUnmounted, ref, watch } from 'vue'
import { Dropdown, Menu, MenuItem, SubMenu, Spin } from 'ant-design-vue'
import { api } from '../../api'
import MessageList from './MessageList.vue'
import { mergeHistory } from './chat-history'
import type { ChatItem, ChatSession } from './chat-types'

const props = withDefaults(
  defineProps<{
    sessionId: string
    title?: string
    sessions?: ChatSession[]
    sessionGroups?: { id: string; name: string; sessions: ChatSession[] }[] | null
    sessionGroupsLoading?: boolean
    excludeSessionId?: string
    handleSide?: 'left' | 'right'
  }>(),
  {
    sessions: () => [],
    sessionGroups: null,
    sessionGroupsLoading: false,
    excludeSessionId: '',
    handleSide: 'right',
  },
)

const emit = defineEmits<{
  (e: 'update:sessionId', id: string): void
  (e: 'loadGroups'): void
}>()

const items = ref<ChatItem[]>([])
const loading = ref(false)
const failed = ref(false)
const messageListRef = ref<{ scrollToBottom: () => void } | null>(null)

const switchable = computed(() =>
  (props.sessions || []).filter(s => s.id && s.id !== props.excludeSessionId),
)

const pickerGroups = computed(() => {
  const groups = (props.sessionGroups && props.sessionGroups.length)
    ? props.sessionGroups
    : [{ id: '__all__', name: '', sessions: props.sessions || [] }]
  return groups
    .map(g => ({
      ...g,
      sessions: g.sessions.filter(
        s => s.id && s.id !== props.excludeSessionId && s.id !== props.sessionId,
      ),
    }))
    .filter(g => g.sessions.length > 0)
})

async function load() {
  if (!props.sessionId) {
    items.value = []
    return
  }
  loading.value = true
  failed.value = false
  try {
    const res = await api.get(`/v1/conversations/${props.sessionId}?limit=50`)
    const data = res.data?.data || res.data
    items.value = mergeHistory(data?.messages || [], data?.tool_calls || [])
    await nextTick()
    messageListRef.value?.scrollToBottom?.()
  } catch {
    failed.value = true
    items.value = []
  } finally {
    loading.value = false
  }
}

watch(() => props.sessionId, load, { immediate: true })

async function refresh() {
  await load()
}

function onPick(id: string) {
  if (id && id !== props.sessionId) emit('update:sessionId', id)
}

function onMenuClick(info: { key: string | number }) {
  onPick(String(info.key))
}

function onPickerOpenChange(open: boolean) {
  if (open) emit('loadGroups')
}

const WIDTH_KEY = 'chiron:split-width:v1'
const MIN_WIDTH = 260
const MAX_RATIO = 0.6
const DEAD_ZONE_PX = 4

const paneRef = ref<HTMLElement | null>(null)
const paneWidth = ref<number | null>(readWidth())
const resizing = ref(false)

function readWidth(): number | null {
  try {
    const raw = localStorage.getItem(WIDTH_KEY)
    if (!raw) return null
    const n = Number.parseInt(raw, 10)
    return Number.isFinite(n) && n > 0 ? n : null
  } catch {
    return null
  }
}

function clampWidth(px: number): number {
  const container = paneRef.value?.parentElement?.clientWidth || 0
  const max = container > 0 ? Math.max(MIN_WIDTH, Math.round(container * MAX_RATIO)) : 900
  return Math.min(Math.max(Math.round(px), MIN_WIDTH), max)
}

function persistWidth() {
  if (paneWidth.value === null) return
  try {
    localStorage.setItem(WIDTH_KEY, String(paneWidth.value))
  } catch {
  }
}

let startX = 0
let startWidth = 0
let pressing = false
let widthBeforeDrag: number | null = null

function onResizeStart(e: PointerEvent) {
  const el = paneRef.value
  if (!el) return
  pressing = true
  resizing.value = false
  startX = e.clientX
  startWidth = el.getBoundingClientRect().width
  widthBeforeDrag = paneWidth.value
  ;(e.currentTarget as HTMLElement).setPointerCapture?.(e.pointerId)
  e.preventDefault()
}

function onResizeEscape(e: KeyboardEvent) {
  if (e.key !== 'Escape') return
  e.preventDefault()
  e.stopPropagation()
  cancelResize()
}

function cancelResize() {
  resizing.value = false
  pressing = false
  window.removeEventListener('keydown', onResizeEscape, true)
  paneWidth.value = widthBeforeDrag
}

function onResizeMove(e: PointerEvent) {
  if (!pressing && !resizing.value) return
  if (!resizing.value) {
    if (Math.abs(e.clientX - startX) < DEAD_ZONE_PX) return
    resizing.value = true
    window.addEventListener('keydown', onResizeEscape, true)
  }
  const delta = props.handleSide === 'left' ? startX - e.clientX : e.clientX - startX
  paneWidth.value = clampWidth(startWidth + delta)
}

function onResizeEnd(e: PointerEvent) {
  pressing = false
  if (!resizing.value) {
    ;(e.currentTarget as HTMLElement).releasePointerCapture?.(e.pointerId)
    return
  }
  resizing.value = false
  window.removeEventListener('keydown', onResizeEscape, true)
  ;(e.currentTarget as HTMLElement).releasePointerCapture?.(e.pointerId)
  persistWidth()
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
  resizing.value = false
  window.removeEventListener('keydown', onResizeEscape, true)
  try {
    localStorage.removeItem(WIDTH_KEY)
  } catch {
  }
}

const paneStyle = computed(() =>
  paneWidth.value ? { width: `${paneWidth.value}px`, flex: '0 0 auto' } : {},
)

let paneObserver: ResizeObserver | null = null
let lastPaneHeight = 0

onMounted(() => {
  if (typeof ResizeObserver === 'undefined' || !paneRef.value) return
  paneObserver = new ResizeObserver(() => {
    const h = paneRef.value?.clientHeight ?? 0
    const becameVisible = lastPaneHeight <= 0 && h > 0
    lastPaneHeight = h
    if (becameVisible) {
      void nextTick().then(() => messageListRef.value?.scrollToBottom?.())
    }
  })
  paneObserver.observe(paneRef.value)
})

onUnmounted(() => {
  window.removeEventListener('keydown', onResizeEscape, true)
  paneObserver?.disconnect()
  paneObserver = null
})

defineExpose({ refresh })
</script>

<template>
  <aside
    ref="paneRef"
    class="preview-pane"
    :class="{ resizing }"
    :style="paneStyle"
  >
    <div
      class="pp-resize"
      :class="`handle-${handleSide}`"
      role="separator"
      aria-orientation="vertical"
      :aria-label="$t('auth.drag_to_resize_double_click_to_reset')"
      tabindex="0"
      @pointerdown="onResizeStart"
      @pointermove="onResizeMove"
      @pointerup="onResizeEnd"
      @pointercancel="onResizeEnd"
      @dblclick="resetWidth"
      @keydown="onResizeKey"
    />
    <header class="pp-head">
      <Dropdown
        v-if="switchable.length || pickerGroups.length || sessionGroupsLoading"
        trigger="click"
        placement="bottomLeft"
        @open-change="onPickerOpenChange"
      >
        <button
          type="button"
          class="pp-select"
          :title="$t('chat.switch_the_split_view_session')"
        >
          <span class="pp-select-label">{{ title || sessionId.slice(0, 8) }}</span>
          <span class="pp-select-caret">▾</span>
        </button>
        <template #overlay>
          <Menu class="pp-menu" @click="onMenuClick">
            <div v-if="sessionGroupsLoading" class="pp-menu-loading">
              <Spin size="small" />
            </div>
            <SubMenu
              v-for="g in pickerGroups"
              :key="g.id"
              :title="g.name || $t('chat.reference_session')"
            >
              <MenuItem
                v-for="s in g.sessions"
                :key="s.id"
              >
                {{ s.title || $t('chat.new_conversation') }}
              </MenuItem>
            </SubMenu>
          </Menu>
        </template>
      </Dropdown>
      <span
        v-else
        class="pp-title"
      >{{ title || $t('chat.reference_session') }}</span>
      <button
        type="button"
        class="pp-btn"
        :title="$t('common.refresh')"
        @click="refresh"
      >
        ⟳
      </button>
    </header>
    <div class="pp-body">
      <div
        v-if="loading && !items.length"
        class="pp-empty"
      >
        {{ $t('common.loading') }}
      </div>
      <div
        v-else-if="failed"
        class="pp-empty"
      >
        {{ $t('errors.failed_to_load_the_session_may_be_deleted_or_inaccessible') }}
      </div>
      <div
        v-else-if="!items.length"
        class="pp-empty"
      >
        {{ $t('chat.this_session_has_no_messages_yet') }}
      </div>
      <MessageList
        v-else
        ref="messageListRef"
        :items="items"
        :loading="loading"
        :session-key="sessionId"
      />
    </div>
  </aside>
</template>

<style scoped>
.preview-pane {
  position: relative;
  display: flex; flex-direction: column; min-width: 0; height: 100%;
  border-inline-start: var(--hairline-width) solid var(--border-subtle);
  overflow: hidden;
}
.pp-head {
  flex: none; display: flex; align-items: center; justify-content: space-between; gap: 8px;
  padding: 6px 12px; border-bottom: var(--hairline-width) solid var(--border-subtle);
}
.pp-title {
  font-size: var(--fs-sm); font-weight: var(--fw-semibold);
  overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
}
.pp-select {
  flex: 1; min-width: 0; max-width: 100%;
  display: flex; align-items: center; justify-content: space-between; gap: 6px;
  font-size: var(--fs-sm); font-weight: var(--fw-semibold);
  color: var(--text-primary); background: transparent;
  border: none; outline: none; cursor: pointer;
  padding: 2px 0;
  transition: color var(--dur-fast) ease, background-color var(--dur-fast) ease, border-color var(--dur-fast) ease;
}
.pp-select-label { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.pp-select-caret { flex: none; color: var(--text-tertiary); font-size: var(--fs-xs); }
.pp-select:hover { color: var(--accent); }
.pp-select:focus-visible { outline: var(--focus-ring-width) solid var(--focus-ring-color); outline-offset: var(--focus-ring-offset); border-radius: var(--radius-sm); }
.pp-menu { max-height: 60vh; overflow-y: auto; }
.pp-menu-loading { display: flex; justify-content: center; padding: var(--space-2) 0; }
.pp-btn {
  flex: none; border: none; background: transparent; color: var(--text-tertiary);
  cursor: pointer; font-size: var(--fs-sm); padding: 0 4px;
  transition: color var(--dur-fast) ease, background-color var(--dur-fast) ease, border-color var(--dur-fast) ease;
}
.pp-btn:hover { color: var(--text-primary); }
.pp-body { flex: 1 1 0; min-height: 0; display: flex; flex-direction: column; overflow: hidden; padding: 8px 4px; }
.pp-body :deep(.message-list-wrap) { flex: 1 1 0; min-height: 0; height: auto; }
.pp-body :deep(.message-list) { flex: 1 1 0; min-width: 0; min-height: 0; height: auto; overflow-y: auto; overscroll-behavior: contain; }
.pp-empty { padding: 16px 12px; color: var(--text-tertiary); font-size: var(--fs-xs); }

.pp-resize {
  position: absolute; top: 0; bottom: 0; width: 6px;
  z-index: var(--z-sticky);
  cursor: col-resize;
  background: transparent;
  transition: background-color var(--dur-fast) var(--ease-out);
  touch-action: none;
}
.pp-resize.handle-right { right: -3px; }
.pp-resize.handle-left { left: -3px; }
.pp-resize:hover,
.preview-pane.resizing .pp-resize { background: var(--primary-bg); }
.pp-resize:focus-visible { outline: 2px solid var(--primary); outline-offset: -2px; }
.preview-pane.resizing { user-select: none; }
</style>
