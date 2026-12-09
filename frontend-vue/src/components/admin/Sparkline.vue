<script setup lang="ts">
import { computed } from 'vue'

const props = withDefaults(
  defineProps<{
    values: number[]
    label: string
    emptyLabel: string
    tone?: 'accent' | 'danger' | 'success'
    height?: number
  }>(),
  { tone: 'accent', height: 44 },
)

const W = 100
const H = 30

const drawn = computed(() => {
  const vals = props.values.filter(v => Number.isFinite(v))
  if (vals.length === 0) return { points: '', last: null as { x: number; y: number } | null }
  const min = Math.min(...vals)
  const max = Math.max(...vals)
  const span = max - min
  const yOf = (v: number) => {
    if (span === 0) return H / 2
    return H - ((v - min) / span) * (H - 2) - 1
  }
  const step = vals.length === 1 ? 0 : W / (vals.length - 1)
  const pts = vals.map((v, i) => `${(i * step).toFixed(2)},${yOf(v).toFixed(2)}`)
  const last = {
    x: (vals.length - 1) * step,
    y: yOf(vals[vals.length - 1]),
  }
  if (vals.length === 1) {
    return { points: `0,${last.y.toFixed(2)} ${W},${last.y.toFixed(2)}`, last }
  }
  return { points: pts.join(' '), last }
})
</script>

<template>
  <div
    class="sparkline"
    :class="`sparkline--${tone}`"
    :style="{ height: `${height}px` }"
  >
    <span
      v-if="!drawn.points"
      class="sparkline__empty"
    >{{ emptyLabel }}</span>
    <svg
      v-else
      :viewBox="`0 0 ${W} ${H}`"
      preserveAspectRatio="none"
      role="img"
      :aria-label="label"
      data-test="sparkline"
    >
      <polyline
        :points="drawn.points"
        fill="none"
        stroke="currentColor"
        stroke-width="1.5"
        stroke-linecap="round"
        stroke-linejoin="round"
        vector-effect="non-scaling-stroke"
      />
      <circle
        v-if="drawn.last"
        :cx="drawn.last.x"
        :cy="drawn.last.y"
        r="1.6"
        fill="currentColor"
      />
    </svg>
  </div>
</template>

<style scoped>
.sparkline {
  width: 100%;
  display: flex;
  align-items: center;
  justify-content: center;
  color: var(--primary);
}

.sparkline--danger { color: var(--error); }
.sparkline--success { color: var(--success); }

.sparkline svg {
  width: 100%;
  height: 100%;
  display: block;
  overflow: visible;
}

.sparkline__empty {
  color: var(--text-quaternary);
  font-size: var(--fs-xs, 12px);
}
</style>
