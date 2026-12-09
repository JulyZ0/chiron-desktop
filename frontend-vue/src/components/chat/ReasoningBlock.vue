<script setup lang="ts">
import { ref, computed, watch, nextTick } from 'vue'
import { CaretRightOutlined } from '@ant-design/icons-vue'

const props = defineProps<{ content: string; streaming?: boolean }>()

const BOTTOM_ANCHOR_EPSILON_PX = 48

const expanded = ref(false)
const userToggled = ref(false)
const bodyRef = ref<HTMLElement | null>(null)
const following = ref(true)

const summary = computed(() => {
  const text = props.content.trimEnd()
  if (props.streaming) {
    const nl = text.lastIndexOf('\n')
    return nl === -1 ? text : text.slice(nl + 1)
  }
  const nl = text.indexOf('\n')
  return nl === -1 ? text : text.slice(0, nl)
})

function toggle() {
  userToggled.value = true
  expanded.value = !expanded.value
}

watch(
  () => props.streaming,
  (now) => {
    if (userToggled.value) return
    expanded.value = !!now
  },
  { immediate: true },
)

function onBodyScroll() {
  const el = bodyRef.value
  if (!el) return
  const distance = el.scrollHeight - el.clientHeight - el.scrollTop
  following.value = distance <= BOTTOM_ANCHOR_EPSILON_PX
}

watch(
  () => props.content,
  async () => {
    if (!following.value || !expanded.value) return
    await nextTick()
    const el = bodyRef.value
    if (el) el.scrollTop = el.scrollHeight
  },
)

async function stickToBottom() {
  following.value = true
  await nextTick()
  const el = bodyRef.value
  if (el) el.scrollTop = el.scrollHeight
}
</script>

<template>
  <div
    class="reasoning-row chat-row-shell"
    :data-state="streaming ? 'running' : 'ok'"
  >
    <button
      class="reasoning-main chat-row-head"
      type="button"
      :aria-expanded="expanded"
      @click="toggle"
    >
      <CaretRightOutlined
        class="chat-chevron"
        :class="{ open: expanded }"
      />
      <span
        class="think-icon"
        aria-hidden
      >💭</span>
      <span class="think-label">Think</span>
      <span
        class="chat-sep"
        aria-hidden
      />
      <span
        class="chat-state-dot"
        :data-state="streaming ? 'running' : 'done'"
        aria-hidden
      />
      <span class="think-summary">{{ summary }}</span>
    </button>
    <div
      class="think-grid"
      :class="{ open: expanded }"
    >
      <div class="think-inner">
        <div class="think-body-wrap">
          <div
            ref="bodyRef"
            class="think-body"
            @scroll.passive="onBodyScroll"
          >
            {{ content }}
          </div>
          <button
            v-if="!following"
            type="button"
            class="think-bottom"
            @click="stickToBottom"
          >
            {{ $t('common.back_to_bottom') }}
          </button>
        </div>
      </div>
    </div>
  </div>
</template>

<!-- 行节奏 / chevron / 状态点 / 展开动画 / reduced-motion 均由全局 .chat-* 原语提供
     （src/style.css），此处只保留 Think 行独有的内容样式 -->
<style scoped>
.think-icon { font-size: var(--fs-xs); flex-shrink: 0; }
.think-label { font-weight: var(--fw-semibold); color: var(--text-primary); font-size: var(--fs-sm); }
.think-summary { flex: 1; min-width: 0; overflow: hidden; white-space: nowrap; text-overflow: ellipsis; color: var(--text-tertiary); font-size: var(--fs-xs); text-align: start; }
.reasoning-row[data-state='running'] .think-summary { color: var(--primary); }

.think-grid {
  display: grid;
  grid-template-rows: 0fr;
  transition: grid-template-rows var(--dur-normal) var(--ease-out);
}
.think-grid.open { grid-template-rows: 1fr; }
.think-inner { min-height: 0; overflow: hidden; }

.think-body-wrap { position: relative; }
.think-body {
  padding: 10px 12px; margin-top: 2px;
  max-height: 40vh; overflow: auto;
  font-size: var(--fs-sm); line-height: 1.7; color: var(--text-secondary);
  background: var(--elev-1); border: 0;
  border-radius: var(--sig-radius-button); white-space: pre-wrap;
}
.reasoning-row[data-state='running'] .think-body {
  background-image: linear-gradient(100deg,
    var(--text-secondary) 40%,
    var(--text-primary) 50%,
    var(--text-secondary) 60%);
  background-size: 200% 100%;
  -webkit-background-clip: text;
  background-clip: text;
  color: transparent;
  animation:
    cdsWlGlow var(--dur-glow-a) ease-in-out infinite,
    cdsShimmerText var(--dur-shimmer) cubic-bezier(0.714, 0.121, 0.211, 0.888) infinite;
}
.think-bottom {
  position: absolute; right: 10px; bottom: 10px;
  padding: 3px 8px;
  border: var(--hairline-width) solid var(--border-card); border-radius: var(--radius-full);
  background: var(--bg-page); color: var(--text-secondary);
  font-size: var(--fs-xs); cursor: pointer;
  transition: color var(--dur-fast) ease, background-color var(--dur-fast) ease, border-color var(--dur-fast) ease;
}
.think-bottom:hover { color: var(--text-primary); }
</style>
