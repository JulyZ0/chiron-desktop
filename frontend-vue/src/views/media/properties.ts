import type { MenuAction } from './menuModel'

export interface PropertySource {
  id: string
  name: string
  type: string
  size?: number
  mime_type?: string
  category?: string
  file_url?: string
  created_at?: string
  updated_at?: string
  tags?: string[]
  parentPath?: string[]
}

export interface PropertyRow {
  key: string
  labelKey: string
  value: string
  copyable: boolean
  truncate: boolean
}

export function isFolder(source: Pick<PropertySource, 'type'>): boolean {
  return source.type === 'folder'
}

export function formatSize(bytes: number | undefined, folder: boolean): string {
  if (folder) return '—'
  if (bytes === undefined) return '—'
  if (bytes === 0) return '0 B'
  const units = ['B', 'KB', 'MB', 'GB', 'TB']
  let value = bytes
  let unit = 0
  while (value >= 1024 && unit < units.length - 1) {
    value /= 1024
    unit += 1
  }
  return unit === 0 ? `${Math.round(value)} B` : `${value.toFixed(1)} ${units[unit]}`
}

export function fullPath(source: Pick<PropertySource, 'name' | 'parentPath'>): string {
  const parts = [...(source.parentPath ?? []), source.name].filter(Boolean)
  return parts.join('/')
}

export function buildPropertyRows(
  source: PropertySource,
  formatDateTime: (value: string | undefined) => string,
): PropertyRow[] {
  const folder = isFolder(source)
  const rows: PropertyRow[] = [
    {
      key: 'name',
      labelKey: 'common.name',
      value: source.name,
      copyable: false,
      truncate: false,
    },
    {
      key: 'path',
      labelKey: 'media.property_path',
      value: fullPath(source),
      copyable: true,
      truncate: true,
    },
    {
      key: 'type',
      labelKey: 'common.type',
      value: folder ? '—' : (source.type || '—'),
      copyable: false,
      truncate: false,
    },
    {
      key: 'size',
      labelKey: 'common.size',
      value: formatSize(source.size, folder),
      copyable: false,
      truncate: false,
    },
  ]

  if (!folder) {
    rows.push({
      key: 'mime',
      labelKey: 'media.property_mime',
      value: source.mime_type || '—',
      copyable: false,
      truncate: false,
    })
  }

  if (source.category) {
    rows.push({
      key: 'category',
      labelKey: 'common.category',
      value: source.category,
      copyable: false,
      truncate: false,
    })
  }

  rows.push(
    {
      key: 'created',
      labelKey: 'common.created_at',
      value: formatDateTime(source.created_at),
      copyable: false,
      truncate: false,
    },
    {
      key: 'updated',
      labelKey: 'common.updated_at',
      value: formatDateTime(source.updated_at || source.created_at),
      copyable: false,
      truncate: false,
    },
  )

  if (source.tags && source.tags.length > 0) {
    rows.push({
      key: 'tags',
      labelKey: 'common.tag',
      value: source.tags.join(', '),
      copyable: true,
      truncate: true,
    })
  }

  rows.push({
    key: 'id',
    labelKey: 'media.property_id',
    value: source.id,
    copyable: true,
    truncate: false,
  })

  if (!folder && source.file_url) {
    rows.push({
      key: 'url',
      labelKey: 'media.property_url',
      value: source.file_url,
      copyable: true,
      truncate: true,
    })
  }

  return rows
}

export const PROPERTY_ACTIONS: readonly MenuAction[] = [
  'open',
  'rename',
  'copy',
  'delete',
]
