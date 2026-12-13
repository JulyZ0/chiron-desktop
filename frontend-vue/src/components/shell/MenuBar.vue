<script setup lang="ts">
// 自绘菜单栏：应用图标 + 名称 + 文件/编辑/视图/帮助。
//
// 为什么要它：Wails 在 frameless 下不挂原生菜单栏（窗口选项里也显式
// DisableMenu），而 Windows 的 native 模式下菜单是系统画的一条灰带，和应用的
// 设计语言对不上。这里用 DOM 画一条同高度的菜单带，挂在 AppLayout 的 .topbar 里，
// 由 AppLayout 负责拖拽区与窗口按钮，本组件只负责「图标 + 名称 + 菜单」。
//
// 几个硬约束，改之前先看：
//   1) 拖动：Wails v3 的拖拽是 `--wails-draggable: drag` 的**计算样式**判定
//      （internal/runtime/desktop/@wailsio/runtime/src/drag.ts），自定义属性会继承，
//      所以整条菜单栏必须显式 `--wails-draggable: no-drag`，否则按钮会变成拖窗口。
//   2) RTL：阿拉伯语（locales/ar）会切 dir="rtl"，这里只允许逻辑属性
//      （inset-inline-* / padding-inline-* / text-align: start），
//      scripts/check-rtl-logical.mjs 会拦物理属性。
//   3) 主题：不写死色值（scripts/check-theme-token-contract.mjs），全走 --token。
//   4) 字号：不写裸 px（scripts/check-font-size-ratchet.mjs），用 --fs-*。
//   5) 键盘：Tab 进得来、方向键走得动、Esc 关得掉、Esc 之后焦点回到触发按钮。

import { computed, nextTick, onBeforeUnmount, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'
import { Modal, message } from 'ant-design-vue'

// 应用图标：assets/appicon/appicon-256.png 的逐字节副本，放在 src/assets 下是为了
// 让 vite 在 dev 与 build 两条路上都能取到（仓库根的 assets/ 在 vite 的 fs.allow
// 之外，import 根目录图会让 wails3 dev 的白名单报错）。换图时两边一起换。
import appIconUrl from '../../assets/app-icon.png'
import { useThemeStore } from '../../stores/theme'
import { useDeviceStore, desktopHost } from '../../stores/device'
import { closeWindow } from '../../utils/windowControls'

const emit = defineEmits<{
  (event: 'open-settings'): void
}>()

const { t } = useI18n()
const router = useRouter()
const themeStore = useThemeStore()
const deviceStore = useDeviceStore()

type MenuId = 'file' | 'edit' | 'view' | 'help'

// 一个扁平形状而不是 discriminated union：条目要在模板里按 v-if 分渲染，
// 联合类型在模板表达式里没法可靠收窄（vue-tsc 会把 entry.labelKey 当成不存在）。
interface MenuEntry {
  kind: 'item' | 'separator'
  id: string
  labelKey?: string
  shortcut?: string
  run?: () => void | Promise<void>
}

const MENU_ORDER: MenuId[] = ['file', 'edit', 'view', 'help']

const roots = ref<HTMLElement | null>(null)
const triggers: Partial<Record<MenuId, HTMLButtonElement>> = {}
const panels: Partial<Record<MenuId, HTMLElement>> = {}

// openMenu = 展开中的菜单；focusIndex = 菜单栏里的漫游 tabindex（Tab 只停一次）。
const openMenu = ref<MenuId | null>(null)
const focusIndex = ref(0)
const aboutOpen = ref(false)
const appInfo = ref<{ version: string; packaged: boolean } | null>(null)

// ---- 动作 ----

function goNewSession(): void {
  // 和命令面板的「新对话」同一个动作（CommandPalette.vue 里也是 router.push('/chat')）。
  // 已经在 /chat 时补一个事件：会话由 ChatView 自己持有，谁监听谁就能真正开新会话，
  // 这个菜单不需要知道它的内部状态。
  if (router.currentRoute.value.path === '/chat') {
    window.dispatchEvent(new CustomEvent('chiron:new-session'))
    return
  }
  void router.push('/chat')
}

function openSettings(): void {
  emit('open-settings')
}

async function checkUpdates(): Promise<void> {
  message.loading({ content: t('menubar.help.checking'), key: 'menubar-update', duration: 0 })
  const result = await deviceStore.checkUpdate()
  if (result.ok && result.hasUpdate) {
    message.info({
      content: t('menubar.help.update_available', { version: result.latest || '' }),
      key: 'menubar-update',
      duration: 4,
    })
    return
  }
  if (result.ok) {
    message.success({
      content: t('menubar.help.up_to_date', { version: result.current || '' }),
      key: 'menubar-update',
      duration: 3,
    })
    return
  }
  message.warning({
    content:
      result.reason === 'unsupported'
        ? t('menubar.help.update_unsupported')
        : t('menubar.help.check_failed', { reason: result.message || result.reason || '' }),
    key: 'menubar-update',
    duration: 5,
  })
}

// 编辑菜单：WebView2 里没有 bindings 能撤销/粘贴，只能走 Chromium 的编辑命令。
// execCommand 虽被标记废弃，但它仍然是 Chromium 里唯一能作用到「当前焦点输入框」
// 的同步接口；navigator.clipboard 只能读写剪贴板文本，替代不了 undo/redo。
function runEditCommand(command: 'undo' | 'redo' | 'cut' | 'copy' | 'paste' | 'selectAll'): void {
  try {
    document.execCommand(command)
  } catch (err) {
    message.warning(t('menubar.action_failed', { reason: (err as Error)?.message || String(err) }))
  }
}

async function toggleFullscreen(): Promise<void> {
  try {
    if (document.fullscreenElement) {
      await document.exitFullscreen()
    } else {
      await document.documentElement.requestFullscreen()
    }
  } catch (err) {
    message.warning(t('menubar.action_failed', { reason: (err as Error)?.message || String(err) }))
  }
}

function reloadInterface(): void {
  window.location.reload()
}

async function openAbout(): Promise<void> {
  aboutOpen.value = true
  const info = await deviceStore.getAppInfo()
  appInfo.value = info ? { version: info.version, packaged: info.packaged } : null
}

function openSetup(): void {
  void desktopHost()?.openSetup?.()
}

// ---- 菜单定义 ----

const menus = computed<Record<MenuId, MenuEntry[]>>(() => ({
  file: [
    { kind: 'item', id: 'new-session', labelKey: 'menubar.file.new_session', shortcut: 'Ctrl+N', run: goNewSession },
    { kind: 'item', id: 'open-settings', labelKey: 'menubar.file.open_settings', shortcut: 'Ctrl+,', run: openSettings },
    { kind: 'separator', id: 'sep-file-1' },
    { kind: 'item', id: 'check-update', labelKey: 'menubar.file.check_update', run: checkUpdates },
    { kind: 'item', id: 'about', labelKey: 'menubar.file.about', run: openAbout },
    { kind: 'separator', id: 'sep-file-2' },
    { kind: 'item', id: 'close-window', labelKey: 'menubar.file.close_window', shortcut: 'Alt+F4', run: closeWindow },
  ],
  edit: [
    { kind: 'item', id: 'undo', labelKey: 'menubar.edit.undo', shortcut: 'Ctrl+Z', run: () => runEditCommand('undo') },
    { kind: 'item', id: 'redo', labelKey: 'menubar.edit.redo', shortcut: 'Ctrl+Y', run: () => runEditCommand('redo') },
    { kind: 'separator', id: 'sep-edit-1' },
    { kind: 'item', id: 'cut', labelKey: 'menubar.edit.cut', shortcut: 'Ctrl+X', run: () => runEditCommand('cut') },
    { kind: 'item', id: 'copy', labelKey: 'menubar.edit.copy', shortcut: 'Ctrl+C', run: () => runEditCommand('copy') },
    { kind: 'item', id: 'paste', labelKey: 'menubar.edit.paste', shortcut: 'Ctrl+V', run: () => runEditCommand('paste') },
    { kind: 'separator', id: 'sep-edit-2' },
    { kind: 'item', id: 'select-all', labelKey: 'menubar.edit.select_all', shortcut: 'Ctrl+A', run: () => runEditCommand('selectAll') },
  ],
  view: [
    { kind: 'item', id: 'toggle-theme', labelKey: 'menubar.view.toggle_theme', run: () => themeStore.toggleTheme() },
    { kind: 'item', id: 'toggle-fullscreen', labelKey: 'menubar.view.toggle_fullscreen', shortcut: 'F11', run: toggleFullscreen },
    { kind: 'separator', id: 'sep-view-1' },
    { kind: 'item', id: 'reload', labelKey: 'menubar.view.reload', shortcut: 'Ctrl+R', run: reloadInterface },
  ],
  help: [
    { kind: 'item', id: 'about', labelKey: 'menubar.help.about', run: openAbout },
    { kind: 'item', id: 'check-update', labelKey: 'menubar.file.check_update', run: checkUpdates },
    { kind: 'separator', id: 'sep-help-1' },
    { kind: 'item', id: 'open-setup', labelKey: 'menubar.help.open_setup', run: openSetup },
  ],
}))

// ---- 焦点/展开 ----

function panelId(menu: MenuId): string {
  return `menubar-panel-${menu}`
}

function itemsOf(menu: MenuId): HTMLButtonElement[] {
  const panel = panels[menu]
  if (!panel) return []
  return Array.from(panel.querySelectorAll<HTMLButtonElement>('button[data-menubar-item]'))
}

// Vue 的函数式 ref 会传 Element | ComponentPublicInstance | null，这里统一用 unknown
// 收进来再 instanceof 收窄：直接 as Element 在 vue-tsc 下是「类型无重叠」的硬转换。
function setTrigger(menu: MenuId, el: unknown): void {
  if (el instanceof HTMLButtonElement) triggers[menu] = el
  else delete triggers[menu]
}

function setPanel(menu: MenuId, el: unknown): void {
  if (el instanceof HTMLElement) panels[menu] = el
  else delete panels[menu]
}

async function openMenuAt(index: number, position: 'first' | 'last' = 'first'): Promise<void> {
  const menu = MENU_ORDER[index]
  if (!menu) return
  focusIndex.value = index
  openMenu.value = menu
  await nextTick()
  const items = itemsOf(menu)
  if (!items.length) return
  ;(position === 'last' ? items[items.length - 1] : items[0]).focus()
}

function closeMenu(restoreFocus = true): void {
  const menu = openMenu.value
  openMenu.value = null
  if (!restoreFocus || !menu) return
  const index = MENU_ORDER.indexOf(menu)
  if (index >= 0) focusIndex.value = index
  triggers[menu]?.focus()
}

function toggleMenu(menu: MenuId): void {
  if (openMenu.value === menu) closeMenu()
  else void openMenuAt(MENU_ORDER.indexOf(menu))
}

function onTriggerKeydown(event: KeyboardEvent, index: number): void {
  switch (event.key) {
    case 'ArrowDown':
    case 'Enter':
    case ' ':
      event.preventDefault()
      void openMenuAt(index, 'first')
      break
    case 'ArrowUp':
      event.preventDefault()
      void openMenuAt(index, 'last')
      break
    case 'ArrowRight':
    case 'ArrowLeft': {
      event.preventDefault()
      // RTL 下「右」在视觉上是前一个菜单，方向键语义跟着文字方向走。
      const step = document.documentElement.dir === 'rtl' ? -1 : 1
      const delta = event.key === 'ArrowRight' ? step : -step
      const next = (index + delta + MENU_ORDER.length) % MENU_ORDER.length
      focusIndex.value = next
      triggers[MENU_ORDER[next]]?.focus()
      if (openMenu.value) void openMenuAt(next)
      break
    }
    case 'Home':
    case 'End': {
      event.preventDefault()
      const next = event.key === 'Home' ? 0 : MENU_ORDER.length - 1
      focusIndex.value = next
      triggers[MENU_ORDER[next]]?.focus()
      if (openMenu.value) void openMenuAt(next)
      break
    }
    default:
      break
  }
}

function onPanelKeydown(event: KeyboardEvent, menu: MenuId): void {
  const items = itemsOf(menu)
  const current = items.indexOf(document.activeElement as HTMLButtonElement)
  const index = MENU_ORDER.indexOf(menu)

  switch (event.key) {
    case 'Escape':
      event.preventDefault()
      closeMenu()
      break
    case 'Tab':
      // 不抢 Tab：关掉面板，把焦点交给浏览器继续往下走。
      closeMenu(false)
      break
    case 'ArrowDown':
      event.preventDefault()
      if (items.length) items[(current + 1 + items.length) % items.length].focus()
      break
    case 'ArrowUp':
      event.preventDefault()
      if (items.length) items[(current - 1 + items.length) % items.length].focus()
      break
    case 'Home':
      event.preventDefault()
      items[0]?.focus()
      break
    case 'End':
      event.preventDefault()
      items[items.length - 1]?.focus()
      break
    case 'ArrowRight':
    case 'ArrowLeft': {
      event.preventDefault()
      const step = document.documentElement.dir === 'rtl' ? -1 : 1
      const delta = event.key === 'ArrowRight' ? step : -step
      void openMenuAt((index + delta + MENU_ORDER.length) % MENU_ORDER.length)
      break
    }
    default:
      break
  }
}

async function onItemSelected(entry: MenuEntry): Promise<void> {
  if (entry.kind !== 'item' || !entry.run) return
  const menu = openMenu.value
  closeMenu()
  try {
    await entry.run()
  } catch (err) {
    message.warning(t('menubar.action_failed', { reason: (err as Error)?.message || String(err) }))
  }
  if (menu) triggers[menu]?.blur()
}

function onDocumentPointerDown(event: PointerEvent): void {
  if (!openMenu.value) return
  const target = event.target
  if (target instanceof Node && roots.value?.contains(target)) return
  closeMenu(false)
}

function onWindowBlur(): void {
  // 窗口失焦（切到别的应用）时收起菜单，否则回来时面板还挂着且没有焦点。
  if (openMenu.value) closeMenu(false)
}

onMounted(() => {
  document.addEventListener('pointerdown', onDocumentPointerDown, true)
  window.addEventListener('blur', onWindowBlur)
})

onBeforeUnmount(() => {
  document.removeEventListener('pointerdown', onDocumentPointerDown, true)
  window.removeEventListener('blur', onWindowBlur)
})
</script>

<template>
  <div
    ref="roots"
    class="menubar"
    role="menubar"
    :aria-label="t('menubar.label')"
  >
    <span class="menubar-identity">
      <img
        class="menubar-app-icon"
        :src="appIconUrl"
        alt=""
        aria-hidden="true"
        draggable="false"
      >
      <span class="menubar-app-name">{{ t('menubar.app_name') }}</span>
    </span>

    <div
      v-for="(menu, index) in MENU_ORDER"
      :key="menu"
      class="menubar-menu"
    >
      <button
        :ref="(el) => setTrigger(menu, el)"
        type="button"
        role="menuitem"
        class="menubar-trigger"
        aria-haspopup="true"
        :aria-expanded="openMenu === menu"
        :aria-controls="panelId(menu)"
        :tabindex="focusIndex === index ? 0 : -1"
        :data-menubar-menu="menu"
        @click="toggleMenu(menu)"
        @keydown="(event) => onTriggerKeydown(event as KeyboardEvent, index)"
        @mouseenter="openMenu && openMenu !== menu && openMenuAt(index)"
      >
        {{ t(`menubar.${menu}.label`) }}
      </button>

      <div
        v-if="openMenu === menu"
        :id="panelId(menu)"
        :ref="(el) => setPanel(menu, el)"
        class="menubar-panel"
        role="menu"
        :aria-label="t(`menubar.${menu}.label`)"
        @keydown="(event) => onPanelKeydown(event as KeyboardEvent, menu)"
      >
        <template
          v-for="entry in menus[menu]"
          :key="entry.id"
        >
          <div
            v-if="entry.kind === 'separator'"
            class="menubar-separator"
            role="separator"
            aria-hidden="true"
          />
          <button
            v-else
            type="button"
            role="menuitem"
            class="menubar-item"
            data-menubar-item
            :data-menubar-item-id="entry.id"
            @click="onItemSelected(entry)"
          >
            <span class="menubar-item-label">{{ entry.labelKey ? t(entry.labelKey) : '' }}</span>
            <span
              v-if="entry.shortcut"
              class="menubar-item-shortcut"
              aria-hidden="true"
            >{{ entry.shortcut }}</span>
          </button>
        </template>
      </div>
    </div>

    <Modal
      :open="aboutOpen"
      :title="t('menubar.about.title')"
      :footer="null"
      centered
      @cancel="aboutOpen = false"
    >
      <div class="menubar-about">
        <img
          class="menubar-about-icon"
          :src="appIconUrl"
          alt=""
          aria-hidden="true"
        >
        <dl class="menubar-about-grid">
          <dt>{{ t('menubar.about.version') }}</dt>
          <dd>{{ appInfo?.version || '—' }}</dd>
          <dt>{{ t('menubar.about.platform') }}</dt>
          <dd>{{ desktopHost()?.platform || '—' }}</dd>
          <dt>{{ t('menubar.about.runtime') }}</dt>
          <dd>Wails 3</dd>
        </dl>
      </div>
      <div class="menubar-about-footer">
        <button
          type="button"
          class="menubar-about-close"
          @click="aboutOpen = false"
        >
          {{ t('menubar.about.close') }}
        </button>
      </div>
    </Modal>
  </div>
</template>

<style scoped>
.menubar {
  display: flex;
  align-items: center;
  gap: 2px;
  min-width: 0;
  /* 顶栏整体是拖动面（--wails-draggable 会继承），菜单必须自己切开。 */
  --wails-draggable: no-drag;
}

.menubar-identity {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding-inline: 2px 8px;
  min-width: 0;
}

.menubar-app-icon {
  display: block;
  width: 18px;
  height: 18px;
  border-radius: var(--radius-sm);
  flex: none;
  user-select: none;
}

.menubar-app-name {
  font-size: var(--fs-sm);
  font-weight: var(--fw-semibold);
  color: var(--text-primary);
  white-space: nowrap;
}

.menubar-menu {
  position: relative;
  display: inline-flex;
}

.menubar-trigger {
  height: 26px;
  padding-inline: 8px;
  border: 0;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--text-secondary);
  font-size: var(--fs-sm);
  font-family: inherit;
  line-height: 1;
  white-space: nowrap;
  cursor: default;
  transition: background-color var(--dur-fast) ease, color var(--dur-fast) ease;
}

.menubar-trigger:hover,
.menubar-trigger[aria-expanded='true'] {
  background: var(--bg-surface-hover);
  color: var(--text-primary);
}

.menubar-trigger:focus-visible {
  outline: var(--hairline-width) solid var(--primary);
  outline-offset: calc(var(--hairline-width) * -1);
}

.menubar-panel {
  position: absolute;
  inset-block-start: calc(100% + 4px);
  /* 逻辑属性：ar 的 dir="rtl" 下面板自动贴到同一侧，不用写 right。 */
  inset-inline-start: 0;
  z-index: var(--z-dropdown);
  display: flex;
  flex-direction: column;
  gap: 1px;
  min-width: 200px;
  padding: 4px;
  border: var(--hairline-width) solid var(--border-default);
  border-radius: var(--radius-md);
  background: var(--bg-elevated);
  box-shadow: var(--sig-shadow-card);
}

.menubar-item {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 16px;
  width: 100%;
  height: 28px;
  padding-inline: 8px;
  border: 0;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--text-primary);
  font-size: var(--fs-sm);
  font-family: inherit;
  text-align: start;
  cursor: default;
}

.menubar-item:hover {
  background: var(--bg-surface-hover);
}

.menubar-item:focus-visible {
  outline: var(--hairline-width) solid var(--primary);
  outline-offset: calc(var(--hairline-width) * -1);
}

.menubar-item-label {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.menubar-item-shortcut {
  color: var(--text-tertiary);
  font-size: var(--fs-xs);
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
}

.menubar-separator {
  height: var(--hairline-width);
  margin-block: 4px;
  background: var(--border-default);
}

.menubar-about {
  display: flex;
  align-items: center;
  gap: 16px;
}

.menubar-about-icon {
  display: block;
  width: 48px;
  height: 48px;
  border-radius: var(--radius-md);
  flex: none;
}

.menubar-about-grid {
  display: grid;
  grid-template-columns: auto 1fr;
  gap: 4px 12px;
  margin: 0;
  font-size: var(--fs-sm);
}

.menubar-about-grid dt {
  color: var(--text-secondary);
}

.menubar-about-grid dd {
  margin: 0;
  color: var(--text-primary);
}

.menubar-about-footer {
  display: flex;
  justify-content: flex-end;
  margin-block-start: 16px;
}

.menubar-about-close {
  height: 30px;
  padding-inline: 14px;
  border: var(--hairline-width) solid var(--border-default);
  border-radius: var(--radius-sm);
  background: var(--bg-surface-hover);
  color: var(--text-primary);
  font-size: var(--fs-sm);
  font-family: inherit;
  cursor: pointer;
  transition: border-color var(--dur-fast) ease;
}

.menubar-about-close:hover {
  border-color: var(--primary);
}

.menubar-about-close:focus-visible {
  outline: var(--hairline-width) solid var(--primary);
  outline-offset: calc(var(--hairline-width) * -1);
}
</style>
