import { t } from '../i18n'

import { ref, type Ref } from 'vue'

export function useCrudResource<T>(initialData: T, loader: () => Promise<T>) {
  const data = ref(initialData) as Ref<T>
  const loading = ref(true)
  const error = ref<string | null>(null)

  async function load(): Promise<void> {
    loading.value = true
    error.value = null
    try {
      data.value = await loader()
    } catch (e) {
      error.value = apiErrorMessage(e, t('errors.failed_to_load'))
    } finally {
      loading.value = false
    }
  }

  return { data, loading, error, load, reload: load }
}

export function apiErrorMessage(error: unknown, fallback: string): string {
  const message = (error as { response?: { data?: { error?: unknown } } })?.response?.data?.error
  return typeof message === 'string' && message ? message : fallback
}
