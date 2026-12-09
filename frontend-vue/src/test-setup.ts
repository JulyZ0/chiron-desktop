if (typeof window !== 'undefined') {
  const store: Record<string, string> = {}
  const localStoragePolyfill = {
    getItem: (k: string): string | null => store[k] ?? null,
    setItem: (k: string, v: string): void => { store[k] = String(v) },
    removeItem: (k: string): void => { delete store[k] },
    clear: (): void => { Object.keys(store).forEach((k) => delete store[k]) },
    key: (i: number): string | null => Object.keys(store)[i] ?? null,
    get length(): number { return Object.keys(store).length },
  }
  if (!window.localStorage || typeof window.localStorage.setItem !== 'function') {
    Object.defineProperty(window, 'localStorage', {
      value: localStoragePolyfill,
      configurable: true,
      writable: true,
    })
  }
}

import { config } from '@vue/test-utils'
import { i18n } from './i18n'

config.global.plugins = [i18n]
