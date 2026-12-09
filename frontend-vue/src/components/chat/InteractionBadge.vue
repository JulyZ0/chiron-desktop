<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { Badge } from 'ant-design-vue'
import {
  createUserEventsConnection,
  listMyPendingInteractions,
  type PendingInteraction,
} from '../../api/interactions'
import type { SSEHandle } from '../../api'
import { INTERACTIONS_CHANGED_EVENT, pendingUnionCount } from './pendingReconcile'

const props = defineProps<{
  pollMs?: number
  liveIds?: string[]
}>()
const emit = defineEmits<{ (e: 'select', sessionId: string): void }>()

const items = ref<PendingInteraction[]>([])
const source = ref<SSEHandle | null>(null)
let timer: ReturnType<typeof setInterval> | null = null

const count = computed(() => pendingUnionCount(
  items.value,
  (props.liveIds || []).map((id) => ({ id, kind: 'approval' as const })),
))

async function refresh() {
  try {
    items.value = await listMyPendingInteractions()
  } catch {
  }
}

function openFirst() {
  const sessionId = items.value[0]?.session_id
  if (sessionId) emit('select', sessionId)
}

function onInteractionsChanged() {
  void refresh()
}

onMounted(() => {
  void refresh()
  timer = setInterval(() => void refresh(), props.pollMs ?? 30_000)
  window.addEventListener(INTERACTIONS_CHANGED_EVENT, onInteractionsChanged)
  try {
    source.value = createUserEventsConnection(() => void refresh())
  } catch {
    source.value = null
  }
})

onBeforeUnmount(() => {
  if (timer) clearInterval(timer)
  timer = null
  window.removeEventListener(INTERACTIONS_CHANGED_EVENT, onInteractionsChanged)
  source.value?.close()
  source.value = null
})
</script>

<template>
  <button
    v-if="count > 0"
    type="button"
    class="interaction-badge toolbar-btn"
    :title="$t('agent.pending_interactions_title')"
    @click="openFirst"
  >
    <Badge :count="count" :overflow-count="99" />
  </button>
</template>

<style scoped>
.interaction-badge {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  border: none;
  background: transparent;
  cursor: pointer;
  padding: 0;
  overflow: visible;
  transition: color var(--dur-fast) ease, background-color var(--dur-fast) ease, border-color var(--dur-fast) ease;
}
.interaction-badge:hover { background: var(--bg-hover); }
</style>
