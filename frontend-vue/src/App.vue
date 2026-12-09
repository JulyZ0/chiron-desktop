<script setup lang="ts">
import { computed, onMounted, onUnmounted, watchEffect } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { ConfigProvider, theme } from 'ant-design-vue'
import AppLayout from './components/AppLayout.vue'
import TitleBar from './components/shell/TitleBar.vue'
import RouteProgressBar from './components/common/RouteProgressBar.vue'
import ErrorBoundary from './components/common/ErrorBoundary.vue'
import ImageViewer from './components/common/ImageViewer.vue'
import TakeoverOverlay from './components/agent/TakeoverOverlay.vue'
import LockScreen from './components/shell/LockScreen.vue'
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

let unsubQuickAsk: (() => void) | undefined
let unsubQuickAskText: (() => void) | undefined
onMounted(() => {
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

@media (prefers-reduced-motion: reduce) {
  *, *::before, *::after {
    transition: none !important;
  }
}
</style>
