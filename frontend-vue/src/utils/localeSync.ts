import { api } from '../api'
import { hasExplicitLocale, setLocale, setLocaleSyncHook } from '../i18n'
import { currentDeviceMode } from '../stores/device'


type AuthProbe = () => boolean
let authProbe: AuthProbe = () => false

export function installLocaleSync(probe: AuthProbe): void {
  authProbe = probe
  setLocaleSyncHook((code) => {
    void persistLocale(code)
  })
}

export async function persistLocale(code: string): Promise<void> {
  if (currentDeviceMode() === 'local') return
  if (!authProbe()) return

  try {
    await api.put('/v1/auth/profile', { settings: { locale: code } })
  } catch {
  }
}

export function applyServerLocale(serverSettings: Record<string, unknown> | undefined): void {
  if (!serverSettings) return
  const locale = serverSettings.locale
  if (typeof locale !== 'string' || !locale) return
  if (hasExplicitLocale()) return
  setLocale(locale, { persist: false })
}
