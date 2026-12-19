<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watchEffect } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { ConfigProvider, theme } from 'ant-design-vue'
import { api } from './api'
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
import { useAuthStore } from './stores/auth'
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

// AUTH_SETTLE_MS 是等本地会话建立的上限。
const AUTH_SETTLE_MS = 8000

// settleLocalAuth 在放行首屏前先把本地会话建好。
//
// 为什么必要（实测日志）：首屏各面板会并发拉数据，如果它们在鉴权引导完成前发出，
// 拿到的是 401 且不会自己重发——表现为会话/项目列表与健康面板一直为空。
// 把顺序钉死：token 就绪后才让视图挂载。
async function settleLocalAuth(): Promise<void> {
  if (!desktopHost()) return
  try {
    await Promise.race([
      useAuthStore().ensureLocalSession(),
      new Promise(resolve => setTimeout(resolve, AUTH_SETTLE_MS)),
    ])
  } catch {
    // 建不起来也要放行：让用户看到真实的登录/错误提示，而不是卡在启动页。
  }
}

async function pollBackend(): Promise<void> {
  // 用**公开**的 /health 判就绪，不要用 /v1/*：后者需要 Bearer，
  // 而这个闸门跑在页面挂载最早时刻——那时本地会话 token 可能还没建立。
  // 早先这里探测 /v1/system/components，会在鉴权就绪前打一批 401，
  // 结果把后续所有请求带进失败态（会话/项目列表与健康面板一起变空）。
  const ready = await api
    .get('/health', { timeout: 4000 })
    .then(response => response.status === 200)
    .catch(() => false)
  if (ready) {
    await settleLocalAuth()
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
