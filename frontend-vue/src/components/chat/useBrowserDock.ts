import { ref } from 'vue'

const STORAGE_KEY = 'chiron:browser-dock:open'

function readStored(): boolean {
  try {
    return localStorage.getItem(STORAGE_KEY) === '1'
  } catch {
    return false
  }
}

export const browserDockOpen = ref<boolean>(readStored())

export function setBrowserDockOpen(next: boolean): void {
  browserDockOpen.value = next
  try {
    localStorage.setItem(STORAGE_KEY, next ? '1' : '0')
  } catch {
  }
}

export function toggleBrowserDock(): void {
  setBrowserDockOpen(!browserDockOpen.value)
}
