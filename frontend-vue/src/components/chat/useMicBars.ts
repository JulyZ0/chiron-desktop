import { onBeforeUnmount } from 'vue'

const FFT_SIZE = 512
const SMOOTHING = 0.5
const MIN_DB = -70
const MAX_DB = -10
const NOISE_FLOOR = 0.08
const GAMMA = 0.7
const GAIN = 1.5

export const MIC_BAND_COUNT = 6

export interface MicBars {
  start: (stream?: MediaStream) => Promise<void>
  stop: () => void
}

export function useMicBars(onLevels: (levels: number[]) => void): MicBars {
  let stream: MediaStream | null = null
  let ownsStream = false
  let ctx: AudioContext | null = null
  let analyser: AnalyserNode | null = null
  let data: Uint8Array<ArrayBuffer> | null = null
  let raf = 0

  function tick() {
    if (!analyser || !data) return
    analyser.getByteFrequencyData(data)
    const bands = new Array<number>(MIC_BAND_COUNT).fill(0)
    const per = Math.max(1, Math.floor(data.length / MIC_BAND_COUNT))
    for (let b = 0; b < MIC_BAND_COUNT; b++) {
      let sum = 0
      for (let i = b * per; i < (b + 1) * per; i++) sum += data[i] ?? 0
      const raw = sum / per / 255
      const gated = Math.max(0, raw - NOISE_FLOOR) / (1 - NOISE_FLOOR)
      bands[b] = Math.min(1, Math.pow(gated, GAMMA) * GAIN)
    }
    onLevels(bands)
    raf = requestAnimationFrame(tick)
  }

  async function start(external?: MediaStream) {
    try {
      if (external) {
        stream = external
        ownsStream = false
      } else {
        if (!navigator.mediaDevices?.getUserMedia) return
        stream = await navigator.mediaDevices.getUserMedia({ audio: true })
        ownsStream = true
      }
      const Ctor = window.AudioContext ?? (window as unknown as { webkitAudioContext?: typeof AudioContext }).webkitAudioContext
      if (!Ctor) {
        if (ownsStream) stop()
        else stream = null
        return
      }
      ctx = new Ctor()
      analyser = ctx.createAnalyser()
      analyser.fftSize = FFT_SIZE
      analyser.smoothingTimeConstant = SMOOTHING
      analyser.minDecibels = MIN_DB
      analyser.maxDecibels = MAX_DB
      ctx.createMediaStreamSource(stream).connect(analyser)
      data = new Uint8Array(analyser.frequencyBinCount)
      raf = requestAnimationFrame(tick)
    } catch {
      if (ownsStream) stop()
      else stream = null
    }
  }

  function stop() {
    if (raf) cancelAnimationFrame(raf)
    raf = 0
    analyser = null
    data = null
    if (ownsStream) stream?.getTracks().forEach(track => track.stop())
    stream = null
    ownsStream = false
    if (ctx) {
      void ctx.close().catch(() => { })
      ctx = null
    }
    onLevels(new Array<number>(MIC_BAND_COUNT).fill(0))
  }

  onBeforeUnmount(stop)
  return { start, stop }
}
