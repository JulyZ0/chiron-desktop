<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'

import type { ChatSession } from '../../../components/chat/chat-types'

const props = defineProps<{
  sessions: readonly ChatSession[]
  existing: readonly string[]
  busy?: boolean
}>()

const emit = defineEmits<{
  import: [sessionIds: string[]]
  cancel: []
}>()

const { t } = useI18n()

const query = ref('')
const picked = ref<string[]>([])

const candidates = computed(() => {
  const used = new Set(props.existing.filter(Boolean))
  const q = query.value.trim().toLowerCase()
  return props.sessions
    .filter(s => s.id && !used.has(s.id))
    .filter(s => {
      if (!q) return true
      const title = (s.title ?? '').toLowerCase()
      return title.includes(q)
    })
})

function isPicked(id: string): boolean {
  return picked.value.includes(id)
}

function toggle(id: string) {
  picked.value = isPicked(id) ? picked.value.filter(x => x !== id) : [...picked.value, id]
}

function confirm() {
  if (picked.value.length === 0 || props.busy) return
  emit('import', picked.value)
}
</script>

<template>
  <section
    class="map-import"
    :aria-label="t('chat.sessionmap.import')"
  >
    <header class="map-import-head">
      <h3 class="map-import-title">
        {{ t('chat.sessionmap.import') }}
      </h3>
      <button
        type="button"
        class="map-import-close"
        :aria-label="t('chat.sessionmap.cancel')"
        @click="emit('cancel')"
      >
        <span aria-hidden="true">×</span>
      </button>
    </header>

    <input
      v-model="query"
      class="map-import-search"
      type="search"
      :placeholder="t('chat.sessionmap.importSearch')"
      :aria-label="t('chat.sessionmap.importSearch')"
    >

    <p
      v-if="candidates.length === 0"
      class="map-import-note"
    >
      {{ t('chat.sessionmap.importEmpty') }}
    </p>

    <ul
      v-else
      class="map-import-list"
    >
      <li
        v-for="session in candidates"
        :key="session.id"
        class="map-import-item"
      >
        <label class="map-import-label">
          <input
            type="checkbox"
            :checked="isPicked(session.id)"
            @change="toggle(session.id)"
          >
          <span class="map-import-name">{{ session.title || t('chat.sessionmap.untitled') }}</span>
        </label>
      </li>
    </ul>

    <div class="map-import-actions">
      <button
        type="button"
        class="map-import-btn"
        :disabled="busy"
        @click="emit('cancel')"
      >
        {{ t('chat.sessionmap.cancel') }}
      </button>
      <button
        type="button"
        class="map-import-btn is-primary"
        :disabled="picked.length === 0 || busy"
        @click="confirm"
      >
        {{ t('chat.sessionmap.import') }} ({{ picked.length }})
      </button>
    </div>
  </section>
</template>

<style scoped>
.map-import {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 12px;
  border: var(--hairline-width) solid var(--border-default);
  border-radius: var(--radius-lg);
  background: var(--bg-card);
  color: var(--text-primary);
  text-align: start;
}

.map-import-head {
  display: flex;
  align-items: center;
  gap: 8px;
}

.map-import-title {
  flex: 1;
  margin: 0;
  font-size: var(--fs-sm);
  font-weight: var(--fw-semibold);
}

.map-import-close {
  flex-shrink: 0;
  padding: 0 4px;
  border: 0;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--text-tertiary);
  font-size: var(--fs-sm);
  cursor: pointer;
}

.map-import-close:hover {
  background: var(--bg-secondary);
  color: var(--text-primary);
}

.map-import-close:focus-visible,
.map-import-btn:focus-visible,
.map-import-search:focus-visible {
  outline: 2px solid var(--border-focus);
  outline-offset: 1px;
}

.map-import-search {
  padding: 4px 8px;
  border: var(--hairline-width) solid var(--border-default);
  border-radius: var(--radius-sm);
  background: var(--bg-base);
  color: var(--text-primary);
  font-size: var(--fs-sm);
}

.map-import-note {
  margin: 0;
  font-size: var(--fs-xs);
  color: var(--text-tertiary);
}

.map-import-list {
  display: flex;
  flex-direction: column;
  gap: 2px;
  margin: 0;
  padding: 0;
  max-block-size: 240px;
  overflow-y: auto;
  list-style: none;
}

.map-import-label {
  display: flex;
  align-items: center;
  gap: 6px;
  padding: 4px 6px;
  border-radius: var(--radius-sm);
  font-size: var(--fs-sm);
  cursor: pointer;
}

.map-import-label:hover {
  background: var(--bg-secondary);
}

.map-import-name {
  min-inline-size: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--text-secondary);
}

.map-import-actions {
  display: flex;
  gap: 6px;
}

.map-import-btn {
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

.map-import-btn:hover:not(:disabled) {
  background: var(--bg-card);
  color: var(--primary);
  border-color: var(--primary);
}

.map-import-btn.is-primary {
  border-color: var(--primary);
  background: var(--primary);
  color: var(--bg-card);
}

.map-import-btn:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}
</style>
