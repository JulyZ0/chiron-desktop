import { defineStore } from 'pinia'
import { computed, ref, watch } from 'vue'

import type { ChatSession } from '../components/chat/chat-types'
import { describeApiError } from '../utils/apiError'

export interface ActiveProject {
  id: string
  name: string
}

export const useChatSessionStore = defineStore('chatSession', () => {
  const sessions = ref<ChatSession[]>([])
  const activeSessionId = ref('')
  const activeProject = ref<ActiveProject | null>(null)
  const activeProjectError = ref('')
  const activeProjectResolved = ref(true)

  const activeSession = computed(
    () => sessions.value.find(s => s.id === activeSessionId.value) || null,
  )

  async function refreshActiveProject(): Promise<void> {
    const sid = activeSessionId.value
    activeProject.value = null
    activeProjectError.value = ''
    activeProjectResolved.value = false
    if (!sid) {
      activeProjectResolved.value = true
      return
    }
    try {
      const { sessionProject } = await import('../views/sessionmap/projectsApi')
      const project = await sessionProject(sid)
      if (activeSessionId.value !== sid) return
      activeProject.value =
        project && project.root_path
          ? { id: project.id, name: project.name || project.root_path }
          : null
      activeProjectResolved.value = true
    } catch (e) {
      if (activeSessionId.value !== sid) return
      activeProjectError.value = describeApiError(e)
      activeProjectResolved.value = true
    }
  }

  watch(activeSessionId, () => { void refreshActiveProject() })

  return {
    sessions,
    activeSessionId,
    activeProject,
    activeProjectError,
    activeProjectResolved,
    activeSession,
    refreshActiveProject,
  }
})
