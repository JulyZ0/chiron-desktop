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

export function resolveLayout(width: number): LayoutResolution {
  const w = normalizeWidth(width)
  const drawer = w <= LAYOUT_BREAKPOINTS.sidebarDrawer
  return {
    width: w,
    phone: w <= LAYOUT_BREAKPOINTS.mobile,
    compact: w <= LAYOUT_BREAKPOINTS.compact,
    drawer,
    collapseSidebar: drawer,
    workbenchDefaultOpen: w >= LAYOUT_BREAKPOINTS.workbenchWide,
  }
}

export function narrowSidebarQuery(): string {
  return `(max-width: ${LAYOUT_BREAKPOINTS.sidebarDrawer}px)`
}

export function workbenchWideQuery(): string {
  return `(min-width: ${LAYOUT_BREAKPOINTS.workbenchWide}px)`
}

export function splitPaneMaxWidth(containerWidth: number): number {
  const w = normalizeWidth(containerWidth)
  return Math.max(PANEL_WIDTHS.splitPaneMin, Math.round(w * PANEL_WIDTHS.splitPaneMaxRatio))
}

export function sidePanelWidth(containerWidth: number): number {
  return Math.min(PANEL_WIDTHS.sidePanelMax, normalizeWidth(containerWidth))
}
