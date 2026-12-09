<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { getSessionMetrics, type SessionMetrics } from '../../api/sessionRuntime'
import { createKeyedGuard } from '../../utils/staleGuard'

const props = defineProps<{ sessionId?: string }>()

const metrics = ref<SessionMetrics | null>(null)
const loading = ref(false)
const failed = ref(false)

const guard = createKeyedGuard(() => props.sessionId || '')

async function load() {
  if (!props.sessionId) {
    guard.ticket('')
    metrics.value = null
    loading.value = false
    failed.value = false
    return
  }
  const ticket = guard.ticket(props.sessionId)
  loading.value = true
  failed.value = false
  try {
    const data = await getSessionMetrics(props.sessionId)
    if (!guard.isValid(ticket)) return
    metrics.value = data
  } catch {
    if (!guard.isValid(ticket)) return
    failed.value = true
    metrics.value = null
  } finally {
    if (guard.isValid(ticket)) loading.value = false
  }
}
watch(() => props.sessionId, load, { immediate: true })

const fmtInt = (n?: number) => (typeof n === 'number' ? n.toLocaleString() : '—')
const fmtCost = (cents?: number) =>
  typeof cents === 'number' ? `$${(cents / 100).toFixed(4)}` : '—'
const fmtRate = (r?: number) => (typeof r === 'number' ? `${(r * 100).toFixed(1)}%` : '—')
const fmtMs = (ms?: number) => (ms ? `${Math.round(ms)} ms` : '—')
const fmtTps = (tps?: number) => (tps ? `${tps.toFixed(1)} tok/s` : '—')

const totals = computed(() => metrics.value?.totals || {})
const throughput = computed(() => metrics.value?.throughput)

const rows = computed(() => [
  { label: 'chat.stats.turns', value: fmtInt(totals.value.turns) },
  { label: 'chat.stats.inputTokens', value: fmtInt(totals.value.input_tokens) },
  { label: 'chat.stats.outputTokens', value: fmtInt(totals.value.output_tokens) },
  { label: 'chat.stats.cachedTokens', value: fmtInt(totals.value.cached_tokens) },
  { label: 'chat.stats.cacheHitRate', value: fmtRate(totals.value.cache_hit_rate) },
  { label: 'chat.stats.cost', value: fmtCost(totals.value.cost_cents) },
])

const speedRows = computed(() => {
  const t = throughput.value
  if (!t) return []
  return [
    { label: 'chat.stats.ttftP50', value: fmtMs(t.ttft_ms_p50) },
    { label: 'chat.stats.outputTpsP50', value: fmtTps(t.output_tps_p50) },
    { label: 'chat.stats.outputTpsP95', value: fmtTps(t.output_tps_p95) },
  ]
})
</script>

<template>
  <div class="stats-panel">
    <div
      v-if="!sessionId"
      class="stats-empty"
    >
      {{ $t('chat.select_a_session_first_or_send_a_message_to_view_stats') }}
    </div>
    <div
      v-else-if="loading"
      class="stats-empty"
    >
      {{ $t('common.loading') }}
    </div>
    <div
      v-else-if="failed"
      class="stats-empty"
    >
      {{ $t('admin.statistics_unavailable_engine_or_database_temporarily_unreachable') }}
    </div>
    <template v-else>
      <dl class="stats-grid">
        <template
          v-for="row in rows"
          :key="row.label"
        >
          <dt>{{ $t(row.label) }}</dt>
          <dd>{{ row.value }}</dd>
        </template>
      </dl>
      <template v-if="speedRows.length">
        <div class="stats-sub">
          {{ $t('common.throughput') }}
        </div>
        <dl class="stats-grid">
          <template
            v-for="row in speedRows"
            :key="row.label"
          >
            <dt>{{ $t(row.label) }}</dt>
            <dd>{{ row.value }}</dd>
          </template>
        </dl>
      </template>
      <div
        v-if="metrics?.source"
        class="stats-source"
      >
        {{ $t('common.data_source') }}: {{ metrics.source === 'redis' ? $t('admin.realtime_layer_redis') : $t('admin.authoritative_layer_database') }}
      </div>
    </template>
  </div>
</template>

<style scoped>
.stats-panel {
  padding: 10px 12px;
  font-size: var(--fs-xs);
  color: var(--text-secondary);
}
.stats-empty {
  padding: 12px 4px;
  color: var(--text-tertiary);
  font-size: var(--fs-xs);
}
.stats-grid {
  display: grid;
  grid-template-columns: auto 1fr;
  gap: 4px 12px;
  margin: 0;
}
.stats-grid dt {
  color: var(--text-tertiary);
}
.stats-grid dd {
  margin: 0;
  text-align: end;
  font-variant-numeric: tabular-nums;
}
.stats-sub {
  margin: 10px 0 4px;
  font-size: var(--fs-xs);
  color: var(--text-tertiary);
}
.stats-source {
  margin-top: 10px;
  font-size: var(--fs-xs);
  color: var(--text-tertiary);
}
</style>
