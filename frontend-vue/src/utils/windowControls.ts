// 自绘标题栏的窗口控制与「拖动面」判定。
//
// 为什么单独抽一个文件：自绘顶栏被切成两段 DOM —— AppLayout 里的 .topbar（图标 +
// 菜单 + 工作台坞）与 shell/TitleBar.vue 里的 .titlebar（右侧窗口按钮）。两段都要
// 响应「双击最大化」，也都要判断「这次点击落在可拖面上还是落在按钮上」。两处各写
// 一份必然分叉，所以收在这里。
//
// 全部走 window.chironDesktop 的现有绑定（see stores/device.ts 的 WindowTitleBarApi）：
// 没有新通道，也没有直接摸 Wails runtime。

import { desktopHost, type TitleBarMode, type WindowState } from '../stores/device'

export type { TitleBarMode, WindowState }

/** 当前标题栏模式。native = 系统标题栏，此时自绘控件不该出现。 */
export function titleBarMode(): TitleBarMode {
  return desktopHost()?.titleBar?.mode ?? 'native'
}

/** 是否采用自绘标题栏（custom / inset）。 */
export function isCustomTitleBar(): boolean {
  const mode = titleBarMode()
  return mode === 'custom' || mode === 'inset'
}

/** 系统标题栏模式下不该拦截的双击：交给窗口管理器。 */
export function toggleMaximize(): Promise<WindowState | null> {
  const api = desktopHost()?.titleBar
  if (!api) return Promise.resolve(null)
  return api.toggleMaximize().catch(() => null)
}

export function minimizeWindow(): void {
  void desktopHost()?.titleBar?.minimize?.()?.catch?.(() => {})
}

export function closeWindow(): void {
  void desktopHost()?.titleBar?.close?.()?.catch?.(() => {})
}

/**
 * 双击位置是否是「可拖动的空档」。
 *
 * 自绘顶栏上并排放着按钮、菜单、账户浮标，双击它们应该是「点两下按钮」，不是
 * 「最大化窗口」。这里从事件目标往上找，撞到任何交互元素就判否；只到边界元素为
 * 止，避免把整页里更深处的按钮也算进来。
 */
const INTERACTIVE_SELECTOR = [
  'button',
  'a[href]',
  'input',
  'select',
  'textarea',
  '[role="menuitem"]',
  '[role="button"]',
  '[role="menu"]',
  '[contenteditable="true"]',
].join(',')

export function isDragSurface(target: EventTarget | null, boundary: Element | null): boolean {
  if (!(target instanceof Element)) return false
  if (target.closest(INTERACTIVE_SELECTOR)) return false
  if (boundary && !boundary.contains(target)) return false
  return true
}

/**
 * 把「双击顶栏」接到最大化/还原。
 *
 * 返回卸载函数，方便在 onBeforeUnmount 里摘掉：自绘顶栏在 native 模式下会整段
 * 消失，留着的监听会指向已经不存在的节点。
 */
export function onTitleBarDoubleClick(
  element: HTMLElement | null,
  handler: () => void = () => void toggleMaximize(),
): () => void {
  if (!element) return () => {}
  const listener = (event: MouseEvent) => {
    if (event.button !== 0) return
    if (!isDragSurface(event.target, element)) return
    handler()
  }
  element.addEventListener('dblclick', listener)
  return () => element.removeEventListener('dblclick', listener)
}
