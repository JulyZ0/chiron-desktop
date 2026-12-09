/// <reference types="vite/client" />

interface ImportMetaEnv {
  readonly VITE_DEV_AUTH_BYPASS?: string
  readonly VITE_DEV_AUTH_EMAIL?: string
  readonly VITE_DEV_AUTH_PASSWORD?: string
}

interface Window {
  __ChironPerf?: {
    mark: (name: string) => void
    measure: (name: string, startMark: string, endMark: string) => number | null
    getReport: () => {
      lcp: number | null
      fid: number | null
      cls: number | null
      fcp: number | null
      ttfb: number | null
      firstRenderMs: number
    }
  }
}

interface Navigator {
  connection?: {
    effectiveType: string
    downlink: number
    saveData: boolean
    rtt: number
    type: string
  }
}

interface Performance {
  memory?: {
    usedJSHeapSize: number
    totalJSHeapSize: number
    jsHeapSizeLimit: number
  }
}