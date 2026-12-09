import type { AdminModel } from '@/api/modelAdmin'

export const MIN_SUBGROUP_SIZE = 2

export const OTHER_SUBGROUP_LABEL = ''

export interface ModelSubgroup {
  key: string
  label: string
  models: AdminModel[]
  enabledCount: number
}

export interface ModelGroup {
  key: string
  label: string
  subgroups: ModelSubgroup[]
  models: AdminModel[]
  enabledCount: number
}

export function modelNamePrefix(name: string): string {
  const slash = name.indexOf('/')
  if (slash > 0) return name.slice(0, slash)
  const dash = name.indexOf('-')
  if (dash > 0) return name.slice(0, dash)
  return ''
}

export function groupModelsByProvider(models: AdminModel[]): ModelGroup[] {
  const byProvider = new Map<string, AdminModel[]>()
  for (const m of models) {
    const list = byProvider.get(m.provider)
    if (list) list.push(m)
    else byProvider.set(m.provider, [m])
  }

  const groups: ModelGroup[] = []
  for (const [provider, list] of byProvider) {
    const byPrefix = new Map<string, AdminModel[]>()
    for (const m of list) {
      const prefix = modelNamePrefix(m.name)
      const arr = byPrefix.get(prefix)
      if (arr) arr.push(m)
      else byPrefix.set(prefix, [m])
    }

    const subgroups: ModelSubgroup[] = []
    const others: AdminModel[] = []
    for (const [prefix, arr] of byPrefix) {
      if (prefix && arr.length >= MIN_SUBGROUP_SIZE) {
        subgroups.push({
          key: `${provider}/${prefix}`,
          label: prefix,
          models: arr,
          enabledCount: arr.filter(m => m.enabled).length,
        })
      } else {
        others.push(...arr)
      }
    }
    subgroups.sort((a, b) => a.label.localeCompare(b.label))
    if (others.length) {
      subgroups.push({
        key: `${provider}//__other__`,
        label: OTHER_SUBGROUP_LABEL,
        models: others,
        enabledCount: others.filter(m => m.enabled).length,
      })
    }

    groups.push({
      key: provider,
      label: provider,
      subgroups,
      models: list,
      enabledCount: list.filter(m => m.enabled).length,
    })
  }
  return groups
}
