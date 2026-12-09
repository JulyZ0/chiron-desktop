<script setup lang="ts">
import { computed } from 'vue'
import type { ChatSession } from './chat-types'
import type { SubagentEvent } from '../../api/subagent'
import SessionPreviewPane from './SessionPreviewPane.vue'
import SubAgentPane from './SubAgentPane.vue'

const props = defineProps<{
  referenceOpen: boolean
  subagentOpen: boolean
  sessionId: string
  referenceSessionId: string
  referenceTitle: string
  sessions: ChatSession[]
  sessionGroups?: { id: string; name: string; sessions: ChatSession[] }[] | null
  sessionGroupsLoading?: boolean
  excludeSessionId: string
  handleSide: 'left' | 'right'
  liveEvents: SubagentEvent[]
  focusRunId: string
  focusSeq: number
}>()

const active = defineModel<'reference' | 'subagent'>('active', { default: 'reference' })

const emit = defineEmits<{
  (e: 'update:session-id', id: string): void
  (e: 'close-reference'): void
  (e: 'close-subagent'): void
  (e: 'retry-run', payload: { runId: string; text: string }): void
  (e: 'load-groups'): void
  (e: 'preview-artifact', path: string): void
}>()

const both = computed(() => props.referenceOpen && props.subagentOpen)
const showReference = computed(
  () => props.referenceOpen && (!props.subagentOpen || active.value === 'reference'),
)
const showSubagent = computed(
  () => props.subagentOpen && (!props.referenceOpen || active.value === 'subagent'),
)
</script>

<template>
  <section class="reference-dock">
    <div
      v-if="both"
      class="dock-tabs"
      role="tablist"
      :aria-label="$t('common.split_view')"
    >
      <button
        type="button"
        role="tab"
        class="dock-tab"
        :class="{ active: active === 'reference' }"
        :aria-selected="active === 'reference'"
        @click="active = 'reference'"
      >
        {{ $t('chat.reference_session') }}
      </button>
      <button
        type="button"
        role="tab"
        class="dock-tab"
        :class="{ active: active === 'subagent' }"
        :aria-selected="active === 'subagent'"
        @click="active = 'subagent'"
      >
        {{ $t('agent.sub_agent') }}
      </button>
    </div>
    <SessionPreviewPane
      v-if="referenceOpen"
      v-show="showReference"
      :session-id="referenceSessionId"
      :title="referenceTitle"
      :sessions="sessions"
      :session-groups="sessionGroups"
      :session-groups-loading="sessionGroupsLoading"
      :exclude-session-id="excludeSessionId"
      :handle-side="handleSide"
      @load-groups="emit('load-groups')"
      @update:session-id="emit('update:session-id', $event)"
    />
    <SubAgentPane
      v-if="subagentOpen"
      v-show="showSubagent"
      :session-id="sessionId"
      :live-events="liveEvents"
      :handle-side="handleSide"
      :focus-run-id="focusRunId"
      :focus-seq="focusSeq"
      @retry-run="emit('retry-run', $event)"
      @preview-artifact="emit('preview-artifact', $event)"
      @close="emit('close-subagent')"
    />
  </section>
</template>

<style scoped>
.reference-dock {
  display: flex;
  flex-direction: column;
  min-width: 0;
  height: 100%;
  overflow: hidden;
}
.dock-tabs {
  flex: none;
  display: flex;
  gap: 2px;
  padding: 4px 8px;
  border-bottom: var(--hairline-width) solid var(--border-subtle);
  background: var(--bg-secondary);
}
.dock-tab {
  padding: 3px 10px;
  border: none;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--text-secondary);
  font-size: var(--fs-xs);
  cursor: pointer;
}
.dock-tab:hover { background: var(--bg-hover); color: var(--text-primary); }
.dock-tab.active { background: var(--primary-bg); color: var(--primary); }
.reference-dock :deep(> .preview-pane),
.reference-dock :deep(> .subagent-pane) {
  flex: 1 1 auto;
  min-height: 0;
  height: auto;
}
</style>
