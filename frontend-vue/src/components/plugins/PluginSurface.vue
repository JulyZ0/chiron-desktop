<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'

const props = withDefaults(
  defineProps<{
    plugin: string
    entry?: string
    title?: string
  }>(),
  { entry: 'index.html', title: '' },
)

const emit = defineEmits<{
  (e: 'load'): void
  (e: 'message', data: unknown): void
}>()

const frame = ref<HTMLIFrameElement | null>(null)

const src = computed(() => {
  const plugin = encodeURIComponent(props.plugin)
  const entry = String(props.entry || 'index.html')
    .replace(/^[/\\]+/, '')
    .split('/')
    .filter(Boolean)
    .map(encodeURIComponent)
    .join('/')
  return `chiron-plugin://${plugin}/${entry || 'index.html'}`
})

function onMessage(event: MessageEvent) {
  if (!frame.value || event.source !== frame.value.contentWindow) return
  emit('message', event.data)
}

onMounted(() => window.addEventListener('message', onMessage))
onBeforeUnmount(() => window.removeEventListener('message', onMessage))
</script>

<template>
  <div class="plugin-surface">
    <iframe
      ref="frame"
      class="plugin-surface-frame"
      :src="src"
      :title="title || plugin"
      sandbox="allow-scripts"
      referrerpolicy="no-referrer"
      @load="emit('load')"
    />
  </div>
</template>

<style scoped>
.plugin-surface {
  width: 100%;
  height: 100%;
  min-height: 240px;
  background: var(--color-bg-container, #fff);
}
.plugin-surface-frame {
  display: block;
  width: 100%;
  height: 100%;
  border: 0;
}
</style>
