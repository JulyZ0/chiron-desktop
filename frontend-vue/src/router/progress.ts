import { ref } from 'vue'
import type { Router } from 'vue-router'

export const routeLoading = ref(false)

let timer: ReturnType<typeof setTimeout> | null = null

export function startProgress() {
  if (timer) clearTimeout(timer)
  timer = setTimeout(() => { routeLoading.value = true }, 50)
}

export function stopProgress() {
  if (timer) { clearTimeout(timer); timer = null }
  routeLoading.value = false
}

export function setupRoutePreload(router: Router) {
  const preloadedRoutes = new Set<string>()
  
  const getRouteComponent = (routeName: string) => {
    const route = router.getRoutes().find(r => r.name === routeName)
    return route?.components?.default || route?.children?.[0]?.components?.default
  }
  
  const preloadRoute = async (routeName: string) => {
    if (preloadedRoutes.has(routeName)) return
    preloadedRoutes.add(routeName)
    
    try {
      const component = getRouteComponent(routeName)
      if (component && typeof component === 'function') {
        const loadFn = component as () => Promise<unknown>
        await loadFn()
        if (import.meta.env.DEV) {
          console.log(`[Preload] Route ${routeName} preloaded successfully`)
        }
      }
    } catch (error) {
      console.warn(`[Preload] Failed to preload route ${routeName}:`, error)
      preloadedRoutes.delete(routeName)
    }
  }
  
  const idlePreload = (routeName: string) => {
    if ('requestIdleCallback' in window) {
      requestIdleCallback(() => preloadRoute(routeName), { timeout: 2000 })
    } else {
      setTimeout(() => preloadRoute(routeName), 100)
    }
  }
  
  const commonRoutes = [
    'Chat',
    'Agents',
    'Skills',
    'Knowledge',
    'Plugins',
    'AdminDashboard',
  ]
  
  window.addEventListener('load', () => {
    setTimeout(() => {
      commonRoutes.forEach(route => idlePreload(route))
    }, 3000)
  })
  
  const setupHoverPreload = () => {
    const observer = new MutationObserver(() => {
      document.querySelectorAll('[data-preload-route]').forEach(el => {
        const routeName = el.getAttribute('data-preload-route')
        if (routeName) {
          el.addEventListener('mouseenter', () => {
            idlePreload(routeName)
          }, { once: true })
        }
      })
    })
    
    observer.observe(document.body, { childList: true, subtree: true })
  }
  
  if (typeof requestIdleCallback === 'function') {
    requestIdleCallback(setupHoverPreload, { timeout: 1000 })
  } else {
    setTimeout(setupHoverPreload, 1000)
  }
}

export function setupRouteProgress(router: Router) {
  router.beforeEach((_to, from, next) => {
    startProgress()
    next()
  })
  router.afterEach(() => {
    stopProgress()
  })
  router.onError(() => {
    stopProgress()
  })
  
  setupRoutePreload(router)
}
