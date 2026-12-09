import { canRun, type MenuAction, type MenuModel } from './menuModel'

export type ShortcutResult =
  | { kind: 'action'; action: MenuAction }
  | { kind: 'blocked'; action: MenuAction }
  | { kind: 'escape' }
  | { kind: 'none' }

export interface ShortcutContext {
  inEditable: boolean
  modalOpen: boolean
  model: MenuModel
  hasSelection: boolean
}

export function isEditableTarget(target: {
  tagName?: string
  isContentEditable?: boolean
  getAttribute?: (name: string) => string | null
} | null): boolean {
  if (!target) return false
  if (target.isContentEditable) return true
  const tag = (target.tagName || '').toUpperCase()
  if (tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT') return true
  return target.getAttribute?.('role') === 'textbox'
}

export interface KeyEventLike {
  key: string
  ctrlKey?: boolean
  metaKey?: boolean
  shiftKey?: boolean
  altKey?: boolean
}

export function resolveShortcut(
  event: KeyEventLike,
  ctx: ShortcutContext,
): ShortcutResult {
  if (ctx.modalOpen) return { kind: 'none' }

  const key = event.key
  const isEscape = key === 'Escape'

  if (ctx.inEditable && !isEscape) return { kind: 'none' }

  if (isEscape) {
    return ctx.hasSelection ? { kind: 'escape' } : { kind: 'none' }
  }

  const action = matchAction(event)
  if (!action) return { kind: 'none' }
  return canRun(ctx.model, action)
    ? { kind: 'action', action }
    :
      { kind: 'blocked', action }
}

function matchAction(event: KeyEventLike): MenuAction | null {
  const add = !!(event.ctrlKey || event.metaKey)
  const shift = !!event.shiftKey
  const alt = !!event.altKey
  const key = event.key

  if (alt && key === 'Enter') {
    return !add && !shift ? 'properties' : null
  }
  if (alt) return null

  if (add) {
    if (shift) return null
    switch (key.toLowerCase()) {
      case 'a': return 'select-all'
      case 'c': return 'copy'
      case 'x': return 'cut'
      case 'v': return 'paste'
      default: return null
    }
  }

  if (shift) return null

  switch (key) {
    case 'F2': return 'rename'
    case 'Delete': return 'delete'
    case 'F5': return 'refresh'
    default: return null
  }
}

export function shouldPreventDefault(result: ShortcutResult): boolean {
  return result.kind === 'action' || result.kind === 'blocked' || result.kind === 'escape'
}
