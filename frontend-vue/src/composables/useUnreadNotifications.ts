import { getCurrentInstance, onUnmounted, ref } from 'vue'
import { fetchUnreadCount } from '../api/notifications'
import { desktopHost } from '../stores/device'
import { i18n } from '../i18n'

export const UNREAD_POLL_MS = 30_000

export const NOTIFICATIONS_CHANGED_EVENT = 'chiron:notifications-changed'

export function announceNotificationsChanged(): void {
  window.dispatchEvent(new Event(NOTIFICATIONS_CHANGED_EVENT))
}

export function useUnreadNotifications() {
  const unread = ref(0)
  let timer: ReturnType<typeof setInterval> | null = null
  let inFlight = false
  let active = false
  let lastCount: number | null = null

  function pushToTray(count: number): void {
    desktopHost()?.setTrayUnread?.(count)
  }

  async function refresh(): Promise<void> {
    if (!active || inFlight) return
    inFlight = true
    try {
      const next = await fetchUnreadCount()
      const prev = lastCount
      lastCount = next
      unread.value = next
      pushToTray(next)
      if (prev !== null && next > prev && document.hidden) {
        desktopHost()?.notifyNative?.({
          title: 'Chiron',
          body: i18n.global.t('notifications.native_body', { n: next - prev }),
        })
      }
    } catch {
    } finally {
      inFlight = false
    }
  }

  function onVisible(): void {
    if (document.visibilityState === 'visible') void refresh()
  }

  function onChanged(): void {
    void refresh()
  }

  function start(): void {
    if (timer) return
    active = true
    void refresh()
    timer = setInterval(() => {
      void refresh()
    }, UNREAD_POLL_MS)
    document.addEventListener('visibilitychange', onVisible)
    window.addEventListener('online', onVisible)
    window.addEventListener(NOTIFICATIONS_CHANGED_EVENT, onChanged)
  }

  function stop(): void {
    active = false
    lastCount = null
    if (timer) {
      clearInterval(timer)
      timer = null
    }
    document.removeEventListener('visibilitychange', onVisible)
    window.removeEventListener('online', onVisible)
    window.removeEventListener(NOTIFICATIONS_CHANGED_EVENT, onChanged)
    pushToTray(0)
  }

  if (getCurrentInstance()) onUnmounted(stop)

  return { unread, refresh, start, stop }
}
