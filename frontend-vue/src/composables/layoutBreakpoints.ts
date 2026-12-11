export const LAYOUT_BREAKPOINTS = {
  mobile: 576,
  compact: 768,
  sidebarDrawer: 1024,
  workbenchWide: 1280,
} as const

export const PANEL_WIDTHS = {
  splitPaneMin: 260,
  splitPaneMaxRatio: 0.6,
  sidePanelMax: 420,
} as const

function normalizeWidth(width: number): number {
  return Number.isFinite(width) && width > 0 ? width : 0
}

export interface LayoutResolution {
  width: number
  phone: boolean
  compact: boolean
  drawer: boolean
  collapseSidebar: boolean
  workbenchDefaultOpen: boolean
}

export function narrowSidebarQuery(): string {
  return `(max-width: ${LAYOUT_BREAKPOINTS.sidebarDrawer}px)`
}

export function workbenchWideQuery(): string {
  return `(min-width: ${LAYOUT_BREAKPOINTS.workbenchWide}px)`
}
