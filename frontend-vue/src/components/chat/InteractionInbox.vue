<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import AskCard from './AskCard.vue'
import SubAgentApprovalCard from './SubAgentApprovalCard.vue'
import {
  listPendingInteractions,
  resolveInteraction,
  type PendingInteraction,
} from '../../api/interactions'
import { allowFreeTextOf, notifyInteractionsChanged, reconcilePending, type LiveTicketRef } from './pendingReconcile'
import { describeApiError } from '../../utils/apiError'

const props = defineProps<{
  sessionId: string
  liveTickets?: LiveTicketRef[]
}>()
const emit = defineEmits<{ (e: 'wake'): void }>()

const { t } = useI18n()

import { createKeyedGuard } from '../../utils/staleGuard'

const items = ref<PendingInteraction[]>([])
const loadingList = ref(false)
const submitting = ref<Record<string, boolean>>({})
const errors = ref<Record<string, string>>({})
const capDraft = ref<Record<string, string | number>>({})

const listGuard = createKeyedGuard(() => props.sessionId || '')

async function refresh() {
  if (!props.sessionId) {
    items.value = []
    return
  }
  const ticket = listGuard.ticket(props.sessionId)
  loadingList.value = true
  try {
    const fetched = await listPendingInteractions(props.sessionId)
    if (!listGuard.isValid(ticket)) return
    items.value = fetched
    for (const item of items.value) {
      if (item.kind === 'budget' && capDraft.value[item.id] === undefined) {
        capDraft.value[item.id] = String(suggestedCap(item))
      }
    }
  } catch {
    if (listGuard.isValid(ticket)) items.value = []
  } finally {
    if (listGuard.isValid(ticket)) loadingList.value = false
  }
}

watch(() => props.sessionId, () => { void refresh() }, { immediate: true })

const nowTick = ref(Date.now())
let expiryTimer: ReturnType<typeof globalThis.setInterval> | null = null
watch(
  () => props.sessionId,
  () => {
    if (expiryTimer !== null) return
    expiryTimer = globalThis.setInterval(() => { nowTick.value = Date.now() }, 1000)
  },
  { immediate: true },
)
onBeforeUnmount(() => {
  if (expiryTimer !== null) {
    globalThis.clearInterval(expiryTimer)
    expiryTimer = null
  }
})

const rows = computed(() => reconcilePending(items.value, props.liveTickets || [], nowTick.value))

const inboxRows = computed(() => rows.value.filter((row) => !row.live))

defineExpose({ refresh })

async function respond(item: PendingInteraction, response: Record<string, unknown>) {
  if (submitting.value[item.id]) return
  submitting.value[item.id] = true
  errors.value[item.id] = ''
  try {
    const ok = await resolveInteraction({
      interactionId: item.id,
      sessionId: props.sessionId,
      response,
    })
    if (!ok) {
      errors.value[item.id] = t('errors.answer_submission_failed_please_retry')
      return
    }
    if (item.kind === 'budget') {
      void refresh()
    } else {
      item.status = 'answered'
    }
    notifyInteractionsChanged()
    emit('wake')
  } catch (e) {
    errors.value[item.id] = describeApiError(e)
  } finally {
    submitting.value[item.id] = false
  }
}

function decideApproval(item: PendingInteraction, approved: boolean) {
  void respond(item, { decision: approved ? 'approve' : 'reject' })
}

function editApproval(item: PendingInteraction, args: string) {
  void respond(item, { decision: 'edit', arguments: JSON.parse(args) })
}

function approvalArgs(item: PendingInteraction): string {
  const args = item.request?.arguments
  if (args == null) return ''
  try {
    return JSON.stringify(args)
  } catch {
    return ''
  }
}
function approvalContent(item: PendingInteraction): string {
  return String(item.request?.question ?? item.reason ?? '')
}
function approvalToolName(item: PendingInteraction): string {
  return String(item.tool_name || item.request?.tool_name || '')
}
function questionText(item: PendingInteraction): string {
  return String(item.request?.question ?? '')
}
function questionOptions(item: PendingInteraction): string[] {
  const options = item.request?.options
  return Array.isArray(options) ? options.map(o => String(o)) : []
}

function suggestedCap(item: PendingInteraction): number {
  const raw = Number(item.request?.suggested_cap_tokens ?? 0)
  return Number.isFinite(raw) && raw > 0 ? Math.floor(raw) : 0
}

function tokenCount(item: PendingInteraction, key: string): string {
  const raw = item.request?.[key]
  if (typeof raw !== 'number' || !Number.isFinite(raw) || raw < 0) return '—'
  return raw.toLocaleString()
}

function raiseBudget(item: PendingInteraction) {
  const raw = String(capDraft.value[item.id] ?? '').trim()
  const cap = Number(raw)
  if (!raw || !Number.isInteger(cap) || cap <= 0) {
    errors.value[item.id] = t('agent.budget_invalid_cap')
    return
  }
  errors.value[item.id] = ''
  void respond(item, { cap_tokens: cap })
}
</script>

<template>
  <div
    v-if="inboxRows.length"
    class="interaction-inbox"
  >
    <div class="inbox-head">
      <span class="inbox-title">{{ $t('agent.pending_interactions_title') }}</span>
      <button
        class="inbox-refresh"
        type="button"
        :disabled="loadingList"
        :aria-label="$t('common.retry')"
        @click="refresh"
      >
        {{ $t('common.retry') }}
      </button>
    </div>

    <div
      v-for="item in inboxRows"
      :key="item.id"
      class="inbox-item"
    >
      <div
        v-if="item.status === 'answered'"
        class="inbox-answered"
      >
        <span class="inbox-answered-mark">✓</span>
        <span>{{ $t('agent.interaction_answered_waiting') }}</span>
      </div>

      <template v-else-if="item.kind === 'approval'">
        <SubAgentApprovalCard
          :tool-name="approvalToolName(item)"
          :args="approvalArgs(item)"
          :content="approvalContent(item)"
          :submitting="!!submitting[item.id]"
          :error="errors[item.id]"
          @decide="(approved: boolean) => decideApproval(item, approved)"
          @edit="(args: string) => editApproval(item, args)"
        />
      </template>

      <AskCard
        v-else-if="item.kind === 'question'"
        :question="questionText(item)"
        :options="questionOptions(item)"
        :allow-free-text="allowFreeTextOf(item)"
        :expired="item.expired"
        @answer="(value: string) => respond(item, { answer: value })"
        @decline="() => respond(item, { declined: true })"
      />

      <div
        v-else-if="item.kind === 'budget'"
        class="inbox-budget"
      >
        <p class="inbox-budget-question">
          {{ questionText(item) }}
        </p>
        <p class="inbox-budget-numbers">
          {{ $t('agent.budget_exhausted_summary', {
            spent: tokenCount(item, 'settled_tokens'),
            cap: tokenCount(item, 'cap_tokens'),
          }) }}
        </p>
        <label class="inbox-budget-field">
          <span>{{ $t('agent.budget_new_cap_label') }}</span>
          <input
            v-model="capDraft[item.id]"
            type="number"
            min="1"
            step="1"
            :disabled="!!submitting[item.id]"
          >
        </label>
        <button
          class="inbox-budget-submit"
          type="button"
          :disabled="!!submitting[item.id]"
          @click="raiseBudget(item)"
        >
          {{ $t('agent.budget_submit') }}
        </button>
        <div
          v-if="errors[item.id]"
          class="inbox-error"
        >
          {{ errors[item.id] }}
        </div>
      </div>

      <div
        v-if="errors[item.id] && item.kind === 'question'"
        class="inbox-error"
      >
        {{ errors[item.id] }}
      </div>
    </div>
  </div>
</template>

<style scoped>
.interaction-inbox {
  margin: 0 0 8px;
  padding: 10px 12px;
  border: var(--hairline-width) solid var(--border);
  border-radius: var(--radius-xl);
  background: var(--bg-surface);
}
.inbox-head {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-bottom: 8px;
}
.inbox-title {
  font-size: var(--fs-xs);
  font-weight: var(--fw-semibold);
  color: var(--accent);
  background: var(--accent-bg);
  padding: 2px 10px;
  border-radius: var(--sig-radius-button);
}
.inbox-refresh {
  margin-inline-start: auto;
  border: var(--hairline-width) solid var(--border);
  border-radius: var(--sig-radius-button);
  background: var(--bg-surface);
  color: var(--text-secondary);
  font-size: var(--fs-xs);
  line-height: 18px;
  padding: 2px 10px;
  cursor: pointer;
  transition: color var(--dur-fast) ease, background-color var(--dur-fast) ease, border-color var(--dur-fast) ease;
}
.inbox-refresh:hover { border-color: var(--primary); color: var(--primary); }
.inbox-refresh:disabled { opacity: 0.5; cursor: default; }
.inbox-item { margin-bottom: 8px; }
.inbox-item:last-child { margin-bottom: 0; }
.inbox-answered {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 8px 10px;
  border: 1px dashed var(--border);
  border-radius: var(--sig-radius-button);
  background: var(--bg-card);
  color: var(--text-secondary);
  font-size: var(--fs-sm);
}
.inbox-answered-mark { color: var(--success, #16a34a); }
.inbox-budget {
  padding: 10px 12px;
  border: var(--hairline-width) solid var(--border);
  border-radius: var(--sig-radius-button);
  background: var(--bg-card);
}
.inbox-budget-question {
  margin: 0 0 6px;
  font-size: var(--fs-sm);
  color: var(--text-primary);
}
.inbox-budget-numbers {
  margin: 0 0 8px;
  font-size: var(--fs-xs);
  color: var(--text-secondary);
  font-variant-numeric: tabular-nums;
}
.inbox-budget-field {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-bottom: 8px;
  font-size: var(--fs-xs);
  color: var(--text-secondary);
}
.inbox-budget-field input {
  width: 160px;
  padding: 4px 8px;
  border: var(--hairline-width) solid var(--border);
  border-radius: var(--radius-lg);
  background: var(--bg-surface);
  color: var(--text-primary);
  font-size: var(--fs-sm);
}
.inbox-budget-submit {
  border: var(--hairline-width) solid var(--accent);
  border-radius: var(--sig-radius-button);
  background: var(--accent);
  color: var(--accent-text, #fff);
  font-size: var(--fs-xs);
  line-height: 18px;
  padding: 3px 12px;
  cursor: pointer;
  transition: color var(--dur-fast) ease, background-color var(--dur-fast) ease, border-color var(--dur-fast) ease;
}
.inbox-budget-submit:hover { filter: brightness(0.94); }
.inbox-budget-submit:disabled { opacity: 0.5; cursor: default; }
.inbox-error {
  margin-top: 6px;
  font-size: var(--fs-xs);
  color: var(--danger, var(--error));
}
</style>
