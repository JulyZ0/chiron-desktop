import { ref, onUnmounted, getCurrentInstance } from 'vue'

export function useSmsCountdown(initialSeconds = 60) {
  const remaining = ref(0)
  let timer: ReturnType<typeof setInterval> | null = null

  function stop() {
    if (timer !== null) {
      clearInterval(timer)
      timer = null
    }
  }

  function start(seconds?: number) {
    const total = seconds ?? initialSeconds
    if (total <= 0) return
    stop()
    remaining.value = total
    timer = setInterval(() => {
      remaining.value--
      if (remaining.value <= 0) {
        remaining.value = 0
        stop()
      }
    }, 1000)
  }

  if (getCurrentInstance()) {
    onUnmounted(stop)
  }

  return { remaining, start, stop }
}
