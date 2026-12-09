<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'

import type { ForkMode, ForkTier } from '../useMapActions'
import type { ForkPoint } from '../types'

const props = withDefaults(
  defineProps<{
    sourceTitle?: string
    points?: readonly ForkPoint[]
    total?: number
    loading?: boolean
    busy?: boolean
    error?: string
  }>(),
  { points: () => [], total: 0, sourceTitle: '', error: '' },
)

const emit = defineEmits<{
  confirm: [payload: { tier: ForkTier; fromIndex: number; mode?: ForkMode }]
  cancel: []
}>()

const { t } = useI18n()

const MIN_CONDENSE = 3

const DEFAULT_KEEP_TAIL = 4

const tier = ref<ForkTier>('full')
const customMode = ref<ForkMode>('condensed')
const customPoint = ref(1)

const total = computed(() => (props.total > 0 ? props.total : props.points.length))
const isEmpty = computed(() => !props.loading && total.value <= 0)

const fromIndex = computed(() => {
  if (tier.value !== 'custom') return total.value
  return customPoint.value
})

const usesCondense = computed(() => {
  if (tier.value === 'condensed') return true
  if (tier.value === 'custom') return customMode.value === 'condensed'
  return false
})

const condenseBlocked = computed(
  () => usesCondense.value && !props.loading && fromIndex.value < MIN_CONDENSE,
)

const canConfirm = computed(
  () => !props.loading && !props.busy && !isEmpty.value && !condenseBlocked.value,
)

const preview = computed(() => {
  if (isEmpty.value) return t('chat.sessionmap.forkEmptySession')
  if (condenseBlocked.value) return t('chat.sessionmap.forkTooShort', { n: MIN_CONDENSE })
  if (!usesCondense.value) {
    return t('chat.sessionmap.forkPreviewFull', { n: fromIndex.value })
  }
  if (tier.value === 'condensed') {
    return t('chat.sessionmap.forkPreviewCondensed', { n: fromIndex.value })
  }
  return t('chat.sessionmap.forkPreviewKeepTail', { k: DEFAULT_KEEP_TAIL })
})

watch(
  total,
  (n) => {
    if (n > 0 && (customPoint.value > n || customPoint.value < 1)) {
      customPoint.value = n
    }
  },
  { immediate: true },
)

function confirm() {
  if (!canConfirm.value) return
  const payload: { tier: ForkTier; fromIndex: number; mode?: ForkMode } = {
    tier: tier.value,
    fromIndex: fromIndex.value,
  }
  if (tier.value === 'custom') payload.mode = customMode.value
  emit('confirm', payload)
}

function onKeydown(event: KeyboardEvent) {
  if (event.key === 'Escape') {
    event.stopPropagation()
    emit('cancel')
    return
  }
  if (event.key === 'Enter' && (event.metaKey || event.ctrlKey)) {
    event.preventDefault()
    confirm()
  }
}

function pointLabel(point: ForkPoint): string {
  return `#${point.index} · ${point.preview}`
}
</script>

<template>
  <section
    class="map-fork"
    :aria-label="t('chat.sessionmap.forkTitle')"
    @keydown="onKeydown"
  >
    <header class="map-fork-head">
      <h3 class="map-fork-title">
        {{ t('chat.sessionmap.forkTitle') }}
      </h3>
      <button
        type="button"
        class="map-fork-close"
        :aria-label="t('chat.sessionmap.cancel')"
        @click="emit('cancel')"
      >
        <span aria-hidden="true">×</span>
      </button>
    </header>

    <p
      v-if="sourceTitle"
      class="map-fork-source"
    >
      {{ sourceTitle }}
    </p>

    <fieldset class="map-fork-tiers">
      <legend class="map-fork-legend">
        {{ t('chat.sessionmap.forkMode') }}
      </legend>

      <label
        v-for="option in [
          { value: 'full', label: 'forkTierFull', hint: 'forkTierFullHint' },
          { value: 'condensed', label: 'forkTierCondensed', hint: 'forkTierCondensedHint' },
          { value: 'custom', label: 'forkTierCustom', hint: 'forkTierCustomHint' },
        ]"
        :key="option.value"
        class="map-fork-tier"
        :class="{ 'is-active': tier === option.value }"
      >
        <input
          v-model="tier"
          type="radio"
          name="map-fork-tier"
          :value="option.value"
          :disabled="busy"
        >
        <span class="map-fork-tier-body">
          <span class="map-fork-tier-label">{{ t(`chat.sessionmap.${option.label}`) }}</span>
          <span class="map-fork-tier-hint">{{ t(`chat.sessionmap.${option.hint}`) }}</span>
        </span>
      </label>
    </fieldset>

    <template v-if="tier === 'custom'">
      <label
        class="map-fork-label"
        for="map-fork-point"
      >{{ t('chat.sessionmap.forkPoint') }}</label>
      <select
        id="map-fork-point"
        v-model.number="customPoint"
        class="map-fork-select"
        :disabled="busy || loading || isEmpty"
      >
        <option
          v-for="point in points"
          :key="point.index"
          :value="point.index"
        >
          {{ pointLabel(point) }}
        </option>
      </select>
      <p
        v-if="!loading && points.length === 0"
        class="map-fork-note"
      >
        {{ t('chat.sessionmap.forkNoPoints') }}
      </p>
      <p class="map-fork-note">
        {{ t('chat.sessionmap.forkPointHint') }}
      </p>

      <label
        class="map-fork-label"
        for="map-fork-custom-mode"
      >{{ t('chat.sessionmap.forkMode') }}</label>
      <select
        id="map-fork-custom-mode"
        v-model="customMode"
        class="map-fork-select"
        :disabled="busy"
      >
        <option value="condensed">
          {{ t('chat.sessionmap.forkModeCondensed') }}
        </option>
        <option value="full">
          {{ t('chat.sessionmap.forkModeFull') }}
        </option>
      </select>
    </template>

    <p
      class="map-fork-preview"
      :class="{ 'is-blocked': !canConfirm && !loading }"
    >
      {{ loading ? t('chat.sessionmap.loading') : preview }}
    </p>

    <p
      v-if="error"
      class="map-fork-error"
      role="alert"
    >
      {{ error }}
    </p>

    <div class="map-fork-actions">
      <button
        type="button"
        class="map-fork-btn"
        :disabled="busy"
        @click="emit('cancel')"
      >
        {{ t('chat.sessionmap.cancel') }}
      </button>
      <button
        type="button"
        class="map-fork-btn is-primary"
        :disabled="!canConfirm"
        @click="confirm"
      >
        {{ busy ? t('chat.sessionmap.loading') : t('chat.sessionmap.forkConfirm') }}
      </button>
    </div>
  </section>
</template>

<style scoped>
.map-fork {
  display: flex;
  flex-direction: column;
  gap: 6px;
  padding: 12px;
  border: var(--hairline-width) solid var(--border-default);
  border-radius: var(--radius-lg);
  background: var(--bg-card);
  color: var(--text-primary);
  text-align: start;
}

.map-fork-head {
  display: flex;
  align-items: center;
  gap: 8px;
}

.map-fork-title {
  flex: 1;
  margin: 0;
  font-size: var(--fs-sm);
  font-weight: var(--fw-semibold);
}

.map-fork-close {
  flex-shrink: 0;
  padding: 0 4px;
  border: 0;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--text-tertiary);
  font-size: var(--fs-sm);
  cursor: pointer;
}

.map-fork-close:hover {
  background: var(--bg-secondary);
  color: var(--text-primary);
}

.map-fork-source {
  margin: 0;
  font-size: var(--fs-xs);
  color: var(--text-secondary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.map-fork-tiers {
  display: flex;
  flex-direction: column;
  gap: 4px;
  margin: 0;
  padding: 0;
  border: 0;
}

.map-fork-legend {
  padding: 0;
  font-size: var(--fs-xs);
  color: var(--text-secondary);
}

.map-fork-tier {
  display: flex;
  gap: 6px;
  padding: 4px 6px;
  border: var(--hairline-width) solid transparent;
  border-radius: var(--radius-sm);
  cursor: pointer;
}

.map-fork-tier.is-active {
  border-color: var(--primary);
  background: var(--bg-secondary);
}

.map-fork-tier input {
  margin-block-start: 2px;
}

.map-fork-tier-body {
  display: flex;
  flex-direction: column;
  gap: 1px;
}

.map-fork-tier-label {
  font-size: var(--fs-sm);
}

.map-fork-tier-hint {
  font-size: var(--fs-xs);
  color: var(--text-tertiary);
}

.map-fork-label {
  font-size: var(--fs-xs);
  color: var(--text-secondary);
}

.map-fork-select {
  padding: 4px 8px;
  border: var(--hairline-width) solid var(--border-default);
  border-radius: var(--radius-sm);
  background: var(--bg-base);
  color: var(--text-primary);
  font-size: var(--fs-sm);
  font-family: inherit;
}

.map-fork-note {
  margin: 0;
  font-size: var(--fs-xs);
  color: var(--text-tertiary);
}

.map-fork-preview {
  margin: 0;
  font-size: var(--fs-xs);
  color: var(--text-secondary);
}

.map-fork-preview.is-blocked {
  color: var(--warning);
}

.map-fork-error {
  margin: 0;
  font-size: var(--fs-xs);
  color: var(--warning);
}

.map-fork-actions {
  display: flex;
  gap: 6px;
  margin-block-start: 4px;
}

.map-fork-btn {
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

.map-fork-btn:hover:not(:disabled) {
  background: var(--bg-card);
  color: var(--primary);
  border-color: var(--primary);
}

.map-fork-btn.is-primary {
  border-color: var(--primary);
  background: var(--primary);
  color: var(--bg-card);
}

.map-fork-btn:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}

.map-fork-close:focus-visible,
.map-fork-btn:focus-visible,
.map-fork-select:focus-visible {
  outline: 2px solid var(--border-focus);
  outline-offset: 1px;
}
</style>
