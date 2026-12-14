<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watchEffect } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { ConfigProvider, theme } from 'ant-design-vue'
import { fetchComponentsHealth, isComponentUp } from './api/systemHealth'
import AppLayout from './components/AppLayout.vue'
import TitleBar from './components/shell/TitleBar.vue'
import RouteProgressBar from './components/common/RouteProgressBar.vue'
import ErrorBoundary from './components/common/ErrorBoundary.vue'
import ImageViewer from './components/common/ImageViewer.vue'
import TakeoverOverlay from './components/agent/TakeoverOverlay.vue'
import LockScreen from './components/shell/LockScreen.vue'
import BootSplash from './components/shell/BootSplash.vue'
import { useThemeStore } from './stores/theme'
import { useTypographyStore } from './stores/typography'
import { languageMeta } from './i18n/languages'
import { desktopHost } from './stores/device'
import { requestQuickAsk, submitQuickAskText } from './utils/quickAsk'

const route = useRoute()
const router = useRouter()
const { locale } = useI18n()
const antdLocale = computed(() => languageMeta(locale.value).antd)
const themeStore = useThemeStore()
useTypographyStore()
const showLayout = computed(
  () =>
    route.matched.length > 0 &&
    !['Login', 'Register', 'ChangePassword'].includes(route.name as string) &&
    route.meta.public !== true,
)

const themeConfig = computed(() => ({
  algorithm: themeStore.isDark ? theme.darkAlgorithm : theme.defaultAlgorithm,
  token: themeStore.antdTokens,
}))

themeStore.init()

watchEffect(() => {
  const root = document.documentElement
  root.setAttribute('data-theme', themeStore.cssThemeId)
  if (themeStore.isDark) root.classList.add('dark')
  else root.classList.remove('dark')
})

// ---------- 本地栈启动闸 ----------
//
// 窗口秒开，但 PG/Redis 与网关要十几到几十秒才就绪。这段时间里会话与项目列表
// 都是空的——用户会以为数据丢了（实测反馈）。启动期显示明确提示，就绪后广播
// 一个事件让各页面重新拉数据，提示自动消失。
const BACKEND_POLL_MS = 600
const BACKEND_MAX_WAIT_MS = 12_000
const backendStarting = ref(false)
// splashVisible 与 backendStarting 分开：就绪后还要播完褪去动画再卸载。
const splashVisible = ref(false)
let backendPollTimer: ReturnType<typeof setTimeout> | null = null
let backendWaitStarted = 0

function stopBackendPolling(): void {
  if (backendPollTimer) {
    clearTimeout(backendPollTimer)
    backendPollTimer = null
  }
}

function markBackendReady(): void {
  stopBackendPolling()
  if (!backendStarting.value) return
  backendStarting.value = false
  // 各页面收到后重新拉列表：启动期的空结果不该被当成"没有数据"。
  window.dispatchEvent(new CustomEvent('chiron:backend-ready'))
}

async function pollBackend(): Promise<void> {
  // fetchComponentsHealth 现在只在拿到**真实组件数据**时返回非 null
  // （错误体会被拒掉），所以这里的判据是可信的；仍然要求 postgres 真的可用，
  // 否则进去也是空列表。12 秒上限兜底，不会无限挡着。
  const health = await fetchComponentsHealth().catch(() => null)
  if (health && isComponentUp(health.postgres)) {
    markBackendReady()
    return
  }
  if (Date.now() - backendWaitStarted >= BACKEND_MAX_WAIT_MS) {
    // 等不到就放行：宁可让用户看到真实报错，也不要一直挡在启动页。
    markBackendReady()
    return
  }
  backendPollTimer = setTimeout(() => { void pollBackend() }, BACKEND_POLL_MS)
}

function startBackendGate(): void {
  if (!desktopHost()) return
  backendStarting.value = true
  splashVisible.value = true
  backendWaitStarted = Date.now()
  void pollBackend()
}

let unsubQuickAsk: (() => void) | undefined
let unsubQuickAskText: (() => void) | undefined
onMounted(() => {
  startBackendGate()
  const host = desktopHost()
  unsubQuickAsk = host?.onQuickAsk?.(() => {
    requestQuickAsk()
    if (route.path !== '/chat') void router.push('/chat')
  })
  unsubQuickAskText = host?.onQuickAskText?.((text) => {
    if (!text) return
    if (route.path !== '/chat') void router.push('/chat')
    submitQuickAskText(text)
  })
})
onUnmounted(() => {
  stopBackendPolling()
  unsubQuickAsk?.()
  unsubQuickAsk = undefined
  unsubQuickAskText?.()
  unsubQuickAskText = undefined
})
</script>

<template>
  <ConfigProvider
    :theme="themeConfig"
    :locale="antdLocale"
  >
    <RouteProgressBar />
    <TitleBar />
    <BootSplash
      v-if="splashVisible"
      :ready="!backendStarting"
      @gone="splashVisible = false"
    />
    <ErrorBoundary>
      <AppLayout v-if="showLayout" />
      <router-view v-else />
    </ErrorBoundary>
    <ImageViewer />
    <TakeoverOverlay v-if="showLayout" />
    <LockScreen />
  </ConfigProvider>
</template>

<style>
html, body {
  width: 100%;
  height: 100%;
  margin: 0;
  padding: 0;
}

#app {
  background: var(--bg-page);
  color: var(--text-primary);
  transition: background-color var(--dur-slow) var(--ease-out),
              color var(--dur-slow) var(--ease-out);
}

body {
  font-family: var(--font-sans);
  font-feature-settings: 'cv02', 'cv03', 'cv04', 'cv11';
  -webkit-font-smoothing: antialiased;
  -moz-osx-font-smoothing: grayscale;
  background: var(--bg-page);
  transition: background-color var(--dur-slow) var(--ease-out),
              background-image var(--dur-slow) var(--ease-out);
}

:root {
  transition-property: background-color, border-color, box-shadow, color;
  transition-duration: var(--dur-sheet);
  transition-timing-function: var(--ease-out);
  transition-delay: 0s;
}

/* 启动动画见 components/shell/BootSplash.vue（全屏，token 驱动）。 */

@media (prefers-reduced-motion: reduce) {
  *, *::before, *::after {
    transition: none !important;
  }
}
</style>
