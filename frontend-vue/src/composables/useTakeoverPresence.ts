import { onMounted, onUnmounted } from 'vue'
import { reportPresence } from '../api'

const HEARTBEAT_MS = 30_000
const INTERACTION_THROTTLE_MS = 5_000
const ACTIVITY_EVENTS = ['keydown', 'pointerdown', 'wheel'] as const

export function useTakeoverPresence() {
  let heartbeatTimer: ReturnType<typeof setInterval> | null = null
  let lastSentAt = 0

  function beat() {
    lastSentAt = Date.now()
    void reportPresence()
  }

  function onActivity() {
    if (Date.now() - lastSentAt < INTERACTION_THROTTLE_MS) return
    beat()
  }

  function onVisible() {
    if (document.visibilityState === 'visible') beat()
  }

  onMounted(() => {
    beat()
    heartbeatTimer = setInterval(beat, HEARTBEAT_MS)
    for (const evt of ACTIVITY_EVENTS) {
      window.addEventListener(evt, onActivity, { passive: true })
    }
    document.addEventListener('visibilitychange', onVisible)
  })

  onUnmounted(() => {
    if (heartbeatTimer) clearInterval(heartbeatTimer)
    heartbeatTimer = null
    for (const evt of ACTIVITY_EVENTS) {
      window.removeEventListener(evt, onActivity)
    }
    document.removeEventListener('visibilitychange', onVisible)
  })
}
