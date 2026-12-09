<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'

const props = withDefaults(
  defineProps<{
    text: string
    speed?: number
  }>(),
  { speed: 32 },
)

const host = ref<HTMLElement | null>(null)
const content = ref<HTMLElement | null>(null)
const overflowing = ref(false)
const duration = ref(0)
const reducedMotion = ref(false)

let observer: ResizeObserver | null = null
let motionQuery: MediaQueryList | null = null

const scrolling = computed(() => overflowing.value && !reducedMotion.value)

function measure(): void {
  const h = host.value
  const c = content.value
  if (!h || !c) return
  if (h.clientWidth === 0) return
  const over = c.scrollWidth > h.clientWidth + 1
  overflowing.value = over
  if (!over) {
    duration.value = 0
    return
  }
  const speed = props.speed > 0 ? props.speed : 32
  const secs = c.scrollWidth / speed
  duration.value = Math.min(30, Math.max(6, Math.round(secs * 10) / 10))
}

function syncMotion(): void {
  reducedMotion.value = !!motionQuery?.matches
  void nextTick(measure)
}

onMounted(() => {
  if (typeof window.matchMedia === 'function') {
    motionQuery = window.matchMedia('(prefers-reduced-motion: reduce)')
    reducedMotion.value = motionQuery.matches
    motionQuery.addEventListener('change', syncMotion)
  }
  if (typeof ResizeObserver !== 'undefined') {
    observer = new ResizeObserver(measure)
    if (host.value) observer.observe(host.value)
    if (content.value) observer.observe(content.value)
  }
  measure()
})

onBeforeUnmount(() => {
  observer?.disconnect()
  observer = null
  motionQuery?.removeEventListener('change', syncMotion)
  motionQuery = null
})

watch(
  () => props.text,
  () => {
    void nextTick(measure)
  },
)
</script>

<template>
  <span
    ref="host"
    class="marquee"
    :class="{ 'is-scrolling': scrolling }"
    :style="scrolling ? { '--marquee-dur': `${duration}s` } : undefined"
  >
    <span
      class="marquee__track"
      :class="{ 'is-scrolling': scrolling }"
    >
      <span
        ref="content"
        class="marquee__text"
      >{{ text }}</span>
      <span
        v-if="scrolling"
        class="marquee__text"
        aria-hidden="true"
      >{{ text }}</span>
    </span>
  </span>
</template>

<style scoped>
.marquee {
  display: block;
  min-width: 0;
  max-width: 100%;
  overflow: hidden;
  white-space: nowrap;
}

.marquee__track {
  display: block;
  min-width: 0;
}

.marquee__track.is-scrolling {
  display: inline-flex;
  gap: 24px;
  animation: chiron-marquee-scroll var(--marquee-dur, var(--dur-slow)) linear infinite;
}

.marquee__text {
  display: block;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.marquee__track.is-scrolling .marquee__text {
  flex: none;
  overflow: visible;
  text-overflow: clip;
}

.marquee:hover .marquee__track.is-scrolling,
.marquee:focus-within .marquee__track.is-scrolling {
  animation-play-state: paused;
}

@keyframes chiron-marquee-scroll {
  from { transform: translateX(0); }
  to { transform: translateX(calc(-50% - 12px)); }
}

[dir='rtl'] .marquee__track.is-scrolling {
  animation-name: chiron-marquee-scroll-rtl;
}

@keyframes chiron-marquee-scroll-rtl {
  from { transform: translateX(0); }
  to { transform: translateX(calc(50% + 12px)); }
}

@media (prefers-reduced-motion: reduce) {
  .marquee__track.is-scrolling {
    display: block;
    animation: none;
  }
}
</style>
