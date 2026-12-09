export type MenuAction =
  | 'open'
  | 'copy'
  | 'cut'
  | 'paste'
  | 'delete'
  | 'rename'
  | 'refresh'
  | 'properties'
  | 'new-folder'
  | 'upload'
  | 'select-all'

export interface MenuContext {
  selectedCount: number
  hasFolder: boolean
  hasFile: boolean
  clipboard: { count: number; mode: 'copy' | 'cut' | null }
  copySupported: boolean
  moveSupported: boolean
}

export interface MenuEntry {
  action: MenuAction
  disabledReason: string
  visible: boolean
}

export type MenuModel = MenuEntry[]

export const REASON = {
  needOne: 'media.menu_need_one',
  needSelection: 'media.menu_need_selection',
  clipboardEmpty: 'media.menu_clipboard_empty',
  copyUnavailable: 'media.menu_copy_unavailable',
  moveUnavailable: 'media.menu_move_unavailable',
  pasteUnavailable: 'media.menu_paste_unavailable',
  mixedSelection: 'media.menu_mixed_selection',
} as const

function pasteUnavailableReason(ctx: MenuContext): string {
  if (ctx.clipboard.mode === 'cut') {
    return ctx.moveSupported ? '' : REASON.moveUnavailable
  }
  return ctx.copySupported ? '' : REASON.copyUnavailable
}

export function buildMenuModel(ctx: MenuContext): MenuModel {
  const one = ctx.selectedCount === 1
  const any = ctx.selectedCount > 0

  const clipboardReady = ctx.clipboard.count > 0

  return [
    {
      action: 'open',
      visible: any,
      disabledReason: !one
        ? (ctx.selectedCount === 0 ? REASON.needSelection : REASON.needOne)
        : '',
    },
    {
      action: 'copy',
      visible: any,
      disabledReason: !any
        ? REASON.needSelection
        : (!ctx.copySupported ? REASON.copyUnavailable : ''),
    },
    {
      action: 'cut',
      visible: any,
      disabledReason: !any
        ? REASON.needSelection
        : (!ctx.moveSupported ? REASON.moveUnavailable : ''),
    },
    {
      action: 'paste',
      visible: true,
      disabledReason: !clipboardReady
        ? REASON.clipboardEmpty
        : (pasteUnavailableReason(ctx)),
    },
    {
      action: 'rename',
      visible: any,
      disabledReason: !one
        ? (ctx.selectedCount === 0 ? REASON.needSelection : REASON.needOne)
        : '',
    },
    {
      action: 'delete',
      visible: any,
      disabledReason: !any ? REASON.needSelection : '',
    },
    {
      action: 'refresh',
      visible: true,
      disabledReason: '',
    },
    {
      action: 'properties',
      visible: any,
      disabledReason: !one
        ? (ctx.selectedCount === 0 ? REASON.needSelection : REASON.needOne)
        : '',
    },
    {
      action: 'new-folder',
      visible: true,
      disabledReason: '',
    },
    {
      action: 'upload',
      visible: true,
      disabledReason: '',
    },
    {
      action: 'select-all',
      visible: true,
      disabledReason: '',
    },
  ]
}

export function entryOf(model: MenuModel, action: MenuAction): MenuEntry | undefined {
  return model.find((entry) => entry.action === action)
}

export function canRun(model: MenuModel, action: MenuAction): boolean {
  const entry = entryOf(model, action)
  return !!entry && entry.visible && entry.disabledReason === ''
}

export type DangerLevel = 'plain' | 'strong'

export interface DeleteScope {
  selectedCount: number
  hasFolder: boolean
  descendantCount: number | null
}

export function deleteDanger(scope: DeleteScope): DangerLevel {
  if (scope.hasFolder) return 'strong'
  if (scope.selectedCount > 5) return 'strong'
  return 'plain'
}


export const LABEL_KEYS: Record<MenuAction, string> = {
  open: 'media.menu_open',
  copy: 'common.copy',
  cut: 'media.menu_cut',
  paste: 'media.menu_paste',
  delete: 'common.delete',
  rename: 'common.rename',
  refresh: 'common.refresh',
  properties: 'media.menu_properties',
  'new-folder': 'media.menu_new_folder',
  upload: 'media.menu_upload',
  'select-all': 'common.select_all',
}

export const SHORTCUTS: Partial<Record<MenuAction, string>> = {
  copy: 'Ctrl+C',
  cut: 'Ctrl+X',
  paste: 'Ctrl+V',
  delete: 'Delete',
  rename: 'F2',
  refresh: 'F5',
  properties: 'Alt+Enter',
  'select-all': 'Ctrl+A',
}

export const MENU_GROUPS: readonly (readonly MenuAction[])[] = [
  ['open'],
  ['copy', 'cut', 'paste'],
  ['rename', 'delete'],
  ['refresh', 'properties'],
  ['new-folder', 'upload', 'select-all'],
]

export interface MenuDescriptor {
  action: MenuAction
  labelKey: string
  shortcut: string
  disabled: boolean
  reasonKey: string
  dividerBefore: boolean
}

export function buildMenuDescriptors(model: MenuModel): MenuDescriptor[] {
  const out: MenuDescriptor[] = []
  let first = true
  for (const group of MENU_GROUPS) {
    const rendered: MenuDescriptor[] = []
    for (const action of group) {
      const entry = entryOf(model, action)
      if (!entry || !entry.visible) continue
      rendered.push({
        action,
        labelKey: LABEL_KEYS[action],
        shortcut: SHORTCUTS[action] ?? '',
        disabled: entry.disabledReason !== '',
        reasonKey: entry.disabledReason,
        dividerBefore: false,
      })
    }
    if (rendered.length === 0) continue
    if (!first) rendered[0]!.dividerBefore = true
    first = false
    out.push(...rendered)
  }
  return out
}
