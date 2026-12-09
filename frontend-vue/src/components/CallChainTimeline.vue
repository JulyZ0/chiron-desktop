<!-- Unified CallChain Timeline — 聊天界面底部折叠面板 -->
<template>
  <div
    v-if="isVisible"
    class="callchain-timeline"
  >
    <CollapseTransition>
      <div
        class="timeline-header"
        role="button"
        tabindex="0"
        :aria-expanded="isExpanded"
        @click="toggle"
        @keydown.enter.prevent="toggle"
        @keydown.space.prevent="toggle"
      >
        <span class="header-title">
          <svg
            width="16"
            height="16"
            viewBox="0 0 16 16"
            fill="none"
          >
            <path
              d="M8 1v14M1 8h14"
              stroke="currentColor"
              stroke-width="2"
            />
          </svg>
          {{ $t('agent.tool_call_chain_n_tools_ms_ms_total', { n: spanCount, ms: totalDurationMs }) }}
        </span>
        <button
          class="view-toggle"
          :title="$t('chat.trace_view_toggle_tooltip')"
          @click.stop="viewMode = viewMode === 'graph' ? 'timeline' : 'graph'"
        >
          {{ viewMode === 'graph' ? $t('chat.trace_view_timeline') : $t('chat.trace_view_graph') }}
        </button>
        <span class="header-icon">{{ isExpanded ? '▼' : '▶' }}</span>
      </div>

      <div
        v-if="isExpanded"
        ref="bodyRef"
        class="timeline-body"
        data-testid="trace-body"
        :data-follow="stickToTail ? 'true' : 'false'"
        @scroll.passive="onScroll"
      >
        <div
          v-if="viewMode === 'graph'"
          class="graph-body"
        >
          <div
            v-for="(row, idx) in graphRows"
            :key="idx"
            class="graph-node"
            :style="{ paddingInlineStart: (row.depth * 18 + 8) + 'px' }"
          >
            <span class="graph-kind">{{ row.node.kind || 'span' }}</span>
            <span class="node-name">{{ getSpanDisplayName(row.node) }}</span>
            <span class="node-duration">{{ durationLabel(row.node) }}</span>
          </div>
          <div
            v-if="!graphRows.length"
            class="graph-empty"
          >
            {{ $t('chat.trace_graph_empty') }}
          </div>
        </div>
        <template v-else>
          <div
            v-if="hiddenTurnCount > 0"
            class="cap-notice"
            data-testid="trace-cap-notice"
          >
            <span class="cap-text">{{ $t('chat.trace_capped_recent_turns', { n: DEFAULT_VISIBLE_TURNS, total: turnGroups.length }) }}</span>
            <button
              type="button"
              class="cap-action"
              data-testid="trace-show-all"
              @click="showAllTurns = true"
            >
              {{ $t('chat.trace_show_all_turns', { total: turnGroups.length }) }}
            </button>
          </div>
          <div
            v-else-if="showAllTurns && turnGroups.length > DEFAULT_VISIBLE_TURNS"
            class="cap-notice"
          >
            <button
              type="button"
              class="cap-action"
              data-testid="trace-collapse-recent"
              @click="showAllTurns = false"
            >
              {{ $t('chat.trace_collapse_to_recent', { n: DEFAULT_VISIBLE_TURNS }) }}
            </button>
          </div>

          <button
            v-if="hasEarlierRows"
            type="button"
            class="load-earlier"
            data-testid="trace-load-earlier"
            @click="loadEarlier"
          >
            {{ $t('chat.trace_load_earlier', { n: earlierRowPageSize }) }}
          </button>

          <div
            v-for="(span, idx) in windowedRows"
            :key="rowKey(span, idx)"
            class="timeline-node"
            data-testid="trace-row"
            :data-span-name="span.span_name"
          >
            <div
              class="node-line"
              :class="getNodeClass(span)"
            >
              <span class="node-icon">{{ getNodeIcon(span) }}</span>
              <div class="node-content">
                <div class="node-header">
                  <span class="node-name">{{ getSpanDisplayName(span) }}</span>
                  <span
                    class="node-duration"
                    data-testid="trace-duration"
                  >{{ durationLabel(span) }}</span>
                </div>

                <div
                  v-if="span.showDetails"
                  class="node-details"
                >
                  <pre class="metadata-json">{{ formatMetadata(span.metadata) }}</pre>
                </div>
              </div>

              <button
                class="details-toggle"
                @click.stop="span.showDetails = !span.showDetails"
              >
                {{ span.showDetails ? $t('common.collapse') : $t('common.details') }}
              </button>
            </div>
          </div>

          <div
            v-if="!windowedRows.length"
            class="graph-empty"
            data-testid="trace-empty"
          >
            {{ $t('chat.trace_timeline_empty') }}
          </div>

          <div
            v-if="windowedRows.length"
            class="timeline-node complete"
          >
            <CheckCircleOutlined style="color: var(--success)" />
            <span>{{ $t('chat.inference_complete_total_ms_ms', { ms: totalDurationMs }) }}</span>
          </div>

          <div
            ref="tailRef"
            class="tail-sentinel"
            aria-hidden="true"
          />
        </template>
      </div>
    </CollapseTransition>
  </div>
</template>

<script setup lang="ts">
import { ref, computed, watch, nextTick } from 'vue'
import { CheckCircleOutlined } from '@ant-design/icons-vue'
import CollapseTransition from '@/components/CollapseTransition.vue'
import { api } from '../api'
import { useI18n } from 'vue-i18n'
import {
  DEFAULT_PAGE_SIZE,
  DEFAULT_VISIBLE_TURNS,
  capToRecentTurns,
  groupSpansByTurn,
  isInProgressSpan,
  sumTopLevelDurationMs,
  tailWindow,
} from './chat/traceWindow'

const { t } = useI18n()

interface TraceSpan {
  trace_id: string
  span_name: string
  duration_ms?: number | null
  timestamp: string
  tenant_id: number
  metadata?: Record<string, unknown>
  showDetails?: boolean
  span_id?: string
  parent_span_id?: string
  kind?: string
  turn_id?: string
  turn_index?: number
  status?: string
}

interface TraceGraphNode extends TraceSpan {
  children?: TraceGraphNode[]
}

const props = defineProps<{
  visible?: boolean
  spans?: TraceSpan[]
  traceId?: string
  tenantId?: string | number
}>()

const emit = defineEmits<{
  (e: 'select', span: TraceSpan): void
}>()

const fetchedSpans = ref<TraceSpan[]>([])
const fetching = ref(false)

watch(() => props.traceId, async (id) => {
  if (!id) {
    fetchedSpans.value = []
    return
  }
  fetching.value = true
  try {
    const response = await api.get(`/v1/traces/${encodeURIComponent(id)}`)
    const payload = response.data?.data ?? response.data
    fetchedSpans.value = (payload?.spans || []).map((s: TraceSpan) => ({ ...s, showDetails: false }))
  } catch {
    fetchedSpans.value = []
  } finally {
    fetching.value = false
  }
}, { immediate: true })

const displaySpans = computed<TraceSpan[]>(() =>
  props.traceId ? fetchedSpans.value : (props.spans || [])
)

const isVisible = computed(() =>
  props.traceId ? displaySpans.value.length > 0 : !!props.visible
)

const isExpanded = ref(false)

function toggle() {
  isExpanded.value = !isExpanded.value
}

const viewMode = ref<'timeline' | 'graph'>('timeline')
const graphRoots = ref<TraceGraphNode[]>([])

watch([() => props.traceId, viewMode], async ([id, mode]) => {
  if (!id || mode !== 'graph') return
  try {
    const response = await api.get(`/v1/traces/${encodeURIComponent(id)}/graph`)
    const payload = response.data?.data ?? response.data
    graphRoots.value = payload?.roots || []
  } catch {
    graphRoots.value = []
  }
}, { immediate: true })

interface GraphRow { node: TraceGraphNode; depth: number }

function flatten(nodes: TraceGraphNode[], depth = 0, out: GraphRow[] = []): GraphRow[] {
  for (const n of nodes) {
    out.push({ node: n, depth })
    if (n.children?.length) flatten(n.children, depth + 1, out)
  }
  return out
}

const graphRows = computed<GraphRow[]>(() => flatten(graphRoots.value))

const spanCount = computed(() => displaySpans.value.filter(s => s.span_name.startsWith('tool:')).length)

const totalDurationMs = computed(() => sumTopLevelDurationMs(displaySpans.value))

const showAllTurns = ref(false)

const turnGroups = computed(() => groupSpansByTurn(displaySpans.value))

const cappedTurns = computed(() =>
  showAllTurns.value
    ? { groups: turnGroups.value, hiddenTurns: 0 }
    : capToRecentTurns(turnGroups.value, DEFAULT_VISIBLE_TURNS)
)

const hiddenTurnCount = computed(() => cappedTurns.value.hiddenTurns)

const pages = ref(1)

const scopedSpans = computed<TraceSpan[]>(() => cappedTurns.value.groups.flatMap(g => g.spans))

const tailResult = computed(() => tailWindow(scopedSpans.value, DEFAULT_PAGE_SIZE, pages.value))

const windowedRows = computed<TraceSpan[]>(() => tailResult.value.rows)

const hasEarlierRows = computed(() => tailResult.value.hasMore)

const earlierRowPageSize = computed(() => Math.min(DEFAULT_PAGE_SIZE, tailResult.value.hiddenCount))

function loadEarlier() {
  pages.value += 1
}

watch(() => props.traceId, () => {
  pages.value = 1
  showAllTurns.value = false
  stickToTail.value = true
})

const bodyRef = ref<HTMLElement | null>(null)
const tailRef = ref<HTMLElement | null>(null)
const stickToTail = ref(true)
const FOLLOW_THRESHOLD_PX = 24

function onScroll() {
  const el = bodyRef.value
  if (!el) return
  const distance = el.scrollHeight - el.clientHeight - el.scrollTop
  stickToTail.value = distance <= FOLLOW_THRESHOLD_PX
}

async function followTail() {
  if (!stickToTail.value) return
  await nextTick()
  const el = tailRef.value
  if (el && typeof el.scrollIntoView === 'function') el.scrollIntoView({ block: 'end' })
}

watch([() => windowedRows.value.length, isExpanded], () => { void followTail() })
watch(stickToTail, () => { void followTail() })

function rowKey(span: TraceSpan, idx: number): string {
  return span.span_id || `${span.span_name}#${tailResult.value.start + idx}`
}

function durationLabel(span: TraceSpan | TraceGraphNode): string {
  if (isInProgressSpan(span)) return t('chat.trace_row_in_progress')
  const ms = Number(span.duration_ms ?? 0)
  return `${Number.isFinite(ms) ? Math.round(ms) : 0}ms`
}

function getNodeClass(span: TraceSpan): string {
  if (span.span_name === 'llm_call') return 'type-llm'
  if (span.span_name.startsWith('tool:')) return 'type-tool'
  if (span.span_name.includes('workflow')) return 'type-workflow'
  return 'type-default'
}

function getNodeIcon(span: TraceSpan): string {
  if (span.span_name === 'llm_call') return '🧠'
  if (span.span_name.startsWith('tool:')) {
    const toolName = span.span_name.replace('tool:', '')
    const iconMap: Record<string, string> = {
      read_file: '📄',
      write_file: '✏️',
      shell_exec: '💻',
      grep_files: '🔍',
      workflow_run: '⚙️',
    }
    return iconMap[toolName] || '🔧'
  }
  return '📊'
}

function getSpanDisplayName(span: TraceSpan): string {
  if (span.span_name === 'llm_call') {
    const model = span.metadata?.model || 'unknown'
    const inputTokens = span.metadata?.input_tokens || 0
    return t('agent.llm_call_model_tokens_tokens', { model, tokens: inputTokens })
  }
  if (span.span_name.startsWith('tool:')) {
    const toolName = span.span_name.replace('tool:', '')
    return capitalize(toolName.replace(/_/g, ' '))
  }
  return span.span_name
}

function formatMetadata(metadata?: Record<string, unknown>): string {
  if (!metadata) return '{}'
  return JSON.stringify(metadata, null, 2)
}

function capitalize(str: string): string {
  return str.charAt(0).toUpperCase() + str.slice(1)
}
</script>

<style scoped>
.view-toggle {
  margin-inline-start: 8px;
  padding: 1px 8px;
  font-size: var(--fs-xs);
  border: var(--hairline-width) solid var(--border);
  border-radius: var(--radius-md);
  background: transparent;
  cursor: pointer;
  transition: color var(--dur-fast) ease, background-color var(--dur-fast) ease, border-color var(--dur-fast) ease;
}
.view-toggle:hover { color: var(--primary); }
.graph-body {
  padding: 6px 0;
}
.graph-node {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 3px 8px;
  font-size: var(--fs-sm);
}
.graph-kind {
  font-size: var(--fs-xs);
  text-transform: uppercase;
  letter-spacing: 0.04em;
  border: var(--hairline-width) solid var(--border);
  border-radius: var(--radius-sm);
  padding: 0 4px;
}
.graph-empty {
  padding: 8px;
  font-size: var(--fs-sm);
}
.cap-notice {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  margin-bottom: 8px;
  padding: 6px 10px;
  font-size: var(--fs-sm);
  color: var(--text-secondary);
  background: var(--bg-secondary);
  border: var(--hairline-width) solid var(--border);
  border-radius: var(--radius-md);
}
.cap-text {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.cap-action,
.load-earlier {
  flex-shrink: 0;
  padding: 2px 8px;
  font-size: var(--fs-sm);
  color: var(--primary);
  background: none;
  border: var(--hairline-width) solid var(--primary);
  border-radius: var(--radius-md);
  cursor: pointer;
  transition: background-color var(--dur-fast) ease, color var(--dur-fast) ease;
}
.cap-action:hover,
.load-earlier:hover {
  background: var(--primary);
  color: var(--on-solid);
}
.load-earlier {
  display: block;
  width: 100%;
  margin-bottom: 8px;
  padding: 4px 8px;
}
.tail-sentinel {
  height: 1px;
}
.callchain-timeline {
  margin-top: 12px;
  border: var(--hairline-width) solid var(--border);
  border-radius: var(--radius-lg);
  overflow: hidden;
  background: var(--bg-card);
}

.timeline-header {
  display: flex;
  justify-content: space-between;
  align-items: center;
  padding: 10px 16px;
  background: var(--bg-secondary);
  cursor: pointer;
  user-select: none;
  transition: background var(--dur-fast) ease;
}

.timeline-header:hover {
  background: var(--bg-hover);
}

.header-title {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: var(--fs-sm);
  font-weight: var(--fw-semibold);
  color: var(--text-primary);
}

.header-icon {
  font-size: var(--fs-sm);
  color: var(--text-tertiary);
}

.timeline-body {
  padding: 12px;
  max-height: 400px;
  overflow-y: auto;
}

.timeline-node {
  display: flex;
  align-items: center;
  margin-bottom: 8px;
}

.complete {
  color: var(--success);
  font-weight: var(--fw-medium);
}

.node-line {
  display: flex;
  align-items: center;
  gap: 12px;
  padding: 8px 12px;
  background: var(--bg-card);
  border: var(--hairline-width) solid var(--border);
  border-inline-start: 3px solid var(--border);
  border-radius: var(--radius-lg);
  transition: background var(--dur-fast) ease, border-color var(--dur-fast) ease;
}

.node-line:hover {
  background: var(--bg-hover);
}

.node-line.type-llm {
  border-inline-start-color: var(--node-violet);
}

.node-line.type-tool {
  border-inline-start-color: var(--info);
}

.node-line.type-workflow {
  border-inline-start-color: var(--node-pink);
}

.node-icon {
  font-size: var(--fs-xl);
}

.node-content {
  flex: 1;
  min-width: 0;
}

.node-header {
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: 8px;
}

.node-name {
  font-size: var(--fs-sm);
  font-weight: var(--fw-medium);
  color: var(--text-primary);
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.node-duration {
  font-size: var(--fs-sm);
  color: var(--text-tertiary);
  flex-shrink: 0;
  font-variant-numeric: tabular-nums;
}

.node-details {
  margin-top: 8px;
}

.metadata-json {
  background: var(--bg-secondary);
  padding: 8px 12px;
  border-radius: var(--radius-md);
  font-family: var(--font-mono);
  font-size: var(--fs-sm);
  line-height: 1.5;
  overflow-x: auto;
  max-height: 200px;
  overflow-y: auto;
  color: var(--text-secondary);
  overflow-wrap: anywhere;
  word-break: normal;
}

.details-toggle {
  padding: 4px 10px;
  font-size: var(--fs-sm);
  color: var(--primary);
  background: none;
  border: var(--hairline-width) solid var(--primary);
  border-radius: var(--radius-md);
  cursor: pointer;
  transition: background var(--dur-fast) ease, color var(--dur-fast) ease;
  flex-shrink: 0;
}

.details-toggle:hover {
  background: var(--primary);
  color: var(--on-solid);
}

.details-toggle:focus-visible,
.timeline-header:focus-visible,
.cap-action:focus-visible,
.load-earlier:focus-visible {
  outline: var(--focus-ring-width) solid var(--focus-ring-color);
  outline-offset: var(--focus-ring-offset);
}

@media (max-width: 768px) {
  .timeline-body { padding: 10px; }
  .node-line { gap: 8px; padding: 8px 10px; }
  .details-toggle { min-height: 32px; }
  .cap-action, .load-earlier { min-height: 32px; }
}

@media (prefers-reduced-motion: reduce) {
  .timeline-header,
  .node-line,
  .details-toggle,
  .cap-action,
  .load-earlier {
    transition: none;
  }
}
</style>
