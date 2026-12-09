<script setup lang="ts">
import { computed } from 'vue'
import { Tag } from 'ant-design-vue'
import { DownOutlined, RightOutlined } from '@ant-design/icons-vue'
import type { SubagentRunView } from '../../api/subagent'

import { useI18n } from 'vue-i18n'
const { t } = useI18n()

const props = withDefaults(defineProps<{
  run: SubagentRunView
  depth?: number
  selected?: boolean
  childCount?: number
  collapsed?: boolean
  liveTail?: string
  pending?: number
  cancelling?: boolean
  rerunning?: boolean
  now?: number
}>(), {
  depth: 1,
  selected: false,
  childCount: 0,
  collapsed: false,
  liveTail: '',
  pending: 0,
  cancelling: false,
  rerunning: false,
  now: 0,
})

const emit = defineEmits<{
  (e: 'select'): void
  (e: 'toggle'): void
  (e: 'stop'): void
  (e: 'pending'): void
  (e: 'rerun'): void
}>()

const TERMINAL = new Set(['completed', 'failed', 'cancelled', 'killed', 'stopped', 'lost', 'done', 'partial'])

const terminal = computed(() => TERMINAL.has(String(props.run.status)))
const failed = computed(() => String(props.run.status) === 'failed')
const partial = computed(() => String(props.run.status) === 'partial')

const STATUS_COLOR: Record<string, string> = {
  queued: 'default',
  running: 'processing',
  reasoning: 'processing',
  responding: 'processing',
  tool: 'processing',
  retrying: 'warning',
  completed: 'success',
  failed: 'error',
  cancelled: 'default',
}

const statusColor = computed(() => STATUS_COLOR[String(props.run.status)] || 'default')
const name = computed(() => props.run.profile || props.run.run_id)
const summary = computed(() => {
  const text = (props.run.summary || '').trim()
  if (text) return text
  if (String(props.run.status) === 'failed') return (props.run.error || '').trim()
  return ''
})

const elapsedSec = computed(() => {
  if (terminal.value || !props.now || !props.run.created_at) return 0
  const start = new Date(props.run.created_at).getTime()
  if (Number.isNaN(start)) return 0
  const sec = Math.floor((props.now - start) / 1000)
  return sec > 0 ? sec : 0
})

const usage = computed(() => ({
  input: props.run.usage?.input_tokens || 0,
  output: props.run.usage?.output_tokens || 0,
  steps: props.run.usage?.steps || 0,
}))

const budgetExceeded = computed(() => {
  if (props.run.budget_exceeded === true) return true
  if (String(props.run.status) === 'partial') return true
  return String(props.run.error || '').startsWith('budget_exceeded')
})

const indent = computed(() => 8 + Math.min(props.depth - 1, 3) * 14)

function onKeydown(e: KeyboardEvent) {
  if (e.key !== 'Enter' && e.key !== ' ') return
  e.preventDefault()
  emit('select')
}
</script>

<template>
  <article
    class="run-card"
    :class="{ selected, running: !terminal, failed, terminal, 'budget-hit': budgetExceeded }"
    :style="{ marginInlineStart: `${indent}px` }"
    :aria-current="selected ? 'true' : undefined"
  >
    <span
      class="rail"
      aria-hidden="true"
    >
      <span class="dot" />
    </span>

    <div class="card-body">
      <header class="card-head">
        <button
          v-if="childCount"
          type="button"
          class="twisty"
          :aria-expanded="!collapsed"
          :aria-label="$t('agent.subagent_card_children_n', { n: childCount })"
          @click.stop="emit('toggle')"
        >
          <DownOutlined v-if="!collapsed" />
          <RightOutlined v-else />
        </button>
        <span
          v-else
          class="twisty placeholder"
          aria-hidden="true"
        />

        <Tag :color="statusColor">
          {{ run.status }}
        </Tag>

        <button
          type="button"
          class="run-name"
          :title="summary || name"
          @click="emit('select')"
          @keydown="onKeydown"
        >
          {{ name }}
        </button>

        <span
          v-if="elapsedSec"
          class="run-elapsed"
        >{{ $t('agent.subagent_card_elapsed', { s: elapsedSec }) }}</span>

        <span
          class="run-budget"
          :class="{ 'budget-hit': budgetExceeded }"
          :title="$t('agent.subagent_card_budget', { input: usage.input, output: usage.output, steps: usage.steps })"
        >
          ↑{{ usage.input }} · ↓{{ usage.output }}<template v-if="usage.steps"> · {{ usage.steps }}</template>
        </span>
        <Tag
          v-if="budgetExceeded"
          color="warning"
          class="budget-tag"
          :title="$t('agent.subagent_budget_exceeded_hint')"
        >
          {{ $t('agent.subagent_budget_exceeded') }}
        </Tag>

        <span class="card-actions">
          <button
            v-if="pending"
            type="button"
            class="run-approval"
            :title="$t('agent.sub_agent_is_waiting_for_your_confirmation_or_answer')"
            @click.stop="emit('pending')"
          >
            ⚠ {{ $t('common.pending') }}{{ pending > 1 ? ` ×${pending}` : '' }}
          </button>
          <button
            type="button"
            class="run-open"
            :aria-label="$t('agent.subagent_card_view')"
            :title="$t('agent.subagent_card_view')"
            @click.stop="emit('select')"
          >
            {{ $t('agent.subagent_card_view') }}
          </button>
          <button
            v-if="failed || partial"
            type="button"
            class="run-retry"
            :disabled="rerunning"
            :title="$t('agent.subagent_card_retry_hint')"
            @click.stop="emit('rerun')"
          >
            {{ rerunning ? '…' : $t('agent.subagent_card_retry') }}
          </button>
          <button
            v-if="!terminal"
            type="button"
            class="run-stop"
            :disabled="cancelling"
            :title="$t('agent.stop_this_sub_agent')"
            :aria-label="$t('agent.stop_this_sub_agent')"
            @click.stop="emit('stop')"
          >
            {{ cancelling ? '…' : '■' }}
          </button>
        </span>
      </header>

      <p
        v-if="summary"
        class="card-summary"
        :title="summary"
      >
        {{ summary }}
      </p>
      <p
        v-else
        class="card-summary muted"
      >
        {{ $t('agent.subagent_card_empty_summary') }}
      </p>

      <p
        v-if="liveTail"
        class="card-tail"
        :class="{ 'is-error': failed }"
        :title="liveTail"
      >
        <span
          v-if="!terminal"
          class="tail-pulse"
          aria-hidden="true"
        />
        {{ liveTail }}
      </p>

      <footer class="card-foot">
        <span class="foot-depth">{{ $t('agent.subagent_card_depth', { n: depth }) }}</span>
        <span
          v-if="run.redacted_count"
          class="foot-redacted"
          :title="$t('common.sensitive_snippets_desensitized_before_storage')"
        >🔒{{ run.redacted_count }}</span>
        <span
          v-if="run.source"
          class="foot-source"
        >{{ run.source }}</span>
      </footer>
    </div>
  </article>
</template>

<style scoped>
.run-card {
  position: relative;
  display: flex;
  gap: 8px;
  padding: 8px 10px 8px 6px;
  border: var(--hairline-width) solid var(--border);
  border-radius: var(--radius-md);
  background: var(--bg-card);
  transition: border-color var(--dur-fast), background var(--dur-fast), box-shadow var(--dur-fast);
}
.run-card:hover { border-color: var(--primary); }
.run-card.selected {
  border-color: var(--primary);
  background: var(--primary-bg);
}
.run-card.failed {
  border-color: var(--error);
  background: var(--error-bg);
}
.run-card.budget-hit {
  border-color: var(--warning);
  background: var(--warning-bg, var(--bg-card));
}
.run-card:focus-within { box-shadow: 0 0 0 var(--focus-ring-width) var(--focus-ring-glow); }

.rail {
  position: relative;
  flex: none;
  width: 12px;
  display: flex;
  justify-content: center;
  padding-top: 6px;
}
.rail::before {
  content: '';
  position: absolute;
  top: 0;
  bottom: 0;
  width: var(--hairline-width);
  background: var(--border);
}
.dot {
  position: relative;
  width: 7px;
  height: 7px;
  border-radius: 50%;
  background: var(--text-disabled);
  box-shadow: 0 0 0 3px var(--bg-card);
}
.run-card.running .dot { background: var(--primary); animation: dot-pulse var(--dur-pulse) ease-in-out infinite; }
.run-card.terminal .dot { background: var(--success); }
.run-card.failed .dot { background: var(--error); }

@keyframes dot-pulse {
  50% { opacity: 0.35; }
}

.card-body { flex: 1; min-width: 0; display: flex; flex-direction: column; gap: 4px; }
.card-head { display: flex; align-items: center; gap: 6px; flex-wrap: wrap; }
.twisty {
  flex: none;
  width: 16px;
  height: 16px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  border: none;
  background: transparent;
  color: var(--text-tertiary);
  font-size: var(--fs-xs);
  cursor: pointer;
  border-radius: var(--radius-sm);
}
.twisty:hover { color: var(--primary); }
.twisty:focus-visible { outline: var(--focus-ring-width) solid var(--focus-ring-color); }
.twisty.placeholder { cursor: default; }

.run-name {
  min-width: 0;
  max-width: 160px;
  padding: 0;
  border: none;
  background: transparent;
  color: var(--text-primary);
  font-size: var(--fs-sm);
  font-weight: var(--fw-medium);
  text-align: start;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
  cursor: pointer;
}
.run-name:hover { color: var(--primary); }
.run-name:focus-visible { outline: var(--focus-ring-width) solid var(--focus-ring-color); outline-offset: 1px; }

.run-elapsed { font-size: var(--fs-xs); color: var(--text-tertiary); font-variant-numeric: tabular-nums; }
.run-budget { font-size: var(--fs-xs); color: var(--text-muted); font-variant-numeric: tabular-nums; }
.run-budget.budget-hit { color: var(--warning); font-weight: var(--fw-medium); }
.budget-tag { margin-inline-start: 2px; }

.card-actions { display: flex; align-items: center; gap: 4px; margin-inline-start: auto; }
.card-actions button {
  min-height: 22px;
  padding: 0 6px;
  border: var(--hairline-width) solid var(--border);
  border-radius: var(--radius-sm);
  background: var(--bg-card);
  color: var(--text-secondary);
  font-size: var(--fs-xs);
  cursor: pointer;
  transition: border-color var(--dur-fast), color var(--dur-fast);
}
.card-actions button:hover { border-color: var(--primary); color: var(--primary); }
.card-actions button:focus-visible { outline: var(--focus-ring-width) solid var(--focus-ring-color); outline-offset: 1px; }
.card-actions button:disabled { opacity: 0.5; cursor: default; }
.run-approval { border-color: var(--warning) !important; color: var(--warning) !important; }
.run-retry { border-color: var(--error) !important; color: var(--error) !important; }
.run-stop { width: 22px; padding: 0 !important; }

.card-summary {
  margin: 0;
  font-size: var(--fs-sm);
  line-height: 1.5;
  color: var(--text-secondary);
  overflow: hidden;
  text-overflow: ellipsis;
  display: -webkit-box;
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
}
.card-summary.muted { color: var(--text-tertiary); font-style: italic; }

.card-tail {
  display: flex;
  align-items: center;
  gap: 6px;
  margin: 0;
  font-family: var(--font-mono);
  font-size: var(--fs-xs);
  color: var(--text-tertiary);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}
.card-tail.is-error { color: var(--error); white-space: normal; -webkit-line-clamp: 2; display: -webkit-box; -webkit-box-orient: vertical; }
.tail-pulse {
  flex: none;
  width: 5px;
  height: 5px;
  border-radius: 50%;
  background: var(--primary);
  animation: dot-pulse var(--dur-pulse) ease-in-out infinite;
}

.card-foot { display: flex; align-items: center; gap: 8px; font-size: var(--fs-xs); color: var(--text-muted); }

@media (prefers-reduced-motion: reduce) {
  .run-card, .card-actions button { transition: none; }
  .dot, .tail-pulse { animation: none; }
}
</style>
