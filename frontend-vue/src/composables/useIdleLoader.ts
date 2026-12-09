import { ref } from 'vue'

interface UseIdleLoaderOptions {
  timeout?: number
  priority?: 'high' | 'low'
}

export function useIdleLoader(options: UseIdleLoaderOptions = {}) {
  const {
    timeout = 2000,
    priority = 'high',
  } = options

  const ready = ref(false)
  const loading = ref(false)
  const error = ref<Error | null>(null)

  const executeWhenIdle = (task: () => Promise<void>) => {
    if (loading.value) return
    
    loading.value = true
    error.value = null

    const runTask = async (deadline?: IdleDeadline) => {
      try {
        if (deadline && !deadline.didTimeout) {
          await task()
        } else {
          await task()
        }
        ready.value = true
      } catch (e) {
        error.value = e as Error
        console.error('[useIdleLoader] Task failed:', e)
      } finally {
        loading.value = false
      }
    }

    if ('requestIdleCallback' in window) {
      requestIdleCallback(deadline => runTask(deadline), { 
        timeout: priority === 'high' ? timeout : timeout * 2 
      })
    } else {
      setTimeout(() => runTask(), priority === 'high' ? 100 : 500)
    }
  }

  const executeMultiple = (tasks: Array<() => Promise<void>>) => {
    tasks.forEach((task, index) => {
      setTimeout(() => executeWhenIdle(task), index * 100)
    })
  }

  const reset = () => {
    ready.value = false
    loading.value = false
    error.value = null
  }

  return {
    ready,
    loading,
    error,
    executeWhenIdle,
    executeMultiple,
    reset,
  }
}