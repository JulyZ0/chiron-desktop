<script setup lang="ts">
import { computed } from 'vue'
import type { SubagentEvent } from '../../api/subagent'
import SubAgentPanel from './SubAgentPanel.vue'
import { SUBAGENT_DOCK_WIDTH_KEY } from './useSubAgentDock'
import { useSplitWidth } from './useSplitWidth'

const props = withDefaults(defineProps<{
  sessionId?: string
  liveEvents?: SubagentEvent[]
  handleSide?: 'left' | 'right'
  focusRunId?: string
  focusSeq?: number
}>(), { sessionId: '', liveEvents: () => [], handleSide: 'right', focusRunId: '', focusSeq: 0 })

const emit = defineEmits<{
  (e: 'close'): void
  (e: 'retry-run', payload: { runId: string; text: string }): void
  (e: 'preview-artifact', path: string): void
}>()

const {
  paneRef,
  resizing,
  paneStyle,
  onResizeStart,
  onResizeMove,
  onResizeEnd,
  onResizeKey,
  resetWidth,
} = useSplitWidth({
  storageKey: SUBAGENT_DOCK_WIDTH_KEY,
  handleSide: () => props.handleSide,
})

const runningCount = computed(() => {
  const active = new Set<string>()
  for (const e of props.liveEvents) {
    if (!e?.run_id) continue
    if (e.type === 'subagent.done') active.delete(e.run_id)
    else active.add(e.run_id)
  }
  return active.size
})
</script>

<template>
  <aside
    ref="paneRef"
    class="subagent-pane"
    :class="{ resizing }"
    :style="paneStyle"
  >
    <div
      class="sp-resize"
      :class="`handle-${handleSide}`"
      role="separator"
      aria-orientation="vertical"
      :aria-label="$t('auth.drag_to_resize_double_click_to_reset')"
      tabindex="0"
      @pointerdown="onResizeStart"
      @pointermove="onResizeMove"
      @pointerup="onResizeEnd"
      @pointercancel="onResizeEnd"
      @dblclick="resetWidth"
      @keydown="onResizeKey"
    />
    <header class="sp-head">
      <span class="sp-title">{{ $t('agent.sub_agent_dock') }}</span>
      <span
        v-if="runningCount"
        class="sp-running"
        :title="$t('agent.sub_agent_is_running')"
      >{{ runningCount }}</span>
      <button
        type="button"
        class="sp-close"
        :title="$t('common.close')"
        @click="emit('close')"
      >
        ✕
      </button>
    </header>
    <div class="sp-body">
      <SubAgentPanel
        :session-id="sessionId"
        :live-events="liveEvents"
        :focus-run-id="focusRunId"
        :focus-seq="focusSeq"
        hide-header
        @retry-run="emit('retry-run', $event)"
        @preview-artifact="emit('preview-artifact', $event)"
      />
    </div>
  </aside>
</template>

<style scoped>
.subagent-pane {
  position: relative;
  display: flex; flex-direction: column; min-width: 0; height: 100%;
  border-inline-start: var(--hairline-width) solid var(--border-subtle);
  overflow: hidden;
}
.sp-head {
  flex: none; display: flex; align-items: center; gap: 8px;
  padding: 6px 12px; border-bottom: var(--hairline-width) solid var(--border-subtle);
}
.sp-title {
  flex: 1; min-width: 0;
  font-size: var(--fs-sm); font-weight: var(--fw-semibold);
  overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
}
.sp-running {
  flex: none; min-width: 16px; padding: 0 5px; border-radius: var(--radius-full);
  background: var(--primary-bg); color: var(--primary);
  font-size: var(--fs-xs); font-variant-numeric: tabular-nums; text-align: center;
}
.sp-close {
  flex: none; width: 22px; height: 22px; padding: 0;
  display: inline-flex; align-items: center; justify-content: center;
  border: none; border-radius: var(--radius-sm); background: transparent;
  color: var(--text-tertiary); cursor: pointer;
  transition: color var(--dur-fast) ease, background-color var(--dur-fast) ease, border-color var(--dur-fast) ease;
}
.sp-close:hover { background: var(--bg-hover); color: var(--text-primary); }
.sp-body { flex: 1; min-height: 0; overflow-y: auto; }

.sp-resize {
  position: absolute; top: 0; bottom: 0; width: 6px;
  z-index: var(--z-sticky);
  cursor: col-resize;
  background: transparent;
  transition: background-color var(--dur-fast) var(--ease-out);
  touch-action: none;
}
.sp-resize.handle-right { right: -3px; }
.sp-resize.handle-left { left: -3px; }
.sp-resize:hover,
.subagent-pane.resizing .sp-resize { background: var(--primary-bg); }
.sp-resize:focus-visible { outline: 2px solid var(--primary); outline-offset: -2px; }
.subagent-pane.resizing { user-select: none; }
</style>
