<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'

import { getChatSessionMessages } from '../../../api'
import { updateSessionMeta } from '../useMapActions'
import type { MapCard } from '../useSessionMapGraph'

const props = defineProps<{
  card: MapCard
  editable?: boolean
}>()

const emit = defineEmits<{
  close: []
  followup: []
  fork: []
  'meta-updated': [patch: { alias: string; tag: string }]
}>()

const { t } = useI18n()

interface RawMessage {
  role?: string
  content?: string
  tool_calls?: string
}

const loading = ref(false)
const failed = ref(false)
const messages = ref<RawMessage[]>([])

async function load() {
  const sessionId = props.card.sessionId
  if (!sessionId) {
    messages.value = []
    failed.value = false
    return
  }
  loading.value = true
  failed.value = false
  try {
    const res = await getChatSessionMessages(sessionId)
    const payload = (res?.messages ? res : (res?.data ?? {})) as { messages?: unknown[] }
    messages.value = Array.isArray(payload.messages) ? (payload.messages as RawMessage[]) : []
  } catch {
    failed.value = true
    messages.value = []
  } finally {
    loading.value = false
  }
}

watch(() => props.card.sessionId, load, { immediate: true })

function countToolCalls(raw?: string): number {
  if (!raw) return 0
  try {
    const parsed: unknown = JSON.parse(raw)
    return Array.isArray(parsed) ? parsed.length : 0
  } catch {
    return 0
  }
}

const stats = computed(() => {
  const list = messages.value
  let turns = 0
  let tools = 0
  for (const m of list) {
    if (m.role === 'user') turns += 1
    tools += countToolCalls(m.tool_calls)
  }
  return { turns, tools, messages: list.length }
})

const aliasDraft = ref('')
const tagDraft = ref('')
const saving = ref(false)
const saveError = ref('')

watch(
  () => [props.card.id, props.card.alias, props.card.tag] as const,
  () => {
    aliasDraft.value = props.card.alias ?? ''
    tagDraft.value = props.card.tag ?? ''
    saveError.value = ''
  },
  { immediate: true },
)

const dirty = computed(
  () => aliasDraft.value !== (props.card.alias ?? '') || tagDraft.value !== (props.card.tag ?? ''),
)

async function save() {
  const sessionId = props.card.sessionId
  if (!sessionId || !dirty.value || saving.value) return
  saving.value = true
  saveError.value = ''
  try {
    const alias = aliasDraft.value.trim()
    const tag = tagDraft.value.trim()
    await updateSessionMeta(sessionId, { alias, tag })
    emit('meta-updated', { alias, tag })
  } catch {
    saveError.value = t('chat.sessionmap.serviceFailed')
  } finally {
    saving.value = false
  }
}

const forkPoint = computed(() => {
  if (props.card.branchFromSeq > 0) return props.card.branchFromSeq
  return stats.value.turns
})
</script>

<template>
  <aside
    class="map-inspector"
    :aria-label="t('chat.sessionmap.inspector')"
  >
    <header class="map-inspector-head">
      <h3 class="map-inspector-title">
        {{ card.title || t('chat.sessionmap.untitled') }}
      </h3>
      <button
        type="button"
        class="map-inspector-close"
        :aria-label="t('chat.sessionmap.cancel')"
        @click="emit('close')"
      >
        <span aria-hidden="true">×</span>
      </button>
    </header>

    <p
      v-if="failed"
      class="map-inspector-note"
    >
      {{ t('chat.sessionmap.serviceFailed') }}
    </p>

    <dl class="map-inspector-stats">
      <div class="map-inspector-stat">
        <dt>{{ t('chat.sessionmap.turns') }}</dt>
        <dd>{{ stats.turns }}</dd>
      </div>
      <div class="map-inspector-stat">
        <dt>{{ t('chat.sessionmap.tools') }}</dt>
        <dd>{{ stats.tools }}</dd>
      </div>
      <div class="map-inspector-stat">
        <dt>{{ t('chat.sessionmap.messages') }}</dt>
        <dd>{{ stats.messages }}</dd>
      </div>
    </dl>

    <p
      v-if="loading"
      class="map-inspector-note"
    >
      {{ t('chat.sessionmap.loading') }}
    </p>

    <template v-if="editable && card.hasSession">
      <div class="map-inspector-field">
        <label
          class="map-inspector-label"
          for="map-inspector-alias"
        >{{ t('chat.sessionmap.alias') }}</label>
        <input
          id="map-inspector-alias"
          v-model="aliasDraft"
          class="map-inspector-input"
          type="text"
          maxlength="64"
          :placeholder="t('chat.sessionmap.aliasPlaceholder')"
        >
      </div>

      <div class="map-inspector-field">
        <label
          class="map-inspector-label"
          for="map-inspector-tag"
        >{{ t('chat.sessionmap.tag') }}</label>
        <input
          id="map-inspector-tag"
          v-model="tagDraft"
          class="map-inspector-input"
          type="text"
          maxlength="64"
          :placeholder="t('chat.sessionmap.tagPlaceholder')"
        >
      </div>

      <p
        v-if="saveError"
        class="map-inspector-error"
        role="alert"
      >
        {{ saveError }}
      </p>

      <div class="map-inspector-actions">
        <button
          type="button"
          class="map-inspector-btn is-primary"
          :disabled="!dirty || saving"
          @click="save"
        >
          {{ t('chat.sessionmap.save') }}
        </button>
      </div>

      <div class="map-inspector-actions">
        <button
          type="button"
          class="map-inspector-btn"
          @click="emit('followup')"
        >
          {{ t('chat.sessionmap.followupHere') }}
        </button>
        <button
          type="button"
          class="map-inspector-btn"
          :disabled="forkPoint <= 0"
          @click="emit('fork')"
        >
          {{ t('chat.sessionmap.forkHere') }}
        </button>
      </div>
    </template>
  </aside>
</template>

<style scoped>
.map-inspector {
  display: flex;
  flex-direction: column;
  gap: 10px;
  padding: 12px;
  border: var(--hairline-width) solid var(--border-default);
  border-radius: var(--radius-lg);
  background: var(--bg-card);
  color: var(--text-primary);
  text-align: start;
}

.map-inspector-head {
  display: flex;
  align-items: flex-start;
  gap: 8px;
}

.map-inspector-title {
  flex: 1;
  min-inline-size: 0;
  margin: 0;
  font-size: var(--fs-sm);
  font-weight: var(--fw-semibold);
  line-height: var(--lh-snug);
  color: var(--text-primary);
  overflow-wrap: anywhere;
}

.map-inspector-close {
  flex-shrink: 0;
  padding: 0 4px;
  border: 0;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--text-tertiary);
  font-size: var(--fs-sm);
  cursor: pointer;
}

.map-inspector-close:hover {
  background: var(--bg-secondary);
  color: var(--text-primary);
}

.map-inspector-close:focus-visible,
.map-inspector-btn:focus-visible,
.map-inspector-input:focus-visible {
  outline: 2px solid var(--border-focus);
  outline-offset: 1px;
}

.map-inspector-stats {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 6px;
  margin: 0;
}

.map-inspector-stat {
  padding: 6px 8px;
  border-radius: var(--radius-md);
  background: var(--bg-secondary);
  text-align: start;
}

.map-inspector-stat dt {
  font-size: var(--fs-xs);
  color: var(--text-tertiary);
}

.map-inspector-stat dd {
  margin: 2px 0 0;
  font-size: var(--fs-sm);
  font-weight: var(--fw-semibold);
  font-variant-numeric: tabular-nums;
  color: var(--text-primary);
}

.map-inspector-field {
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.map-inspector-label {
  font-size: var(--fs-xs);
  color: var(--text-secondary);
}

.map-inspector-input {
  padding: 4px 8px;
  border: var(--hairline-width) solid var(--border-default);
  border-radius: var(--radius-sm);
  background: var(--bg-base);
  color: var(--text-primary);
  font-size: var(--fs-sm);
}

.map-inspector-note {
  margin: 0;
  font-size: var(--fs-xs);
  color: var(--text-tertiary);
}

.map-inspector-error {
  margin: 0;
  font-size: var(--fs-xs);
  color: var(--warning);
}

.map-inspector-actions {
  display: flex;
  gap: 6px;
}

.map-inspector-btn {
  flex: 1;
  padding: 4px 10px;
  border: var(--hairline-width) solid var(--border-default);
  border-radius: var(--radius-sm);
  background: var(--bg-secondary);
  color: var(--text-secondary);
  font-size: var(--fs-xs);
  cursor: pointer;
  transition: background var(--dur-fast), color var(--dur-fast);
}

.map-inspector-btn:hover:not(:disabled) {
  background: var(--bg-card);
  color: var(--primary);
  border-color: var(--primary);
}

.map-inspector-btn.is-primary {
  border-color: var(--primary);
  background: var(--primary);
  color: var(--bg-card);
}

.map-inspector-btn:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}
</style>
