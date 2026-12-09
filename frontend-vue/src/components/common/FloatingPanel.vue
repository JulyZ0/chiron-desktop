<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'

const props = defineProps<{
  open: boolean
  title: string
  width?: number
  bottomInset?: number
}>()

const emit = defineEmits<{ (e: 'close'): void }>()

const root = ref<HTMLElement | null>(null)
let lastFocused: HTMLElement | null = null

const maxHeight = computed(() => {
  const inset = props.bottomInset ?? 0
  const viewport = typeof window !== 'undefined' ? window.innerHeight : 800
  return `${Math.max(160, viewport - inset - 24)}px`
})

watch(
  () => props.open,
  async (open) => {
    if (!open) {
      lastFocused?.focus?.()
      return
    }
    lastFocused = (document.activeElement as HTMLElement) || null
    await nextTick()
    root.value
      ?.querySelector<HTMLElement>(
        'button, [href], input, select, textarea, [tabindex]:not([tabindex="-1"])',
      )
      ?.focus?.()
  },
)
</script>

<template>
  <Teleport to="body">
    <Transition name="fp">
      <section
        v-if="open"
        ref="root"
        class="fp"
        role="dialog"
        aria-modal="false"
        :aria-label="title"
        :style="{ width: `${width ?? 320}px`, maxHeight }"
      >
        <header class="fp-head">
          <span class="fp-title">{{ title }}</span>
          <button
            type="button"
            class="fp-close"
            :title="$t('common.close')"
            @click="emit('close')"
          >
            ✕
          </button>
        </header>
        <div class="fp-body">
          <slot />
        </div>
      </section>
    </Transition>
  </Teleport>
</template>

<style scoped>
.fp {
  position: fixed;
  right: var(--space-3);
  bottom: var(--space-3);
  z-index: var(--z-dropdown);
  display: flex;
  flex-direction: column;
  background: var(--bg-elevated, var(--bg-page));
  border: var(--hairline-width) solid var(--border-subtle);
  border-radius: var(--radius-xl);
  box-shadow: var(--shadow-lg);
  overflow: hidden;
}
.fp-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-2);
  padding: var(--space-2) var(--space-3);
  border-bottom: var(--hairline-width) solid var(--border-subtle);
}
.fp-title {
  font-size: var(--fs-sm);
  font-weight: var(--fw-semibold);
  color: var(--text-primary);
}
.fp-close {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 22px;
  height: 22px;
  padding: 0;
  border: none;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--text-tertiary);
  cursor: pointer;
  transition: color var(--dur-fast) ease, background-color var(--dur-fast) ease, border-color var(--dur-fast) ease;
}
.fp-close:hover {
  background: var(--bg-hover, var(--bg-page));
  color: var(--text-primary);
}
.fp-body {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
}

.fp-enter-active,
.fp-leave-active {
  transition:
    opacity var(--dur-fast) var(--ease-out),
    transform var(--dur-fast) var(--ease-out);
}
.fp-enter-from,
.fp-leave-to {
  opacity: 0;
  transform: translateY(6px);
}
@media (prefers-reduced-motion: reduce) {
  .fp-enter-active,
  .fp-leave-active {
    transition: opacity var(--dur-fast) linear;
  }
  .fp-enter-from,
  .fp-leave-to {
    transform: none;
  }
}

@media (max-width: 768px) {
  .fp {
    right: 0;
    left: 0;
    bottom: 0;
    width: 100% !important;
    max-height: 72vh !important;
    border-radius: var(--radius-2xl) var(--radius-2xl) 0 0;
    border-bottom: none;
  }
}
</style>
