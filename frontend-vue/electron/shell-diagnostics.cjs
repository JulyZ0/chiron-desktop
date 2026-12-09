'use strict'

const GPU_FEATURE_KEYS = [
  'gpu_compositing',
  'gpu_device',
  'rasterization',
  '2d_canvas',
  'canvas_oop_rasterization',
  'multiple_raster_threads',
  'webgl',
  'webgl2',
  'video_decode',
  'video_encode',
  'vulkan',
  'opengl',
]

const MAX_STATUS_LENGTH = 64

const MAX_MEMORY_ROWS = 11

const PROCESS_TYPES = {
  Browser: 'browser',
  Tab: 'renderer',
  GPU: 'gpu',
  Utility: 'utility',
  Zygote: 'utility',
  Sandbox: 'utility',
  PepperPlugin: 'utility',
  NetworkService: 'utility',
}

const kb = value => {
  const n = Number(value)
  if (!Number.isFinite(n) || n <= 0) return 0
  return Math.min(Math.round(n), 2 ** 31 - 1)
}

const status = value => {
  const text = typeof value === 'string' ? value : String(value ?? '')
  return text.slice(0, MAX_STATUS_LENGTH)
}

function graphicsReport({ app, argv, disableGpuEnv } = {}) {
  const features = {}
  let ok = false
  try {
    const raw = app && typeof app.getGPUFeatureStatus === 'function' ? app.getGPUFeatureStatus() : null
    if (raw && typeof raw === 'object') {
      for (const key of GPU_FEATURE_KEYS) {
        if (Object.hasOwn(raw, key)) features[key] = status(raw[key])
      }
      ok = true
    }
  } catch {
  }
  const args = Array.isArray(argv) ? argv : []
  const disabledBy = args.includes('--disable-gpu')
    ? 'flag'
    : String(disableGpuEnv || '') === '1'
      ? 'env'
      : ''
  return { ok, features, disabledBy }
}

function processMemoryRows(metrics) {
  const list = Array.isArray(metrics) ? metrics : []
  return list.slice(0, MAX_MEMORY_ROWS).map(metric => ({
    process: PROCESS_TYPES[status(metric?.type)] || 'utility',
    workingSetKB: kb(metric?.memory?.workingSetSize),
    privateKB: kb(metric?.memory?.privateBytes),
  }))
}

module.exports = {
  GPU_FEATURE_KEYS,
  MAX_STATUS_LENGTH,
  MAX_MEMORY_ROWS,
  PROCESS_TYPES,
  graphicsReport,
  processMemoryRows,
}
