import { createI18n } from 'vue-i18n'
import dayjs from 'dayjs'
import 'dayjs/locale/zh-cn'
import 'dayjs/locale/en'
import 'dayjs/locale/ar'

import { DEFAULT_LOCALE, LANGUAGES, languageMeta, isSupported, type LanguageMeta } from './languages'
import zhCN from '../locales/zh-CN'
import enUS from '../locales/en-US'
import ar from '../locales/ar'

const STORAGE_KEY = 'chiron.locale'

function readStoredLocale(): string | null {
  try {
    const v = globalThis.localStorage?.getItem(STORAGE_KEY) ?? null
    return isSupported(v) ? v : null
  } catch {
    return null
  }
}

function writeStoredLocale(code: string): void {
  try {
    globalThis.localStorage?.setItem(STORAGE_KEY, code)
  } catch {
  }
}

function matchNavigatorLocale(): string | null {
  const preferred = globalThis.navigator?.languages ?? [globalThis.navigator?.language].filter(Boolean)
  for (const raw of preferred as string[]) {
    if (isSupported(raw)) return raw
    const base = raw.split('-')[0]
    const hit = LANGUAGES.find(l => l.code === base || l.code.split('-')[0] === base)
    if (hit) return hit.code
  }
  return null
}

function initialLocale(): string {
  if (import.meta.env.MODE === 'test') return DEFAULT_LOCALE
  return readStoredLocale() ?? matchNavigatorLocale() ?? DEFAULT_LOCALE
}

export const i18n = createI18n({
  legacy: false,
  globalInjection: true,
  locale: initialLocale(),
  fallbackLocale: DEFAULT_LOCALE,
  messages: {
    'zh-CN': zhCN,
    'en-US': enUS,
    ar,
  },
  missingWarn: import.meta.env.DEV,
  fallbackWarn: import.meta.env.DEV,
})

export function currentLocale(): string {
  return i18n.global.locale.value as string
}

export function hasExplicitLocale(): boolean {
  return readStoredLocale() !== null
}

export function applyDocumentLocale(meta: LanguageMeta = languageMeta(currentLocale())): void {
  if (typeof document !== 'undefined') {
    const root = document.documentElement
    root.setAttribute('lang', meta.code)
    root.setAttribute('dir', meta.dir)
    document.title = t('common.appTitle')
  }
  dayjs.locale(meta.dayjs)
}

type LocaleSyncHook = (code: string) => void
let syncHook: LocaleSyncHook | null = null

export function setLocaleSyncHook(hook: LocaleSyncHook | null): void {
  syncHook = hook
}

export function setLocale(code: string, options: { persist?: boolean } = {}): void {
  const meta = languageMeta(code)
  i18n.global.locale.value = meta.code
  writeStoredLocale(meta.code)
  applyDocumentLocale(meta)
  if (options.persist !== false) {
    syncHook?.(meta.code)
  }
}

export function t(key: string, named?: Record<string, unknown>): string {
  if (!named) return i18n.global.t(key)
  const translate = i18n.global.t as unknown as (k: string, n?: Record<string, unknown>) => string
  return translate(key, named)
}

export function hasMessage(key: string): boolean {
  return i18n.global.te(key)
}
