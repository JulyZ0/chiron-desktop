import { ref } from 'vue'

const STORAGE_KEY = 'chiron.memory.project'

function readStored(): string {
  try {
    return (localStorage.getItem(STORAGE_KEY) || '').trim()
  } catch {
    return ''
  }
}

export const currentProject = ref<string>(readStored())

export function setProject(name: string): void {
  const next = (name || '').trim()
  currentProject.value = next
  try {
    if (next) localStorage.setItem(STORAGE_KEY, next)
    else localStorage.removeItem(STORAGE_KEY)
  } catch {
  }
}

export function projectParams(): Record<string, string> {
  return currentProject.value ? { project: currentProject.value } : {}
}
