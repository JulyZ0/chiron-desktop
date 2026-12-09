import { ref } from 'vue'
import { useI18n } from 'vue-i18n'

export interface PendingApproval {
  id: string
  toolName: string
  arguments: string
  expiresAt?: number
  sessionId?: string
}

export interface ApprovalEditState {
  open: boolean
  text: string
  error: string
}

export interface ApprovalEditDeps {
  resolveApproval: (a: PendingApproval, approved: boolean, editedArguments?: string) => Promise<unknown>
}

export function useApprovalEdit(deps: ApprovalEditDeps) {
  const { t } = useI18n()
  const { resolveApproval } = deps

  const approvalEdits = ref<Record<string, ApprovalEditState>>({})

  function approvalEdit(a: PendingApproval): ApprovalEditState | undefined {
    return approvalEdits.value[a.id]
  }

  function prettyArguments(raw: string): string {
    const text = (raw || '').trim()
    if (!text) return ''
    try {
      return JSON.stringify(JSON.parse(text), null, 2)
    } catch {
      return text
    }
  }

  function validateApprovalArgs(text: string): string {
    let parsed: unknown
    try {
      parsed = JSON.parse(text.trim())
    } catch {
      return t('errors.approval_edit_invalid_json')
    }
    if (parsed === null || typeof parsed !== 'object' || Array.isArray(parsed)) {
      return t('errors.approval_edit_must_be_json_object')
    }
    return ''
  }

  function toggleApprovalEdit(a: PendingApproval) {
    const cur = approvalEdits.value[a.id]
    if (cur?.open) {
      approvalEdits.value = {
        ...approvalEdits.value,
        [a.id]: { open: false, text: cur.text, error: '' },
      }
      return
    }
    const text = cur?.text || prettyArguments(a.arguments)
    approvalEdits.value = {
      ...approvalEdits.value,
      [a.id]: { open: true, text, error: validateApprovalArgs(text) },
    }
  }

  function onApprovalEditInput(a: PendingApproval, text: string) {
    approvalEdits.value = {
      ...approvalEdits.value,
      [a.id]: { open: true, text, error: validateApprovalArgs(text) },
    }
  }

  function clearApprovalEdit(id: string) {
    if (!approvalEdits.value[id]) return
    const next = { ...approvalEdits.value }
    delete next[id]
    approvalEdits.value = next
  }

  async function submitApprovalEdit(a: PendingApproval) {
    const text = approvalEdits.value[a.id]?.text || ''
    const error = validateApprovalArgs(text)
    if (error) {
      approvalEdits.value = {
        ...approvalEdits.value,
        [a.id]: { open: true, text, error },
      }
      return
    }
    await resolveApproval(a, true, JSON.stringify(JSON.parse(text.trim())))
  }

  return {
    approvalEdit,
    toggleApprovalEdit,
    onApprovalEditInput,
    clearApprovalEdit,
    submitApprovalEdit,
  }
}
