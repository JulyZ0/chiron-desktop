import {
  listModels,
  getWorkspaceIsolation,
  type LlmModel,
} from './index'
import { fetchComponentsHealth, isComponentUp, type ComponentsHealth } from './systemHealth'
import { listKnowledgeBases } from './knowledge'


export type WelcomeStepId = 'models' | 'connectivity' | 'capabilities' | 'firstMessage'

export type WelcomeStepStatus = 'completed' | 'skipped'

export const WELCOME_STEPS: readonly WelcomeStepId[] = [
  'models',
  'connectivity',
  'capabilities',
  'firstMessage',
]

export interface WelcomeProgress {
  version: 1
  step: WelcomeStepId
  steps: Partial<Record<WelcomeStepId, WelcomeStepStatus>>
  done: boolean
  updatedAt: number
}

const STORAGE_PREFIX = 'chiron.welcome.v1.'

export function welcomeStorageKey(userId?: string | null): string {
  const id = (userId ?? '').trim()
  return `${STORAGE_PREFIX}${id || 'anonymous'}`
}

function getStorage(): Storage | null {
  try {
    return typeof globalThis.localStorage === 'undefined' ? null : globalThis.localStorage
  } catch {
    return null
  }
}

export function createEmptyProgress(): WelcomeProgress {
  return { version: 1, step: WELCOME_STEPS[0], steps: {}, done: false, updatedAt: 0 }
}

export function loadWelcomeProgress(userId?: string | null): WelcomeProgress {
  const raw = getStorage()?.getItem(welcomeStorageKey(userId))
  if (!raw) return createEmptyProgress()
  try {
    const parsed = JSON.parse(raw) as Partial<WelcomeProgress> | null
    if (!parsed || typeof parsed !== 'object') return createEmptyProgress()
    const step = WELCOME_STEPS.includes(parsed.step as WelcomeStepId)
      ? (parsed.step as WelcomeStepId)
      : WELCOME_STEPS[0]
    const steps: Partial<Record<WelcomeStepId, WelcomeStepStatus>> = {}
    const rawSteps = parsed.steps
    if (rawSteps && typeof rawSteps === 'object') {
      for (const key of WELCOME_STEPS) {
        const value = (rawSteps as Record<string, unknown>)[key]
        if (value === 'completed' || value === 'skipped') steps[key] = value
      }
    }
    const done = parsed.done === true || WELCOME_STEPS.every(s => !!steps[s])
    return {
      version: 1,
      step,
      steps,
      done,
      updatedAt: typeof parsed.updatedAt === 'number' ? parsed.updatedAt : 0,
    }
  } catch {
    return createEmptyProgress()
  }
}

export function saveWelcomeProgress(
  userId: string | null | undefined,
  progress: WelcomeProgress,
): WelcomeProgress {
  const steps: Partial<Record<WelcomeStepId, WelcomeStepStatus>> = {}
  for (const key of WELCOME_STEPS) {
    const value = progress.steps?.[key]
    if (value === 'completed' || value === 'skipped') steps[key] = value
  }
  const normalized: WelcomeProgress = {
    version: 1,
    step: WELCOME_STEPS.includes(progress.step) ? progress.step : WELCOME_STEPS[0],
    steps,
    done: progress.done === true || WELCOME_STEPS.every(s => !!steps[s]),
    updatedAt: Date.now(),
  }
  try {
    getStorage()?.setItem(welcomeStorageKey(userId), JSON.stringify(normalized))
  } catch {
  }
  return normalized
}

export function markWelcomeStep(
  userId: string | null | undefined,
  step: WelcomeStepId,
  status: WelcomeStepStatus,
): WelcomeProgress {
  const current = loadWelcomeProgress(userId)
  const steps: Partial<Record<WelcomeStepId, WelcomeStepStatus>> = { ...current.steps, [step]: status }
  const index = WELCOME_STEPS.indexOf(step)
  const nextStep = index >= 0 && index < WELCOME_STEPS.length - 1 ? WELCOME_STEPS[index + 1] : step
  return saveWelcomeProgress(userId, { ...current, steps, step: nextStep, done: false })
}

export function setWelcomeStep(
  userId: string | null | undefined,
  step: WelcomeStepId,
): WelcomeProgress {
  const current = loadWelcomeProgress(userId)
  return saveWelcomeProgress(userId, { ...current, step })
}

export function resetWelcomeProgress(userId?: string | null): WelcomeProgress {
  try {
    getStorage()?.removeItem(welcomeStorageKey(userId))
  } catch {
  }
  return createEmptyProgress()
}

export function isWelcomeDone(userId?: string | null): boolean {
  return loadWelcomeProgress(userId).done
}


export interface ModelsProbe {
  ok: boolean
  models: LlmModel[]
  error?: string
}

const MODELS_CACHE_TTL_MS = 30_000
let modelsCache: { count: number; at: number } | null = null

export function invalidateWelcomeModelCache(): void {
  modelsCache = null
}

function errorText(err: unknown): string {
  const e = err as { response?: { data?: { error?: unknown } }; message?: string }
  const server = e?.response?.data?.error
  if (typeof server === 'string' && server) return server
  return typeof e?.message === 'string' ? e.message : ''
}

export async function probeModels(): Promise<ModelsProbe> {
  try {
    const models = await listModels()
    modelsCache = { count: models.length, at: Date.now() }
    return { ok: true, models }
  } catch (err) {
    return { ok: false, models: [], error: errorText(err) }
  }
}

export async function hasUsableModels(now = Date.now()): Promise<boolean> {
  const count = await resolveModelCount(now)
  return count !== null && count > 0
}

async function resolveModelCount(now: number): Promise<number | null> {
  if (modelsCache && now - modelsCache.at < MODELS_CACHE_TTL_MS) {
    return modelsCache.count
  }
  const probe = await probeModels()
  return probe.ok ? probe.models.length : null
}

export async function shouldAutoEnterWelcome(
  userId?: string | null,
  now = Date.now(),
): Promise<boolean> {
  const id = (userId ?? '').trim()
  if (!id) return false
  if (isWelcomeDone(id)) return false
  try {
    return (await resolveModelCount(now)) === 0
  } catch {
    return false
  }
}

export const WELCOME_ENTRY_PATHS: readonly string[] = ['/', '/chat']


export type WelcomeComponentKey = 'postgres' | 'redis' | 'engine' | 'gateway'

export const WELCOME_COMPONENT_KEYS: readonly WelcomeComponentKey[] = [
  'postgres',
  'redis',
  'engine',
  'gateway',
]

export const WELCOME_REQUIRED_COMPONENT_KEYS: readonly WelcomeComponentKey[] = [
  'postgres',
  'redis',
  'engine',
]

export interface WelcomeComponentRow {
  key: WelcomeComponentKey
  up: boolean | null
}

export function welcomeComponentRows(health: ComponentsHealth | null): WelcomeComponentRow[] {
  return WELCOME_COMPONENT_KEYS.map(key => {
    const component = health?.[key]
    return { key, up: component ? isComponentUp(component) : null }
  })
}

export function welcomeConnectivityOk(health: ComponentsHealth | null): boolean {
  if (!health) return false
  return WELCOME_REQUIRED_COMPONENT_KEYS.every(key => isComponentUp(health[key]))
}

export interface ConnectivityProbe {
  ok: boolean
  allUp: boolean
  health: ComponentsHealth | null
  rows: WelcomeComponentRow[]
}

export async function probeConnectivity(): Promise<ConnectivityProbe> {
  const health = await fetchComponentsHealth()
  return {
    ok: health !== null,
    allUp: welcomeConnectivityOk(health),
    health,
    rows: welcomeComponentRows(health),
  }
}


export interface KnowledgeProbe {
  ok: boolean
  total: number
  ready: number
  indexing: number
  error?: string
}

export interface IsolationProbe {
  ok: boolean
  effective: string | null
  belowFloor: boolean
  reasons: string[]
  network?: string
  credentials?: string
  error?: string
}

export interface CapabilitiesProbe {
  knowledge: KnowledgeProbe
  isolation: IsolationProbe
}

async function probeKnowledge(): Promise<KnowledgeProbe> {
  try {
    const bases = await listKnowledgeBases()
    return {
      ok: true,
      total: bases.length,
      ready: bases.filter(kb => kb.status === 'ready' && kb.enabled !== false).length,
      indexing: bases.filter(kb => kb.status === 'indexing').length,
    }
  } catch (err) {
    return { ok: false, total: 0, ready: 0, indexing: 0, error: errorText(err) }
  }
}

async function probeIsolation(): Promise<IsolationProbe> {
  try {
    const status = await getWorkspaceIsolation()
    return {
      ok: true,
      effective: status?.workspace_mode ?? null,
      belowFloor: false,
      reasons: [],
      network: status?.network_policy,
      credentials: status?.credential_policy,
    }
  } catch (err) {
    return { ok: false, effective: null, belowFloor: false, reasons: [], error: errorText(err) }
  }
}

export async function probeCapabilities(): Promise<CapabilitiesProbe> {
  const [knowledge, isolation] = await Promise.all([probeKnowledge(), probeIsolation()])
  return { knowledge, isolation }
}
