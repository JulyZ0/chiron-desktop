import { createApp } from 'vue'
import { createPinia } from 'pinia'
import { message } from 'ant-design-vue'
import 'ant-design-vue/dist/reset.css'
import '@fontsource-variable/geist'
import router from './router'
import App from './App.vue'
import './style.css'
import './styles/zcode-skin.css'
import { usePerformanceMonitor } from './composables/usePerformanceMonitor'
import { setupRequestInterceptors } from './utils/requestOptimizer'
import { api } from './api'
import './utils/frontendDiagnostics'
import { useAuthStore } from './stores/auth'
import { i18n, applyDocumentLocale } from './i18n'
import { installLocaleSync } from './utils/localeSync'
import { syncDevAuthBypassFromUrl } from './stores/device'
import { notify } from './utils/notify'

syncDevAuthBypassFromUrl()

applyDocumentLocale()

const app = createApp(App)

let chunkErrorNotified = false
router.onError((err) => {
  const text = String((err as { message?: string })?.message ?? err)
  if (/dynamically imported module|Importing a module script failed|Loading chunk/i.test(text)) {
    if (!chunkErrorNotified) {
      chunkErrorNotified = true
      notify.error(i18n.global.t('errors.chunk_load_failed'))
    }
    return
  }
  console.error('[router]', err)
})
app.config.errorHandler = (err, _instance, info) => {
  console.error(`[vue:${info}]`, err)
  notify.error(i18n.global.t('errors.unhandled_error'))
}
window.addEventListener('unhandledrejection', (event) => {
  console.error('[unhandledrejection]', event.reason)
  notify.error(i18n.global.t('errors.unhandled_error'))
})

performance.mark('app-init-start')

const { initMonitor, mark, measure } = usePerformanceMonitor()
initMonitor()

if (import.meta.env.DEV) {
  window.__ChironPerf = { mark, measure, getReport: () => usePerformanceMonitor().getReport() }
}

setupRequestInterceptors(api)

const pinia = createPinia()

app.use(i18n)
app.use(pinia)
app.use(router)

installLocaleSync(() => {
  try {
    return !!useAuthStore(pinia).user
  } catch {
    return false
  }
})

message.config({ duration: 2.5 })

// BOOT_TOKEN_WAIT_MS 是"建会话后再挂载"的上限。
// 本地模式首次启动没有 token，initToken 会立刻返回；此时必须先把本地会话建起来，
// 否则首屏各面板会并发请求并全部拿到 401（实测 8 个，且不会自己重发），
// 表现就是会话/项目列表与健康面板一直为空。
const BOOT_TOKEN_WAIT_MS = 9000
let mounted = false
function mountApp() {
  if (mounted) return
  mounted = true
  app.mount('#app')

  performance.mark('vue-first-render')
  performance.mark('app-init-end')

  if (import.meta.env.PROD) {
    performance.measure('app-init-duration', 'app-init-start', 'app-init-end')
  }
}

const auth = useAuthStore(pinia)
const bootWait = new Promise<void>((resolve) => {
  setTimeout(resolve, BOOT_TOKEN_WAIT_MS)
})
void Promise.race([
  (async () => {
    await auth.initToken().catch((err: unknown) => {
      console.warn('[boot] token init failed:', err)
    })
    if (!auth.token || !auth.user) {
      await auth.ensureLocalSession().catch((err: unknown) => {
        console.warn('[boot] local session failed:', err)
        return false
      })
    }
  })(),
  bootWait,
]).then(mountApp, mountApp)

if (import.meta.env.PROD && 'serviceWorker' in navigator && location.protocol !== 'file:') {
  window.addEventListener('load', () => {
    navigator.serviceWorker.register(`${import.meta.env.BASE_URL}sw.js`).catch(() => {})
  })
}
