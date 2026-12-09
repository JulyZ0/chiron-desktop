import { defineStore } from 'pinia'
import { ref, watch } from 'vue'

import { t } from '../i18n'
const STORAGE_KEY = 'chiron:typography:v1'

export type Density = 'compact' | 'default' | 'comfortable'

export interface TypographyState {
  textSize: number
  leading: number
  gap: number
  contentWidth: number
  density: Density
}

export const TYPOGRAPHY_DEFAULTS: TypographyState = {
  textSize: 16,
  leading: 1.75,
  gap: 6,
  contentWidth: 960,
  density: 'default',
}

export const TEXT_SIZE_OPTIONS = [
  { label: t('common.compact'), value: 14 },
  { label: t('common.standard'), value: 16 },
  { label: t('common.spacious'), value: 18 },
]
export const LEADING_OPTIONS = [
  { label: t('common.strict'), value: 1.6 },
  { label: t('common.standard'), value: 1.75 },
  { label: t('common.loose'), value: 2 },
]
export const GAP_OPTIONS = [
  { label: t('common.compact'), value: 2 },
  { label: t('common.standard'), value: 6 },
  { label: t('common.roomy'), value: 14 },
]
export const CONTENT_WIDTH_OPTIONS = [
  { label: t('common.comfortable'), value: 720 },
  { label: t('common.wide'), value: 960 },
  { label: t('common.ultra_wide'), value: 1200 },
]
export const DENSITY_OPTIONS = [
  { label: t('common.compact'), value: 'compact' },
  { label: t('common.standard'), value: 'default' },
  { label: t('common.comfortable'), value: 'comfortable' },
]

function clampNumber(value: unknown, min: number, max: number, fallback: number): number {
  return typeof value === 'number' && Number.isFinite(value)
    ? Math.min(max, Math.max(min, value))
    : fallback
}

function readDensity(value: unknown): Density {
  return value === 'compact' || value === 'comfortable' ? value : TYPOGRAPHY_DEFAULTS.density
}

function read(): TypographyState {
  try {
    const raw = localStorage.getItem(STORAGE_KEY)
    if (!raw) return { ...TYPOGRAPHY_DEFAULTS }
    const parsed = JSON.parse(raw) as Partial<TypographyState>
    return {
      textSize: clampNumber(parsed.textSize, 12, 22, TYPOGRAPHY_DEFAULTS.textSize),
      leading: clampNumber(parsed.leading, 1.2, 2.4, TYPOGRAPHY_DEFAULTS.leading),
      gap: clampNumber(parsed.gap, 0, 32, TYPOGRAPHY_DEFAULTS.gap),
      contentWidth: clampNumber(parsed.contentWidth, 640, 1400, TYPOGRAPHY_DEFAULTS.contentWidth),
      density: readDensity(parsed.density),
    }
  } catch {
    return { ...TYPOGRAPHY_DEFAULTS }
  }
}

export const useTypographyStore = defineStore('typography', () => {
  const state = ref<TypographyState>(read())

  function apply() {
    const root = document.documentElement
    root.style.setProperty('--chat-text-size', `${state.value.textSize}px`)
    root.style.setProperty('--chat-text-leading', String(state.value.leading))
    const gapRatio = state.value.gap / (TYPOGRAPHY_DEFAULTS.textSize * TYPOGRAPHY_DEFAULTS.leading)
    root.style.setProperty('--chat-msg-gap', `calc(var(--chat-text-size) * var(--chat-text-leading) * ${gapRatio.toFixed(3)})`)
    root.style.setProperty('--chat-content-width', `${state.value.contentWidth}px`)
    if (state.value.density === 'default') delete root.dataset.density
    else root.dataset.density = state.value.density
  }

  function persist() {
    try {
      localStorage.setItem(STORAGE_KEY, JSON.stringify(state.value))
    } catch { }
  }

  function setTextSize(value: number) { state.value = { ...state.value, textSize: value } }
  function setLeading(value: number) { state.value = { ...state.value, leading: value } }
  function setGap(value: number) { state.value = { ...state.value, gap: value } }
  function setContentWidth(value: number) { state.value = { ...state.value, contentWidth: value } }
  function setDensity(value: Density) { state.value = { ...state.value, density: readDensity(value) } }
  function reset() { state.value = { ...TYPOGRAPHY_DEFAULTS } }

  watch(state, () => { apply(); persist() }, { immediate: true, deep: true, flush: 'sync' })

  return { state, apply, setTextSize, setLeading, setGap, setContentWidth, setDensity, reset }
})
