<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import { Button, Card, Empty, Popconfirm, Segmented, Space, Spin, Tag, message } from 'ant-design-vue'
import { BellOutlined, ReloadOutlined, CheckOutlined, DeleteOutlined } from '@ant-design/icons-vue'
import { useI18n } from 'vue-i18n'
import {
  clearNotifications,
  deleteNotification,
  listNotifications,
  markNotificationsRead,
  type NotificationItem,
} from '../api/notifications'
import { serverErrorMessage } from '../utils/apiError'
import { announceNotificationsChanged } from '../composables/useUnreadNotifications'

const { t } = useI18n()
const router = useRouter()

type Filter = 'all' | 'unread'

const filter = ref<Filter>('all')
const loading = ref(false)
const marking = ref(false)
const items = ref<NotificationItem[]>([])
const unreadCount = ref(0)
const markingId = ref('')
const deletingId = ref('')
const clearing = ref(false)

const emptyText = computed(() =>
  filter.value === 'unread' ? t('notifications.empty_unread') : t('notifications.empty'),
)

async function load() {
  loading.value = true
  try {
    const res = await listNotifications({ unreadOnly: filter.value === 'unread' })
    items.value = res.items
    unreadCount.value = res.unread_count
  } catch (err) {
    message.error(serverErrorMessage(err, t('notifications.load_failed')))
  } finally {
    loading.value = false
  }
}

function switchFilter(next: Filter) {
  if (filter.value === next) return
  filter.value = next
  void load()
}

function bodyText(item: NotificationItem): string {
  const p = item.payload
  const str = (k: string): string => (typeof p[k] === 'string' ? (p[k] as string) : '')
  const status = str('status') || '—'

  switch (item.kind) {
    case 'subagent_failed': {
      const profile = str('profile')
      const errorCode = str('error_code') || '—'
      return profile
        ? t('notifications.body.subagent_failed', { profile, status, error_code: errorCode })
        : t('notifications.body.subagent_failed_anonymous', { status, error_code: errorCode })
    }
    case 'share_revoked': {
      const title = str('title')
      return title
        ? t('notifications.body.share_revoked', { title })
        : t('notifications.body.share_revoked_untitled')
    }
    default:
      return t('notifications.body.no_detail')
  }
}

function kindLabel(item: NotificationItem): string {
  const key = `notifications.kind.${item.kind}`
  const label = t(key)
  return label === key ? item.kind : label
}

function kindColor(item: NotificationItem): string {
  switch (item.kind) {
    case 'subagent_failed':
      return 'warning'
    case 'share_revoked':
      return 'default'
    default:
      return 'default'
  }
}

function formatTime(value: string): string {
  if (!value) return ''
  const d = new Date(value)
  return Number.isNaN(d.getTime()) ? value : d.toLocaleString()
}

function canOpenSession(item: NotificationItem): boolean {
  return Boolean(item.session_id)
}

function openSession(item: NotificationItem) {
  if (!item.session_id) return
  void router.push({ path: '/chat', query: { session: item.session_id } })
}

async function markOne(item: NotificationItem) {
  if (item.read) return
  markingId.value = item.id
  try {
    const updated = await markNotificationsRead({ ids: [item.id] })
    if (updated > 0) {
      item.read = true
      item.read_at = new Date().toISOString()
      unreadCount.value = Math.max(0, unreadCount.value - updated)
      announceNotificationsChanged()
      if (filter.value === 'unread') {
        items.value = items.value.filter(it => it.id !== item.id)
      }
    }
  } catch (err) {
    message.error(serverErrorMessage(err, t('notifications.mark_read_failed')))
  } finally {
    markingId.value = ''
  }
}

async function markAll() {
  marking.value = true
  try {
    const updated = await markNotificationsRead({ all: true })
    if (updated === 0) {
      message.info(t('notifications.nothing_to_mark'))
      return
    }
    message.success(t('notifications.marked_read', { n: updated }))
    announceNotificationsChanged()
    await load()
  } catch (err) {
    message.error(serverErrorMessage(err, t('notifications.mark_read_failed')))
  } finally {
    marking.value = false
  }
}

async function removeOne(item: NotificationItem) {
  deletingId.value = item.id
  try {
    const deleted = await deleteNotification(item.id)
    if (deleted > 0) {
      items.value = items.value.filter(it => it.id !== item.id)
      if (!item.read) unreadCount.value = Math.max(0, unreadCount.value - 1)
      announceNotificationsChanged()
      message.success(t('notifications.deleted'))
    }
  } catch (err) {
    message.error(serverErrorMessage(err, t('notifications.delete_failed')))
  } finally {
    deletingId.value = ''
  }
}

async function clearRead() {
  clearing.value = true
  try {
    const deleted = await clearNotifications('read')
    if (deleted > 0) message.success(t('notifications.cleared', { n: deleted }))
    else message.info(t('notifications.nothing_to_delete'))
    if (deleted > 0) announceNotificationsChanged()
    await load()
  } catch (err) {
    message.error(serverErrorMessage(err, t('notifications.delete_failed')))
  } finally {
    clearing.value = false
  }
}

onMounted(load)
</script>

<template>
  <div class="notifications-view">
    <div class="page-header">
      <div class="title">
        <BellOutlined />
        <span>{{ $t('notifications.title') }}</span>
        <Tag
          v-if="unreadCount > 0"
          color="red"
        >
          {{ $t('notifications.unread_badge') }} {{ unreadCount }}
        </Tag>
        <span class="subtitle">{{ $t('notifications.subtitle') }}</span>
      </div>
      <Space>
        <Segmented
          :value="filter"
          :options="[
            { label: $t('notifications.filter_all'), value: 'all' },
            { label: $t('notifications.filter_unread'), value: 'unread' },
          ]"
          @change="(v) => switchFilter(v as Filter)"
        />
        <Button
          :disabled="unreadCount === 0"
          :loading="marking"
          @click="markAll"
        >
          <template #icon>
            <CheckOutlined />
          </template>
          {{ $t('notifications.mark_all_read') }}
        </Button>
        <Button
          :loading="clearing"
          @click="clearRead"
        >
          <template #icon>
            <DeleteOutlined />
          </template>
          {{ $t('notifications.clear_read') }}
        </Button>
        <Button
          :loading="loading"
          @click="load"
        >
          <template #icon>
            <ReloadOutlined />
          </template>
          {{ $t('notifications.refresh') }}
        </Button>
      </Space>
    </div>

    <Card :bordered="false">
      <Spin :spinning="loading">
        <Empty
          v-if="items.length === 0 && !loading"
          :description="emptyText"
        />
        <ul
          v-else
          class="notification-list"
        >
          <li
            v-for="item in items"
            :key="item.id"
            class="notification-row"
            :class="{ 'is-unread': !item.read }"
          >
            <div class="row-main">
              <div class="row-head">
                <Tag :color="kindColor(item)">
                  {{ kindLabel(item) }}
                </Tag>
                <span class="row-time">{{ formatTime(item.created_at) }}</span>
                <Tag
                  v-if="!item.read"
                  color="blue"
                >
                  {{ $t('notifications.filter_unread') }}
                </Tag>
              </div>
              <p class="row-body">
                {{ bodyText(item) }}
              </p>
            </div>
            <Space class="row-actions">
              <Button
                v-if="canOpenSession(item)"
                size="small"
                @click="openSession(item)"
              >
                {{ $t('notifications.view_detail') }}
              </Button>
              <Button
                v-if="!item.read"
                size="small"
                :loading="markingId === item.id"
                @click="markOne(item)"
              >
                {{ $t('notifications.mark_read') }}
              </Button>
              <Popconfirm
                :title="$t('notifications.delete_confirm')"
                :ok-text="$t('common.delete')"
                :cancel-text="$t('common.cancel')"
                @confirm="removeOne(item)"
              >
                <Button
                  size="small"
                  danger
                  :loading="deletingId === item.id"
                >
                  <template #icon>
                    <DeleteOutlined />
                  </template>
                  {{ $t('common.delete') }}
                </Button>
              </Popconfirm>
            </Space>
          </li>
        </ul>
      </Spin>
    </Card>
  </div>
</template>

<style scoped>
.notifications-view {
  padding: 24px;
  max-width: 1080px;
  margin: 0 auto;
}

.title {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: var(--fs-2xl);
  font-weight: var(--fw-semibold);
}

.title .subtitle {
  font-size: var(--fs-sm);
  font-weight: normal;
  color: var(--text-secondary);
  margin-inline-start: 4px;
}

.notification-list {
  list-style: none;
  margin: 0;
  padding: 0;
}

.notification-row {
  display: flex;
  justify-content: space-between;
  align-items: flex-start;
  gap: 12px;
  padding: 14px 4px;
  border-bottom: 1px solid var(--border-color);
}

.notification-row:last-child {
  border-bottom: none;
}

.notification-row.is-unread {
  border-inline-start: 3px solid var(--node-indigo);
  padding-inline-start: 12px;
}

.row-main {
  min-width: 0;
  flex: 1;
}

.row-head {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}

.row-time {
  font-size: var(--fs-sm);
  color: var(--text-secondary);
}

.row-body {
  margin: 6px 0 0;
  font-size: var(--fs-base);
  line-height: 1.55;
  color: var(--text-primary);
  word-break: break-word;
}

.row-actions {
  flex-shrink: 0;
}
</style>
