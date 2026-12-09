<script setup lang="ts">
import { ref, computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { CaretRightOutlined } from '@ant-design/icons-vue'
import type { ToolCallItem } from './chat-types'
import { toolSummary, toolTargetPath } from '../../utils/toolFamily'
import { toolGroupKind } from './transcriptProjection'
import { revealInWorkbench } from '../workbench/useWorkbench'

const props = defineProps<{ item: ToolCallItem; depth?: number }>()
const expanded = ref(false)
const { t } = useI18n()

function prettyArgs(): string {
  try {
    return JSON.stringify(JSON.parse(props.item.arguments || '{}'), null, 2)
  } catch {
    return props.item.arguments || ''
  }
}

const family = computed(() => toolGroupKind(props.item.name))

const summary = computed(() => toolSummary(props.item.name, props.item.arguments))

const targetPath = computed(() => toolTargetPath(props.item.name, props.item.arguments))

const padLeft = computed(() => (props.depth || 0) * 22)

function revealTarget() {
  if (targetPath.value) revealInWorkbench(targetPath.value)
}
</script>

<template>
  <div
    class="tool-row-wrap chat-row-shell"
    :data-state="item.status"
    :data-tool="item.name"
    :data-family="family"
  >
    <div
      v-if="(depth || 0) > 0"
      class="tree-guide"
      :style="{ left: `${padLeft - 14}px` }"
      aria-hidden
    />

    <div
      class="tool-row"
      :style="{ marginLeft: `${padLeft}px` }"
    >
      <button
        class="tool-main chat-row-head"
        type="button"
        :aria-expanded="expanded"
        @click="expanded = !expanded"
      >
        <CaretRightOutlined
          class="chat-chevron"
          :class="{ open: expanded }"
        />
        <span class="tool-name">{{ item.name }}</span>
        <span
          class="chat-sep"
          aria-hidden
        />
        <span
          class="chat-state-dot"
          :data-state="item.status"
          aria-hidden
        />
        <span class="tool-summary">{{ summary }}</span>
      </button>

      <button
        v-if="targetPath"
        type="button"
        class="tool-open"
        :title="t('chat.workbench_open_in_panel', { path: targetPath })"
        @click.stop="revealTarget"
      >↗</button>

      <Transition name="chat-expand">
        <div
          v-if="expanded"
          class="tool-args"
        >
          <pre>{{ prettyArgs() }}</pre>
        </div>
      </Transition>
    </div>
  </div>
</template>

<!-- 行节奏 / chevron / 状态点 / 展开动画 / reduced-motion 来自全局 .chat-* 原语（style.css）；
     此处保留工具行独有的缩进导线、running sweep 流光与参数块 -->
<style scoped>
.tool-row-wrap { position: relative; }
.tree-guide { position: absolute; top: 0; bottom: 0; width: 1px; background: var(--border); }

.tool-row { position: relative; overflow: hidden; border-radius: var(--sig-radius-code); }
.tool-row:hover { background: var(--bg-hover); }
.tool-name { font-family: var(--font-mono); font-size: var(--fs-sm); color: var(--text-primary); font-weight: var(--fw-regular); white-space: nowrap; }
.tool-row-wrap[data-family='modify'] .tool-name { color: var(--warning, #d97706); }
.tool-row-wrap[data-family='explore'] .tool-name { color: var(--primary, #2563eb); }
.tool-row-wrap[data-family='delegate'] .tool-name { color: var(--trajectory-tool-call, var(--primary, #2563eb)); }
.tool-summary { flex: 1; min-width: 0; overflow: hidden; white-space: nowrap; text-overflow: ellipsis; color: var(--text-tertiary); font-size: var(--fs-xs); }

.tool-open {
  position: absolute; inset-inline-end: 4px; top: 50%;
  display: flex; align-items: center; justify-content: center;
  width: 22px; height: 22px; padding: 0;
  transform: translateY(-50%);
  border: none; border-radius: var(--radius-sm);
  background: var(--bg-secondary); color: var(--text-tertiary);
  font-size: var(--fs-xs); line-height: 1; cursor: pointer;
  opacity: 0; transition: opacity var(--dur-fast) var(--ease-out);
}
.tool-row:hover .tool-open, .tool-open:focus-visible { opacity: 1; }
.tool-open:hover { color: var(--text-primary); background: var(--bg-surface-hover); }
.tool-open:focus-visible { outline: 2px solid var(--primary); outline-offset: -2px; }

.tool-row-wrap[data-state='running'] .tool-row { position: relative; }
.tool-row-wrap[data-state='running'] .tool-row::after {
  content: ''; position: absolute; top: 0; bottom: 0; left: 0; width: 300px;
  background: linear-gradient(90deg, transparent 0%, color-mix(in srgb, var(--bg-page) 60%, transparent) 55%, transparent 100%);
  animation: toolRowSweep var(--dur-sweep) cubic-bezier(0.45, 0, 0.55, 1) infinite; pointer-events: none;
}
@keyframes toolRowSweep { 0% { transform: translateX(-100%); } 100% { transform: translateX(350%); } }
@media (prefers-reduced-motion: reduce) {
  .tool-row-wrap[data-state='running'] .tool-row::after { display: none; }
}

.tool-args { padding: 8px 12px; margin: 2px 8px 6px; background: var(--bg-secondary); border: var(--hairline-width) solid var(--border-card); border-radius: var(--sig-radius-button); }
.tool-args pre { margin: 0; font-family: var(--font-mono); font-size: var(--fs-xs); color: var(--text-secondary); white-space: pre-wrap; overflow-wrap: anywhere; word-break: normal; }
@media (max-width: 576px) { .tool-args { margin: 2px 4px 6px; } }
</style>
