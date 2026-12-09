import { h, type VNode } from 'vue'
import {
  BellOutlined,
  KeyOutlined,
  LockOutlined,
  LogoutOutlined,
  SettingOutlined,
  UserSwitchOutlined,
} from '@ant-design/icons-vue'


export interface AccountMenuItem {
  key: string
  label: string
  icon: () => VNode
}

export interface AccountMenuOptions {
  isLocal: boolean
  includeApiKeys?: boolean
}

export function buildAccountMenuItems(
  tr: (key: string) => string,
  options: AccountMenuOptions,
): AccountMenuItem[] {
  const { isLocal, includeApiKeys = true } = options

  const items: AccountMenuItem[] = [
    { key: 'settings', label: tr('settings.settings'), icon: () => h(SettingOutlined) },
    { key: 'profile', label: tr('settings.profile'), icon: () => h(UserSwitchOutlined) },
  ]

  items.push({
    key: 'notifications',
    label: tr('notifications.title'),
    icon: () => h(BellOutlined),
  })
  if (includeApiKeys) {
    items.push({
      key: 'api-keys',
      label: tr('settings.user_api_key_title'),
      icon: () => h(KeyOutlined),
    })
  }

  if (isLocal) {
    items.push({ key: 'lock', label: tr('auth.lock_now'), icon: () => h(LockOutlined) })
  } else {
    items.push({ key: 'logout', label: tr('auth.logout'), icon: () => h(LogoutOutlined) })
  }

  return items
}

export function accountMenuRoute(key: string): string | null {
  switch (key) {
    case 'profile':
      return '/profile'
    case 'notifications':
      return '/notifications'
    case 'api-keys':
      return '/api-keys'
    default:
      return null
  }
}
