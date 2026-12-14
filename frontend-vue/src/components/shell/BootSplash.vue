<script setup lang="ts">
// 全屏启动动画。
//
// 节奏：品牌字标按切片逐个从右侧飞入 → 全部就位后呼吸式渐隐渐显 →
// 后端就绪时按贝塞尔曲线整体褪去。
//
// 为什么用切片而不是逐个字母：SVG 里的字标是一条完整 <path>（见
// chironWordmarkPath.ts），没有字母边界。把横向均分成 6 条 clipPath 是
// 在不拆路径的前提下最接近"逐字母"的做法，并且完全复用真实字形。
//
// 裁切窗口按 path 的真实包围盒算出：把 1098 个坐标对过一遍 <g> 变换后，
// x ∈ [21, 491]、y ∈ [205, 306]，且关于 256 对称。早先手写的 220 宽窗口
// 只覆盖了中间一段，导致字标两边被截断。
//
// 所有时长/缓动/z-index 都取 src/style.css 的 token（动效契约）。
import { ref, watch } from 'vue'

import { CHIRON_WORDMARK_PATH } from './chironWordmarkPath'

const props = defineProps<{
  /** 后端是否已就绪：true 时开始褪去。 */
  ready: boolean
}>()

const emit = defineEmits<{ gone: [] }>()

const VIEW_X = -8
const VIEW_Y = 189
const VIEW_W = 528
const VIEW_H = 134
const SLICES = 6
const SLICE_W = VIEW_W / SLICES

const slices = Array.from({ length: SLICES }, (_, i) => ({
  id: `chiron-slice-${i}`,
  x: VIEW_X + i * SLICE_W,
  i,
}))

const fadeOut = ref(false)

// MIN_HOLD_MS 是启动页的最短停留时间：即便后端秒就绪，也要让字标飞完
// 并完成一次呼吸再褪去，否则动画会"没播完就进去了"。
// 3000ms ≈ 六片飞入（6×120 + 1100 = 1820ms）+ 一次呼吸（--dur-glow-a 1800ms）的大半。
const MIN_HOLD_MS = 3000
const shownAt = Date.now()
let holdTimer: ReturnType<typeof setTimeout> | null = null

function scheduleFadeOut(): void {
  const remaining = MIN_HOLD_MS - (Date.now() - shownAt)
  if (remaining <= 0) {
    fadeOut.value = true
    return
  }
  if (holdTimer) return
  holdTimer = setTimeout(() => {
    holdTimer = null
    fadeOut.value = true
  }, remaining)
}

watch(
  () => props.ready,
  (ready) => {
    if (ready) scheduleFadeOut()
  },
  { immediate: true },
)

function onFadeOutEnd(): void {
  if (fadeOut.value) emit('gone')
}
</script>

<template>
  <div
    class="splash"
    :class="{ 'splash--out': fadeOut }"
    role="status"
    aria-live="polite"
    @animationend.self="onFadeOutEnd"
  >
    <svg
      class="splash__mark"
      :viewBox="`${VIEW_X} ${VIEW_Y} ${VIEW_W} ${VIEW_H}`"
      xmlns="http://www.w3.org/2000/svg"
      role="img"
      aria-label="Chiron"
      focusable="false"
    >
      <defs>
        <clipPath
          v-for="slice in slices"
          :id="slice.id"
          :key="slice.id"
        >
          <rect
            :x="slice.x"
            :y="VIEW_Y"
            :width="SLICE_W"
            :height="VIEW_H"
          />
        </clipPath>
      </defs>
      <g
        v-for="slice in slices"
        :key="slice.i"
        class="splash__slice"
        :style="{ '--i': slice.i }"
        :clip-path="`url(#${slice.id})`"
      >
        <path
          :d="CHIRON_WORDMARK_PATH"
          fill="currentColor"
          transform="translate(256 256) scale(1.0824) translate(-258.75 -256)"
        />
      </g>
    </svg>
  </div>
</template>

<style scoped>
.splash {
  position: fixed;
  inset: 0;
  z-index: var(--z-progress);
  display: flex;
  align-items: center;
  justify-content: center;
  background: var(--bg-page);
  animation: splash-out var(--dur-page) var(--ease-out) both;
  animation-play-state: paused;
}
/* 只在就绪后才让褪去动画真的跑，避免启动期就播完。 */
.splash--out { animation-play-state: running; }

.splash__mark {
  width: min(72vw, 560px);
  height: auto;
  color: var(--accent);
  /* 全部飞入那一刻才开始呼吸：最后一封的延迟 + 一封的时长。 */
  animation: splash-breathe var(--dur-glow-a) var(--ease-in-out) infinite;
  animation-delay: calc(var(--dur-stagger) * 2 * 6 + var(--dur-sweep));
}

.splash__slice {
  opacity: 0;
  /* 放慢：单封 --dur-sweep(1100ms)，间隔 --dur-stagger×2(120ms)。
     六片飞完约 1.8s，比早先 0.75s 慢一倍多。 */
  animation: splash-letter-in var(--dur-sweep) var(--ease-out) both;
  animation-delay: calc(var(--dur-stagger) * 2 * var(--i));
}

@keyframes splash-letter-in {
  from { opacity: 0; transform: translateX(26%); }
  to { opacity: 1; transform: translateX(0); }
}

/* 呼吸：幅度刻意小，避免闪烁刺眼。 */
@keyframes splash-breathe {
  0%, 100% { opacity: 1; }
  50% { opacity: 0.45; }
}

@keyframes splash-out {
  from { opacity: 1; }
  to { opacity: 0; visibility: hidden; }
}

@media (prefers-reduced-motion: reduce) {
  .splash,
  .splash__mark,
  .splash__slice {
    animation: none;
    opacity: 1;
    transform: none;
  }
}
</style>
