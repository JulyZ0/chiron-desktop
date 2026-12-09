<script setup lang="ts">
import { computed } from 'vue'
import { CloudServerOutlined, DisconnectOutlined, ApartmentOutlined, BarChartOutlined } from '@ant-design/icons-vue'
import ContextRing from './ContextRing.vue'
import type { TurnStatsItem } from './chat-types'
import { useI18n } from 'vue-i18n'

const { t } = useI18n()

const props = defineProps<{
  model?: string
  stats?: TurnStatsItem | null
  contextUsed?: number | null
  contextLimit?: number | null
  compactRatio?: number | null
  contextEstimated?: boolean | null
  breakdown?: Record<string, number> | null
  largest?: Array<{ class?: string; role?: string; tokens?: number }> | null
  cache?: { prefix_changed?: string[]; first_turn?: boolean } | null
  compaction?: { beforeTokens?: number; afterTokens?: number; savedTokens?: number } | null
  budget?: Record<string, { used?: number; limit?: number }> | null
  costCents?: number | null
  online: boolean
  subagentActiveCount?: number
}>()

const emit = defineEmits<{
  (e: 'toggle-subagents'): void
  (e: 'toggle-stats'): void
  (e: 'toggle-health'): void
}>()

const hasUsage = computed(() => Boolean(props.stats && (props.stats.inputTokens || props.stats.outputTokens)))

const compactionText = computed(() => {
  const c = props.compaction
  if (!c || !c.savedTokens) return ''
  const k = (n?: number) => (n ? `${(n / 1000).toFixed(1)}k` : '0')
  return t('common.compressed_before_after', { before: k(c.beforeTokens), after: k(c.afterTokens) })
})

const budgetText = computed(() => {
  const b = props.budget
  if (!b) return ''
  const parts: string[] = []
  if (b.steps?.limit) parts.push(`${b.steps.used ?? 0}/${b.steps.limit}`)
  if (b.tokens?.limit) parts.push(`${Math.round(((b.tokens.used ?? 0) / b.tokens.limit) * 100)}%`)
  return parts.join(' ')
})

const budgetTitle = computed(() => {
  const b = props.budget
  if (!b) return ''
  return Object.entries(b)
    .map(([axis, v]) => `${axis}: ${v?.used ?? 0}${v?.limit ? ` / ${v.limit}` : ' (unlimited)'}`)
    .join('\n')
})

const costText = computed(() => {
  const c = props.costCents
  if (c == null) return ''
  return `¥${(c / 100).toFixed(2)}`
})

const cacheWarnText = computed(() => {
  const parts = props.cache?.prefix_changed
  if (!parts || parts.length === 0) return ''
  return t('common.cache_prefix_changed', { parts: parts.join(' + ') })
})
</script>

<template>
  <div class="chat-status">
    <span class="cs-item cs-model">{{ model || $t('agent.default_model') }}</span>
    <span
      v-if="budgetText"
      class="cs-item cs-budget"
      :title="budgetTitle"
    >{{ budgetText }}</span>
    <span
      v-if="costText"
      class="cs-item cs-cost tnum"
    >{{ costText }}</span>
    <span
      v-if="cacheWarnText"
      class="cs-item cs-cache-warn"
    >{{ cacheWarnText }}</span>
    <template v-if="hasUsage">
      <span
        class="cs-sep"
        aria-hidden
      />
      <span class="cs-item tnum">{{ stats?.inputTokens ?? 0 }} in / {{ stats?.outputTokens ?? 0 }} out</span>
      <span
        v-if="stats?.durationSec"
        class="cs-item"
      ><span class="tnum-fixed">{{ stats.durationSec }}s</span></span>
    </template>
    <span
      v-if="compactionText"
      class="cs-item cs-compaction"
    >{{ compactionText }}</span>
    <span class="cs-spacer" />
    <ContextRing
      :used="contextUsed ?? null"
      :limit="contextLimit ?? null"
      :compact-ratio="compactRatio ?? null"
      :estimated="contextEstimated ?? false"
      :breakdown="breakdown ?? null"
      :largest="largest ?? null"
    />
    <button
      type="button"
      class="cs-item cs-trigger"
      :title="$t('agent.sub_agent_run_popover')"
      @click="emit('toggle-subagents')"
    >
      <ApartmentOutlined />
      <span>{{ $t('agent.sub_agent') }}</span>
      <span
        v-if="subagentActiveCount"
        class="cs-badge"
      >{{ subagentActiveCount }}</span>
    </button>
    <button
      type="button"
      class="cs-item cs-trigger"
      :title="$t('billing.session_stats_tokens_cost_cache_hits_throughput_popover')"
      @click="emit('toggle-stats')"
    >
      <BarChartOutlined />
      <span>{{ $t('common.statistics') }}</span>
    </button>
    <button
      type="button"
      class="cs-item cs-trigger cs-conn"
      :class="{ offline: !online }"
      :title="$t('common.component_health_and_memory_click_for_details')"
      @click="emit('toggle-health')"
    >
      <CloudServerOutlined v-if="online" />
      <DisconnectOutlined v-else />
      <span>{{ online ? $t('chat.status.online') : $t('chat.status.offline') }}</span>
    </button>
  </div>
</template>

<!-- 状态栏：除两个悬浮窗触发器外均为只读展示；字号与颜色都走 token，切主题自动跟随 -->
<style scoped>
.chat-status {
  flex: none;
  display: flex; align-items: center; gap: 8px;
  height: 26px; padding: 0 16px;
  border-top: var(--hairline-width) solid var(--border-subtle);
  background: var(--bg-page);
  font-size: var(--fs-xs); color: var(--text-tertiary);
  font-variant-numeric: tabular-nums;
}
.cs-item { display: inline-flex; align-items: center; gap: 4px; white-space: nowrap; }
.cs-model { max-width: 38%; overflow: hidden; text-overflow: ellipsis; font-family: var(--font-mono); }
.cs-sep { flex: none; width: 2px; height: 2px; border-radius: 1px; background: var(--text-muted); }
.cs-spacer { flex: 1; }
.cs-conn.offline { color: var(--warning); }
.cs-trigger {
  padding: 2px 6px; margin: 0 -4px;
  border: none; border-radius: var(--radius-sm);
  background: transparent; color: inherit;
  font: inherit; cursor: pointer;
  transition: color var(--dur-fast) ease, background-color var(--dur-fast) ease, border-color var(--dur-fast) ease;
}
.cs-trigger:hover { background: var(--bg-hover); color: var(--text-primary); }
.cs-trigger:focus-visible { outline: 2px solid var(--primary); outline-offset: 1px; }
.cs-badge {
  min-width: 14px; height: 14px; padding: 0 4px;
  border-radius: var(--radius-full);
  background: var(--primary); color: var(--on-solid);
  font-size: var(--fs-xs); line-height: 14px; text-align: center;
  font-variant-numeric: tabular-nums;
}
@media (max-width: 576px) { .chat-status { padding: 0 12px; } .cs-model { max-width: 30%; } }
</style>
