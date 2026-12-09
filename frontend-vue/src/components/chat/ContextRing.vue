<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { Popover } from 'ant-design-vue'
import ContextLayers from './ContextLayers.vue'

const { t } = useI18n()

const props = defineProps<{
  used?: number | null
  limit?: number | null
  compactRatio?: number | null
  estimated?: boolean | null
  breakdown?: Record<string, number> | null
  largest?: Array<{ class?: string; role?: string; tokens?: number }> | null
}>()

const R = 8
const CIRC = 2 * Math.PI * R

const percent = computed(() => {
  if (!props.used || !props.limit || props.limit <= 0) return null
  return Math.min(1, props.used / props.limit)
})

const dash = computed(() => (percent.value === null ? 0 : CIRC * percent.value))

const tone = computed(() => {
  if (percent.value === null) return 'idle'
  if (percent.value >= 0.9) return 'danger'
  if (percent.value >= 0.7) return 'warn'
  return 'ok'
})

const label = computed(() => (percent.value === null ? '—' : `${Math.round(percent.value * 100)}%`))

const remaining = computed(() => {
  if (percent.value === null || props.limit == null || props.used == null) return null
  return Math.max(0, props.limit - props.used)
})

const fmtK = (n?: number) => (n ? `${(n / 1000).toFixed(1)}k` : '0')

const title = computed(() => {
  if (percent.value === null) return t('common.context_usage_no_data')
  const parts = [t('common.context_usage_label_last_request_used_tokens_limit_limit', { label: label.value, used: props.used, limit: props.limit })]
  if (props.estimated) parts.push(t('common.context_usage_estimated'))
  if (remaining.value !== null) parts.push(t('common.context_remaining_tokens', { n: remaining.value }))
  if (props.compactRatio && props.compactRatio > 0) {
    parts.push(t('common.context_compacts_at', { pct: Math.round(props.compactRatio * 100) }))
  }
  const b = props.breakdown
  if (b && (b.system || b.tools || b.user || b.assistant || b.tool_results)) {
    parts.push(t('common.context_breakdown', {
      system: fmtK(b.system),
      tools: fmtK(b.tools),
      user: fmtK(b.user),
      assistant: fmtK(b.assistant),
      tool_results: fmtK(b.tool_results),
    }))
  }
  const top = props.largest
  if (top?.length) {
    parts.push(t('common.context_largest_items', {
      items: top.map(x => `${x.role || x.class || '?'} ${fmtK(x.tokens)}`).join(' / '),
    }))
  }
  return parts.join(' ')
})
</script>

<template>
  <Popover
    trigger="click"
    placement="topRight"
    :title="t('common.context_layers_title')"
  >
    <template #content>
      <ContextLayers
        :breakdown="breakdown"
        :largest="largest"
        :estimated="estimated"
      />
    </template>
    <span
      class="ctx-ring"
      role="button"
      tabindex="0"
      :data-tone="tone"
      :title="title"
      :aria-label="title"
    >
      <svg
        width="20"
        height="20"
        viewBox="0 0 20 20"
        aria-hidden="true"
      >
        <circle
          class="ctx-track"
          cx="10"
          cy="10"
          :r="R"
        />
        <circle
          class="ctx-bar"
          cx="10"
          cy="10"
          :r="R"
          :stroke-dasharray="`${dash} ${CIRC}`"
        />
      </svg>
      <span class="ctx-label">{{ label }}</span>
      <span class="ctx-title">{{ title }}</span>
    </span>
  </Popover>
</template>

<style scoped>
.ctx-ring { display: inline-flex; align-items: center; gap: 5px; color: var(--text-tertiary); }
.ctx-ring svg { transform: rotate(-90deg); }
.ctx-track, .ctx-bar { fill: none; stroke-width: 2.5; }
.ctx-track { stroke: var(--border-default); }
.ctx-bar { stroke: currentColor; stroke-linecap: round; transition: stroke-dasharray var(--dur-normal) var(--ease-out); }
.ctx-label { font-variant-numeric: tabular-nums; }
.ctx-ring[data-tone='ok'] { color: var(--success); }
.ctx-ring[data-tone='warn'] { color: var(--warning); }
.ctx-ring[data-tone='danger'] { color: var(--error); }
.ctx-ring { cursor: pointer; }
.ctx-ring:focus-visible { outline: 2px solid var(--border-focus, var(--primary)); outline-offset: 2px; border-radius: var(--radius-sm); }
.ctx-title { position: absolute; width: 1px; height: 1px; overflow: hidden; clip-path: inset(50%); }
@media (prefers-reduced-motion: reduce) { .ctx-bar { transition: none; } }
</style>
