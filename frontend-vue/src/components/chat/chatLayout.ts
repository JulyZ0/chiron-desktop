export const CHAT_MAIN_MIN_WIDTH = 560

export const CHAT_AUX_MAX_RATIO = 0.55

export const CHAT_DOCK_MIN_WIDTH = 260

export const CHAT_DOCK_MAX_RATIO = 0.6

export interface DockPaneRequest {
  id: string
  side: 'left' | 'right'
  minWidth?: number
  preferredWidth?: number
  priority?: number
}

export interface DockLayout {
  main: number
  widths: Record<string, number>
  collapsed: string[]
}

export function computeDockLayout(
  containerWidth: number,
  panes: readonly DockPaneRequest[],
  options: {
    mainMin?: number
    maxAuxRatio?: number
    maxDockRatio?: number
  } = {},
): DockLayout {
  const mainMin = options.mainMin ?? CHAT_MAIN_MIN_WIDTH
  const maxAuxRatio = options.maxAuxRatio ?? CHAT_AUX_MAX_RATIO
  const maxDockRatio = options.maxDockRatio ?? CHAT_DOCK_MAX_RATIO
  const container = Math.max(0, Math.floor(containerWidth))
  const auxBudget = Math.max(0, Math.min(container * maxAuxRatio, container - mainMin))
  const perDockBudget = Math.max(0, Math.floor(container * maxDockRatio))

  const ordered = [...panes].sort(
    (a, b) => (a.priority ?? 100) - (b.priority ?? 100) || a.id.localeCompare(b.id),
  )

  const widths: Record<string, number> = {}
  const collapsed: string[] = []
  let used = 0

  for (const pane of ordered) {
    const min = Math.max(1, pane.minWidth ?? CHAT_DOCK_MIN_WIDTH)
    const preferred = Math.max(min, pane.preferredWidth ?? min)
    const available = Math.floor(auxBudget - used)
    if (available < min) {
      collapsed.push(pane.id)
      continue
    }
    const width = Math.min(preferred, perDockBudget, available)
    widths[pane.id] = width
    used += width
  }

  return {
    main: Math.max(0, container - used),
    widths,
    collapsed,
  }
}

export function clampDockWidth(input: {
  next: number
  pane: HTMLElement | null
  minWidth?: number
  maxRatio?: number
  mainMin?: number
}): number {
  const min = input.minWidth ?? CHAT_DOCK_MIN_WIDTH
  const pane = input.pane
  const layout = pane?.closest('.chat-layout') as HTMLElement | null
  const container = layout?.clientWidth ?? pane?.parentElement?.clientWidth ?? 0
  if (!pane || container <= 0) return Math.max(min, Math.round(input.next))

  const main = layout?.querySelector('.chat-main') as HTMLElement | null
  const mainWidth = main?.getBoundingClientRect().width ?? 0
  const paneWidth = pane.getBoundingClientRect().width
  const others = Math.max(0, container - mainWidth - paneWidth)
  const maxByMain = Math.floor(container - others - (input.mainMin ?? CHAT_MAIN_MIN_WIDTH))
  const maxByRatio = Math.floor(container * (input.maxRatio ?? CHAT_DOCK_MAX_RATIO))
  const max = Math.max(min, Math.min(maxByRatio, maxByMain))
  return Math.min(max, Math.max(min, Math.round(input.next)))
}
