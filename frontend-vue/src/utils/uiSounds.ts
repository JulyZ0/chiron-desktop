import { ref } from 'vue'

const STORAGE_KEY = 'chiron:ui-sounds:v1'
const MASTER_GAIN = 0.05
const ATTACK = 0.008

export type UiSound = 'voice-enter' | 'voice-exit' | 'tool-pending' | 'disconnected'

interface Tone {
  freq: number
  at: number
  dur: number
}

const RECIPES: Record<UiSound, Tone[]> = {
  'voice-enter': [{ freq: 660, at: 0, dur: 0.07 }, { freq: 880, at: 0.06, dur: 0.08 }],
  'voice-exit': [{ freq: 880, at: 0, dur: 0.07 }, { freq: 660, at: 0.06, dur: 0.09 }],
  'tool-pending': [{ freq: 880, at: 0, dur: 0.06 }, { freq: 1174.7, at: 0.085, dur: 0.1 }],
  disconnected: [{ freq: 330, at: 0, dur: 0.1 }, { freq: 196, at: 0.1, dur: 0.22 }],
}

function readEnabled(): boolean {
  try {
    return localStorage.getItem(STORAGE_KEY) === '1'
  } catch {
    return false
  }
}

export const soundsEnabled = ref(readEnabled())

export function setSoundsEnabled(value: boolean): void {
  soundsEnabled.value = value
  try {
    if (value) localStorage.setItem(STORAGE_KEY, '1')
    else localStorage.removeItem(STORAGE_KEY)
  } catch { }
}

let ctx: AudioContext | null = null

function audio(): AudioContext | null {
  if (typeof window === 'undefined') return null
  const Ctor = window.AudioContext
    ?? (window as unknown as { webkitAudioContext?: typeof AudioContext }).webkitAudioContext
  if (!Ctor) return null
  if (!ctx) {
    try {
      ctx = new Ctor()
    } catch {
      return null
    }
  }
  if (ctx.state === 'suspended') void ctx.resume()
  return ctx
}

export function playUiSound(kind: UiSound): void {
  if (!soundsEnabled.value) return
  const ac = audio()
  if (!ac) return
  const base = ac.currentTime
  for (const tone of RECIPES[kind]) {
    const osc = ac.createOscillator()
    const gain = ac.createGain()
    osc.type = 'sine'
    const start = base + tone.at
    const end = start + tone.dur
    osc.frequency.setValueAtTime(tone.freq, start)
    gain.gain.setValueAtTime(0.0001, start)
    gain.gain.exponentialRampToValueAtTime(MASTER_GAIN, start + ATTACK)
    gain.gain.exponentialRampToValueAtTime(0.0001, end)
    osc.connect(gain).connect(ac.destination)
    osc.start(start)
    osc.stop(end + 0.01)
  }
}
