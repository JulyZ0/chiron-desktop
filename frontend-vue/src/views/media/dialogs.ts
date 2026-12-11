import type { DangerLevel } from './menuModel'

export interface DeleteScopeDetail {
  selectedCount: number
  folderCount: number
  fileCount: number
  descendantCount: number | null
}

export interface DeleteConfirmText {
  titleKey: string
  messageKey: string
  params: Record<string, number>
  danger: DangerLevel
  requireAcknowledge: boolean
}

export function buildDeleteConfirm(scope: DeleteScopeDetail): DeleteConfirmText {
  const danger: DangerLevel =
    scope.folderCount > 0 || scope.selectedCount > 5 ? 'strong' : 'plain'

  if (danger === 'plain') {
    return {
      titleKey: 'media.delete_confirm_title',
      messageKey: 'media.delete_confirm_plain',
      params: { n: scope.selectedCount },
      danger,
      requireAcknowledge: false,
    }
  }

  if (scope.folderCount > 0 && scope.descendantCount !== null) {
    return {
      titleKey: 'media.delete_confirm_title',
      messageKey: 'media.delete_confirm_strong',
      params: {
        folders: scope.folderCount,
        files: scope.fileCount,
      },
      danger,
      requireAcknowledge: scope.descendantCount >= 50,
    }
  }

  if (scope.folderCount > 0) {
    return {
      titleKey: 'media.delete_confirm_title',
      messageKey: 'media.delete_confirm_strong_unknown',
      params: {},
      danger,
      requireAcknowledge: false,
    }
  }

  return {
    titleKey: 'media.delete_confirm_title',
    messageKey: 'media.delete_confirm_plain',
    params: { n: scope.selectedCount },
    danger,
    requireAcknowledge: false,
  }
}

export interface ConflictRow {
  id: string
  name: string
  choice: 'replace' | 'skip' | 'keep-both'
  previewName: string
}

export interface ConflictDialogText {
  titleKey: string
  messageKey: string
  params: Record<string, number>
  rows: ConflictRow[]
  showApplyAll: boolean
}
