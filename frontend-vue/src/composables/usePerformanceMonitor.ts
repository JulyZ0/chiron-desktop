import { ref, computed } from 'vue'

export interface PerfData {
  lcp: number | null
  fid: number | null
  cls: number | null
  fcp: number | null
  ttfb: number | null
  firstRenderMs: number
}

interface ExtendedPerformanceEntry {
  processingStart?: number
  startTime: number
  hadRecentInput?: boolean
  value?: number
  responseStart?: number
  attribution?: unknown
  name: string
  entryType: string
  duration?: number
}

export function usePerformanceMonitor() {
  const perfData = ref<PerfData>({
    lcp: null,
    fid: null,
    cls: null,
    fcp: null,
    ttfb: null,
    firstRenderMs: 0,
  })

  const networkStatus = computed(() => {
    if (!navigator.onLine) return 'offline'
    const conn = (navigator as Navigator & { connection?: { effectiveType?: string } }).connection
    return conn?.effectiveType ?? 'unknown'
  })

  const memoryStatus = computed(() => {
    if (!('performance' in window) || !('memory' in performance)) return null
    const mem = (performance as Performance & {
      memory?: { usedJSHeapSize: number; totalJSHeapSize: number; jsHeapSizeLimit: number }
    }).memory
    if (!mem) return null
    return {
      usedJSHeapSize: mem.usedJSHeapSize,
      totalJSHeapSize: mem.totalJSHeapSize,
      jsHeapSizeLimit: mem.jsHeapSizeLimit,
      usagePercent: Math.round((mem.usedJSHeapSize / mem.jsHeapSizeLimit) * 100),
    }
  })

  const initMonitor = () => {
    const start = performance.now()
    const observer = new PerformanceObserver(list => {
      for (const entry of list.getEntries()) {
        if (entry.name === 'vue-first-render') {
          perfData.value.firstRenderMs = Math.round(entry.duration)
          performance.clearMarks('vue-first-render')
          observer.disconnect()
        }
      }
    })
    try {
      observer.observe({ entryTypes: ['mark'] })
    } catch {
    }

    try {
      new PerformanceObserver(list => {
        const entries = list.getEntries()
        if (entries.length > 0) {
          perfData.value.lcp = Math.round(entries[entries.length - 1].startTime)
        }
      }).observe({ type: 'largest-contentful-paint', buffered: true })
    } catch { }

    try {
      new PerformanceObserver(list => {
        for (const entry of list.getEntries() as ExtendedPerformanceEntry[]) {
          const value = Math.round((entry.processingStart ?? 0) - (entry.startTime ?? 0))
          if (perfData.value.fid === null || value < perfData.value.fid) {
            perfData.value.fid = value
          }
        }
      }).observe({ type: 'first-input', buffered: true })
    } catch { }

    let clsValue = 0
    try {
      new PerformanceObserver(list => {
        for (const entry of list.getEntries() as ExtendedPerformanceEntry[]) {
          if (!entry.hadRecentInput) {
            clsValue += (entry.value ?? 0)
            perfData.value.cls = clsValue
          }
        }
      }).observe({ type: 'layout-shift', buffered: true })
    } catch { }

    try {
      new PerformanceObserver(list => {
        for (const entry of list.getEntries()) {
          if (entry.entryType === 'paint' && entry.name === 'first-contentful-paint') {
            perfData.value.fcp = Math.round(entry.startTime)
          }
        }
      }).observe({ type: 'paint', buffered: true })
    } catch { }

    try {
      new PerformanceObserver(list => {
        for (const entry of list.getEntries() as ExtendedPerformanceEntry[]) {
          if (entry.entryType === 'navigation') {
            perfData.value.ttfb = Math.round(entry.responseStart ?? 0)
          }
        }
      }).observe({ type: 'navigation', buffered: true })
    } catch { }

    if (import.meta.env.DEV) {
      try {
        new PerformanceObserver(list => {
          for (const entry of list.getEntries() as ExtendedPerformanceEntry[]) {
            console.warn(
              `[Performance] Long task detected: ${Math.round(entry.duration ?? 0)}ms`,
              entry.attribution
            )
          }
        }).observe({ type: 'longtask', buffered: true })
      } catch { }
    }

    const onOnline = () => console.log('[Performance] Network: online')
    const onOffline = () => console.warn('[Performance] Network: offline')
    window.addEventListener('online', onOnline)
    window.addEventListener('offline', onOffline)
  }

  const mark = (name: string) => {
    performance.mark(name)
  }

  const measure = (name: string, startMark: string, endMark: string) => {
    try {
      performance.measure(name, startMark, endMark)
      return performance.getEntriesByName(name)[0]?.duration ?? null
    } catch {
      return null
    }
  }

  const getReport = (): PerfData => {
    return { ...perfData.value }
  }

  return {
    perfData,
    networkStatus,
    memoryStatus,
    initMonitor,
    mark,
    measure,
    getReport,
  }
}