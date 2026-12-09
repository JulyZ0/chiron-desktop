<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import { Button, Dropdown, Menu, MenuItem, MenuDivider, SubMenu, Modal, Input } from 'ant-design-vue'
import {
  SearchOutlined, CloseOutlined, LeftOutlined, DownOutlined,
  PlusOutlined, EllipsisOutlined, EditOutlined, PushpinOutlined,
  ShareAltOutlined, DeleteOutlined, TagOutlined,
  ApartmentOutlined, BarChartOutlined,
} from '@ant-design/icons-vue'
import type { ContextChip } from './contextChips'
import { DEFAULT_KB_WEIGHT, KB_WEIGHT_MAX, KB_WEIGHT_MIN, clampKbWeight } from './contextChips'
import { formatRelativeTime } from './chat-types'
import type { ChatItem, ChatSession } from './chat-types'
import { mergeTagOptions, normalizeTag, TAG_MAX_LEN } from './sessionTags'
import SessionStatsPanel from './SessionStatsPanel.vue'
import BackgroundJobsPanel from './BackgroundJobsPanel.vue'
import ProjectSidebar from '../../views/sessionmap/ProjectSidebar.vue'
import PluginSurface from '../plugins/PluginSurface.vue'
import { parsePluginMessage } from '../plugins/pluginBridge'
import type { PluginSurfaceInfo } from '../plugins/pluginEntry'

import { useI18n } from 'vue-i18n'
const { t: tr } = useI18n()

const props = withDefaults(defineProps<{
  items: ChatItem[]
  selectedIndex: number | null
  open: boolean
  view: 'trajectory' | 'sessions' | 'jobs' | 'plugin'
  sessions: ChatSession[]
  activeSessionId: string
  contextChips?: ContextChip[]
  runningSessionIds?: Set<string>
  pluginSurfaces?: PluginSurfaceInfo[]
}>(), {
  contextChips: () => [],
  runningSessionIds: () => new Set<string>(),
  pluginSurfaces: () => [],
})

const emit = defineEmits<{
  (e: 'focus', index: number): void
  (e: 'close'): void
  (e: 'update:view', view: 'trajectory' | 'sessions' | 'jobs' | 'plugin'): void
  (e: 'open-map'): void
  (e: 'create', projectId?: string): void
  (e: 'switch', id: string): void
  (e: 'delete', id: string): void
  (e: 'rename', id: string, currentTitle: string): void
  (e: 'pin', id: string, pinned: boolean): void
  (e: 'share', id: string): void
  (e: 'tag', id: string, tag: string): void
  (e: 'remove-context', type: ContextChip['type'], value: string): void
  (e: 'kb-weight', value: string, weight: number): void
  (e: 'clear-context'): void
  (e: 'binding-changed'): void
  (e: 'plugin-reference', text: string): void
}>()

const trajectoryQuery = ref('')
const sessionQuery = ref('')
const hoveredIndex = ref<number | null>(null)
const menuSessionId = ref<string | null>(null)

const activePluginName = ref('')
watch(
  () => props.pluginSurfaces,
  (list) => {
    if (!list.length) return
    if (!list.some(s => s.name === activePluginName.value)) activePluginName.value = list[0].name
  },
  { immediate: true },
)
const activePluginSurface = computed(
  () => props.pluginSurfaces.find(s => s.name === activePluginName.value) || props.pluginSurfaces[0] || null,
)

function onPluginMessage(data: unknown) {
  const message = parsePluginMessage(data)
  if (!message) return
  emit('plugin-reference', message.text)
}

const drawerMq = window.matchMedia('(max-width: 1024px)')
const isDrawerMode = ref(drawerMq.matches)
drawerMq.addEventListener?.('change', (e: MediaQueryListEvent) => { isDrawerMode.value = e.matches })

const dragX = ref(0)
const dragStartX = ref(0)
const dragging = ref(false)
const SWIPE_THRESHOLD = 80

function onTouchStart(e: TouchEvent) {
  if (!props.open || !isDrawerMode.value) return
  const touch = e.touches[0]
  dragStartX.value = touch.clientX
  dragging.value = true
}

function onTouchMove(e: TouchEvent) {
  if (!dragging.value) return
  const touch = e.touches[0]
  const delta = touch.clientX - dragStartX.value
  dragX.value = Math.min(0, delta)
}

function onTouchEnd() {
  if (!dragging.value) return
  dragging.value = false
  if (dragX.value < -SWIPE_THRESHOLD) {
    emit('close')
  }
  dragX.value = 0
}

const panelStyle = computed(() => {
  if (isDrawerMode.value && dragX.value !== 0) {
    return { transform: `translateX(${dragX.value}px)`, transition: dragging.value ? 'none' : 'transform var(--dur-normal) ease' }
  }
  return undefined
})

const activeSession = computed(() => props.sessions.find(s => s.id === props.activeSessionId) || null)

function chipOrder(chip: ContextChip): number {
  const sameType = props.contextChips.filter(c => c.type === chip.type)
  if (sameType.length < 2) return 0
  return sameType.findIndex(c => c.value === chip.value) + 1
}

const kbChips = computed(() => props.contextChips.filter(c => c.type === 'kb'))
const weightsExpanded = ref(false)

function kbWeightOf(chip: ContextChip): number {
  return clampKbWeight(chip.weight ?? DEFAULT_KB_WEIGHT)
}

function onWeightInput(chip: ContextChip, event: Event) {
  const raw = (event.target as HTMLInputElement).value
  emit('kb-weight', chip.value, clampKbWeight(raw))
}

const userIndexes = computed(() =>
  props.items
    .map((it, i) => ({ it, i }))
    .filter(x => x.it.kind === 'text' && x.it.role === 'user')
    .map(x => x.i),
)

const filteredIndexes = computed(() => {
  const q = trajectoryQuery.value.trim().toLowerCase()
  if (!q) return userIndexes.value
  return userIndexes.value.filter(i => {
    const it = props.items[i]
    return it.kind === 'text' && it.content.toLowerCase().includes(q)
  })
})

function summary(index: number): string {
  const it = props.items[index]
  if (it.kind !== 'text') return ''
  const s = it.content.replace(/\s+/g, ' ').trim()
  return s.length > 40 ? s.slice(0, 40) + '…' : s
}

const filteredSessions = computed(() => {
  const q = sessionQuery.value.trim().toLowerCase()
  const all = props.sessions || []
  let list = all
  if (activeTag.value) {
    list = list.filter(s => (s.tag || '') === activeTag.value)
  }
  if (!q) return list
  return list.filter(s => (s.title || '').toLowerCase().includes(q))
})

const activeTag = ref('')
const usedTags = computed(() => {
  const set = new Set<string>()
  for (const s of props.sessions || []) {
    if (s.tag) set.add(s.tag)
  }
  return Array.from(set)
})
const tagOptions = computed(() => mergeTagOptions(usedTags.value))

function branchTip(s: ChatSession): string {
  const from = s.parent_title ? tr('common.branched_from_title', { title: s.parent_title }) : tr('chat.branched_from_a_deleted_session')
  const seq = s.branch_from_seq ? tr('common.starting_from_item_n', { n: s.branch_from_seq }) : ''
  return from + seq
}

const customTagTarget = ref('')
const customTagText = ref('')
function openCustomTag(sessionId: string) {
  customTagTarget.value = sessionId
  customTagText.value = ''
}
async function applyCustomTag() {
  const sessionId = customTagTarget.value
  const tag = normalizeTag(customTagText.value)
  customTagTarget.value = ''
  if (!sessionId || !tag) return
  emit('tag', sessionId, tag)
}

function toggleTag(tag: string) {
  activeTag.value = activeTag.value === tag ? '' : tag
}

const BUCKET_LABELS = computed<Record<string, string>>(() => ({
  today: tr('common.today'), yesterday: tr('common.yesterday'), within7Days: tr('common.within_7_days'), earlier: tr('common.earlier'),
}))

interface SessionGroup { label: string; sessions: ChatSession[] }
const groupedSessions = computed<SessionGroup[]>(() => {
  const list = filteredSessions.value
  const pinned = list.filter(s => s.pinned)
  const rest = list.filter(s => !s.pinned)
  const now = new Date()
  const startOfToday = new Date(now.getFullYear(), now.getMonth(), now.getDate()).getTime()
  const startOfYesterday = startOfToday - 86400000
  const startOf7Days = startOfToday - 7 * 86400000
  const groups: SessionGroup[] = []
  if (pinned.length) groups.push({ label: tr('common.pin_to_top'), sessions: pinned })
  const buckets: Record<string, ChatSession[]> = { today: [], yesterday: [], within7Days: [], earlier: [] }
  for (const s of rest) {
    const ts = new Date(s.updated_at || s.created_at || 0).getTime()
    if (ts >= startOfToday) buckets.today.push(s)
    else if (ts >= startOfYesterday) buckets.yesterday.push(s)
    else if (ts >= startOf7Days) buckets.within7Days.push(s)
    else buckets.earlier.push(s)
  }
  for (const key of ['today', 'yesterday', 'within7Days', 'earlier']) {
    if (buckets[key].length) groups.push({ label: BUCKET_LABELS.value[key], sessions: buckets[key] })
  }
  return groups
})

function onMenuOpenChange(open: boolean, id: string) {
  menuSessionId.value = open ? id : null
}

const projectSidebar = ref<{ refresh: () => Promise<void> } | null>(null)

function onProjectCreateSession(projectId: string) {
  emit('create', projectId)
}

watch(
  () => props.sessions.length,
  () => {
    void projectSidebar.value?.refresh()
  },
)

function onSessionListKeydown(e: KeyboardEvent) {
  if (!['ArrowDown', 'ArrowUp', 'Home', 'End'].includes(e.key)) return
  const rows = Array.from(
    (e.currentTarget as HTMLElement).querySelectorAll<HTMLElement>('.session-row'),
  )
  if (!rows.length) return
  const current = rows.indexOf(document.activeElement as HTMLElement)
  let next = current
  if (e.key === 'Home') next = 0
  else if (e.key === 'End') next = rows.length - 1
  else if (e.key === 'ArrowDown') next = current < 0 ? 0 : Math.min(rows.length - 1, current + 1)
  else next = current < 0 ? 0 : Math.max(0, current - 1)
  e.preventDefault()
  rows[next]?.focus()
}

function pickSession(id: string) {
  emit('switch', id)
  emit('update:view', 'trajectory')
}

const panelRef = ref<HTMLElement | null>(null)
let focusBeforeTrap: HTMLElement | null = null

function focusableInPanel(): HTMLElement[] {
  const root = panelRef.value
  if (!root) return []
  return Array.from(
    root.querySelectorAll<HTMLElement>(
      'a[href], button:not([disabled]), input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])',
    ),
  ).filter(el => el.offsetParent !== null || el === document.activeElement)
}

watch(
  [() => props.open, isDrawerMode],
  ([open, drawer]) => {
    if (open && drawer) {
      focusBeforeTrap = document.activeElement as HTMLElement | null
      void nextTick(() => focusableInPanel()[0]?.focus())
    } else if (focusBeforeTrap) {
      focusBeforeTrap.focus()
      focusBeforeTrap = null
    }
  },
  { immediate: true },
)

function onPanelKeydown(e: KeyboardEvent) {
  if (e.key !== 'Tab' || !props.open || !isDrawerMode.value) return
  const items = focusableInPanel()
  if (!items.length) return
  const first = items[0]
  const last = items[items.length - 1]
  const current = document.activeElement as HTMLElement | null
  if (e.shiftKey && (current === first || !panelRef.value?.contains(current))) {
    e.preventDefault()
    last.focus()
  } else if (!e.shiftKey && current === last) {
    e.preventDefault()
    first.focus()
  }
}
</script>

<template>
  <div
    ref="panelRef"
    class="side-panel"
    :class="{ open, dragging }"
    :style="panelStyle"
    role="complementary"
    :aria-hidden="!open"
    @keydown="onPanelKeydown"
    @touchstart.passive="onTouchStart"
    @touchmove.passive="onTouchMove"
    @touchend.passive="onTouchEnd"
  >
    <div class="panel-toolbar">
      <button
        v-if="view === 'trajectory'"
        type="button"
        class="session-picker"
        :title="$t('chat.switch_session_name', { name: activeSession?.title || $t('chat.new_conversation') })"
        @click="emit('update:view', 'sessions')"
      >
        <span class="session-picker-name">{{ activeSession?.title || $t('chat.new_conversation') }}</span>
        <DownOutlined class="session-picker-arrow" />
      </button>
      <button
        v-else
        type="button"
        class="session-back"
        @click="emit('update:view', 'trajectory')"
      >
        <LeftOutlined />
        <span class="session-picker-name">{{ activeSession?.title || $t('chat.new_conversation') }}</span>
      </button>
      <CloseOutlined
        class="toolbar-close"
        :title="$t('common.collapse_panel')"
        @click="emit('close')"
      />
    </div>

    <div
      v-if="contextChips.length"
      class="panel-context"
    >
      <span class="ctx-title">{{ $t('common.current_context') }}</span>
      <div class="ctx-chips">
        <span
          v-for="c in contextChips"
          :key="c.type"
          class="ctx-chip"
          :title="$t('common.label_click_to_remove', { label: c.label })"
        >
          <span class="ctx-chip-label">
            <template v-if="chipOrder(c)">{{ chipOrder(c) }}. </template>{{ c.label }}
          </span>
          <CloseOutlined
            class="ctx-chip-remove"
            :title="$t('common.remove_label', { label: c.label })"
            @click="emit('remove-context', c.type, c.value)"
          />
        </span>
      </div>
      <div
        v-if="kbChips.length >= 2"
        class="ctx-weights"
      >
        <button
          type="button"
          class="weights-head"
          data-testid="kb-weights-toggle"
          :title="$t('knowledge.kb_weights_hint')"
          :aria-expanded="weightsExpanded"
          @click="weightsExpanded = !weightsExpanded"
        >
          <span class="weights-title">{{ $t('knowledge.kb_weights') }}</span>
          <DownOutlined
            class="weights-arrow"
            :class="{ expanded: weightsExpanded }"
          />
        </button>
        <div
          v-if="weightsExpanded"
          class="weights-body"
          data-testid="kb-weights-body"
        >
          <div
            v-for="chip in kbChips"
            :key="chip.value"
            class="weight-row"
            :data-testid="`kb-weight-row-${chip.value}`"
          >
            <span
              class="weight-name"
              :title="chip.label"
            >{{ chip.label }}</span>
            <input
              class="weight-slider"
              type="range"
              :min="KB_WEIGHT_MIN"
              :max="KB_WEIGHT_MAX"
              step="0.1"
              :value="kbWeightOf(chip)"
              :aria-label="$t('knowledge.kb_weight_for', { name: chip.label })"
              @input="onWeightInput(chip, $event)"
            >
            <span class="weight-value">{{ kbWeightOf(chip).toFixed(1) }}</span>
          </div>
        </div>
      </div>
    </div>

    <template v-if="view === 'trajectory'">
      <div class="panel-search">
        <SearchOutlined class="search-icon" />
        <input
          v-model="trajectoryQuery"
          class="search-input"
          :placeholder="$t('common.search_question')"
          :aria-label="$t('common.search_question')"
        >
        <CloseOutlined
          v-if="trajectoryQuery"
          class="search-clear"
          @click="trajectoryQuery = ''"
        />
      </div>

      <div class="timeline">
        <div class="timeline-labels">
          <span>0</span><span>50</span><span>100</span>
        </div>
        <div class="timeline-track">
          <div
            v-for="i in filteredIndexes"
            :key="i"
            class="timeline-span"
            :class="{ selected: i === selectedIndex }"
            :data-selected="i === selectedIndex ? undefined : (selectedIndex === null ? undefined : 'false')"
            :data-hovered="i === hoveredIndex"
            :data-current="i === selectedIndex"
            :style="{
              left: `calc(${((userIndexes.indexOf(i)) / Math.max(userIndexes.length, 1)) * 100}% + 4px)`,
              width: `calc(${100 / Math.max(userIndexes.length, 1)}% - 8px)`,
            }"
            :title="summary(i)"
            role="button"
            tabindex="0"
            :aria-label="summary(i)"
            @click.stop="emit('focus', i)"
            @keydown.enter.prevent="emit('focus', i)"
            @keydown.space.prevent="emit('focus', i)"
            @mouseenter="hoveredIndex = i"
            @mouseleave="hoveredIndex = null"
          />
          <div
            v-if="filteredIndexes.length === 0"
            class="timeline-empty"
          >
            {{ $t('common.no_question') }}
          </div>
        </div>
      </div>

      <div class="anchor-list scroll-fade">
        <div
          v-for="i in filteredIndexes"
          :key="i"
          class="anchor-row"
          :class="{ active: i === selectedIndex }"
          role="button"
          tabindex="0"
          :aria-label="summary(i)"
          @click="emit('focus', i)"
          @keydown.enter.prevent="emit('focus', i)"
          @keydown.space.prevent="emit('focus', i)"
        >
          <span
            class="row-dot"
            aria-hidden
          />
          <span class="row-text">{{ summary(i) }}</span>
        </div>
        <div
          v-if="filteredIndexes.length === 0"
          class="list-empty"
        >
          {{ $t('chat.no_questions_in_this_session_yet') }}
        </div>
      </div>

    </template>

    <template v-else-if="view === 'sessions'">
      <ProjectSidebar
        ref="projectSidebar"
        @open-session="pickSession"
        @create-session="onProjectCreateSession"
        @open-canvas="emit('open-map')"
        @binding-changed="emit('binding-changed')"
      />

      <div class="sessions-divider">
        <span>{{ $t('chat.all_sessions') }}</span>
      </div>

      <div class="sessions-head">
        <Button
          block
          type="primary"
          size="small"
          @click="emit('create')"
        >
          <template #icon>
            <PlusOutlined />
          </template>
          {{ $t('chat.new_conversation') }}
        </Button>
        <div class="panel-search">
          <SearchOutlined class="search-icon" />
          <input
            v-model="sessionQuery"
            class="search-input"
            :placeholder="$t('chat.search_sessions')"
            :aria-label="$t('chat.search_sessions')"
          >
          <CloseOutlined
            v-if="sessionQuery"
            class="search-clear"
            @click="sessionQuery = ''"
          />
        </div>
        <div
          v-if="usedTags.length"
          class="tag-filter"
        >
          <button
            v-for="tag in usedTags"
            :key="tag"
            class="tag-chip"
            :class="{ active: activeTag === tag }"
            type="button"
            @click="toggleTag(tag)"
          >
            {{ tag }}
          </button>
        </div>
      </div>

      <div
        class="session-list scroll-fade"
        @keydown="onSessionListKeydown"
      >
        <div
          v-if="filteredSessions.length === 0"
          class="list-empty"
        >
          {{ $t('chat.no_conversations_yet') }}
        </div>
        <template
          v-for="group in groupedSessions"
          :key="group.label"
        >
          <div class="session-group-label">
            {{ group.label }}
          </div>
          <div
            v-for="s in group.sessions"
            :key="s.id"
            class="session-row"
            :class="{ active: s.id === activeSessionId, pinned: s.pinned, 'menu-open': menuSessionId === s.id }"
            role="button"
            tabindex="0"
            @click="pickSession(s.id)"
            @keydown.enter.prevent="pickSession(s.id)"
            @keydown.space.prevent="pickSession(s.id)"
          >
            <div class="session-info">
              <div class="session-title-line">
                <span
                  v-if="runningSessionIds.has(s.id)"
                  class="session-run-dot"
                  role="img"
                  :aria-label="$t('common.running_2')"
                />
                <PushpinOutlined
                  v-if="s.pinned"
                  class="pin-icon"
                />
                <span class="session-title">{{ s.title || $t('chat.new_conversation') }}</span>
                <span
                  v-if="s.parent_session_id"
                  class="session-branch"
                  :title="branchTip(s)"
                >{{ $t('common.branch') }}</span>
                <span
                  v-if="s.tag"
                  class="session-tag"
                >{{ s.tag }}</span>
              </div>
              <span class="session-time">{{ formatRelativeTime(s.updated_at || s.created_at, tr) }}</span>
            </div>
            <Dropdown
              trigger="click"
              placement="bottomRight"
              @open-change="(v: boolean) => onMenuOpenChange(v, s.id)"
            >
              <Button
                type="text"
                size="small"
                class="session-more-btn"
                :aria-label="$t('chat.session_action_name', { name: s.title || $t('chat.new_conversation') })"
                @click.stop
              >
                <template #icon>
                  <EllipsisOutlined />
                </template>
              </Button>
              <template #overlay>
                <Menu class="session-menu">
                  <MenuItem
                    key="rename"
                    @click="emit('rename', s.id, s.title || '')"
                  >
                    <EditOutlined class="menu-icon" />{{ $t('common.rename') }}
                  </MenuItem>
                  <MenuItem
                    key="pin"
                    @click="emit('pin', s.id, !s.pinned)"
                  >
                    <PushpinOutlined class="menu-icon" />{{ s.pinned ? $t('common.unpin') : $t('common.pin_to_top') }}
                  </MenuItem>
                  <MenuDivider />
                  <MenuItem
                    v-for="t in tagOptions"
                    :key="'tag-'+t"
                    @click="emit('tag', s.id, t)"
                  >
                    <TagOutlined class="menu-icon" />{{ $t('common.tag_label', { label: t }) }}
                  </MenuItem>
                  <MenuItem
                    key="tag-custom"
                    @click="openCustomTag(s.id)"
                  >
                    <EditOutlined class="menu-icon" />{{ $t('common.custom_tag_2') }}
                  </MenuItem>
                  <MenuItem
                    key="tag-clear"
                    @click="emit('tag', s.id, '')"
                  >
                    <CloseOutlined class="menu-icon" />{{ $t('common.clear_tags') }}
                  </MenuItem>
                  <MenuDivider />
                  <MenuItem
                    key="share"
                    @click="emit('share', s.id)"
                  >
                    <ShareAltOutlined class="menu-icon" />{{ $t('common.share') }}
                  </MenuItem>
                  <MenuDivider />
                  <MenuItem
                    key="delete"
                    danger
                    @click="emit('delete', s.id)"
                  >
                    <DeleteOutlined class="menu-icon" />{{ $t('common.delete') }}
                  </MenuItem>
                </Menu>
              </template>
            </Dropdown>
          </div>
        </template>
      </div>


      <Modal
        :open="!!customTagTarget"
        :title="tr('common.custom_tag')"
        :ok-text="tr('common.confirm')"
        :cancel-text="tr('common.cancel')"
        @ok="applyCustomTag"
        @cancel="customTagTarget = ''"
      >
        <Input
          v-model:value="customTagText"
          :maxlength="TAG_MAX_LEN"
          :placeholder="tr('common.enter_tag_name_max_64_chars')"
          @press-enter="applyCustomTag"
        />
      </Modal>
    </template>

    <template v-else-if="view === 'jobs'">
      <BackgroundJobsPanel
        :session-id="activeSessionId"
        :active="open"
      />
    </template>

    <template v-else-if="view === 'plugin'">
      <div
        v-if="activePluginSurface"
        class="plugin-panel"
      >
        <div
          v-if="pluginSurfaces.length > 1"
          class="plugin-tabs"
          role="tablist"
        >
          <button
            v-for="surface in pluginSurfaces"
            :key="surface.name"
            type="button"
            class="plugin-tab"
            :class="{ active: surface.name === activePluginSurface.name }"
            role="tab"
            :aria-selected="surface.name === activePluginSurface.name"
            @click="activePluginName = surface.name"
          >
            {{ surface.name }}
          </button>
        </div>
        <PluginSurface
          :key="activePluginSurface.name"
          class="plugin-panel-frame"
          :plugin="activePluginSurface.name"
          :entry="activePluginSurface.entry"
          :title="activePluginSurface.title"
          @message="onPluginMessage"
        />
      </div>
      <div
        v-else
        class="list-empty"
      >
        {{ $t('common.empty') }}
      </div>
    </template>
  </div>
</template>

<style scoped>
.side-panel {
  position: absolute;
  top: 0; right: 0; bottom: 0;
  width: 320px;
  z-index: var(--z-page-panel);
  display: flex; flex-direction: column;
  background: var(--bg-card);
  border-inline-start: var(--hairline-width) solid var(--border);
  box-shadow: var(--sig-shadow-hover);
  transform: translateX(100%);
  visibility: hidden;
  transition: transform var(--dur-normal) ease, visibility var(--dur-normal);
  touch-action: pan-y;
  will-change: transform;
}
.side-panel.open { transform: translateX(0); visibility: visible; }
.side-panel.dragging { transition: none; }
@media (max-width: 768px) { .side-panel { width: 100%; } }
@media (min-width: 1025px) {
  .side-panel {
    position: relative; top: auto; right: auto; bottom: auto;
    width: 300px; z-index: auto;
    flex: none;
    transform: none; visibility: visible;
    box-shadow: none;
  }
  .side-panel:not(.open) { display: none; }
}
@media (max-width: 1024px) { .side-panel { width: min(420px, 100%); } }
@media (max-width: 768px) {
  .session-picker, .session-back { height: 36px; }
  .toolbar-close { padding: 10px; font-size: var(--fs-base); }
  .session-more-btn { width: 36px; height: 36px; }
  .anchor-row { min-height: 36px; }
  .tag-chip { min-height: 32px; }
}
@media (max-width: 576px) { .side-panel { width: 100%; } }
@media (hover: none) { .session-more-btn { opacity: 1; } }

.panel-toolbar {
  flex: none; display: flex; align-items: center; gap: 8px;
  height: 44px; padding: 0 12px;
  border-bottom: var(--hairline-width) solid var(--border);
}
.session-picker, .session-back {
  flex: 1; min-width: 0; display: flex; align-items: center; gap: 6px;
  height: 28px; padding: 0 8px; border: none; border-radius: var(--sig-radius-button);
  background: transparent; color: var(--text-primary);
  font-size: var(--fs-sm); font-weight: var(--fw-semibold); cursor: pointer;
  transition: background var(--dur-fast) ease;
}
.session-picker:hover, .session-back:hover { background: var(--bg-hover); }
.session-picker-name { flex: 1; min-width: 0; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; text-align: start; }
.session-picker-arrow { flex: none; font-size: var(--fs-xs); color: var(--text-tertiary); }
.toolbar-close { flex: none; font-size: var(--fs-sm); color: var(--text-tertiary); cursor: pointer; padding: 4px; border-radius: var(--radius-sm); transition: color var(--dur-fast) ease, background var(--dur-fast) ease; }
.toolbar-close:hover { color: var(--text-primary); background: var(--bg-hover); }

.panel-context { flex: none; padding: 8px 12px 0; }
.ctx-title { display: block; font-size: var(--fs-xs); color: var(--text-tertiary); margin-bottom: 6px; }
.ctx-chips { display: flex; flex-wrap: wrap; gap: 6px; }
.ctx-chip {
  display: inline-flex; align-items: center; gap: 6px;
  padding: 2px 8px; border-radius: var(--sig-radius-button);
  box-shadow: inset 0 0 0 var(--hairline-width) var(--border); background: var(--bg-card);
  color: var(--text-secondary); font-size: var(--fs-xs);
  transition: box-shadow var(--dur-fast) ease, color var(--dur-fast) ease;
}
.ctx-chip:hover { box-shadow: inset 0 0 0 var(--hairline-width) var(--primary); color: var(--primary); }
.ctx-chip-label { max-width: 160px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.ctx-chip-remove {
 font-size: var(--fs-xs); color: var(--text-tertiary); cursor: pointer;
  transition: color var(--dur-fast) ease, background-color var(--dur-fast) ease, border-color var(--dur-fast) ease;
}
.ctx-chip-remove:hover { color: var(--danger, var(--error)); }

.ctx-weights { margin-top: 6px; }
.weights-head {
  display: inline-flex; align-items: center; gap: 6px;
  padding: 2px 6px; border: none; background: none; cursor: pointer;
  font-size: var(--fs-xs); color: var(--text-tertiary); border-radius: var(--sig-radius-button);
  transition: color var(--dur-fast) ease, background-color var(--dur-fast) ease;
}
.weights-head:hover { color: var(--primary); background: var(--primary-bg); }
.weights-title { white-space: nowrap; }
.weights-arrow { transition: transform var(--dur-fast) ease; }
.weights-arrow.expanded { transform: rotate(180deg); }
.weights-body { display: flex; flex-direction: column; gap: 4px; margin-top: 4px; }
.weight-row { display: flex; align-items: center; gap: 8px; font-size: var(--fs-xs); color: var(--text-secondary); }
.weight-name { flex: 0 1 40%; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.weight-slider { flex: 1 1 auto; min-width: 0; accent-color: var(--primary); }
.weight-value { flex: none; font-variant-numeric: tabular-nums; color: var(--text-tertiary); }

.panel-search { flex: none; display: flex; align-items: center; gap: 4px; margin: 8px 12px 0; padding: 0 8px; height: 28px; background: var(--bg-secondary); border-radius: var(--sig-radius-button); }
.search-icon { font-size: var(--fs-xs); color: var(--text-tertiary); }
.search-input { flex: 1; border: none; outline: none; background: none; font-size: var(--fs-xs); color: var(--text-primary); }
.panel-search:focus-within { box-shadow: 0 0 0 var(--focus-ring-width) var(--focus-ring-glow); }
.search-clear {
 font-size: var(--fs-xs); color: var(--text-tertiary); cursor: pointer;
  transition: color var(--dur-fast) ease, background-color var(--dur-fast) ease, border-color var(--dur-fast) ease;
}
.search-clear:hover { color: var(--primary); }

.timeline {
  flex: none; display: grid; grid-template-columns: 44px minmax(0, 1fr);
  height: 50px; margin-top: 8px; overflow: hidden;
  border-bottom: var(--hairline-width) solid var(--border);
  background: var(--bg-secondary);
  user-select: none;
}
.timeline-labels { position: relative; border-inline-end: var(--hairline-width) solid var(--border); color: var(--text-tertiary); font-size: var(--fs-xs); line-height: 1; }
.timeline-labels span { position: absolute; right: 3px; height: 8px; display: flex; align-items: center; }
.timeline-labels span:nth-child(1) { top: 7px; }
.timeline-labels span:nth-child(2) { top: 21px; }
.timeline-labels span:nth-child(3) { top: 35px; }
.timeline-track { position: relative; overflow: hidden; cursor: crosshair; }
.timeline-span {
  position: absolute; top: 21px; height: 8px; min-width: 2px;
  border-radius: 1px;
  background: var(--primary);
  opacity: 0.78;
  transition: opacity var(--dur-fast) ease;
}
.timeline-span[data-hovered='true']:not([data-current='true']) {
  opacity: 1;
  box-shadow: 0 0 0 1px var(--bg-secondary), 0 0 0 2px color-mix(in srgb, var(--primary) 80%, transparent);
}
.timeline-span[data-selected='false'] { opacity: 0.2; }
.timeline-span[data-current='true'] { opacity: 1; }
.timeline-empty { position: absolute; top: 50%; left: 50%; transform: translate(-50%, -50%); color: var(--text-tertiary); font-size: var(--fs-xs); }

.anchor-list { flex: 1; overflow-y: auto; padding: 6px; scrollbar-width: thin; scrollbar-color: var(--text-disabled) transparent; }
.anchor-row { display: flex; align-items: center; gap: 8px; padding: 7px 8px; border-radius: var(--sig-radius-button); cursor: pointer; transition: background var(--dur-fast) ease; }
.anchor-row:hover { background: var(--bg-hover); }
.anchor-row.active { background: var(--primary-bg); }
.row-dot { flex: none; width: 6px; height: 6px; border-radius: 50%; background: var(--primary); }
.row-text { flex: 1; min-width: 0; font-size: var(--fs-xs); color: var(--text-secondary); white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.anchor-row.active .row-text { color: var(--primary); font-weight: var(--fw-semibold); }
.list-empty { padding: 20px 8px; text-align: center; color: var(--text-muted); font-size: var(--fs-xs); }

.sessions-head { flex: none; display: flex; flex-direction: column; gap: 8px; padding: 10px 12px 0; }
.sessions-divider {
  flex: none;
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 10px 12px 0;
  font-size: var(--fs-xs);
  font-weight: 600;
  color: var(--text-secondary);
  text-transform: uppercase;
  letter-spacing: 0.04em;
}
.sessions-divider::after {
  content: '';
  flex: 1;
  height: 1px;
  background: var(--border-color);
}
.session-list { flex: 1; overflow-y: auto; padding: 6px; scrollbar-width: thin; scrollbar-color: var(--text-disabled) transparent; }

.tag-filter { display: flex; gap: 6px; padding: 4px 12px 8px; flex-wrap: wrap; }
.tag-chip { padding: 2px 10px; border-radius: var(--sig-radius-button); box-shadow: inset 0 0 0 var(--hairline-width) var(--border); background: var(--bg-card); color: var(--text-tertiary); font-size: var(--fs-xs); cursor: pointer; transition: box-shadow var(--dur-fast), color var(--dur-fast); }
.tag-chip:hover { box-shadow: inset 0 0 0 var(--hairline-width) var(--primary); color: var(--primary); }
.tag-chip:active { animation: cdsPillDip var(--dur-snap) var(--ease-snap); }
.tag-chip.active { background: var(--primary); color: var(--on-solid); box-shadow: inset 0 0 0 var(--hairline-width) var(--primary); }
.session-tag { display: inline-block; padding: 0 6px; border-radius: var(--sig-radius-card); background: var(--bg-hover); color: var(--text-tertiary); font-size: var(--fs-xs); line-height: 16px; margin-inline-start: 4px; flex-shrink: 0; }
.session-branch { display: inline-block; padding: 0 6px; border-radius: var(--sig-radius-card); background: var(--primary-bg); color: var(--primary); font-size: var(--fs-xs); line-height: 16px; margin-inline-start: 4px; flex-shrink: 0; }
.session-group-label { font-size: var(--fs-xs); font-weight: var(--fw-semibold); color: var(--text-tertiary); padding: 12px 8px 4px; text-transform: uppercase; letter-spacing: 0.5px; }
.session-row {
  content-visibility: auto;
  contain-intrinsic-size: auto 44px;
  display: flex; align-items: center; gap: 4px;
  padding: 0 10px; height: 40px; border-radius: var(--sig-radius-card);
  cursor: pointer; margin-bottom: 1px;
  transition: background var(--dur-fast) ease;
  position: relative;
}
.session-row:hover, .session-row.menu-open { background: var(--bg-hover); }
.session-row.active { background: var(--primary-bg); }
.session-row.active::before {
  content: ''; position: absolute; left: 0; top: 8px; bottom: 8px;
  width: 2px; border-radius: 1px; background: var(--primary);
}
.session-info { flex: 1; min-width: 0; display: flex; flex-direction: column; gap: 1px; }
.session-title-line { display: flex; align-items: center; gap: 4px; min-width: 0; }
.session-run-dot {
  flex: none; width: 6px; height: 6px; border-radius: 50%;
  background: var(--primary);
  animation: sessionRunBreath var(--dur-pulse) ease-in-out infinite;
}
@keyframes sessionRunBreath {
  0%, 100% { box-shadow: 0 0 0 0 var(--ring-outer); opacity: 1; }
  50% { box-shadow: 0 0 0 3px var(--ring-outer); opacity: 0.65; }
}
.pin-icon { flex: none; font-size: var(--fs-xs); color: var(--primary); }
.session-title { font-size: var(--fs-sm); color: var(--text-primary); white-space: nowrap; overflow: hidden; text-overflow: ellipsis; line-height: 18px; }
.session-row.active .session-title { color: var(--primary); font-weight: var(--fw-semibold); }
.session-time { font-size: var(--fs-xs); color: var(--text-muted); line-height: 14px; }
.session-more-btn { opacity: 0; flex-shrink: 0; width: 22px; height: 22px; color: var(--text-muted); }
.session-row:hover .session-more-btn, .session-row.menu-open .session-more-btn { opacity: 1; }
.session-more-btn:hover { color: var(--text-primary); }
.session-menu { --session-menu-r: var(--sig-radius-code); --session-menu-pad: 4px; --session-menu-inner-r: max(0px, calc(var(--session-menu-r) - var(--session-menu-pad))); min-width: 148px; border-radius: var(--session-menu-r); padding: var(--session-menu-pad); box-shadow: var(--shadow-lg); }
.session-menu :deep(.ant-dropdown-menu-item) { display: flex; align-items: center; gap: 8px; font-size: var(--fs-sm); border-radius: var(--session-menu-inner-r, var(--sig-radius-button)); }
.menu-icon { font-size: var(--fs-base); }

.plugin-panel { flex: 1; min-height: 0; display: flex; flex-direction: column; }
.plugin-tabs {
  flex: none; display: flex; gap: 4px; padding: 8px 12px 0;
  overflow-x: auto; scrollbar-width: none;
}
.plugin-tabs::-webkit-scrollbar { display: none; }
.plugin-tab {
  flex: none; padding: 2px 10px; border: none; cursor: pointer;
  border-radius: var(--sig-radius-button);
  background: transparent; color: var(--text-tertiary); font-size: var(--fs-xs);
  box-shadow: inset 0 0 0 var(--hairline-width) var(--border);
  transition: color var(--dur-fast) ease, box-shadow var(--dur-fast) ease;
}
.plugin-tab:hover { color: var(--text-primary); }
.plugin-tab.active { color: var(--primary); box-shadow: inset 0 0 0 var(--hairline-width) var(--primary); }
.plugin-panel-frame { flex: 1; min-height: 0; margin-top: 8px; }
</style>
