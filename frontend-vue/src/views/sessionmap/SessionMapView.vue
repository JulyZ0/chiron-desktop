<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'

import { serverErrorMessage } from '../../utils/apiError'
import type { ChatSession } from '../../components/chat/chat-types'
import CardInspector from './components/CardInspector.vue'
import DraftComposer from './components/DraftComposer.vue'
import ForkDialog from './components/ForkDialog.vue'
import ImportPicker from './components/ImportPicker.vue'
import MapCanvas from './components/MapCanvas.vue'
import ThreadDetail from './components/ThreadDetail.vue'
import { getForkPoints } from './api'
import {
  createSession,
  forkSession,
  sendMessage,
  type ForkMode,
  type ForkTier,
  type MapActionDeps,
} from './useMapActions'
import type { ForkPoint } from './types'
import { ancestorsToExpand, buildMapGraph, findCardBySession } from './useSessionMapGraph'
import { layoutNodes } from './useMapLayout'
import { useSessionMapWorkspace } from './useSessionMapWorkspace'

const props = defineProps<{
  sessions: readonly ChatSession[]
  activeSessionId?: string
  runningSessionIds?: readonly string[]
  streamPreviews?: Record<string, string>
  buildLlmConfig?: () => Record<string, unknown>
}>()

const emit = defineEmits<{
  close: []
  'switch-session': [sessionId: string]
  'refresh-sessions': []
}>()

const { t } = useI18n()

const deps: MapActionDeps = { buildLlmConfig: props.buildLlmConfig }

const {
  workspaces,
  activeId,
  nodes,
  loading,
  loadError,
  saveError,
  load,
  select,
  removeActive,
  addNode,
  dropNode,
  dragNode,
  collapseNode,
  replaceNodes,
  flush,
} = useSessionMapWorkspace()

const selectedCardId = ref('')
const detailCardId = ref('')
const followupCardId = ref('')
const followupText = ref('')
const draftOpen = ref(false)
const draftBusy = ref(false)
const draftError = ref('')
const importOpen = ref(false)
const importBusy = ref(false)
const actionError = ref('')
const deleteArmed = ref(false)
let deleteTimer: ReturnType<typeof setTimeout> | null = null

const forkCardId = ref('')
const forkBusy = ref(false)
const forkError = ref('')
const forkLoading = ref(false)
const forkPoints = ref<ForkPoint[]>([])
const forkTotal = ref(0)

const sessionIndex = computed(() => new Map(props.sessions.map(s => [s.id, s])))

const collapsedIds = computed(() => new Set(nodes.value.filter(n => n.collapsed).map(n => n.id)))

const runningIds = computed(() => new Set(props.runningSessionIds ?? []))

const graph = computed(() =>
  buildMapGraph(nodes.value, {
    sessions: sessionIndex.value,
    collapsed: collapsedIds.value,
    running: runningIds.value,
  }),
)

const selectedCard = computed(() => graph.value.cards.find(c => c.id === selectedCardId.value) ?? null)
const detailCard = computed(() => graph.value.cards.find(c => c.id === detailCardId.value) ?? null)
const followupCard = computed(() => graph.value.cards.find(c => c.id === followupCardId.value) ?? null)
const existingSessionIds = computed(() => nodes.value.map(n => n.session_id ?? '').filter(Boolean))

void load()

watch(graph, (g) => {
  const ids = new Set(g.cards.map(c => c.id))
  if (selectedCardId.value && !ids.has(selectedCardId.value)) selectedCardId.value = ''
  if (detailCardId.value && !ids.has(detailCardId.value)) detailCardId.value = ''
  if (followupCardId.value && !ids.has(followupCardId.value)) followupCardId.value = ''
})

function openDetail(cardId: string) {
  detailCardId.value = cardId
  selectedCardId.value = cardId
}

function startFollowup(cardId: string) {
  const card = graph.value.cards.find(c => c.id === cardId)
  if (!card?.hasSession) return
  followupCardId.value = cardId
  followupText.value = ''
}

async function submitFollowup() {
  const card = followupCard.value
  const text = followupText.value.trim()
  if (!card?.sessionId || !text) return
  actionError.value = ''
  try {
    await sendMessage(card.sessionId, text, { followup: true, deps })
    followupText.value = ''
    followupCardId.value = ''
    emit('switch-session', card.sessionId)
  } catch {
    actionError.value = t('chat.sessionmap.serviceFailed')
  }
}

async function openFork(cardId: string) {
  const card = graph.value.cards.find(c => c.id === cardId)
  if (!card?.sessionId) return
  actionError.value = ''
  forkError.value = ''
  forkPoints.value = []
  forkTotal.value = 0
  forkCardId.value = cardId
  forkLoading.value = true
  try {
    const result = await getForkPoints(card.sessionId)
    if (forkCardId.value !== cardId) return
    forkPoints.value = result.points
    forkTotal.value = result.total
  } catch (e) {
    if (forkCardId.value === cardId) {
      forkError.value = serverErrorMessage(e, t('chat.sessionmap.forkLoadFailed'))
    }
  } finally {
    if (forkCardId.value === cardId) forkLoading.value = false
  }
}

function closeFork() {
  if (forkBusy.value) return
  forkCardId.value = ''
  forkError.value = ''
  forkPoints.value = []
  forkTotal.value = 0
}

const forkCard = computed(() => graph.value.cards.find(c => c.id === forkCardId.value) ?? null)

async function confirmFork(payload: { tier: ForkTier; fromIndex: number; mode?: ForkMode }) {
  const card = forkCard.value
  if (!card?.sessionId || forkBusy.value) return
  forkBusy.value = true
  forkError.value = ''
  try {
    await flush()
    const created = await forkSession(
      card.sessionId,
      { tier: payload.tier, fromIndex: payload.fromIndex, mode: payload.mode },
      card.title,
    )
    addNode({
      sessionId: created.id,
      title: created.title,
      parentNodeId: card.id,
      branchFromSeq: payload.fromIndex,
    })
    forkBusy.value = false
    closeFork()
    emit('switch-session', created.id)
    emit('refresh-sessions')
  } catch (e) {
    forkError.value = serverErrorMessage(e, t('chat.sessionmap.serviceFailed'))
    forkBusy.value = false
  }
}

function archive(cardId: string) {
  dropNode(cardId)
  if (selectedCardId.value === cardId) selectedCardId.value = ''
  if (detailCardId.value === cardId) detailCardId.value = ''
}

function moveCard(payload: { id: string; x: number; y: number }) {
  dragNode(payload.id, { x: payload.x, y: payload.y })
}

function toggleCollapse(cardId: string) {
  collapseNode(cardId)
}

async function submitDraft(payload: { title: string; text: string }) {
  draftBusy.value = true
  draftError.value = ''
  try {
    const created = await createSession(payload.title, deps, t('chat.sessionmap.newSession'))
    await sendMessage(created.id, payload.text, { deps })
    addNode({ sessionId: created.id, title: created.title })
    draftOpen.value = false
    emit('switch-session', created.id)
  } catch {
    draftError.value = t('chat.sessionmap.serviceFailed')
  } finally {
    draftBusy.value = false
  }
}

function confirmImport(sessionIds: string[]) {
  actionError.value = ''
  for (const id of sessionIds) {
    addNode({ sessionId: id, title: sessionIndex.value.get(id)?.title ?? '' })
  }
  importOpen.value = false
}

function tidy() {
  replaceNodes(layoutNodes(nodes.value))
}

function focusActive() {
  const sid = props.activeSessionId ?? ''
  if (!sid) return
  const card = findCardBySession(graph.value.cards, sid)
  const targetId = card?.id ?? nodes.value.find(n => n.session_id === sid)?.id
  if (!targetId) return
  const expand = new Set(ancestorsToExpand(nodes.value, targetId))
  if (expand.size > 0) {
    replaceNodes(nodes.value.map(n => (expand.has(n.id) ? { ...n, collapsed: false } : n)))
  }
  selectedCardId.value = targetId
}

async function armDelete() {
  if (!deleteArmed.value) {
    deleteArmed.value = true
    deleteTimer = setTimeout(() => {
      deleteArmed.value = false
      deleteTimer = null
    }, 3000)
    return
  }
  if (deleteTimer) clearTimeout(deleteTimer)
  deleteTimer = null
  deleteArmed.value = false
  await removeActive()
}
</script>

<template>
  <div class="map-view">
    <header class="map-view-bar">
      <h2 class="map-view-heading">
        {{ t('chat.session_map') }}
      </h2>

      <label
        class="map-view-label"
        for="map-workspace"
      >{{ t('chat.sessionmap.workspace') }}</label>
      <select
        id="map-workspace"
        class="map-view-select"
        :value="activeId"
        @change="select(($event.target as HTMLSelectElement).value)"
      >
        <option
          v-for="item in workspaces"
          :key="item.id"
          :value="item.id"
        >
          {{ item.name }}
        </option>
      </select>

      <div class="map-view-actions is-trailing">
        <button
          type="button"
          class="map-view-btn"
          @click="tidy"
        >
          {{ t('chat.sessionmap.layout') }}
        </button>
        <button
          type="button"
          class="map-view-btn"
          :disabled="!activeSessionId"
          @click="focusActive"
        >
          {{ t('chat.sessionmap.focusActive') }}
        </button>
        <button
          type="button"
          class="map-view-btn"
          @click="importOpen = true"
        >
          {{ t('chat.sessionmap.import') }}
        </button>
        <button
          type="button"
          class="map-view-btn"
          @click="draftOpen = true"
        >
          {{ t('chat.sessionmap.draft') }}
        </button>
        <button
          type="button"
          class="map-view-btn"
          @click="load()"
        >
          {{ t('chat.sessionmap.refreshCanvas') }}
        </button>
        <button
          type="button"
          class="map-view-btn"
          :class="{ 'is-danger': deleteArmed }"
          @click="armDelete"
        >
          {{ deleteArmed ? t('chat.sessionmap.deleteCanvasConfirm') : t('chat.sessionmap.deleteCanvas') }}
        </button>
        <button
          type="button"
          class="map-view-btn"
          @click="emit('close')"
        >
          {{ t('chat.sessionmap.close') }}
        </button>
      </div>
    </header>

    <p
      v-if="actionError || saveError || loadError"
      class="map-view-error"
      role="alert"
    >
      {{ actionError || saveError || loadError }}
    </p>

    <div class="map-view-body">
      <div class="map-view-canvas">
        <MapCanvas
          :cards="graph.cards"
          :edges="graph.edges"
          :active-id="selectedCardId"
          :stream-previews="streamPreviews"
          @move-card="moveCard"
          @select-card="selectedCardId = $event"
          @toggle-collapse="toggleCollapse"
          @open-detail="openDetail"
          @fork="openFork"
          @followup="startFollowup"
        />
        <p
          v-if="loading"
          class="map-view-note"
        >
          {{ t('chat.sessionmap.loading') }}
        </p>
      </div>

      <aside class="map-view-side">
        <DraftComposer
          v-if="draftOpen"
          :busy="draftBusy"
          :error="draftError"
          @submit="submitDraft"
          @cancel="draftOpen = false"
        />

        <ImportPicker
          v-if="importOpen"
          :sessions="sessions"
          :existing="existingSessionIds"
          :busy="importBusy"
          @import="confirmImport"
          @cancel="importOpen = false"
        />

        <ForkDialog
          v-if="forkCard"
          :source-title="forkCard.title"
          :points="forkPoints"
          :total="forkTotal"
          :loading="forkLoading"
          :busy="forkBusy"
          :error="forkError"
          @confirm="confirmFork"
          @cancel="closeFork"
        />

        <form
          v-if="followupCard"
          class="map-view-followup"
          @submit.prevent="submitFollowup"
        >
          <label
            class="map-view-label"
            for="map-followup-text"
          >{{ t('chat.sessionmap.followupHere') }}</label>
          <textarea
            id="map-followup-text"
            v-model="followupText"
            class="map-view-textarea"
            rows="3"
            :placeholder="t('chat.sessionmap.followupPlaceholder')"
          />
          <div class="map-view-actions">
            <button
              type="submit"
              class="map-view-btn is-primary"
              :disabled="!followupText.trim()"
            >
              {{ t('chat.sessionmap.followupSend') }}
            </button>
            <button
              type="button"
              class="map-view-btn"
              @click="followupCardId = ''"
            >
              {{ t('chat.sessionmap.cancel') }}
            </button>
          </div>
        </form>

        <ThreadDetail
          v-if="detailCard?.sessionId"
          :session-id="detailCard.sessionId"
          :title="detailCard.title"
          @close="detailCardId = ''"
        />

        <CardInspector
          v-if="selectedCard"
          :card="selectedCard"
          editable
          @close="selectedCardId = ''"
          @followup="startFollowup(selectedCard.id)"
          @fork="openFork(selectedCard.id)"
          @meta-updated="emit('refresh-sessions')"
        />

        <button
          v-if="selectedCard"
          type="button"
          class="map-view-btn is-danger"
          @click="archive(selectedCard.id)"
        >
          {{ t('chat.sessionmap.archive') }}
        </button>
      </aside>
    </div>
  </div>
</template>

<style scoped>
.map-view {
  display: flex;
  flex-direction: column;
  block-size: 100%;
  min-block-size: 0;
  background: var(--bg-page);
  color: var(--text-primary);
}

.map-view-bar {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  padding: 8px 12px;
  border-block-end: var(--hairline-width) solid var(--border-default);
  background: var(--bg-card);
}

.map-view-heading {
  margin: 0;
  font-size: var(--fs-sm);
  font-weight: var(--fw-semibold);
}

.map-view-label {
  font-size: var(--fs-xs);
  color: var(--text-secondary);
}

.map-view-select {
  padding: 2px 6px;
  border: var(--hairline-width) solid var(--border-default);
  border-radius: var(--radius-sm);
  background: var(--bg-base);
  color: var(--text-primary);
  font-size: var(--fs-xs);
}

.map-view-actions {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}

.map-view-actions.is-trailing {
  margin-inline-start: auto;
}

.map-view-btn {
  padding: 3px 10px;
  border: var(--hairline-width) solid var(--border-default);
  border-radius: var(--radius-sm);
  background: var(--bg-secondary);
  color: var(--text-secondary);
  font-size: var(--fs-xs);
  cursor: pointer;
  transition: background var(--dur-fast), color var(--dur-fast);
}

.map-view-btn:hover:not(:disabled) {
  background: var(--bg-card);
  color: var(--primary);
  border-color: var(--primary);
}

.map-view-btn.is-primary {
  border-color: var(--primary);
  background: var(--primary);
  color: var(--bg-card);
}

.map-view-btn.is-danger {
  border-color: var(--warning);
  color: var(--warning);
}

.map-view-btn:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}

.map-view-btn:focus-visible,
.map-view-select:focus-visible,
.map-view-textarea:focus-visible {
  outline: 2px solid var(--border-focus);
  outline-offset: 1px;
}

.map-view-error {
  margin: 0;
  padding: 6px 12px;
  background: var(--bg-secondary);
  color: var(--warning);
  font-size: var(--fs-xs);
}

.map-view-body {
  display: flex;
  flex: 1;
  gap: 12px;
  min-block-size: 0;
  padding: 12px;
}

.map-view-canvas {
  position: relative;
  flex: 1;
  min-inline-size: 0;
  min-block-size: 0;
}

.map-view-side {
  display: flex;
  flex-direction: column;
  gap: 10px;
  inline-size: 320px;
  min-block-size: 0;
  overflow-y: auto;
}

.map-view-followup {
  display: flex;
  flex-direction: column;
  gap: 6px;
  padding: 10px;
  border: var(--hairline-width) solid var(--border-default);
  border-radius: var(--radius-lg);
  background: var(--bg-card);
}

.map-view-textarea {
  padding: 4px 8px;
  border: var(--hairline-width) solid var(--border-default);
  border-radius: var(--radius-sm);
  background: var(--bg-base);
  color: var(--text-primary);
  font-family: inherit;
  font-size: var(--fs-sm);
  resize: vertical;
}

.map-view-note {
  position: absolute;
  inset-block-start: 50%;
  inset-inline-start: 50%;
  transform: translate(-50%, -50%);
  margin: 0;
  color: var(--text-tertiary);
  font-size: var(--fs-sm);
  pointer-events: none;
}

@media (max-width: 768px) {
  .map-view-body {
    flex-direction: column;
  }

  .map-view-canvas {
    min-block-size: 440px;
  }

  .map-view-side {
    inline-size: auto;
    max-block-size: 50vh;
  }
}
</style>
