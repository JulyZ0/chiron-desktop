import { computed, ref } from 'vue'
import { defineStore } from 'pinia'

import { t } from '../i18n'

export type ChironMode = 'local' | 'cloud'

export interface DeviceSettings {
  mode: ChironMode
  apiUrl: string
  allowInsecure?: boolean
  local: { dataDir: string; lastStartedAt: string }
  ui: { locale: string; theme: string }
  migration: { legacyCloudDetected: boolean; modeChosenAt: string }
}

export interface ChironDesktopHost {
  isDesktop?: boolean
  platform?: string
  apiUrl?: string
  mode?: ChironMode
  allowInsecure?: boolean
  getDeviceSettings?: () => Promise<DeviceSettings>
  setMode?: (mode: ChironMode, opts?: { deleteLocalData?: boolean }) => Promise<void>
  restart?: () => Promise<void>
  openSetup?: () => Promise<unknown>
  testApiUrl?: (url: string) => Promise<unknown>
  getOsAccount?: () => Promise<string>
  wipeLocalData?: (password?: string) => Promise<WipeLocalDataResult>
  getHelloAvailability?: () => Promise<{ available: boolean; availability?: string }>
  verifyLockPassword?: (
    payload: string | { password: string; token?: string },
  ) => Promise<LockVerifyResult>
  getTwoFactorStatus?: () => Promise<{ ok: boolean; status?: TwoFactorStatus }>
  onAutoLock?: (callback: (payload: { reason?: string }) => void) => () => void
  onQuickAsk?: (callback: () => void) => () => void
  onQuickAskText?: (callback: (text: string) => void) => () => void
  setTrayUnread?: (count: number) => void
  notifyNative?: (payload: { title: string; body: string }) => void
  onEngineCrash?: (
    callback: (payload: { path: string; lastLine?: string; at?: string }) => void,
  ) => () => void
  voiceStatus?: () => Promise<{ available: boolean; cultures: string[]; reason: string }>
  voiceListen?: (options?: { seconds?: number }) => Promise<{ ok: boolean; text: string; error: string }>
  beginTwoFactor?: () => Promise<{ ok: boolean; secret?: string; otpauth?: string; reason?: string; message?: string }>
  confirmTwoFactor?: (token: string) => Promise<{ ok: boolean; recoveryCodes?: string[]; reason?: string; message?: string }>
  disableTwoFactor?: (password: string) => Promise<{ ok: boolean; reason?: string; message?: string }>
  regenerateRecoveryCodes?: (password: string) => Promise<{ ok: boolean; recoveryCodes?: string[]; reason?: string; message?: string }>
  openPath?: (payload: { path: string; reveal?: boolean; root?: string }) => Promise<OpenPathResult>
  getEngineEnvSettings?: () => Promise<EngineEnvSettingsResult>
  saveEngineEnvSettings?: (toggles: Record<string, boolean>) => Promise<EngineEnvSaveResult>
  getAppInfo?: () => Promise<AppInfo>
  checkUpdate?: () => Promise<UpdateCheckResult>
  installUpdate?: () => Promise<UpdateInstallResult>
  getUpdateStatus?: () => Promise<UpdateJobStatus>
  getMountDepsStatus?: () => Promise<MountDepsStatus>
  installMountDep?: (name: MountDepName) => Promise<MountDepInstallResult>
  restartLocalBackend?: () => Promise<{ ok: boolean; reason?: string; message?: string }>

  restartComponent?: (name: string) => Promise<{ ok: boolean; reason?: string; message?: string }>

  titleBar?: WindowTitleBarApi
}

export type TitleBarMode = 'custom' | 'inset' | 'native'

export interface WindowState {
  maximized: boolean
  fullScreen: boolean
  focused: boolean
}

export interface WindowTitleBarApi {
  mode: TitleBarMode
  minimize: () => Promise<boolean>
  toggleMaximize: () => Promise<WindowState>
  close: () => Promise<boolean>
  getState: () => Promise<WindowState>
  onStateChange: (callback: (state: WindowState) => void) => () => void
}

export interface OpenPathResult {
  ok: boolean
  reason?: string
  message?: string
  action?: 'reveal' | 'open'
  kind?: string
}

export interface EngineEnvToggleSpec {
  env: string
  type: 'boolean'
  default: boolean
}

export interface EngineEnvSettingsResult {
  ok: boolean
  dataDir?: string
  toggles: EngineEnvToggleSpec[]
  values: Record<string, boolean>
  reason?: string
  message?: string
}

export interface EngineEnvSaveResult {
  ok: boolean
  values?: Record<string, boolean>
  reason?: string
  message?: string
}

export interface AppInfo {
  version: string
  electron: string
  chrome: string
  packaged: boolean
}

export interface UpdateCheckResult {
  ok: boolean
  current: string
  latest?: string
  hasUpdate?: boolean
  releaseUrl?: string
  reason?: string
  message?: string
}

export interface UpdateInstallResult {
  ok: boolean
  started?: boolean
  version?: string
  path?: string
  reason?: string
  message?: string
  status?: UpdateJobStatus
}

export type UpdateJobState =
  | 'idle'
  | 'downloading'
  | 'paused'
  | 'verifying'
  | 'launching'
  | 'ready'
  | 'error'

export interface UpdateJobStatus {
  state: UpdateJobState
  version?: string
  asset?: string
  url?: string
  total?: number
  downloaded?: number
  message?: string
  reason?: string
}

export type MountDepName = 'rclone' | 'winfsp'

export interface MountDepComponentStatus {
  installed: boolean
  version: string
  installedVersion?: string
  path?: string
}

export interface MountDepsStatus {
  platform: string
  arch: string
  supported: boolean
  depsRoot: string
  rclone: MountDepComponentStatus
  winfsp: MountDepComponentStatus
}

export interface MountDepInstallResult {
  ok: boolean
  already?: boolean
  launched?: boolean
  path?: string
  reason?: string
  message?: string
}

export interface WipeLocalDataResult {
  ok: boolean
  relaunched?: boolean
  reason?: string
  message?: string
  cleaned?: string[]
  warnings?: string[]
  dataDir?: string
}

export const DEVICE_MODE_STORAGE_KEY = 'chiron.device.mode'

export interface LockVerifyResult {
  ok: boolean
  reason?: string
  message?: string
  account?: string
}

export interface TwoFactorStatus {
  enabled: boolean
  enabledAt: string
  recoveryCodesLeft: number
  unreadable: boolean
}

export function isChironMode(value: unknown): value is ChironMode {
  return value === 'local' || value === 'cloud'
}

export function desktopHost(): ChironDesktopHost | undefined {
  return (globalThis as { chironDesktop?: ChironDesktopHost }).chironDesktop
}

export function isDesktopHost(): boolean {
  return Boolean(desktopHost()?.isDesktop)
}

export const DEV_AUTH_BYPASS_STORAGE_KEY = 'chiron.dev.auth-bypass'

const DEV_AUTH_BYPASS_QUERY = 'devAuthBypass'

export function isDevAuthBypassEnabled(): boolean {
  if (!import.meta.env.DEV) return false

  if (import.meta.env.VITE_DEV_AUTH_BYPASS === '1') return true

  try {
    const raw = globalThis.localStorage?.getItem(DEV_AUTH_BYPASS_STORAGE_KEY)
    return raw === '1'
  } catch {
    return false
  }
}

function readBypassFlagFromLocation(): string | null {
  const loc = globalThis.location
  if (!loc) return null
  const fromSearch = new URLSearchParams(loc.search || '').get(DEV_AUTH_BYPASS_QUERY)
  if (fromSearch !== null) return fromSearch
  const hash = loc.hash || ''
  const queryStart = hash.indexOf('?')
  if (queryStart === -1) return null
  return new URLSearchParams(hash.slice(queryStart + 1)).get(DEV_AUTH_BYPASS_QUERY)
}

export function devAuthCredentials(): { email: string; password: string } | null {
  if (!import.meta.env.DEV) return null
  const email = import.meta.env.VITE_DEV_AUTH_EMAIL
  const password = import.meta.env.VITE_DEV_AUTH_PASSWORD
  if (!email || !password) return null
  return { email, password }
}

export function syncDevAuthBypassFromUrl(): void {
  if (!import.meta.env.DEV) return
  try {
    const value = readBypassFlagFromLocation()
    if (value === null) return
    const on = value === '1' || value === 'true'
    if (on) globalThis.localStorage?.setItem(DEV_AUTH_BYPASS_STORAGE_KEY, '1')
    else globalThis.localStorage?.removeItem(DEV_AUTH_BYPASS_STORAGE_KEY)
  } catch {
  }
}

export function clearDevAuthBypass(): void {
  try {
    globalThis.localStorage?.removeItem(DEV_AUTH_BYPASS_STORAGE_KEY)
  } catch {
  }
}

export function readMirroredMode(): ChironMode | null {
  try {
    const raw = globalThis.localStorage?.getItem(DEVICE_MODE_STORAGE_KEY) ?? null
    return isChironMode(raw) ? raw : null
  } catch {
    return null
  }
}

function writeMirroredMode(mode: ChironMode): void {
  try {
    globalThis.localStorage?.setItem(DEVICE_MODE_STORAGE_KEY, mode)
  } catch {
  }
}

let activeMode: ChironMode | null = null

export function setActiveMode(mode: ChironMode | null): void {
  activeMode = mode
}

export function resolveDeviceMode(): ChironMode {
  if (activeMode) return activeMode
  if (!isDesktopHost()) return 'cloud'
  const host = desktopHost()
  if (host && isChironMode(host.mode)) return host.mode
  const mirrored = readMirroredMode()
  if (mirrored) return mirrored
  return 'local'
}

export function currentDeviceMode(): ChironMode {
  return resolveDeviceMode()
}

export const useDeviceStore = defineStore('device', () => {
  const mode = ref<ChironMode>(resolveDeviceMode())
  const settings = ref<DeviceSettings | null>(null)
  const loading = ref(false)
  const switching = ref(false)
  const osAccount = ref('')
  const wiping = ref(false)

  const isDesktop = computed(() => isDesktopHost())

  const canOpenSetup = computed(() => typeof desktopHost()?.openSetup === 'function')

  function isLocal(): boolean {
    return mode.value === 'local'
  }

  function isCloud(): boolean {
    return mode.value === 'cloud'
  }

  function applyMode(next: ChironMode): void {
    mode.value = next
    setActiveMode(next)
    writeMirroredMode(next)
  }

  async function loadSettings(): Promise<void> {
    const host = desktopHost()
    if (!host || !host.getDeviceSettings) return
    loading.value = true
    try {
      const next = await host.getDeviceSettings()
      if (!next || typeof next !== 'object') return
      settings.value = next
      if (isChironMode(next.mode)) applyMode(next.mode)
    } catch {
    } finally {
      loading.value = false
    }
  }

  async function loadOsAccount(): Promise<void> {
    const host = desktopHost()
    if (!host || typeof host.getOsAccount !== 'function') return
    try {
      const account = await host.getOsAccount()
      if (typeof account === 'string') osAccount.value = account
    } catch {
    }
  }

  let ready: Promise<void> | null = null

  async function ensureReady(): Promise<void> {
    if (!ready) {
      ready = Promise.all([loadSettings(), loadOsAccount()]).then(() => undefined)
    }
    await ready
  }

  async function refresh(): Promise<void> {
    ready = Promise.all([loadSettings(), loadOsAccount()]).then(() => undefined)
    await ready
  }

  async function setMode(next: ChironMode, opts: { deleteLocalData?: boolean } = {}): Promise<void> {
    if (!isChironMode(next)) throw new Error(`invalid device mode: ${String(next)}`)
    const host = desktopHost()
    if (!host || !host.setMode) throw new Error('desktop shell does not expose setMode')
    switching.value = true
    try {
      await host.setMode(next, { deleteLocalData: opts.deleteLocalData === true })
      applyMode(next)
      if (settings.value) settings.value = { ...settings.value, mode: next }
    } finally {
      switching.value = false
    }
  }

  async function checkHelloAvailability(): Promise<boolean> {
    const host = desktopHost()
    if (!host || typeof host.getHelloAvailability !== 'function') return false
    try {
      const result = await host.getHelloAvailability()
      return Boolean(result && result.available)
    } catch {
      return false
    }
  }

  async function openConnectionSetup(): Promise<boolean> {
    const host = desktopHost()
    if (!host || !host.openSetup) return false
    await host.openSetup()
    return true
  }

  async function testServerUrl(url: string): Promise<void> {
    const host = desktopHost()
    if (!host || typeof host.testApiUrl !== 'function') {
      throw new Error('desktop shell does not expose testApiUrl')
    }
    await host.testApiUrl(url)
  }

  async function verifyLockPassword(
    password: string,
    token = '',
  ): Promise<LockVerifyResult> {
    const host = desktopHost()
    if (!host || typeof host.verifyLockPassword !== 'function') {
      return {
        ok: false,
        reason: 'unsupported',
        message: t('auth.lock_unsupported'),
      }
    }
    try {
      const result = await host.verifyLockPassword(token ? { password, token } : password)
      return result && typeof result === 'object'
        ? (result as LockVerifyResult)
        : { ok: false, reason: 'unexpected-response', message: 'unexpected response' }
    } catch (err) {
      return {
        ok: false,
        reason: 'error',
        message: (err as Error)?.message || String(err),
      }
    }
  }

  async function getTwoFactorStatus(): Promise<TwoFactorStatus | null> {
    const host = desktopHost()
    if (!host || typeof host.getTwoFactorStatus !== 'function') return null
    try {
      const result = await host.getTwoFactorStatus()
      if (!result || typeof result !== 'object' || !result.ok) return null
      return (result.status as TwoFactorStatus) || null
    } catch {
      return null
    }
  }

  function subscribeAutoLock(callback: (payload: { reason?: string }) => void): () => void {
    const host = desktopHost()
    if (!host || typeof host.onAutoLock !== 'function') return () => {}
    try {
      return host.onAutoLock(callback)
    } catch {
      return () => {}
    }
  }

  async function beginTwoFactor(): Promise<{
    ok: boolean
    secret?: string
    otpauth?: string
    reason?: string
    message?: string
  }> {
    const host = desktopHost()
    if (!host || typeof host.beginTwoFactor !== 'function') {
      return { ok: false, reason: 'unsupported', message: t('auth.lock_unsupported') }
    }
    try {
      const result = await host.beginTwoFactor()
      return result && typeof result === 'object' ? result : { ok: false, reason: 'unexpected-response' }
    } catch (err) {
      return { ok: false, reason: 'error', message: (err as Error)?.message || String(err) }
    }
  }

  async function confirmTwoFactor(token: string): Promise<{
    ok: boolean
    recoveryCodes?: string[]
    reason?: string
    message?: string
  }> {
    const host = desktopHost()
    if (!host || typeof host.confirmTwoFactor !== 'function') {
      return { ok: false, reason: 'unsupported', message: t('auth.lock_unsupported') }
    }
    try {
      const result = await host.confirmTwoFactor(token)
      return result && typeof result === 'object' ? result : { ok: false, reason: 'unexpected-response' }
    } catch (err) {
      return { ok: false, reason: 'error', message: (err as Error)?.message || String(err) }
    }
  }

  async function disableTwoFactor(password: string): Promise<{
    ok: boolean
    reason?: string
    message?: string
  }> {
    const host = desktopHost()
    if (!host || typeof host.disableTwoFactor !== 'function') {
      return { ok: false, reason: 'unsupported', message: t('auth.lock_unsupported') }
    }
    try {
      const result = await host.disableTwoFactor(password)
      return result && typeof result === 'object' ? result : { ok: false, reason: 'unexpected-response' }
    } catch (err) {
      return { ok: false, reason: 'error', message: (err as Error)?.message || String(err) }
    }
  }

  async function regenerateRecoveryCodes(password: string): Promise<{
    ok: boolean
    recoveryCodes?: string[]
    reason?: string
    message?: string
  }> {
    const host = desktopHost()
    if (!host || typeof host.regenerateRecoveryCodes !== 'function') {
      return { ok: false, reason: 'unsupported', message: t('auth.lock_unsupported') }
    }
    try {
      const result = await host.regenerateRecoveryCodes(password)
      return result && typeof result === 'object' ? result : { ok: false, reason: 'unexpected-response' }
    } catch (err) {
      return { ok: false, reason: 'error', message: (err as Error)?.message || String(err) }
    }
  }

  async function loadEngineEnvSettings(): Promise<EngineEnvSettingsResult | null> {
    const host = desktopHost()
    if (!host || typeof host.getEngineEnvSettings !== 'function') return null
    try {
      const result = await host.getEngineEnvSettings()
      return result && typeof result === 'object' ? result : null
    } catch {
      return null
    }
  }

  async function saveEngineEnvSettings(
    toggles: Record<string, boolean>,
  ): Promise<EngineEnvSaveResult> {
    const host = desktopHost()
    if (!host || typeof host.saveEngineEnvSettings !== 'function') {
      return { ok: false, reason: 'unsupported', message: 'desktop shell does not expose saveEngineEnvSettings' }
    }
    try {
      const result = await host.saveEngineEnvSettings({ ...toggles })
      return result && typeof result === 'object'
        ? result
        : { ok: false, reason: 'unexpected-response', message: 'unexpected response' }
    } catch (err) {
      return { ok: false, reason: 'save-failed', message: (err as Error)?.message || String(err) }
    }
  }


  async function getAppInfo(): Promise<AppInfo | null> {
    const host = desktopHost()
    if (!host || typeof host.getAppInfo !== 'function') return null
    try {
      const info = await host.getAppInfo()
      return info && typeof info === 'object' ? (info as AppInfo) : null
    } catch {
      return null
    }
  }

  async function getMountDepsStatus(): Promise<MountDepsStatus | null> {
    const host = desktopHost()
    if (!host || typeof host.getMountDepsStatus !== 'function') return null
    try {
      const result = await host.getMountDepsStatus()
      return result && typeof result === 'object' ? (result as MountDepsStatus) : null
    } catch {
      return null
    }
  }

  async function installMountDep(name: MountDepName): Promise<MountDepInstallResult> {
    const host = desktopHost()
    if (!host || typeof host.installMountDep !== 'function') {
      return { ok: false, reason: 'unsupported', message: 'desktop shell does not support dependency install' }
    }
    try {
      const result = await host.installMountDep(name)
      return result && typeof result === 'object'
        ? (result as MountDepInstallResult)
        : { ok: false, reason: 'unexpected-response' }
    } catch (err) {
      return { ok: false, reason: 'error', message: (err as Error)?.message || String(err) }
    }
  }

  async function checkUpdate(): Promise<UpdateCheckResult> {
    const host = desktopHost()
    if (!host || typeof host.checkUpdate !== 'function') {
      return { ok: false, current: '', reason: 'unsupported', message: 'online update is not supported in this environment' }
    }
    try {
      const result = await host.checkUpdate()
      return result && typeof result === 'object'
        ? (result as UpdateCheckResult)
        : { ok: false, current: '', reason: 'unexpected-response' }
    } catch (err) {
      return { ok: false, current: '', reason: 'error', message: (err as Error)?.message || String(err) }
    }
  }

  async function installUpdate(): Promise<UpdateInstallResult> {
    const host = desktopHost()
    if (!host || typeof host.installUpdate !== 'function') {
      return { ok: false, reason: 'unsupported', message: 'online update is not supported in this environment' }
    }
    try {
      const result = await host.installUpdate()
      return result && typeof result === 'object'
        ? (result as UpdateInstallResult)
        : { ok: false, reason: 'unexpected-response' }
    } catch (err) {
      return { ok: false, reason: 'error', message: (err as Error)?.message || String(err) }
    }
  }

  async function getUpdateStatus(): Promise<UpdateJobStatus | null> {
    const host = desktopHost()
    if (!host || typeof host.getUpdateStatus !== 'function') return null
    try {
      const result = await host.getUpdateStatus()
      return result && typeof result === 'object' ? (result as UpdateJobStatus) : null
    } catch {
      return null
    }
  }

  async function restartLocalBackend(): Promise<{ ok: boolean; reason?: string; message?: string }> {
    const host = desktopHost()
    if (!host || typeof host.restartLocalBackend !== 'function') {
      return { ok: false, reason: 'unsupported', message: 'desktop shell does not expose restartLocalBackend' }
    }
    try {
      const result = await host.restartLocalBackend()
      if (result && typeof result === 'object') return result as { ok: boolean }
      return { ok: true }
    } catch (err) {
      return { ok: false, reason: 'restart-failed', message: (err as Error)?.message || String(err) }
    }
  }

  async function restartComponent(
    name: string,
  ): Promise<{ ok: boolean; reason?: string; message?: string }> {
    const host = desktopHost()
    if (!host || typeof host.restartComponent !== 'function') {
      return {
        ok: false,
        reason: 'unsupported',
        message: 'desktop shell does not expose restartComponent',
      }
    }
    try {
      const result = await host.restartComponent(name)
      if (result && typeof result === 'object') return result as { ok: boolean }
      return { ok: true }
    } catch (err) {
      return { ok: false, reason: 'restart-failed', message: (err as Error)?.message || String(err) }
    }
  }

  async function restart(): Promise<void> {
    const host = desktopHost()
    if (!host || !host.restart) return
    await host.restart()
  }

  async function wipeLocalData(password = ''): Promise<WipeLocalDataResult> {
    const host = desktopHost()
    if (!host || !host.wipeLocalData) {
      return { ok: false, reason: 'unsupported', message: 'desktop shell does not expose wipeLocalData' }
    }
    wiping.value = true
    try {
      const result = await host.wipeLocalData(password)
      return result && typeof result === 'object'
        ? result
        : { ok: false, reason: 'wipe-failed', message: 'unexpected response' }
    } finally {
      wiping.value = false
    }
  }

  writeMirroredMode(mode.value)

  return {
    mode,
    settings,
    loading,
    switching,
    isDesktop,
    osAccount,
    canOpenSetup,
    isLocal,
    isCloud,
    ensureReady,
    refresh,
    setMode,
    restart,
    wiping,
    wipeLocalData,
    checkHelloAvailability,
    verifyLockPassword,
    getTwoFactorStatus,
    subscribeAutoLock,
    beginTwoFactor,
    confirmTwoFactor,
    disableTwoFactor,
    regenerateRecoveryCodes,
    openConnectionSetup,
    testServerUrl,
    restartLocalBackend,
    restartComponent,
    loadEngineEnvSettings,
    saveEngineEnvSettings,
    getAppInfo,
    checkUpdate,
    installUpdate,
    getUpdateStatus,
    getMountDepsStatus,
    installMountDep,
  }
})
