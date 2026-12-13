<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { desktopHost, type TitleBarMode, type WindowState } from '../../stores/device'
import { onTitleBarDoubleClick } from '../../utils/windowControls'

const { t } = useI18n()
const titleBar = desktopHost()?.titleBar

const mode: TitleBarMode = titleBar?.mode ?? 'native'
const visible = mode !== 'native'

const heightPx = mode === 'inset' ? 28 : 36

const CONTROL_BTN_W = 46

const maximized = ref(false)
const fullScreen = ref(false)

function applyState(state: WindowState | null | undefined) {
  if (!state) return
  maximized.value = Boolean(state.maximized)
  fullScreen.value = Boolean(state.fullScreen)
}

function invoke(action: (() => Promise<unknown>) | undefined) {
  action?.()?.catch(() => {})
}

function onMinimize() {
  invoke(titleBar?.minimize)
}

async function onToggleMaximize() {
  try {
    const state = await titleBar?.toggleMaximize()
    applyState(state)
  } catch {
  }
}

function onClose() {
  invoke(titleBar?.close)
}

const strip = ref<HTMLElement | null>(null)
let detachDoubleClick: (() => void) | undefined

let unsubscribe: (() => void) | undefined

onMounted(async () => {
  if (!visible) return
  document.documentElement.style.setProperty('--app-titlebar-h', `${heightPx}px`)
  document.documentElement.style.setProperty(
    '--app-titlebar-controls-w',
    mode === 'custom' ? `${CONTROL_BTN_W * 3}px` : '0px',
  )
  // 双击本条（窗口按钮以外的空白处）→ 最大化/还原。Wails 的 JS 拖拽链路
  // （--wails-draggable → wails:drag）不带 Windows 的 HTCAPTION 双击语义，
  // 所以这一下必须自己接（drag.ts 只在 macOS 上转发 wails:drag:doubleclick）。
  detachDoubleClick = onTitleBarDoubleClick(strip.value, () => {
    void onToggleMaximize()
  })
  if (!titleBar) return
  try {
    applyState(await titleBar.getState())
  } catch {
  }
  unsubscribe = titleBar.onStateChange(applyState)
})

onBeforeUnmount(() => {
  unsubscribe?.()
  unsubscribe = undefined
  detachDoubleClick?.()
  detachDoubleClick = undefined
  if (visible) {
    document.documentElement.style.removeProperty('--app-titlebar-h')
    document.documentElement.style.removeProperty('--app-titlebar-controls-w')
  }
})

const maximizeLabel = computed(() =>
  maximized.value ? t('common.windowRestore') : t('common.windowMaximize'),
)
</script>

<template>
  <div
    v-if="visible"
    :ref="(el) => { strip = (el as HTMLElement | null) }"
    :class="`titlebar titlebar--${mode}`"
    role="presentation"
  >
    <div
      v-if="mode === 'custom'"
      class="titlebar-controls"
    >
      <button
        class="titlebar-btn"
        type="button"
        :aria-label="t('common.windowMinimize')"
        :title="t('common.windowMinimize')"
        @click="onMinimize"
      >
        <svg
          aria-hidden="true"
          viewBox="0 0 10 10"
        >
          <path
            d="M0.5 5.5h9"
            stroke="currentColor"
          />
        </svg>
      </button>
      <button
        class="titlebar-btn"
        type="button"
        :aria-label="maximizeLabel"
        :title="maximizeLabel"
        :disabled="fullScreen"
        @click="onToggleMaximize"
      >
        <svg
          v-if="maximized"
          aria-hidden="true"
          viewBox="0 0 10 10"
        >
          <path
            d="M2.5 0.5h7v7"
            stroke="currentColor"
            fill="none"
          />
          <rect
            x="0.5"
            y="2.5"
            width="7"
            height="7"
            stroke="currentColor"
            fill="none"
          />
        </svg>
        <svg
          v-else
          aria-hidden="true"
          viewBox="0 0 10 10"
        >
          <rect
            x="0.5"
            y="0.5"
            width="9"
            height="9"
            stroke="currentColor"
            fill="none"
          />
        </svg>
      </button>
      <button
        class="titlebar-btn titlebar-btn--close"
        type="button"
        :aria-label="t('common.windowClose')"
        :title="t('common.windowClose')"
        @click="onClose"
      >
        <svg
          aria-hidden="true"
          viewBox="0 0 10 10"
        >
          <path
            d="M0.5 0.5l9 9M9.5 0.5l-9 9"
            stroke="currentColor"
          />
        </svg>
      </button>
    </div>
  </div>
</template>

<style scoped>
.titlebar {
  position: fixed;
  top: 0;
  inset-inline: 0;
  z-index: var(--z-drawer);
  height: var(--app-titlebar-h, 36px);
  display: flex;
  align-items: stretch;
  justify-content: flex-end;
  background: var(--bg-page);
  /* Wails v3 实际认的是 --wails-draggable（见 runtime 的 drag.ts）：
     -webkit-app-region 是 Electron 的词，WebView2 里不生效。 */
  --wails-draggable: drag;
  user-select: none;
}

.titlebar--inset {
  height: var(--app-titlebar-h, 28px);
  background: transparent;
}

.titlebar-controls {
  display: flex;
  align-items: stretch;
  --wails-draggable: no-drag;
}

.titlebar-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 46px;
  border: none;
  border-radius: 0;
  background: transparent;
  color: var(--text-secondary);
  cursor: default;
  transition: background-color var(--dur-fast) ease, color var(--dur-fast) ease;
}

.titlebar-btn svg {
  width: 10px;
  height: 10px;
  stroke-width: 1;
  shape-rendering: crispEdges;
}

.titlebar-btn:hover {
  background: var(--bg-surface-hover);
  color: var(--text-primary);
}

.titlebar-btn:active {
  background: var(--bg-hover);
}

.titlebar-btn:focus-visible {
  outline: var(--hairline-width) solid var(--primary);
  outline-offset: calc(var(--hairline-width) * -1);
}

.titlebar-btn:disabled {
  opacity: 0.4;
}

.titlebar-btn--close:hover {
  background: var(--error);
  color: var(--on-solid);
}

.titlebar-btn--close:active {
  background: var(--error);
  color: var(--on-solid);
  filter: brightness(0.92);
}
</style>
