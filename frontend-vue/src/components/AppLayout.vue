<script lang="ts" setup>
import { computed, h, nextTick, onMounted, onUnmounted, provide, ref, watch, type Component as VueComponent, type VNode } from 'vue'
import { useRouter, useRoute } from 'vue-router'
import { useThemeStore } from '../stores/theme'
import { useAuthStore } from '../stores/auth'
import { desktopHost, useDeviceStore } from '../stores/device'
import { onTitleBarDoubleClick } from '../utils/windowControls'

import {
  Avatar,
  
  Badge,
  Dropdown,
  Menu,
  Modal,
  message,
} from 'ant-design-vue'
import {
  BellOutlined,
  HomeOutlined,
  MessageOutlined,
  UserOutlined,
  BlockOutlined,
  PictureOutlined,
  BookOutlined,
  ThunderboltOutlined,
  CreditCardOutlined,
  SettingOutlined,
  HistoryOutlined,
  RobotOutlined,
  ShopOutlined,
  ApiOutlined,
} from '@ant-design/icons-vue'
import CommandPalette from './CommandPalette.vue'
import BrandMark from './shell/BrandMark.vue'
import MenuBar from './shell/MenuBar.vue'
import { TOPBAR_SLOTS } from './shell/topbarSlots'
import SettingsPanel from './settings/SettingsPanel.vue'
import { buildAccountMenuItems, accountMenuRoute, type AccountMenuItem } from './accountMenu'
import { executeQuickCommand } from "@/components/WorkstationNav.vue"
import { useUnreadNotifications } from '../composables/useUnreadNotifications'
import {
  WORKSTATION_DESCRIPTIONS,
  WORKSTATION_LABELS,
  WORKSTATION_ROUTES,
} from '../types/workstation'

import { useI18n } from 'vue-i18n'
import { useTakeoverPresence } from '../composables/useTakeoverPresence'
import { useKeyboardShortcuts } from '../composables/useKeyboardShortcuts'
import { SHORTCUT_CATALOG, type ShortcutId } from '../config/shortcutCatalog'
const { t: tr } = useI18n()
useTakeoverPresence()
const unreadNotifications = useUnreadNotifications()
const unreadCount = unreadNotifications.unread
const router = useRouter()
const route = useRoute()
const authStore = useAuthStore()
const themeStore = useThemeStore()
const deviceStore = useDeviceStore()

const chatTopbarLeft = ref<HTMLElement | null>(null)
const chatTopbarRight = ref<HTMLElement | null>(null)
provide(TOPBAR_SLOTS, { left: chatTopbarLeft, right: chatTopbarRight })

const hasFrameTitlebar = computed(() => {
  const mode = desktopHost()?.titleBar?.mode
  return mode === 'custom' || mode === 'inset'
})

const isChatPage = computed(() => route.path === '/chat')

function handleApiError(e: Event) {
  const detail = (e as CustomEvent).detail
  message.error(detail.message || tr('errors.request_failed_2'))
}

const topbar = ref<HTMLElement | null>(null)
let detachTopbarDoubleClick: (() => void) | undefined

onMounted(() => {
  window.addEventListener('api:error', handleApiError)
  if (authStore.token) {
    authStore.fetchProfile()
  }
  unreadNotifications.start()
  // 双击顶栏空白处 → 最大化/还原。Wails 的 JS 拖拽不转 Windows 的
  // HTCAPTION 双击语义（drag.ts 只在 macOS 转发 wails:drag:doubleclick），
  // 所以自绘顶栏要自己接；落在按钮/菜单上的双击由 isDragSurface 过滤掉。
  detachTopbarDoubleClick = onTitleBarDoubleClick(topbar.value)
})
onUnmounted(() => {
  window.removeEventListener('api:error', handleApiError)
  document.removeEventListener('click', onQuickDocClick)
  window.removeEventListener('keydown', onQuickKeydown)
  detachTopbarDoubleClick?.()
  detachTopbarDoubleClick = undefined
  unreadNotifications.stop()
})

interface MenuItem {
  key: string
  label: string
  icon?: () => VNode
}

const menuItems = computed<MenuItem[]>(() => {
  const localMode = deviceStore.isLocal()
  const items: MenuItem[] = [
    { key: '/', label: tr('common.home'), icon: () => h(HomeOutlined) },
    { key: WORKSTATION_ROUTES.dialogue, label: WORKSTATION_LABELS.dialogue, icon: () => h(MessageOutlined) },
    { key: WORKSTATION_ROUTES.agent, label: WORKSTATION_LABELS.agent, icon: () => h(UserOutlined) },
    { key: WORKSTATION_ROUTES.skill, label: WORKSTATION_LABELS.skill, icon: () => h(BlockOutlined) },
    { key: '/media', label: tr('common.media'), icon: () => h(PictureOutlined) },
    { key: WORKSTATION_ROUTES.knowledge, label: WORKSTATION_LABELS.knowledge, icon: () => h(BookOutlined) },
    { key: '/market', label: tr('market.nav'), icon: () => h(ShopOutlined) },
    { key: '/memory', label: tr('memory.memory_2'), icon: () => h(HistoryOutlined) },
    { key: WORKSTATION_ROUTES.plugin, label: WORKSTATION_LABELS.plugin, icon: () => h(ApiOutlined) },
    { key: '/billing', label: tr('billing.billing'), icon: () => h(CreditCardOutlined) },
    ...(authStore.isAdmin
      ? [
          { key: '/models', label: tr('agent.model'), icon: () => h(ApiOutlined) },
          { key: '/admin', label: tr('common.manage'), icon: () => h(SettingOutlined) },
        ]
      : []),
  ]
  return items
})

const selectedKeys = computed(() => {
  const exact = menuItems.value.find(m => route.path === m.key)
  if (exact) return [exact.key]
  const parent = menuItems.value.find(m => route.path.startsWith(m.key + '/'))
  return [parent?.key ?? route.path]
})

function handleMenuClick(info: { key: string | number }) {
  router.push(String(info.key))
}

const userMenuItems = computed<AccountMenuItem[]>(() =>
  buildAccountMenuItems((k) => tr(k), {
    isLocal: deviceStore.isLocal(),
    includeApiKeys: !authStore.isApiKeySession,
  }),
)

const settingsOpen = ref(false)

async function handleUserMenuClick(info: { key: string | number }) {
  const key = String(info.key)
  if (key === 'lock') {
    authStore.lock()
    return
  }
  if (key === 'logout') {
    await authStore.logout()
    if (authStore.locked) return
    router.push('/')
    return
  }
  if (key === 'settings') {
    settingsOpen.value = true
    return
  }
  const target = accountMenuRoute(key)
  if (target) {
    router.push(target)
  }
}

interface DockItem {
  key: string
  label: string
  desc: string
  icon: VueComponent
}

const dockItems: DockItem[] = [
  { key: WORKSTATION_ROUTES.dialogue, label: WORKSTATION_LABELS.dialogue, desc: WORKSTATION_DESCRIPTIONS.dialogue, icon: MessageOutlined },
  { key: WORKSTATION_ROUTES.agent, label: WORKSTATION_LABELS.agent, desc: WORKSTATION_DESCRIPTIONS.agent, icon: RobotOutlined },
  { key: WORKSTATION_ROUTES.skill, label: WORKSTATION_LABELS.skill, desc: WORKSTATION_DESCRIPTIONS.skill, icon: ThunderboltOutlined },
  { key: WORKSTATION_ROUTES.knowledge, label: WORKSTATION_LABELS.knowledge, desc: WORKSTATION_DESCRIPTIONS.knowledge, icon: BookOutlined },
  { key: '/market', label: tr('market.nav'), desc: tr('market.subtitle'), icon: ShopOutlined },
  { key: WORKSTATION_ROUTES.plugin, label: WORKSTATION_LABELS.plugin, desc: WORKSTATION_DESCRIPTIONS.plugin, icon: ApiOutlined },
]

const showDock = computed(() => !!authStore.token && route.path !== '/')

function isDockActive(key: string) {
  return route.path === key || route.path.startsWith(key + '/')
}

function goDock(key: string) {
  if (route.path !== key) router.push(key)
}

function specOfDock(id: ShortcutId) {
  const spec = SHORTCUT_CATALOG.find(s => s.id === id)
  if (!spec) throw new Error(`shortcutCatalog is missing "${id}"`)
  return spec
}

useKeyboardShortcuts({
  userId: authStore.user?.id ?? null,
  bindings: [
    { ...specOfDock('goto-workspace-dialogue'), handler: () => goDock(WORKSTATION_ROUTES.dialogue) },
    { ...specOfDock('goto-workspace-agent'), handler: () => goDock(WORKSTATION_ROUTES.agent) },
    { ...specOfDock('goto-workspace-skill'), handler: () => goDock(WORKSTATION_ROUTES.skill) },
    { ...specOfDock('goto-workspace-knowledge'), handler: () => goDock(WORKSTATION_ROUTES.knowledge) },
    { ...specOfDock('goto-workspace-plugin'), handler: () => goDock(WORKSTATION_ROUTES.plugin) },
  ],
})

const quickOpen = ref(false)
const quickInput = ref('')
const quickLoading = ref(false)
const quickPanelEl = ref<HTMLElement | null>(null)
const quickBtnEl = ref<HTMLElement | null>(null)

function onQuickDocClick(e: MouseEvent) {
  const t = e.target as Node
  if (quickPanelEl.value?.contains(t) || quickBtnEl.value?.contains(t)) return
  quickOpen.value = false
}

function onQuickKeydown(e: KeyboardEvent) {
  if (e.key === 'Escape') closeQuickCommand()
}

function toggleQuickCommand() {
  quickOpen.value = !quickOpen.value
}

function closeQuickCommand() {
  quickOpen.value = false
  quickInput.value = ''
}

watch(quickOpen, (open) => {
  if (open) {
    document.addEventListener('click', onQuickDocClick)
    window.addEventListener('keydown', onQuickKeydown)
    nextTick(() => {
      const input = quickPanelEl.value?.querySelector('input') as HTMLInputElement | null
      input?.focus()
    })
  } else {
    document.removeEventListener('click', onQuickDocClick)
    window.removeEventListener('keydown', onQuickKeydown)
  }
})

watch(() => route.path, () => {
  if (quickOpen.value) quickOpen.value = false
})

async function runQuickCommand() {
  const command = quickInput.value.trim()
  if (!command || quickLoading.value) return
  quickLoading.value = true
  try {
    await executeQuickCommand(command)
    closeQuickCommand()
  } catch {
  } finally {
    quickLoading.value = false
  }
}
</script>

<template>
  <div class="app-shell">
    <header
      ref="topbar"
      class="topbar"
      :class="{ 'topbar--floating': !hasFrameTitlebar }"
    >
      <Dropdown
        placement="bottomLeft"
        trigger="click"
      >
        <button
          class="brand-btn"
          :title="$t('common.navigation_menu')"
          :aria-label="$t('common.navigation_menu')"
          type="button"
        >
          <BrandMark :label="$t('common.navigation_menu')" />
        </button>
        <template #overlay>
          <Menu
            :items="menuItems"
            :selected-keys="selectedKeys"
            class="nav-menu"
            @click="handleMenuClick"
          />
        </template>
      </Dropdown>

      <MenuBar
        v-if="hasFrameTitlebar"
        @open-settings="settingsOpen = true"
      />

      <nav
        v-if="showDock"
        :aria-label="$t('common.workstation_dock')"
        class="dock"
      >
        <button
          v-for="item in dockItems"
          :key="item.key"
          :aria-label="item.label"
          :class="{ active: isDockActive(item.key) }"
          class="dock-item"
          type="button"
          @click="goDock(item.key)"
        >
          <component
            :is="item.icon"
            class="dock-icon"
          />
          <span
            class="dock-tip"
            role="tooltip"
          >
            <span class="dock-tip-name">{{ item.label }}</span>
            <span class="dock-tip-desc">{{ item.desc }}</span>
          </span>
        </button>
      </nav>

      <span
        v-if="authStore.isApiKeySession"
        class="api-key-badge"
        :title="$t('auth.api_key_limited_hint')"
      >
        {{ $t('auth.api_key_session') }}
      </span>

      <div
        id="app-topbar-chat-left"
        ref="chatTopbarLeft"
        class="topbar-chat-left"
        :class="{ 'topbar-chat--off': !isChatPage }"
      />
      <div
        class="topbar-grow"
        aria-hidden="true"
      />
      <div
        id="app-topbar-chat-right"
        ref="chatTopbarRight"
        class="topbar-chat-right"
        :class="{ 'topbar-chat--off': !isChatPage }"
      />
    </header>

    <div
      v-if="!isChatPage"
      class="topbar-actions"
    >
      <button
        v-if="authStore.user"
        type="button"
        class="topbar-notify"
        :title="$t('notifications.title')"
        :aria-label="$t('notifications.title')"
        @click="router.push('/notifications')"
      >
        <Badge
          :count="unreadCount"
          :overflow-count="99"
          size="small"
        >
          <BellOutlined class="topbar-notify-icon" />
        </Badge>
      </button>
      <div
        v-if="authStore.user"
        class="user-fab"
      >
        <Dropdown
          trigger="click"
          placement="bottomRight"
        >
          <Avatar
            :size="30"
            :style="{ backgroundColor: 'var(--primary)' }"
            class="user-fab-avatar"
          >
            {{ (authStore.user.nickname || authStore.user.name)?.charAt(0)?.toUpperCase() || 'U' }}
          </Avatar>
          <template #overlay>
            <Menu
              :items="userMenuItems"
              @click="handleUserMenuClick"
            />
          </template>
        </Dropdown>
      </div>
    </div>

    <main
      :class="{ 'app-content--docked': showDock }"
      class="app-content scroll-fade"
    >
      <router-view v-slot="{ Component }">
        <ErrorBoundary>
          <Transition
            mode="out-in"
            name="fade"
            appear
          >
            <component :is="Component" />
          </Transition>
        </ErrorBoundary>
      </router-view>
    </main>

    <CommandPalette />

    <Modal
      v-model:open="settingsOpen"
      :title="$t('settings.settings')"
      :footer="null"
      :width="720"
      destroy-on-close
    >
      <SettingsPanel />
    </Modal>
  </div>
</template>

<style scoped>
.app-shell {
  position: relative;
  height: var(--app-height);
  background: var(--bg-page);
  color: var(--text-primary);
  --panel-bg: var(--bg-elevated);
  --panel-border: var(--border-default);
  --hover-bg: var(--bg-surface-hover);
  --sidebar-bg: var(--bg-sidebar);
}

.topbar {
  position: fixed;
  top: 0;
  inset-inline-start: 0;
  inset-inline-end: var(--app-titlebar-controls-w, 0px);
  z-index: var(--z-drawer);
  height: max(var(--app-titlebar-h), 32px);
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
  padding-inline: 6px;
  /* 拖动面：Wails v3 认 --wails-draggable 的计算样式（runtime/src/drag.ts）；
     -webkit-app-region 一并保留，Electron 时代的老样式与 zcode 皮肤里还写着它。 */
  --wails-draggable: drag;
  -webkit-app-region: drag;
}

/* 自定义属性会继承：整条顶栏是拖动面，里面的按钮/菜单/坞必须自己切开，
   否则按下按钮等于按下标题栏，点击事件收不到。 */
.topbar :is(.brand-btn, .dock, .dock-item, .api-key-badge, .topbar-chat-left, .topbar-chat-right) {
  --wails-draggable: no-drag;
  -webkit-app-region: no-drag;
}

.topbar--floating {
  background: transparent;
  pointer-events: none;
  --wails-draggable: no-drag;
  -webkit-app-region: no-drag;
}

.topbar--floating > .brand-btn,
.topbar--floating > .menubar,
.topbar--floating > .dock,
.topbar--floating > .api-key-badge,
.topbar--floating > .topbar-chat-left,
.topbar--floating > .topbar-chat-right {
  pointer-events: auto;
}

.topbar-grow {
  flex: 1 1 auto;
  min-width: 8px;
}

.topbar-chat-left {
  display: flex;
  align-items: center;
  gap: 8px;
  flex: 0 1 auto;
  min-width: 0;
}

.topbar-chat-right {
  display: flex;
  align-items: center;
  gap: 2px;
  flex: none;
  --wails-draggable: no-drag;
  -webkit-app-region: no-drag;
}

.topbar-chat-left,
.topbar-chat-right {
  transition: opacity var(--dur-fast) ease;
}

.topbar-chat--off {
  opacity: 0;
  pointer-events: none;
}

.api-key-badge {
  display: inline-flex;
  align-items: center;
  height: 22px;
  padding-inline: 8px;
  border-radius: var(--radius-md);
  font-size: var(--fs-xs);
  font-weight: var(--fw-semibold);
  color: var(--text-secondary);
  background: var(--bg-secondary);
  border: var(--hairline-width) solid var(--border);
  white-space: nowrap;
}

.brand-btn {
  display: flex;
  align-items: center;
  gap: 8px;
  height: 32px;
  padding: 0 8px 0 4px;
  border: none;
  border-radius: var(--sig-radius-button);
  background: transparent;
  cursor: pointer;
  transition: background var(--dur-fast) ease;
  --wails-draggable: no-drag;
  -webkit-app-region: no-drag;
}

.brand-btn:hover {
  background: var(--hover-bg);
}

.topbar-actions {
  position: fixed;
  top: 0;
  inset-inline-end: calc(var(--app-titlebar-controls-w, 0px) + 6px);
  z-index: var(--z-drawer);
  height: max(var(--app-titlebar-h), 32px);
  display: flex;
  align-items: center;
  gap: 8px;
  --wails-draggable: no-drag;
  -webkit-app-region: no-drag;
}

.user-fab {
  padding: 2px;
  border-radius: 50%;
  background: var(--comp-header-bg);
  backdrop-filter: blur(var(--sig-blur-header));
  -webkit-backdrop-filter: blur(var(--sig-blur-header));
  border: var(--hairline-width) solid var(--border-default);
  box-shadow: var(--sig-shadow-card);
  cursor: pointer;
  transition: color var(--dur-fast) ease, background-color var(--dur-fast) ease, border-color var(--dur-fast) ease;
}

.topbar-notify {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 34px;
  height: 34px;
  padding: 0;
  border-radius: 50%;
  border: var(--hairline-width) solid var(--border-default);
  background: var(--comp-header-bg);
  backdrop-filter: blur(var(--sig-blur-header));
  -webkit-backdrop-filter: blur(var(--sig-blur-header));
  box-shadow: var(--sig-shadow-card);
  color: var(--text-secondary);
  cursor: pointer;
  transition: color var(--dur-fast) ease, background-color var(--dur-fast) ease, border-color var(--dur-fast) ease;
}

.topbar-notify:hover {
  color: var(--text-primary);
  border-color: var(--primary);
}

.topbar-notify-icon {
  font-size: var(--fs-lg);
}

.user-fab-avatar {
  cursor: pointer;
  display: block;
  transition: color var(--dur-fast) ease, background-color var(--dur-fast) ease, border-color var(--dur-fast) ease;
}

.user-fab-avatar:hover {
  opacity: 0.9;
}

.nav-menu {
  min-width: 200px;
  border-radius: var(--sig-radius-button);
  padding: 4px;
  box-shadow: var(--sig-shadow-hover);
  background: var(--panel-bg) !important;
  backdrop-filter: blur(calc(var(--sig-blur-header) + 4px));
  -webkit-backdrop-filter: blur(calc(var(--sig-blur-header) + 4px));
  border: var(--hairline-width) solid var(--panel-border);
}

.nav-menu :deep(.ant-dropdown-menu-item) {
  display: flex;
  align-items: center;
  gap: 10px;
  font-size: var(--fs-sm);
  border-radius: var(--sig-radius-button);
  padding: 8px 12px !important;
}

.nav-menu :deep(.ant-dropdown-menu-item-selected) {
  background: var(--primary-bg) !important;
  color: var(--primary) !important;
  font-weight: var(--fw-semibold);
}

.app-content {
  height: var(--app-height);
  overflow-y: auto;
  overflow-x: hidden;
}

.dock {
  display: flex;
  align-items: center;
  gap: 2px;
  min-width: 0;
}

.dock-item {
  position: relative;
  width: 32px;
  height: 32px;
  flex: none;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  border: none;
  border-radius: var(--sig-radius-button);
  background: transparent;
  color: var(--text-secondary);
  cursor: pointer;
  transition: background var(--dur-fast) ease, color var(--dur-fast) ease, transform var(--dur-fast) ease;
  -webkit-app-region: no-drag;
}

.dock-item:hover {
  background: var(--hover-bg);
  color: var(--text-primary);
}

.dock-item:active {
  transform: scale(0.94);
}

.dock-item:focus-visible,
.dock-command-btn:focus-visible,
.brand-btn:focus-visible {
  outline: var(--focus-ring-width) solid var(--focus-ring-color);
  outline-offset: var(--focus-ring-offset);
}

.dock-item.active {
  background: var(--primary);
  color: var(--text-inverse);
  box-shadow: 0 4px 14px var(--primary-bg), inset 0 1px 1px var(--on-viewer-faint);
}

.dock-item.active::before {
  content: '';
  position: absolute;
  left: 50%;
  bottom: 3px;
  width: 16px;
  height: 2px;
  border-radius: 1px;
  background: var(--on-solid);
  transform: translateX(-50%) scaleX(0);
  transform-origin: center;
  animation: dockBarIn var(--dur-normal) ease-out forwards;
}

@keyframes dockBarIn {
  to {
    transform: translateX(-50%) scaleX(1);
  }
}

.dock-icon {
  font-size: var(--fs-lg);
}

.dock-tip {
  position: absolute;
  top: calc(100% + 6px);
  left: 50%;
  transform: translateX(-50%) translateY(-4px);
  display: flex;
  flex-direction: column;
  gap: 1px;
  padding: 5px 10px;
  border-radius: var(--sig-radius-button);
  background: var(--panel-bg);
  backdrop-filter: blur(var(--sig-blur-header));
  -webkit-backdrop-filter: blur(var(--sig-blur-header));
  border: var(--hairline-width) solid var(--panel-border);
  box-shadow: var(--sig-shadow-card);
  color: var(--text-primary);
  font-size: var(--fs-sm);
  font-weight: var(--fw-medium);
  white-space: nowrap;
  opacity: 0;
  pointer-events: none;
  transition: opacity var(--dur-fast) ease, transform var(--dur-fast) ease;
  z-index: var(--z-dock);
}

.dock-tip-name {
  line-height: 16px;
}

.dock-tip-desc {
  font-size: var(--fs-xs);
  font-weight: var(--fw-regular);
  color: var(--text-tertiary);
  line-height: 15px;
}

.dock-item:hover .dock-tip {
  opacity: 1;
  transform: translateX(-50%) translateY(0);
}

@media (hover: none) {
  .dock-tip {
    display: none;
  }
}

.dock-command {
  position: relative;
  margin-top: auto;
}

.dock-command-btn {
  width: 44px;
  height: 44px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  border: 1px dashed var(--panel-border);
  border-radius: var(--sig-radius-button);
  background: var(--hover-bg);
  color: var(--text-secondary);
  font-size: var(--fs-xl);
  cursor: pointer;
  transition: color var(--dur-fast) ease, border-color var(--dur-fast) ease, background var(--dur-fast) ease;
}

.dock-command-btn:hover,
.dock-command-btn.open {
  color: var(--primary);
  border-color: var(--primary);
  background: var(--primary-bg);
}

.dock-popover {
  position: absolute;
  left: calc(100% + 10px);
  bottom: 0;
  width: 340px;
  padding: 12px;
  border-radius: var(--sig-radius-code);
  background: var(--panel-bg);
  backdrop-filter: blur(calc(var(--sig-blur-header) + 4px));
  -webkit-backdrop-filter: blur(calc(var(--sig-blur-header) + 4px));
  border: var(--hairline-width) solid var(--panel-border);
  box-shadow: var(--sig-shadow-hover);
  z-index: var(--z-dock);
}

.dock-popover-head {
  margin-bottom: 10px;
}

.dock-popover-title {
  display: block;
  font-size: var(--fs-sm);
  font-weight: var(--fw-semibold);
  color: var(--text-primary);
}

.dock-popover-hint {
  display: block;
  margin-top: 2px;
  font-size: var(--fs-xs);
  line-height: 16px;
  color: var(--text-tertiary);
}

.dock-command-row {
  display: flex;
  gap: 8px;
}

.dock-command-input {
  flex: 1;
  min-width: 0;
  min-height: 40px;
  padding: 8px 12px;
  border: var(--hairline-width) solid var(--border-default);
  border-radius: var(--sig-radius-card);
  background: var(--bg-surface);
  color: var(--text-primary);
  font-size: var(--fs-sm);
  outline: none;
  transition: border-color var(--dur-normal) ease, box-shadow var(--dur-normal) ease;
}

.dock-command-input:focus {
  border-color: var(--primary);
  box-shadow: 0 0 0 3px var(--primary-bg);
}

.dock-command-input::placeholder {
  color: var(--text-quaternary);
}

.dock-command-go {
  flex: none;
  min-height: 40px;
  min-width: 64px;
  padding: 0 14px;
  border: none;
  border-radius: var(--sig-radius-card);
  background: var(--primary);
  color: var(--text-inverse);
  font-size: var(--fs-sm);
  font-weight: var(--fw-medium);
  cursor: pointer;
  transition: background var(--dur-normal) ease, opacity var(--dur-normal) ease;
}

.dock-command-go:hover:not(:disabled) {
  background: var(--primary-hover);
}

.dock-command-go:disabled {
  opacity: 0.6;
  cursor: not-allowed;
}

.dock-spinner {
  display: inline-block;
  width: 14px;
  height: 14px;
  border: 2px solid var(--on-viewer-soft);
  border-top-color: var(--on-solid);
  border-radius: 50%;
  animation: dockSpin var(--dur-spin) linear infinite;
}

@keyframes dockSpin {
  to {
    transform: rotate(360deg);
  }
}

.dock-pop-enter-active,
.dock-pop-leave-active {
  transition: opacity var(--dur-normal) ease, transform var(--dur-normal) ease;
}

.dock-pop-enter-from,
.dock-pop-leave-to {
  opacity: 0;
  transform: translateY(4px);
}

.app-content--docked {
  margin-inline-start: 0;
}

@media (max-width: 768px) {
  .dock-item {
    width: 28px;
    height: 28px;
  }

  .dock-tip {
    display: none;
  }
}

@media (prefers-reduced-motion: reduce) {
  .dock-item,
  .dock-command-btn,
  .dock-command-input,
  .dock-command-go,
  .dock-tip {
    transition: none;
  }

  .dock-item.active::before {
    animation: none;
    transform: translateY(-50%) scaleY(1);
  }

  @media (max-width: 768px) {
    .dock-item.active::before {
      animation: none;
      transform: translateX(-50%) scaleX(1);
    }
  }
}

.fade-enter-active,
.fade-leave-active {
  transition: opacity var(--dur-normal) ease;
}

.fade-enter-from,
.fade-leave-to {
  opacity: 0;
}

.fade-appear-active {
  transition: opacity var(--dur-page) var(--ease-out);
}

.fade-appear-from {
  opacity: 0;
}
</style>