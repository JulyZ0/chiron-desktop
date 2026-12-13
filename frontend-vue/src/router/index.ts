import { createRouter, createWebHashHistory, createWebHistory } from 'vue-router'
import { authGuard } from './guard'
import { setupRouteProgress } from './progress'
import { setupSchemaMismatchWatch } from './schemaMismatch'

import { t } from '../i18n'
const routes = [
  {
    path: '/',
    name: 'Home',
    component: () => import('../views/HomeView.vue'),
  },
  {
    path: '/login',
    name: 'Login',
    component: () => import('../views/LoginView.vue'),
    meta: { public: true },
  },
  {
    path: '/invite/:token',
    name: 'InviteAccept',
    component: () => import('../views/InviteAcceptView.vue'),
    meta: { public: true },
  },
  {
    path: '/change-password',
    name: 'ChangePassword',
    component: () => import('../views/ChangePasswordView.vue'),
    meta: { requiresAuth: true },
  },
  {
    path: '/welcome',
    name: 'Welcome',
    component: () => import('../views/WelcomeView.vue'),
    meta: { requiresAuth: true },
  },
  {
    path: '/chat',
    name: 'Chat',
    component: () => import('../views/ChatView.vue'),
    meta: { requiresAuth: true },
  },
  {
    path: '/models',
    name: 'Models',
    component: () => import('../views/ModelsView.vue'),
    meta: { requiresAuth: true, requiresAdmin: true },
  },
  {
    path: '/s/:token',
    name: 'ShareShort',
    component: () => import('../views/ShareView.vue'),
    meta: { public: true },
  },
  {
    path: '/share/:id',
    name: 'Share',
    component: () => import('../views/ShareView.vue'),
    meta: { public: true },
  },
  {
    path: '/agents',
    name: 'Agents',
    component: () => import('../views/AgentsView.vue'),
    meta: { requiresAuth: true },
  },
  {
    path: '/skills',
    name: 'Skills',
    component: () => import('../views/SkillsView.vue'),
    meta: { requiresAuth: true },
  },
  {
    path: '/billing',
    name: 'Billing',
    component: () => import('../views/BillingView.vue'),
    meta: { requiresAuth: true },
  },
  {
    path: '/billing/prices',
    name: 'BillingPrices',
    component: () => import('../views/PricesView.vue'),
    meta: { requiresAuth: true },
  },
  {
    path: '/profile',
    name: 'Profile',
    component: () => import('../views/ProfileView.vue'),
    meta: { requiresAuth: true },
  },
  {
    path: '/api-keys',
    name: 'UserApiKeys',
    component: () => import('../views/UserApiKeysView.vue'),
    meta: { requiresAuth: true },
  },
  {
    path: '/media',
    name: 'Media',
    component: () => import('../views/MediaView.vue'),
    meta: { requiresAuth: true },
  },
  {
    path: '/plugins',
    name: 'Plugins',
    component: () => import('../views/PluginsView.vue'),
    meta: { requiresAuth: true },
  },
  {
    path: '/knowledge',
    name: 'Knowledge',
    component: () => import('../views/KnowledgeView.vue'),
    meta: { requiresAuth: true },
  },
  {
    path: '/market',
    name: 'Market',
    component: () => import('../views/MarketView.vue'),
    meta: { requiresAuth: true },
  },
  {
    path: '/knowledge/settings',
    name: 'KnowledgeSettings',
    component: () => import('../views/KnowledgeSettingsView.vue'),
    meta: { requiresAuth: true },
  },
  {
    path: '/memory',
    name: 'Memory',
    component: () => import('../views/MemoryView.vue'),
    meta: { requiresAuth: true },
  },
  {
    path: '/notifications',
    name: 'Notifications',
    component: () => import('../views/NotificationsView.vue'),
    meta: { requiresAuth: true },
  },
  {
    path: '/knowledge/:id',
    name: 'KnowledgeDetail',
    component: () => import('../views/KnowledgeDetailView.vue'),
    meta: { requiresAuth: true },
  },
  {
    path: '/admin',
    component: () => import('../views/admin/Layout.vue'),
    meta: { requiresAuth: true, requiresAdmin: true },
    children: [
      {
        path: '',
        redirect: { path: '/admin/monitor', query: { tab: 'overview' } },
      },
      {
        path: 'dashboard',
        redirect: { path: '/admin/monitor', query: { tab: 'overview' } },
      },
      {
        path: 'providers',
        name: 'AdminProviders',
        component: () => import('../views/admin/ProvidersView.vue'),
        meta: { title: t('common.provider_management') },
      },
      { path: 'api-keys', redirect: { path: '/admin/providers' } },
      {
        path: 'monitor',
        name: 'AdminMonitor',
        component: () => import('../views/admin/MonitorView.vue'),
        meta: { requiresPlatformOwner: true, title: t('admin.runtime_monitoring') },
      },
      {
        path: 'performance',
        redirect: { path: '/admin/monitor', query: { tab: 'performance' } },
      },
      {
        path: 'queue',
        redirect: { path: '/admin/monitor', query: { tab: 'queue' } },
      },
      {
        path: 'cache',
        redirect: { path: '/admin/monitor', query: { tab: 'cache' } },
      },
      {
        path: 'users',
        name: 'AdminUsers',
        component: () => import('../views/admin/UsersView.vue'),
        meta: { title: t('admin.userAdmin.page_title') },
      },
      {
        path: 'audit',
        name: 'AdminAudit',
        component: () => import('../views/admin/AuditView.vue'),
        meta: { title: t('admin.operation_audit') },
      },
      {
        path: 'personas',
        name: 'AdminPersonas',
        component: () => import('../views/admin/PersonasView.vue'),
        meta: { title: t('admin.persona_title') },
      },
      {
        path: 'settings',
        name: 'AdminSettings',
        component: () => import('../views/admin/SettingsView.vue'),
        meta: { title: t('settings.system_settings') },
      },
      {
        path: 'shadows',
        name: 'AdminShadowRuntime',
        component: () => import('../views/admin/ShadowWorkspaceView.vue'),
        meta: { title: t('admin.shadow_runtime.page_title') },
      },
      {
        path: 'runtimes',
        name: 'AdminRuntimes',
        component: () => import('../views/admin/RuntimesView.vue'),
        meta: { title: t('admin.runtime.page_title') },
      },
      {
        path: 'scoop',
        name: 'AdminScoop',
        component: () => import('../views/admin/ScoopView.vue'),
        meta: { title: t('admin.scoop.page_title') },
      },
      { path: 'engine-env', redirect: { path: '/admin/settings' } },
      {
        path: 'shares',
        name: 'AdminShares',
        component: () => import('../views/admin/SharesView.vue'),
        meta: { title: t('admin.share_management') },
      },
      {
        path: 'datastores',
        name: 'AdminDataStores',
        component: () => import('../views/admin/DataStoresView.vue'),
        meta: { requiresPlatformOwner: true, title: t('common.data_storage') },
      },
      {
        path: 'diagnostics',
        name: 'AdminDiagnostics',
        component: () => import('../views/admin/DiagnosticsView.vue'),
        meta: { requiresPlatformOwner: true, title: t('admin.diagnostics') },
      },
      {
        path: 'service',
        name: 'AdminService',
        component: () => import('../views/admin/ServiceView.vue'),
        meta: { title: t('admin.service.page_title') },
      },
      {
        path: 'knowledge',
        name: 'AdminKnowledgeConfig',
        component: () => import('../views/admin/KnowledgeConfigView.vue'),
        meta: { title: t('admin.knowledge.page_title') },
      },
      {
        path: 'market',
        name: 'AdminMarketSources',
        component: () => import('../views/admin/MarketSourcesPanel.vue'),
        meta: { title: t('admin.market.page_title') },
      },
      // Python 运行时管理页已随 internal/runtime 一起移除。
      { path: 'redis', redirect: { path: '/admin/datastores', query: { tab: 'redis' } } },
      { path: 'database', redirect: { path: '/admin/datastores', query: { tab: 'database' } } },
    ],
  },
  {
    path: '/schema-mismatch',
    name: 'SchemaMismatch',
    component: () => import('../views/SchemaMismatchView.vue'),
    meta: { public: true },
  },
  {
    path: '/:pathMatch(.*)*',
    name: 'NotFound',
    component: () => import('../views/NotFoundView.vue'),
  },
]

const isFileProtocol = typeof window !== 'undefined' && window.location.protocol === 'file:'

const router = createRouter({
  history: isFileProtocol ? createWebHashHistory() : createWebHistory(),
  routes,
  scrollBehavior(_to, _from, savedPosition) {
    if (savedPosition) return savedPosition
    return { top: 0 }
  },
})

router.beforeEach(authGuard)

setupRouteProgress(router)

setupSchemaMismatchWatch(router)

if (import.meta.env.PROD && 'requestIdleCallback' in window) {
  const ROUTE_CHUNKS = [
    () => import('../views/ChatView.vue'),
    () => import('../views/AgentsView.vue'),
    () => import('../views/ProfileView.vue'),
  ]

  const preloadIfNeeded = (): void => {
    if ('connection' in navigator) {
      const conn = (navigator as Navigator & { connection?: { saveData?: boolean; effectiveType?: string } }).connection
      if (!conn) return
      if (conn.saveData || /2g|3g/i.test(conn.effectiveType)) return
    }
    ROUTE_CHUNKS.forEach(imp => imp().catch(() => {}))
  }

  requestIdleCallback(preloadIfNeeded, { timeout: 3000 })
}

export default router
