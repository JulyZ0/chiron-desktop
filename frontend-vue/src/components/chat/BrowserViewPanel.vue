<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'

import { useI18n } from 'vue-i18n'

const { t } = useI18n()

const props = withDefaults(
  defineProps<{
    visible?: boolean
    actionLabel?: string
    url?: string
    unavailableReason?: string
    networkPolicy?: string
  }>(),
  {
    visible: false,
    actionLabel: '',
    url: '',
    unavailableReason: '',
    networkPolicy: 'inherit',
  },
)

const emit = defineEmits<{
  (e: 'close'): void
}>()

const hostRef = ref<HTMLElement | null>(null)
const attached = ref(false)
const lastError = ref('')

function bridge() {
  const api = (window as unknown as { chironDesktop?: { browserView?: Record<string, unknown> } })
    .chironDesktop
  return api?.browserView as
    | {
        attach: (rect: Rect) => Promise<{ attached: boolean; webContentsId: number }>
        setBounds: (rect: Rect) => Promise<boolean>
        setVisible: (v: boolean) => Promise<boolean>
        detach: () => Promise<boolean>
        setNetworkPolicy: (policy: string) => Promise<boolean>
        status: () => Promise<{ attached: boolean; webContentsId: number | null; url: string }>
      }
    | undefined
}

interface Rect {
  x: number
  y: number
  width: number
  height: number
}

function measure(): Rect | null {
  const el = hostRef.value
  if (!el) return null
  const r = el.getBoundingClientRect()
  if (r.width <= 0 || r.height <= 0) return null
  return {
    x: Math.round(r.left),
    y: Math.round(r.top),
    width: Math.round(r.width),
    height: Math.round(r.height),
  }
}

const canEmbed = computed(() => Boolean(bridge()))
const showHint = computed(() => !canEmbed.value || Boolean(props.unavailableReason))

async function syncBounds(): Promise<void> {
  const api = bridge()
  if (!api || !props.visible || showHint.value) {
    if (api) await api.setVisible(false).catch(() => false)
    return
  }
  if (!attached.value) {
    const rect = measure()
    if (!rect) return
    try {
      await api.attach(rect)
      attached.value = true
      lastError.value = ''
    } catch (err) {
      lastError.value = String((err as Error)?.message || err)
      return
    }
  } else {
    const rect = measure()
    if (rect) await api.setBounds(rect).catch(() => false)
  }
  await api.setVisible(true).catch(() => false)
}

let ro: ResizeObserver | null = null
let rafId = 0

async function syncNetworkPolicy(): Promise<void> {
  const api = bridge()
  if (!api?.setNetworkPolicy) return
  await api.setNetworkPolicy(props.networkPolicy || 'inherit').catch(() => false)
}

watch(() => props.networkPolicy, syncNetworkPolicy)

function scheduleSync(): void {
  if (rafId) return
  rafId = requestAnimationFrame(() => {
    rafId = 0
    void syncBounds()
  })
}

async function teardown(): Promise<void> {
  const api = bridge()
  if (!api) return
  await api.setVisible(false).catch(() => false)
  if (attached.value) {
    await api.detach().catch(() => false)
    attached.value = false
  }
}

onMounted(async () => {
  await nextTick()
  if (typeof ResizeObserver !== 'undefined' && hostRef.value) {
    ro = new ResizeObserver(scheduleSync)
    ro.observe(hostRef.value)
  }
  window.addEventListener('resize', scheduleSync)
  window.addEventListener('scroll', scheduleSync, true)
  void syncBounds()
  void syncNetworkPolicy()
})

onBeforeUnmount(() => {
  ro?.disconnect()
  ro = null
  window.removeEventListener('resize', scheduleSync)
  window.removeEventListener('scroll', scheduleSync, true)
  if (rafId) cancelAnimationFrame(rafId)
  void teardown()
})

watch(
  () => props.visible,
  async (v) => {
    if (!v) {
      await teardown()
      return
    }
    await nextTick()
    await syncBounds()
  },
)
</script>

<template>
  <section class="bvp">
    <header class="bvp-bar">
      <span class="bvp-dot" :class="{ live: visible && !showHint }" aria-hidden="true" />
      <span
        class="bvp-url"
        :title="url"
      >{{ url || t('chat.browser_view_blank') }}</span>
      <span
        v-if="actionLabel"
        class="bvp-action"
        :title="actionLabel"
      >{{ actionLabel }}</span>
      <button
        type="button"
        class="bvp-close"
        :aria-label="t('chat.browser_view_close')"
        :title="t('chat.browser_view_close')"
        @click="emit('close')"
      >×</button>
    </header>

    <div
      ref="hostRef"
      class="bvp-host"
      :class="{ hint: showHint }"
    >
      <div
        v-if="showHint"
        class="bvp-hint"
      >
        {{ unavailableReason || t('chat.browser_view_unavailable') }}
      </div>
      <div
        v-else-if="lastError"
        class="bvp-hint"
      >{{ lastError }}</div>
    </div>
  </section>
</template>

<style scoped>
.bvp {
  display: flex;
  flex-direction: column;
  min-height: 0;
  height: 100%;
  background: var(--surface, #fff);
  border-inline-start: 1px solid var(--border, rgba(0, 0, 0, 0.08));
}

.bvp-bar {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 6px 10px;
  border-bottom: 1px solid var(--border, rgba(0, 0, 0, 0.08));
  font-size: var(--fs-xs);
  min-height: 32px;
}

.bvp-dot {
  width: 7px;
  height: 7px;
  border-radius: 50%;
  background: var(--text-tertiary, rgba(0, 0, 0, 0.3));
  flex: none;
}

.bvp-dot.live {
  background: var(--accent, #2f7cf6);
  box-shadow: 0 0 0 3px color-mix(in srgb, var(--accent, #2f7cf6) 22%, transparent);
}

.bvp-url {
  flex: 1 1 auto;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--text-secondary, rgba(0, 0, 0, 0.65));
  padding-inline-start: 2px;
}

.bvp-action {
  flex: 0 1 auto;
  max-width: 45%;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--text-tertiary, rgba(0, 0, 0, 0.45));
}

.bvp-close {
  flex: none;
  border: 0;
  background: transparent;
  color: var(--text-secondary, rgba(0, 0, 0, 0.65));
  font-size: var(--fs-lg);
  line-height: 1;
  cursor: pointer;
  padding: 2px 6px;
  border-radius: 4px;
}

.bvp-close:hover {
  background: var(--hover, rgba(0, 0, 0, 0.06));
}

.bvp-host {
  position: relative;
  flex: 1 1 auto;
  min-height: 0;
  background: transparent;
}

.bvp-host.hint {
  display: flex;
  align-items: center;
  justify-content: center;
  background: var(--surface-subtle, rgba(0, 0, 0, 0.02));
  padding: 24px;
}

.bvp-hint {
  max-width: 32ch;
  text-align: center;
  font-size: var(--fs-xs);
  line-height: 1.6;
  color: var(--text-tertiary, rgba(0, 0, 0, 0.45));
}
</style>
