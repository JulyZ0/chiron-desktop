import axios from 'axios'
import type { AxiosRequestConfig, Canceler, AxiosInstance, CancelToken } from 'axios'


declare module 'axios' {
  export interface AxiosRequestConfig {
    __retainAcrossNavigation?: boolean
    __requestId?: string
  }
}

interface PendingRequest {
  cancel: Canceler
  config: AxiosRequestConfig
  unlinkCaller?: () => void
}

let requestSequence = 0

function stableStringify(value: unknown): string {
  if (value === null || value === undefined) return ''
  if (typeof value !== 'object') return String(value)
  if (Array.isArray(value)) return `[${value.map(stableStringify).join(',')}]`
  const entries = Object.entries(value as Record<string, unknown>)
    .filter(([, v]) => v !== undefined)
    .sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0))
  return `{${entries.map(([k, v]) => `${k}:${stableStringify(v)}`).join(',')}}`
}

export function requestSignature(config?: AxiosRequestConfig): string {
  if (!config) return ''
  const method = (config.method || 'GET').toUpperCase()
  const url = config.url || ''
  const params = stableStringify(config.params)
  const body = method === 'GET' ? '' : stableStringify(config.data)
  return `${method}:${url}?${params}#${body}`
}

function isRetainedAcrossNavigation(config?: AxiosRequestConfig): boolean {
  return config?.__retainAcrossNavigation === true
}

class RequestManager {
  public pendingRequests: Map<string, PendingRequest> = new Map()
  private requestCache: Map<string, { promise: Promise<unknown>; timestamp: number }> = new Map()
  private readonly CACHE_TTL = 3000

  private getKey(config: AxiosRequestConfig): string {
    return requestSignature(config)
  }

  addRequest(config: AxiosRequestConfig): string {
    const requestId = `req-${++requestSequence}`
    const cancelSource = axios.CancelToken.source()
    const callerToken = config.cancelToken as (CancelToken & { subscribe?: (listener: Canceler) => void }) | undefined
    let unlinkCaller: (() => void) | undefined
    if (callerToken?.subscribe) {
      const listener = cancelSource.cancel
      callerToken.subscribe(listener)
      unlinkCaller = () => callerToken.unsubscribe(listener)
    }
    config.__requestId = requestId
    config.cancelToken = cancelSource.token
    this.pendingRequests.set(requestId, { cancel: cancelSource.cancel, config, unlinkCaller })
    return requestId
  }

  removeRequest(config: AxiosRequestConfig): void {
    const requestId = config?.__requestId
    if (!requestId) return
    const entry = this.pendingRequests.get(requestId)
    if (!entry || entry.config !== config) return
    entry.unlinkCaller?.()
    this.pendingRequests.delete(requestId)
  }

  cancelRequest(target: string | Partial<AxiosRequestConfig>): void {
    if (typeof target === 'string') {
      this.cancelWhere(entry => entry.config.url === target, 'Request cancelled')
      return
    }
    const wantedMethod = target.method ? String(target.method).toUpperCase() : ''
    const wantedUrl = target.url || ''
    const wantedParams = target.params === undefined ? undefined : stableStringify(target.params)
    const wantedBody = target.data === undefined ? undefined : stableStringify(target.data)
    this.cancelWhere(entry => {
      const cfg = entry.config
      if (wantedMethod && String(cfg.method || 'GET').toUpperCase() !== wantedMethod) return false
      if (wantedUrl && cfg.url !== wantedUrl) return false
      if (wantedParams !== undefined && stableStringify(cfg.params) !== wantedParams) return false
      if (wantedBody !== undefined && stableStringify(cfg.data) !== wantedBody) return false
      return true
    }, 'Request cancelled')
  }

  cancelWhere(predicate: (entry: PendingRequest) => boolean, reason = 'Request cancelled'): number {
    let cancelled = 0
    for (const [key, entry] of [...this.pendingRequests]) {
      if (!predicate(entry)) continue
      entry.unlinkCaller?.()
      entry.cancel(reason)
      this.pendingRequests.delete(key)
      cancelled += 1
    }
    return cancelled
  }

  cancelAll(): void {
    for (const [key, entry] of [...this.pendingRequests]) {
      if (isRetainedAcrossNavigation(entry.config)) continue
      entry.unlinkCaller?.()
      entry.cancel('Page navigated away')
      this.pendingRequests.delete(key)
    }
  }

  async deduplicateRequest<T = unknown>(config: AxiosRequestConfig): Promise<unknown> {
    if (config.method?.toUpperCase() !== 'GET') {
      return axios.request<T>(config)
    }

    const key = this.getKey(config)
    const now = Date.now()

    const cached = this.requestCache.get(key)
    if (cached && now - cached.timestamp < this.CACHE_TTL) {
      return cached.promise
    }

    const promise = axios.request<T>(config)
    this.requestCache.set(key, { promise, timestamp: now })
    promise.catch(() => {
      const current = this.requestCache.get(key)
      if (current && current.promise === promise) this.requestCache.delete(key)
    })

    return promise
  }

  cleanupCache(): void {
    const now = Date.now()
    for (const [key, value] of this.requestCache.entries()) {
      if (now - value.timestamp > this.CACHE_TTL) {
        this.requestCache.delete(key)
      }
    }
  }

  get pendingCount(): number {
    return this.pendingRequests.size
  }
}

export const requestManager = new RequestManager()

export function isSlowNetwork(): boolean {
  const conn = (navigator as Navigator & { connection?: { effectiveType?: string; saveData?: boolean } }).connection
  if (!conn) return false
  
  const slowTypes = ['slow-2g', '2g', '3g']
  return slowTypes.includes(conn.effectiveType) || conn.saveData
}

export function setupRequestInterceptors(instance: AxiosInstance): void {
  instance.interceptors.request.use(config => {
    requestManager.addRequest(config)
    return config
  })

  instance.interceptors.response.use(
    response => {
      requestManager.removeRequest(response.config)
      return response
    },
    error => {
      if (error.config) requestManager.removeRequest(error.config)
      return Promise.reject(error)
    }
  )
}

setInterval(() => {
  requestManager.cleanupCache()
}, 10000)
