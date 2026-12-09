import type { RouteLocationNormalized, NavigationGuardNext } from 'vue-router'
import { useAuthStore } from '../stores/auth'
import { currentDeviceMode, isDevAuthBypassEnabled } from '../stores/device'
import { requestManager } from '../utils/requestOptimizer'
import { WELCOME_ENTRY_PATHS, shouldAutoEnterWelcome } from '../api/welcomeStatus'

export async function authGuard(
  to: RouteLocationNormalized,
  _from: RouteLocationNormalized,
  next: NavigationGuardNext,
) {
  if (to.path !== _from.path) {
    requestManager.cancelAll()
  }

  const auth = useAuthStore()

  if (to.meta?.public !== true) {
    await auth.initToken?.()
  }

  const localMode = currentDeviceMode() === 'local'

  if (localMode && to.meta?.cloudOnly) {
    next('/')
    return
  }

  let fence = auth.generation
  const refreshIdentity = async () => {
    try {
      await auth.fetchProfile()
    } catch {
    }
    if (auth.generation === fence) return
    fence = auth.generation
    try {
      await auth.fetchProfile()
    } catch {
    }
  }
  if (to.meta.requiresAdmin || (!auth.user && !to.meta.public)) {
    await refreshIdentity()
  }

  if (to.path === '/login') {
    if (auth.isAuthenticated) {
      const redirect = typeof to.query.redirect === 'string' ? to.query.redirect : '/'
      next(redirect)
      return
    }
    next()
    return
  }

  if (
    !to.meta.public &&
    auth.mustChangePassword &&
    to.path !== '/change-password' &&
    to.path !== '/profile'
  ) {
    next('/change-password')
    return
  }

  if (auth.generation !== fence) {
    fence = auth.generation
    await refreshIdentity()
    if (auth.generation !== fence) {
      if (to.meta.public) next()
      else next('/')
      return
    }
  }

  if (to.meta.requiresAuth && !auth.isAuthenticated) {
    if (localMode) {
      next('/')
      return
    }
    next({ path: '/login', query: { redirect: to.fullPath } })
    return
  }

  if (to.meta.requiresAdmin) {
    const role = auth.user?.role
    if (auth.isApiKeySession || (role !== 'admin' && role !== 'owner' && !isDevAuthBypassEnabled())) {
      next('/')
      return
    }

    if (to.meta.requiresPlatformOwner && !isDevAuthBypassEnabled()) {
      if (auth.isApiKeySession || !auth.isPlatformOwner) {
        next('/')
        return
      }
    }
  }

  if (auth.user && !auth.isApiKeySession && WELCOME_ENTRY_PATHS.includes(to.path)) {
    try {
      if (await shouldAutoEnterWelcome(auth.user.id)) {
        next('/welcome')
        return
      }
    } catch {
    }
  }

  next()
}
