import { defineStore } from 'pinia'
import { ref, computed } from 'vue'
import { api, bumpAuthGeneration, currentAuthGeneration, desktopDeviceToken, loadDesktopToken, setAuthToken } from '../api'
import { clearPrivateStorage } from '../utils/privateStorage'
import { useDeviceStore, isDevAuthBypassEnabled, devAuthCredentials } from './device'
import type { LockVerifyResult } from './device'
import { applyServerLocale } from '../utils/localeSync'
import { shouldBridge } from '../api/gatewayAdapter'

// BRIDGE_WAIT_MS 是等 Wails 运行时（window.wails）加载的上限。
// 实测 1.5 秒内就绪；给到 4 秒留余量。超时也照常发请求——失败时还有一次重试。
const BRIDGE_WAIT_MS = 4000

// waitForDesktopBridge 只在桌面运行时里等待桥接就绪；浏览器模式立即返回。
//
// 为什么必须等：运行时不在了，请求会退化成对资源服务器源的 HTTP 调用
// （http://wails.localhost/v1/...），那是静态资源服务器，只会返回 404。
async function waitForDesktopBridge(timeoutMs: number): Promise<void> {
  const host = (globalThis as { chironDesktop?: { isDesktop?: boolean } }).chironDesktop
  if (host?.isDesktop !== true) return
  if (shouldBridge()) return
  const deadline = Date.now() + timeoutMs
  while (Date.now() < deadline) {
    await new Promise(resolve => setTimeout(resolve, 100))
    if (shouldBridge()) return
  }
}

export interface User {
  id: string
  email: string
  username?: string
  name: string
  nickname?: string
  role: string
  tenant_id: number
  password_set: boolean
  must_change_password: boolean
  settings?: Record<string, unknown>
  perms?: string[]
}

interface AuthProfile {
  user_id: string
  email: string
  username?: string
  name?: string
  nickname?: string
  role: string
  tenant_id?: number
  password_set?: boolean
  must_change_password?: boolean
  auth_method?: 'session' | 'api_key'
  settings?: Record<string, unknown>
  perms?: string[]
}

interface UserStored {
  id: string
  role: string
  name: string
  nickname?: string
  password_set?: boolean
  must_change_password?: boolean
}

type AuthUserPayload = Omit<User, 'password_set' | 'must_change_password'> & {
  password_set?: boolean
  must_change_password?: boolean
}

function normalizeAuthUser(user: AuthUserPayload): User {
  return {
    ...user,
    password_set: user.password_set !== false,
    must_change_password: user.must_change_password !== false,
  }
}

function loadUserFromStorage(): User | null {
  try {
    const raw = localStorage.getItem('user')
    if (!raw) return null
    const stored = JSON.parse(raw) as UserStored
    return normalizeAuthUser({
      id: stored.id, role: stored.role, name: stored.name,
      nickname: stored.nickname, email: '', tenant_id: 0,
      password_set: stored.password_set,
      must_change_password: stored.must_change_password,
    })
  } catch {
    return null
  }
}

function persistUserToStorage(u: User | null) {
  if (u) {
    const stored: UserStored = {
      id: u.id, role: u.role, name: u.name, nickname: u.nickname,
      password_set: u.password_set, must_change_password: u.must_change_password,
    }
    localStorage.setItem('user', JSON.stringify(stored))
  } else {
    localStorage.removeItem('user')
  }
}

export type AuthMethod = 'session' | 'api_key'

const AUTH_METHOD_KEY = 'chiron.auth_method'

function loadAuthMethod(): AuthMethod | null {
  try {
    const raw = localStorage.getItem(AUTH_METHOD_KEY)
    return raw === 'api_key' || raw === 'session' ? raw : null
  } catch {
    return null
  }
}

function persistAuthMethod(method: AuthMethod | null) {
  try {
    if (method) localStorage.setItem(AUTH_METHOD_KEY, method)
    else localStorage.removeItem(AUTH_METHOD_KEY)
  } catch {
  }
}

export const useAuthStore = defineStore('auth', () => {
  const device = useDeviceStore()
  const isLocalMode = () => device.mode === 'local'

  const user = ref<User | null>(loadUserFromStorage())
  const authMethod = ref<AuthMethod | null>(loadAuthMethod())
  const isApiKeySession = computed(() => authMethod.value === 'api_key')

  function setAuthMethod(method: AuthMethod | null) {
    authMethod.value = method
    persistAuthMethod(method)
  }
  const token = ref<string>('')
  let tokenInit: Promise<void> | null = null

  function applyToken(t: string) {
    token.value = t
    setAuthToken(t, isLocalMode() ? 'local' : 'cloud')
  }

  const generation = ref(currentAuthGeneration())

  function beginAuthTransition(reason: string): number {
    generation.value = bumpAuthGeneration(reason)
    return generation.value
  }

  function stillCurrent(gen: number): boolean {
    return generation.value === gen && currentAuthGeneration() === gen
  }

  function dropAccountScopedCache(nextUserId: string) {
    const prevId = user.value?.id
    if (prevId && nextUserId && prevId !== nextUserId) clearPrivateStorage()
  }

  async function initToken(): Promise<void> {
    if (!tokenInit) {
      tokenInit = (async () => {
        if (isLocalMode()) {
          const deviceToken = desktopDeviceToken()
          if (deviceToken) applyToken(deviceToken)
          void ensureLocalSession()
          void lockIfSecondFactorEnabled()
          return
        }
        if (isDevAuthBypassEnabled()) {
          const creds = devAuthCredentials()
          if (!creds) {
            console.warn(
              '[dev-auth-bypass] enabled but VITE_DEV_AUTH_EMAIL / VITE_DEV_AUTH_PASSWORD '
              + 'are not set (put them in frontend-vue/.env.local, which is not committed). '
              + 'Pages will show empty data due to 401.',
            )
            return
          }
          let timer: ReturnType<typeof setTimeout> | undefined
          const loginPromise = login(creds.email, creds.password)
          loginPromise.catch(() => {})
          const timeoutPromise = new Promise<never>((_, reject) => {
            timer = setTimeout(() => reject(new Error('dev auto-login timeout (5s)')), 5000)
          })
          timeoutPromise.catch(() => {})
          try {
            await Promise.race([loginPromise, timeoutPromise])
          } catch (err) {
            console.warn('[dev-auth-bypass] dev auto-login failed:', err)
          }
          return
        }
        if (await bootstrapSession()) return
        const stored = await loadDesktopToken()
        if (stored) {
          applyToken(stored)
          setAuthMethod(stored.startsWith('sk-') ? 'api_key' : 'session')
        }
      })()
    }
    return tokenInit
  }

  async function ensureLocalSession(force = false): Promise<boolean> {
    if (!force && user.value && token.value) return true
    const gen = generation.value
    // 鉴权引导必须等桥接就绪再发。
    //
    // 原因（实测）：Wails 运行时是异步加载的，首帧时 window.wails 一定还不存在，
    // 于是 shouldBridge() 为 false，这次 POST 会走真实 HTTP 打到资源服务器的源上
    // （http://wails.localhost/v1/auth/session → 404）。它**不会自动重试**，
    // 结果是全程没有 token，所有数据请求都失败——表现为会话/项目列表与健康面板全空。
    // 诊断日志里能看到 1.5 秒后 hasWails 已为 true，说明当时只差"再等一下"。
    await waitForDesktopBridge(BRIDGE_WAIT_MS)
    try {
      let response
      try {
        response = await api.post('/v1/auth/session', undefined, {
          __retainAcrossNavigation: true,
        })
      } catch (error) {
        // 桥接晚到时（或恰好越过等待窗口）再给一次机会，而不是直接放弃。
        if (!shouldBridge()) throw error
        response = await api.post('/v1/auth/session', undefined, {
          __retainAcrossNavigation: true,
        })
      }
      const d = response.data?.data
      if (!d?.user) return false
      const localToken = desktopDeviceToken() || d.token || ''
      if (!localToken) return false
      if (!stillCurrent(gen)) return false
      applyToken(localToken)
      setAuthMethod('session')
      user.value = normalizeAuthUser(d.user)
      persistUserToStorage(user.value)
      return true
    } catch {
      return false
    }
  }

  const loading = ref(false)

  const locked = ref(false)

  function lock() {
    if (!isLocalMode()) return
    locked.value = true
  }

  async function lockIfSecondFactorEnabled(): Promise<void> {
    if (!isLocalMode()) return
    const status = await device.getTwoFactorStatus()
    if (status?.enabled) locked.value = true
  }

  const isAuthenticated = computed(() =>
    isLocalMode() || isDevAuthBypassEnabled() ? true : !!user.value,
  )
  const isAdmin = computed(() =>
    !isApiKeySession.value &&
    (isDevAuthBypassEnabled() || user.value?.role === 'admin' || user.value?.role === 'owner'),
  )

  const isPlatformOwner = computed(
    () => !isApiKeySession.value && (isDevAuthBypassEnabled() || user.value?.role === 'owner'),
  )

  async function login(identifier: string, password: string, captcha?: { token: string; randstr?: string }) {
    loading.value = true
    const gen = beginAuthTransition('login')
    try {
      const response = await api.post('/v1/auth/login', {
        identifier,
        email: identifier,
        password,
        captcha_token: captcha?.token || '',
        captcha_randstr: captcha?.randstr || '',
      }, { __silent: true })
      const d = response.data?.data
      if (!d) throw new Error('invalid login response')
      if (!stillCurrent(gen)) return d
      dropAccountScopedCache(d.user?.id || '')
      applyToken(d.token)
      setAuthMethod('session')
      user.value = normalizeAuthUser(d.user)
      persistUserToStorage(user.value)
      return d
    } finally {
      loading.value = false
    }
  }

  async function loginWithApiKey(rawKey: string) {
    const key = rawKey.trim()
    if (!key) throw new Error('api key is required')
    loading.value = true
    const gen = beginAuthTransition('login-api-key')
    try {
      applyToken(key)
      const response = await api.get('/v1/auth/profile', { __silent: true })
      const data = response.data?.data
      if (!data || !data.user_id) throw new Error('invalid api key')
      if (!stillCurrent(gen)) throw new Error('stale api key login response')
      dropAccountScopedCache(data.user_id)
      user.value = {
        id: data.user_id,
        email: data.email || '',
        name: data.name || data.email || 'API Key',
        nickname: data.nickname || undefined,
        username: data.username || undefined,
        role: data.role,
        tenant_id: data.tenant_id || 0,
        password_set: true,
        must_change_password: false,
        settings: data.settings,
        perms: Array.isArray(data.perms) ? data.perms : undefined,
      }
      setAuthMethod('api_key')
      persistUserToStorage(user.value)
      return user.value
    } catch (err) {
      if (stillCurrent(gen)) {
        applyToken('')
        setAuthMethod(null)
      }
      throw err
    } finally {
      loading.value = false
    }
  }

  async function register(
    email: string,
    password: string,
    name: string,
    captcha?: { token: string; randstr?: string },
    emailCode?: string,
  ) {
    loading.value = true
    const gen = beginAuthTransition('register')
    try {
      const response = await api.post('/v1/auth/register', {
        email,
        password,
        name,
        email_code: emailCode || '',
        captcha_token: captcha?.token || '',
        captcha_randstr: captcha?.randstr || '',
      })
      const d = response.data?.data
      if (!d) throw new Error('invalid register response')
      if (!stillCurrent(gen)) return d
      dropAccountScopedCache(d.user?.id || '')
      applyToken(d.token)
      user.value = normalizeAuthUser(d.user)
      persistUserToStorage(user.value)
      return d
    } finally {
      loading.value = false
    }
  }

  async function fetchProfile() {
    if (isLocalMode()) {
      await ensureLocalSession()
      return
    }
    if (!user.value) return
    const gen = generation.value
    try {
      const response = await api.get('/v1/auth/profile')
      const data = response.data?.data as AuthProfile | undefined
      if (!data) throw new Error('invalid profile response')
      if (!stillCurrent(gen)) return
      const authMethod = data.auth_method === 'api_key' ? 'api_key' : 'session'
      dropAccountScopedCache(data.user_id)
      user.value = normalizeAuthUser({
        id: data.user_id,
        email: data.email,
        username: data.username,
        name: data.name || data.email,
        nickname: data.nickname,
        role: data.role,
        tenant_id: data.tenant_id || 0,
        password_set: data.password_set !== false,
        must_change_password: authMethod === 'api_key' ? false : data.must_change_password !== false,
        settings: data.settings,
        perms: Array.isArray(data.perms) ? data.perms : undefined,
      })
      setAuthMethod(authMethod)
      persistUserToStorage(user.value)
      applyServerLocale(data.settings)
    } catch {
      if (stillCurrent(gen)) await logout()
    }
  }

  async function bootstrapSession(): Promise<boolean> {
    const gen = beginAuthTransition('bootstrap-session')
    try {
      const response = await api.get('/v1/auth/session', { withCredentials: true, __silent: true })
      const d = response.data?.data
      if (!d?.token) return false
      if (!stillCurrent(gen)) return false
      dropAccountScopedCache(d.user?.id || '')
      applyToken(d.token)
      setAuthMethod('session')
      user.value = normalizeAuthUser(d.user)
      persistUserToStorage(user.value)
      return true
    } catch {
      return false
    }
  }

  async function changePassword(oldPassword: string, newPassword: string) {
    loading.value = true
    const gen = beginAuthTransition('change-password')
    try {
      const response = await api.post('/v1/auth/password', {
        old_password: oldPassword,
        new_password: newPassword,
      }, { __silent: true })
      const d = response.data?.data
      if (!stillCurrent(gen)) return d
      if (d?.token) applyToken(d.token)
      if (d?.user) {
        user.value = normalizeAuthUser(d.user)
        persistUserToStorage(user.value)
      }
      return d
    } finally {
      loading.value = false
    }
  }

  const mustChangePassword = computed(() => user.value?.must_change_password === true)

  function applySession(t: string, u: User) {
    if (!t) throw new Error('invalid session: empty token')
    beginAuthTransition('apply-session')
    dropAccountScopedCache(u.id)
    applyToken(t)
    setAuthMethod('session')
    user.value = normalizeAuthUser(u)
    persistUserToStorage(user.value)
  }

  async function logout() {
    if (isLocalMode()) {
      locked.value = true
      return
    }
    beginAuthTransition('logout')
    try {
      await api.post('/v1/auth/logout', undefined, { __silent: true })
    } catch {
    }
    applyToken('')
    setAuthMethod(null)
    user.value = null
    persistUserToStorage(null)
    clearPrivateStorage()
  }

  async function unlock(password: string, secondFactor = ''): Promise<LockVerifyResult> {
    if (!locked.value) return { ok: true, reason: 'verified', message: '' }
    const result = await device.verifyLockPassword(password, secondFactor)
    if (result.ok) locked.value = false
    return result
  }

  return {
    user,
    token,
    loading,
    generation,
    stillCurrent,
    locked,
    isAuthenticated,
    isAdmin,
    isPlatformOwner,
    isApiKeySession,
    initToken,
    ensureLocalSession,
    login,
    loginWithApiKey,
    register,
    changePassword,
    mustChangePassword,
    fetchProfile,
    bootstrapSession,
    applySession,
    lock,
    logout,
    unlock,
  }
})
