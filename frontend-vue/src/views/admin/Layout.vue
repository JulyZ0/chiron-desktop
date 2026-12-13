<script setup lang="ts">
import { ref, computed, h, watch, onBeforeUnmount } from 'vue'
import { useRouter, useRoute } from 'vue-router'
import { useAuthStore } from '../../stores/auth'
import { useThemeStore } from '../../stores/theme'
import {
  Layout,
  LayoutSider,
  LayoutHeader,
  LayoutContent,
  Menu,
  MenuItem,
  MenuItemGroup,
  Breadcrumb,
  BreadcrumbItem,
  Button,
  Dropdown,
} from 'ant-design-vue'
import {
  KeyOutlined,
  DatabaseOutlined,
  ThunderboltOutlined,
  SettingOutlined,
  ClockCircleOutlined,
  UserOutlined,
  LogoutOutlined,
  TeamOutlined,
  SafetyOutlined,
  MedicineBoxOutlined,
  CloudServerOutlined,
  BookOutlined,
  ShareAltOutlined,
  ShopOutlined,
  AuditOutlined,
  BarChartOutlined,
  IdcardOutlined,
  WalletOutlined,
  PayCircleOutlined,
  ReconciliationOutlined,
  MenuFoldOutlined,
  MenuUnfoldOutlined,
  BulbOutlined,
  CodeOutlined,
  DeploymentUnitOutlined,

  MailOutlined,
} from '@ant-design/icons-vue'

import { useI18n } from 'vue-i18n'
import type { MenuProps } from 'ant-design-vue'
const { t } = useI18n()
const router = useRouter()
const route = useRoute()
const authStore = useAuthStore()
const themeStore = useThemeStore()

const ADMIN_NAV_COLLAPSED_KEY = 'chiron:admin-nav:collapsed:v1'
function readCollapsed(): boolean {
  try {
    return localStorage.getItem(ADMIN_NAV_COLLAPSED_KEY) === '1'
  } catch {
    return false
  }
}
const auth = useAuthStore()
const collapsed = ref(readCollapsed())
watch(collapsed, value => {
  try {
    localStorage.setItem(ADMIN_NAV_COLLAPSED_KEY, value ? '1' : '0')
  } catch {
  }
})
const isMobile = ref(false)
const drawerOpen = ref(false)

function checkMobile() {
  isMobile.value = window.innerWidth < 960
  if (!isMobile.value) drawerOpen.value = false
}
if (typeof window !== 'undefined') {
  checkMobile()
  window.addEventListener('resize', checkMobile)
}
onBeforeUnmount(() => {
  window.removeEventListener('resize', checkMobile)
})

watch(() => route.path, () => { drawerOpen.value = false })

const breadcrumbs = computed(() => {
  const matched = route.matched.filter(r => r.meta?.title || r.name)
  return matched.map(item => ({
    path: item.path,
    title: (item.meta?.title as string) || (item.name as string) || '',
  }))
})

const menuGroups = computed(() => [
  {
    key: 'g-monitor', label: t('admin.overview_monitoring'),
    children: [
      { key: '/admin/monitor', platformOwnerOnly: true, label: t('admin.runtime_monitoring'), icon: () => h(ThunderboltOutlined) },
    ],
  },
  {
    key: 'g-access', label: t('common.access_security'),
    children: [
      { key: '/admin/users', label: t('admin.userAdmin.page_title'), icon: () => h(TeamOutlined) },
      { key: '/admin/personas', label: t('admin.persona_title'), icon: () => h(IdcardOutlined) },
      { key: '/admin/providers', label: t('common.provider_management'), icon: () => h(KeyOutlined) },
      { key: '/admin/shares', label: t('admin.share_management'), icon: () => h(ShareAltOutlined) },
      { key: '/admin/audit', label: t('admin.operation_audit'), icon: () => h(AuditOutlined) },
    ],
  },
  {
    key: 'g-system', label: t('common.system'),
    children: [
      { key: '/admin/settings', label: t('settings.system_settings'), icon: () => h(SettingOutlined) },
      { key: '/admin/shadows', label: t('admin.shadow_runtime.page_title'), icon: () => h(DeploymentUnitOutlined) },
      { key: '/admin/runtimes', label: t('admin.runtime.page_title'), icon: () => h(CodeOutlined) },
      { key: '/admin/scoop', label: t('admin.scoop.page_title'), icon: () => h(ShopOutlined) },
      { key: '/admin/datastores', platformOwnerOnly: true, label: t('common.data_storage'), icon: () => h(DatabaseOutlined) },
      { key: '/admin/diagnostics', platformOwnerOnly: true, label: t('admin.diagnostics'), icon: () => h(MedicineBoxOutlined) },
      { key: '/admin/service', label: t('admin.service.page_title'), icon: () => h(CloudServerOutlined) },
      { key: '/admin/knowledge', label: t('admin.knowledge.page_title'), icon: () => h(BookOutlined) },
      { key: '/admin/market', label: t('admin.market.page_title'), icon: () => h(ShopOutlined) },
    ],
  },
])

const visibleMenuGroups = computed(() =>
  menuGroups.value
    .map(group => ({
      ...group,
      children: group.children.filter(item => !item.platformOwnerOnly || auth.isPlatformOwner),
    }))
    .filter(group => group.children.length > 0),
)

const selectedKeys = computed(() => {
  const hit = visibleMenuGroups.value
    .flatMap(g => g.children)
    .find(m => route.path === m.key || route.path.startsWith(m.key + '/'))
  return [hit?.key ?? route.path]
})

interface MenuClickInfo {
  key: string | number
}

const userMenuItems = computed<MenuProps['items']>(() => [
  { key: 'profile', label: t('settings.profile'), icon: () => h(UserOutlined) },
  { key: 'toggle-theme', label: themeStore.isDark ? t('common.light_mode') : t('common.dark_mode'), icon: () => h(BulbOutlined) },
  { type: 'divider' as const },
  { key: 'logout', label: t('auth.logout'), icon: () => h(LogoutOutlined) },
])

function handleMenuClick(info: MenuClickInfo) {
  router.push(String(info.key))
}

async function handleUserAction(info: MenuClickInfo) {
  if (info.key === 'logout') {
    await authStore.logout()
    if (authStore.locked) return
    router.push('/')
  } else if (info.key === 'profile') {
    router.push('/profile')
  } else if (info.key === 'toggle-theme') {
    themeStore.toggleTheme()
  }
}
</script>

<template>
  <Layout class="admin-root">
    <LayoutSider
      v-if="!isMobile"
      v-model:collapsed="collapsed"
      collapsible
      :trigger="null"
      :width="240"
      :collapsed-width="72"
      class="admin-sider"
    >
      <div class="sider-menu">
        <Menu
          mode="inline"
          :selected-keys="selectedKeys"
          :inline-collapsed="collapsed"
          @click="handleMenuClick"
        >
          <template
            v-for="g in visibleMenuGroups"
            :key="g.key"
          >
            <MenuItemGroup :title="collapsed ? '' : g.label">
              <MenuItem
                v-for="m in g.children"
                :key="m.key"
              >
                <template #icon>
                  <component :is="m.icon" />
                </template>
                {{ m.label }}
              </MenuItem>
            </MenuItemGroup>
          </template>
        </Menu>
      </div>

      <div class="sider-footer">
        <Dropdown
          :menu="{ items: userMenuItems, onClick: handleUserAction }"
          placement="topLeft"
        >
          <button
            type="button"
            class="sider-user-btn"
            :title="$t('admin.user_menu')"
            :aria-label="$t('admin.user_menu')"
          >
            <UserOutlined />
            <span v-if="!collapsed" class="sider-user-label">{{ $t('admin.user_menu') }}</span>
          </button>
        </Dropdown>
      </div>
    </LayoutSider>

    <LayoutSider
      v-else
      v-model:collapsed="drawerOpen"
      :trigger="null"
      :width="260"
      class="admin-sider admin-sider--drawer"
      :class="{ 'admin-sider--drawer-open': drawerOpen }"
    >
      <div class="sider-menu">
        <Menu
          mode="inline"
          :selected-keys="selectedKeys"
          @click="handleMenuClick"
        >
          <template
            v-for="g in visibleMenuGroups"
            :key="g.key"
          >
            <MenuItemGroup :title="g.label">
              <MenuItem
                v-for="m in g.children"
                :key="m.key"
              >
                <template #icon>
                  <component :is="m.icon" />
                </template>
                {{ m.label }}
              </MenuItem>
            </MenuItemGroup>
          </template>
        </Menu>
      </div>

      <div class="sider-footer">
        <Dropdown
          :menu="{ items: userMenuItems, onClick: handleUserAction }"
          placement="topLeft"
        >
          <button
            type="button"
            class="sider-user-btn"
            :title="$t('admin.user_menu')"
            :aria-label="$t('admin.user_menu')"
          >
            <UserOutlined />
            <span class="sider-user-label">{{ $t('admin.user_menu') }}</span>
          </button>
        </Dropdown>
      </div>
    </LayoutSider>
    <div
      v-if="isMobile && drawerOpen"
      class="admin-drawer-mask"
      aria-hidden="true"
      @click="drawerOpen = false"
    />

    <Layout class="admin-main">
      <LayoutHeader class="admin-header">
        <div class="header-left">
          <Button
            type="text"
            class="header-collapse-btn"
            :title="$t('common.expand_or_collapse_navigation')"
            :aria-label="collapsed ? $t('common.expand_sidebar') : $t('common.collapse_sidebar')"
            @click="isMobile ? (drawerOpen = !drawerOpen) : (collapsed = !collapsed)"
          >
            <component :is="isMobile ? (drawerOpen ? MenuUnfoldOutlined : MenuFoldOutlined) : (collapsed ? MenuUnfoldOutlined : MenuFoldOutlined)" />
          </Button>
          <Breadcrumb class="header-breadcrumb">
            <BreadcrumbItem
              v-for="(item, index) in breadcrumbs"
              :key="item.path"
              :class="{ 'u-hide-sm': index > 0 && index < breadcrumbs.length - 1 }"
            >
              {{ item.title }}
            </BreadcrumbItem>
          </Breadcrumb>
        </div>
      </LayoutHeader>
      <LayoutContent class="admin-content">
        <router-view v-slot="{ Component }">
          <ErrorBoundary>
            <Transition
              name="fade"
              mode="out-in"
            >
              <component :is="Component" />
            </Transition>
          </ErrorBoundary>
        </router-view>
      </LayoutContent>
    </Layout>
  </Layout>
</template>

<style scoped>
.admin-root { height: var(--app-height); background: var(--bg-page); }

.admin-sider {
  background: var(--bg-card) !important;
  border-inline-end: var(--hairline-width) solid var(--border);
  position: relative;
  z-index: var(--z-dropdown);
}
.admin-sider :deep(.ant-layout-sider-children) { display: flex; flex-direction: column; }

.admin-sider--drawer {
  position: fixed !important;
  top: 0; left: 0; bottom: 0;
  transform: translateX(-100%);
  transition: transform var(--dur-normal) ease;
  z-index: var(--z-modal);
  box-shadow: var(--shadow-lg);
}
.admin-sider--drawer-open { transform: translateX(0); }
.admin-drawer-mask {
  position: fixed;
  inset: 0;
  background: var(--bg-overlay);
  z-index: var(--z-overlay);
}

.sider-menu { flex: 1; overflow-y: auto; overflow-x: hidden; padding: 8px 8px 16px; }
.sider-menu :deep(.ant-menu) {
  background: transparent !important;
  border: none !important;
}
.sider-menu :deep(.ant-menu-item-group-title) {
  font-size: var(--fs-xs);
  font-weight: var(--fw-semibold);
  letter-spacing: 0.08em;
  text-transform: uppercase;
  color: var(--text-muted);
  padding: 14px 12px 4px;
}
.sider-menu :deep(.ant-menu-item) {
  display: flex;
  align-items: center;
  gap: 10px;
  height: 36px;
  line-height: 36px;
  margin: 2px 0;
  border-radius: var(--radius-md);
  font-size: var(--fs-sm);
  color: var(--text-secondary);
}
.sider-menu :deep(.ant-menu-item:hover) {
  background: var(--bg-hover) !important;
  color: var(--text-primary) !important;
}
.sider-menu :deep(.ant-menu-item-selected) {
  background: var(--primary-bg) !important;
  color: var(--primary) !important;
  font-weight: var(--fw-semibold);
}
.sider-menu :deep(.ant-menu-item-selected::after) { display: none; }

.admin-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 0 16px 0 12px;
  height: 56px;
  background: var(--bg-card) !important;
  border-bottom: var(--hairline-width) solid var(--border);
  flex-shrink: 0;
}
.header-left { display: flex; align-items: center; gap: 8px; min-width: 0; flex: 1; }
.header-collapse-btn {
  flex-shrink: 0;
  width: 40px;
  height: 40px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  color: var(--text-secondary);
}
.header-collapse-btn:hover { color: var(--text-primary); background: var(--bg-hover); }
.header-breadcrumb { flex: 1; min-width: 0; }
.header-breadcrumb :deep(.ant-breadcrumb) {
  overflow: hidden;
  white-space: nowrap;
}
.header-breadcrumb :deep(.ant-breadcrumb-link) {
  font-size: var(--fs-sm);
  color: var(--text-tertiary);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}
.header-breadcrumb :deep(.ant-breadcrumb-link:last-child) {
  color: var(--text-primary);
  font-weight: var(--fw-medium);
}

.sider-footer {
  flex-shrink: 0;
  padding: 8px;
  border-block-start: var(--hairline-width) solid var(--border);
}
.sider-user-btn {
  width: 100%;
  min-height: 36px;
  display: flex;
  align-items: center;
  gap: 10px;
  padding-inline: 12px;
  border: 0;
  border-radius: var(--radius-md);
  background: transparent;
  color: var(--text-secondary);
  font-size: var(--fs-sm);
  cursor: pointer;
}
.sider-user-btn:hover { color: var(--text-primary); background: var(--bg-hover); }
.sider-user-label { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }

.admin-content {
  padding: clamp(12px, 2.5vw, 24px);
  overflow: auto;
  background: var(--bg-page);
}

.fade-enter-active, .fade-leave-active { transition: opacity var(--dur-normal) ease; }
.fade-enter-from, .fade-leave-to { opacity: 0; }

@media (max-width: 960px) {
  .sider-menu :deep(.ant-menu-item) {
    height: 40px;
    line-height: 40px;
  }
}
</style>