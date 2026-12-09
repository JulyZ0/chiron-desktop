import type { Ref } from 'vue'
import { useI18n } from 'vue-i18n'

import { recoverSession } from '../api'
import type { ChatItem } from '../components/chat/chat-types'
import { describeApiError } from '../utils/apiError'
import { notify } from '../utils/notify'

export interface MessageFailureDeps {
  items: Ref<ChatItem[]>
  activeSessionId: Ref<string>
}

export interface FailureMeta {
  code?: string
  retryAfterSec?: number
  retryable?: boolean
  reason?: string
}

export function useMessageFailure(deps: MessageFailureDeps) {
  const { t } = useI18n()
  const { items, activeSessionId } = deps

  function markMessageFailed(
    itemId: string | undefined,
    errorMsg: string,
    meta?: FailureMeta,
  ) {
    if (!itemId) return
    const it = items.value.find(i => i.id === itemId)
    if (it && it.kind === 'text') {
      it.error = true
      it.errorMsg = errorMsg
      it.errorCode = meta?.code
      it.errorRetryAfterSec = meta?.retryAfterSec
      it.errorRetryable = meta?.retryable
      it.errorReason = meta?.reason
    }
  }

  function describeFailureMeta(e: unknown): FailureMeta {
    const data = (
      e as {
        response?: {
          data?: {
            code?: string
            retryable?: boolean
            params?: { retry_after_seconds?: number; reason?: string }
          }
        }
      }
    )?.response?.data
    if (!data) return {}
    const sec = data.params?.retry_after_seconds
    const reason = data.params?.reason
    return {
      code: typeof data.code === 'string' ? data.code : undefined,
      retryAfterSec: typeof sec === 'number' ? sec : undefined,
      retryable: typeof data.retryable === 'boolean' ? data.retryable : undefined,
      reason: typeof reason === 'string' ? reason : undefined,
    }
  }

  async function repairSession(itemId: string) {
    const target = activeSessionId.value
    if (!target) return
    try {
      await recoverSession(target)
      const it = items.value.find(i => i.id === itemId)
      if (it && it.kind === 'text') {
        it.error = false
        it.errorMsg = undefined
        it.errorCode = undefined
        it.errorRetryAfterSec = undefined
      }
      notify.success(t('errors.session_repaired'))
    } catch (e) {
      const meta = describeFailureMeta(e)
      const min = meta.retryAfterSec ? Math.max(1, Math.ceil(meta.retryAfterSec / 60)) : 0
      if (min) {
        notify.warning(`${t('errors.session_busy')} ${t('errors.session_busy_auto_recover', { n: min })}`)
      } else {
        notify.error(describeApiError(e))
      }
    }
  }

  return { markMessageFailed, describeFailureMeta, repairSession }
}
