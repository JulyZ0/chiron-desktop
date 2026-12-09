<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'

const props = defineProps<{
  breakdown?: Record<string, number> | null
  largest?: Array<{ class?: string; role?: string; tokens?: number }> | null
  estimated?: boolean | null
}>()

const { t } = useI18n()

const LAYER_META = [
  { key: 'system', labelKey: 'common.context_layer_system' },
  { key: 'tools', labelKey: 'common.context_layer_tools' },
  { key: 'user', labelKey: 'common.context_layer_user' },
  { key: 'assistant', labelKey: 'common.context_layer_assistant' },
  { key: 'tool_results', labelKey: 'common.context_layer_tool_results' },
] as const

const rows = computed(() => {
  const b = props.breakdown
  if (!b) return []
  const total = LAYER_META.reduce((sum, m) => sum + (Number(b[m.key]) || 0), 0)
  return LAYER_META.map(m => {
    const tokens = Number(b[m.key]) || 0
    return {
      key: m.key,
      label: t(m.labelKey),
      tokens,
      share: total > 0 ? (tokens / total) * 100 : 0,
    }
  })
})

const total = computed(() => rows.value.reduce((sum, r) => sum + r.tokens, 0))

const fmtFull = (n: number) => n.toLocaleString()
const fmtK = (n?: number) => (n ? `${(n / 1000).toFixed(1)}k` : '0')
</script>

<template>
  <div class="ctx-layers">
    <template v-if="rows.length && total > 0">
      <div
        v-for="r in rows"
        :key="r.key"
        class="ctx-layers__row"
      >
        <span class="ctx-layers__label">{{ r.label }}</span>
        <span class="ctx-layers__bar"><i :style="{ inlineSize: `${r.share}%` }" /></span>
        <span class="ctx-layers__num">{{ fmtFull(r.tokens) }}</span>
      </div>
      <div class="ctx-layers__row ctx-layers__row--total">
        <span class="ctx-layers__label">{{ t('common.context_total') }}</span>
        <span class="ctx-layers__num">{{ fmtFull(total) }}</span>
      </div>
    </template>
    <div
      v-else
      class="ctx-layers__empty"
    >
      {{ t('common.context_no_breakdown') }}
    </div>

    <div
      v-if="largest?.length"
      class="ctx-layers__largest"
    >
      <div class="ctx-layers__sub">{{ t('common.context_largest_title') }}</div>
      <div
        v-for="(x, i) in largest"
        :key="i"
        class="ctx-layers__row"
      >
        <span class="ctx-layers__label">{{ x.role || x.class || '?' }}</span>
        <span class="ctx-layers__num">{{ fmtK(x.tokens) }}</span>
      </div>
    </div>

    <div
      v-if="estimated"
      class="ctx-layers__note"
    >
      {{ t('common.context_usage_estimated') }}
    </div>
  </div>
</template>

<style scoped>
.ctx-layers { min-inline-size: 220px; font-size: var(--font-size-xs, 12px); }
.ctx-layers__row { display: flex; align-items: center; gap: 8px; line-height: 1.9; }
.ctx-layers__label { flex: 0 0 auto; min-inline-size: 72px; color: var(--text-secondary); }
.ctx-layers__bar { flex: 1 1 auto; block-size: 6px; border-radius: var(--radius-sm); background: var(--border-default); overflow: hidden; }
.ctx-layers__bar i { display: block; block-size: 100%; background: var(--primary); border-radius: inherit; }
.ctx-layers__num { flex: 0 0 auto; font-variant-numeric: tabular-nums; color: var(--text-primary); }
.ctx-layers__row--total { border-block-start: 1px solid var(--border-default); margin-block-start: 4px; padding-block-start: 4px; }
.ctx-layers__row--total .ctx-layers__label,
.ctx-layers__row--total .ctx-layers__num { color: var(--text-primary); font-weight: 600; }
.ctx-layers__sub { color: var(--text-tertiary); margin-block-start: 8px; }
.ctx-layers__largest { border-block-start: 1px solid var(--border-default); margin-block-start: 6px; }
.ctx-layers__empty { color: var(--text-tertiary); }
.ctx-layers__note { color: var(--text-tertiary); margin-block-start: 6px; }
</style>
