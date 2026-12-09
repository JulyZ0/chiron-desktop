<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { VueFlow } from '@vue-flow/core'
import type { Edge, Node } from '@vue-flow/core'
import { Background } from '@vue-flow/background'
import { Controls } from '@vue-flow/controls'
import { MiniMap } from '@vue-flow/minimap'

import SessionCard from './SessionCard.vue'
import type { MapCard, MapEdge } from '../useSessionMapGraph'

const props = defineProps<{
  cards: MapCard[]
  edges: MapEdge[]
  readonly?: boolean
  activeId?: string
  streamPreviews?: Record<string, string>
}>()

const emit = defineEmits<{
  'move-card': [payload: { id: string; x: number; y: number }]
  'select-card': [id: string]
  'toggle-collapse': [id: string]
  'open-detail': [id: string]
  fork: [id: string]
  followup: [id: string]
}>()

const { t } = useI18n()

const nodes = computed<Node<MapCard>[]>(() =>
  props.cards.map(card => ({
    id: card.id,
    type: 'map-card',
    position: { x: card.x, y: card.y },
    data: card,
    selected: card.id === props.activeId,
    draggable: !props.readonly,
    connectable: false,
  })),
)

const flowEdges = computed<Edge[]>(() =>
  props.edges.map(edge => ({
    id: edge.id,
    source: edge.source,
    target: edge.target,
    type: 'smoothstep',
    animated: false,
    style: edge.kind === 'branch' ? { strokeDasharray: '4 3' } : undefined,
    data: { kind: edge.kind },
  })),
)

function onNodeDragStop(payload: { node: Node }) {
  const { id, position } = payload.node
  emit('move-card', { id, x: Math.round(position.x), y: Math.round(position.y) })
}

function onNodeClick(payload: { node: Node }) {
  emit('select-card', payload.node.id)
}
</script>

<template>
  <div class="map-canvas">
    <VueFlow
      :nodes="nodes"
      :edges="flowEdges"
      :nodes-draggable="!readonly"
      :nodes-connectable="false"
      :elements-selectable="true"
      :min-zoom="0.2"
      :max-zoom="2"
      :fit-view-on-init="cards.length > 0"
      :default-edge-options="{ type: 'smoothstep' }"
      class="map-canvas-flow"
      @node-drag-stop="onNodeDragStop"
      @node-click="onNodeClick"
    >
      <Background
        :gap="16"
        :size="1"
      />
      <Controls :show-interactive="false" />
      <MiniMap
        pannable
        zoomable
      />

      <template #node-map-card="nodeProps">
        <SessionCard
          :card="nodeProps.data"
          :editable="!readonly"
          :preview="streamPreviews?.[nodeProps.data.sessionId] ?? ''"
          @toggle-collapse="emit('toggle-collapse', nodeProps.id)"
          @open-detail="emit('open-detail', nodeProps.id)"
          @fork="emit('fork', nodeProps.id)"
          @followup="emit('followup', nodeProps.id)"
        />
      </template>
    </VueFlow>

    <p
      v-if="cards.length === 0"
      class="map-canvas-empty"
    >
      {{ t('chat.sessionmap.empty') }}
    </p>

    <p class="map-canvas-hint">
      {{ t('chat.sessionmap.canvasHint') }}
    </p>
  </div>
</template>

<!--
  非 scoped 块：Vue Flow 的样式表必须全局引入（库内部元素不在本组件的 scope 里）。
  与画布库样式统一 —— 避免版本内联两份。
-->
<style>
@import '@vue-flow/core/dist/style.css';
@import '@vue-flow/core/dist/theme-default.css';
@import '@vue-flow/controls/dist/style.css';
@import '@vue-flow/minimap/dist/style.css';
</style>

<style scoped>
.map-canvas {
  --vf-node-bg: var(--bg-card);
  --vf-node-text: var(--text-primary);
  --vf-node-color: var(--border-default);
  --vf-connection-path: var(--border-strong);
  --vf-handle: var(--primary);
  --vf-box-shadow: var(--shadow-sm);

  position: relative;
  block-size: 100%;
  inline-size: 100%;
  background: var(--bg-base);
  border-radius: var(--radius-lg);
  overflow: hidden;
}

.map-canvas-flow {
  block-size: 100%;
  inline-size: 100%;
  background: var(--bg-base);
}

.map-canvas :deep(.vue-flow__edge-path) {
  stroke: var(--border-strong);
  stroke-width: 1.5;
}

.map-canvas :deep(.vue-flow__edge.selected .vue-flow__edge-path),
.map-canvas :deep(.vue-flow__edge:hover .vue-flow__edge-path) {
  stroke: var(--primary);
}

.map-canvas :deep(.vue-flow__background) {
  color: var(--border-subtle);
}

.map-canvas :deep(.vue-flow__controls) {
  box-shadow: var(--shadow-sm);
}

.map-canvas :deep(.vue-flow__controls-button) {
  background: var(--bg-card);
  border-block-end: var(--hairline-width) solid var(--border-subtle);
  color: var(--text-secondary);
  fill: var(--text-secondary);
}

.map-canvas :deep(.vue-flow__controls-button:hover) {
  background: var(--bg-secondary);
}

.map-canvas :deep(.vue-flow__minimap) {
  background: var(--bg-card);
  border: var(--hairline-width) solid var(--border-default);
  border-radius: var(--radius-md);
}

.map-canvas :deep(.vue-flow__minimap-mask) {
  fill: var(--bg-secondary);
  fill-opacity: 0.7;
}

.map-canvas :deep(.vue-flow__node.selected) {
  outline: 2px solid var(--accent);
  outline-offset: 2px;
  border-radius: var(--radius-lg);
}

.map-canvas :deep(.vue-flow__node:focus-visible) {
  outline: 2px solid var(--border-focus);
  outline-offset: 2px;
}

.map-canvas-empty {
  position: absolute;
  inset-block-start: 50%;
  inset-inline-start: 50%;
  transform: translate(-50%, -50%);
  margin: 0;
  color: var(--text-tertiary);
  font-size: var(--fs-sm);
  pointer-events: none;
}

.map-canvas-hint {
  display: none;
  position: absolute;
  inset-block-end: 8px;
  inset-inline: 8px;
  z-index: var(--z-local);
  margin: 0;
  padding: 6px 10px;
  border-radius: var(--radius-md);
  background: var(--bg-secondary);
  color: var(--text-tertiary);
  font-size: var(--fs-xs);
  text-align: center;
  pointer-events: none;
}

@media (max-width: 768px) {
  .map-canvas-hint {
    display: block;
  }

  .map-canvas :deep(.vue-flow__minimap) {
    display: none;
  }
}
</style>
