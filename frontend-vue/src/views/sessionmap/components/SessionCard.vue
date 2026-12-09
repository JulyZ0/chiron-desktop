<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { Handle, Position } from '@vue-flow/core'

import type { MapCard } from '../useSessionMapGraph'

const props = defineProps<{
  card: MapCard
  editable?: boolean
  preview?: string
}>()

const emit = defineEmits<{
  'toggle-collapse': []
  'open-detail': []
  fork: []
  followup: []
}>()

const { t } = useI18n()

const branchLabel = computed(() => {
  const { branchFromSeq, parentTitle } = props.card
  if (branchFromSeq <= 0) return ''
  return parentTitle
    ? t('chat.sessionmap.branchFrom', { title: parentTitle, seq: branchFromSeq })
    : t('chat.sessionmap.branchFromUnknown', { seq: branchFromSeq })
})

const collapseLabel = computed(() =>
  props.card.collapsed
    ? t('chat.sessionmap.expandChildren', { n: props.card.descendantCount })
    : t('chat.sessionmap.collapseChildren', { n: props.card.descendantCount }),
)
</script>

<template>
  <div
    class="map-card"
    :class="{
      'is-running': card.running,
      'is-collapsed': card.collapsed,
      'is-detached': !card.hasSession,
      'is-pinned': card.pinned,
    }"
  >
    <Handle
      type="target"
      :position="Position.Top"
      class="map-card-handle"
    />

    <header class="map-card-head">
      <span
        v-if="card.pinned"
        class="map-card-pin"
        aria-hidden="true"
      >★</span>
      <span
        class="map-card-title"
        :title="card.title"
      >{{ card.title || t('chat.sessionmap.untitled') }}</span>
      <span
        v-if="card.running"
        class="map-card-pulse"
        :aria-label="t('chat.sessionmap.running')"
        role="status"
      />
    </header>

    <p
      v-if="branchLabel"
      class="map-card-branch"
    >
      {{ branchLabel }}
    </p>

    <p
      v-if="card.tag"
      class="map-card-tag"
    >
      {{ card.tag }}
    </p>

    <p
      v-if="!card.hasSession"
      class="map-card-detached"
    >
      {{ t('chat.sessionmap.detached') }}
    </p>

    <p
      v-if="card.running && preview"
      class="map-card-preview"
      role="status"
    >
      {{ preview }}
    </p>

    <footer class="map-card-actions">
      <button
        v-if="card.childCount > 0"
        type="button"
        class="map-card-btn"
        :aria-expanded="!card.collapsed"
        :aria-label="collapseLabel"
        :title="collapseLabel"
        @click.stop="emit('toggle-collapse')"
      >
        <span aria-hidden="true">{{ card.collapsed ? '+' : '−' }}</span>
        <span
          v-if="card.collapsed && card.descendantCount > 0"
          class="map-card-count"
        >{{ card.descendantCount }}</span>
      </button>

      <button
        type="button"
        class="map-card-btn"
        :aria-label="t('chat.sessionmap.openDetail')"
        :title="t('chat.sessionmap.openDetail')"
        @click.stop="emit('open-detail')"
      >
        <span aria-hidden="true">⋯</span>
      </button>

      <button
        v-if="editable && card.hasSession"
        type="button"
        class="map-card-btn"
        :aria-label="t('chat.sessionmap.followupHere')"
        :title="t('chat.sessionmap.followupHere')"
        @click.stop="emit('followup')"
      >
        <span aria-hidden="true">↩</span>
      </button>

      <button
        v-if="editable && card.hasSession"
        type="button"
        class="map-card-btn"
        :aria-label="t('chat.sessionmap.forkHere')"
        :title="t('chat.sessionmap.forkHere')"
        @click.stop="emit('fork')"
      >
        <span aria-hidden="true">⑂</span>
      </button>
    </footer>

    <Handle
      type="source"
      :position="Position.Bottom"
      class="map-card-handle"
    />
  </div>
</template>

<style scoped>
.map-card {
  width: 220px;
  padding: 10px 12px;
  border: var(--hairline-width) solid var(--border-default);
  border-radius: var(--radius-lg);
  background: var(--bg-card);
  color: var(--text-primary);
  box-shadow: var(--shadow-sm);
  text-align: start;
  transition: border-color var(--dur-fast), box-shadow var(--dur-fast);
}

.map-card:hover {
  border-color: var(--primary);
  box-shadow: var(--shadow-md);
}

.map-card.is-running {
  border-color: var(--accent);
  animation: map-card-pulse var(--dur-pulse) var(--ease-in-out) infinite;
}

@keyframes map-card-pulse {
  0%, 100% { box-shadow: 0 0 0 0 var(--accent-bg); }
  50% { box-shadow: 0 0 0 4px var(--accent-bg); }
}

.map-card.is-collapsed {
  border-style: dashed;
}

.map-card.is-detached {
  border-style: dotted;
  opacity: 0.72;
}

.map-card.is-pinned {
  border-color: var(--border-strong);
}

.map-card-head {
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
}

.map-card-pin {
  flex-shrink: 0;
  color: var(--warning);
  font-size: var(--fs-xs);
}

.map-card-title {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-weight: var(--fw-semibold);
  font-size: var(--fs-sm);
  color: var(--text-primary);
}

.map-card-pulse {
  flex-shrink: 0;
  width: 6px;
  height: 6px;
  border-radius: var(--radius-full);
  background: var(--accent);
  animation: map-card-dot var(--dur-pulse) var(--ease-in-out) infinite;
}

@keyframes map-card-dot {
  0%, 100% { opacity: 1; }
  50% { opacity: 0.3; }
}

.map-card-branch,
.map-card-tag,
.map-card-detached {
  margin: 6px 0 0;
  font-size: var(--fs-xs);
  line-height: var(--lh-snug);
  color: var(--text-tertiary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.map-card-branch {
  color: var(--text-link);
}

.map-card-preview {
  display: -webkit-box;
  -webkit-box-orient: vertical;
  -webkit-line-clamp: 2;
  overflow: hidden;
  margin: 6px 0 0;
  font-size: var(--fs-xs);
  line-height: var(--lh-snug);
  color: var(--text-secondary);
  overflow-wrap: anywhere;
  transition: opacity var(--dur-fast);
}

.map-card-tag {
  display: inline-block;
  padding: 1px 6px;
  border-radius: var(--radius-sm);
  background: var(--bg-secondary);
  color: var(--text-secondary);
}

.map-card-actions {
  display: flex;
  align-items: center;
  gap: 4px;
  margin-top: 8px;
}

.map-card-btn {
  display: inline-flex;
  align-items: center;
  gap: 2px;
  padding: 2px 6px;
  border: var(--hairline-width) solid transparent;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--text-tertiary);
  font-size: var(--fs-xs);
  line-height: 1.4;
  cursor: pointer;
  transition: background var(--dur-fast), color var(--dur-fast);
}

.map-card-btn:hover {
  background: var(--bg-secondary);
  color: var(--primary);
  border-color: var(--border-subtle);
}

.map-card-btn:focus-visible {
  outline: 2px solid var(--border-focus);
  outline-offset: 1px;
}

.map-card-count {
  font-variant-numeric: tabular-nums;
}

.map-card-handle {
  width: 8px;
  height: 8px;
  background: var(--primary);
  border: var(--hairline-width) solid var(--bg-card);
}

.map-card {
  margin-inline: 0;
}
</style>
