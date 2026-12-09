export type EffortValue = '' | 'low' | 'high' | 'max'

export const EFFORT_ORDER: readonly EffortValue[] = ['', 'low', 'high', 'max']

export const EFFORT_DEFAULT = 'default'

export function normalizeEffort(value: unknown): EffortValue {
  const raw = String(value ?? '')
  return (EFFORT_ORDER as readonly string[]).includes(raw) ? (raw as EffortValue) : ''
}

export function effortFromSelect(value: unknown): EffortValue {
  const raw = String(value ?? '')
  return normalizeEffort(raw === EFFORT_DEFAULT ? '' : raw)
}

export function effortLabelOf(t: (key: string) => string, value: unknown): string {
  const labels: Record<string, string> = {
    '': t('common.off'),
    low: t('common.low'),
    high: t('common.high'),
    max: t('common.highest'),
  }
  return labels[normalizeEffort(value)] ?? labels['']
}

export function effortSelectOptions(t: (key: string) => string): { value: string; label: string }[] {
  return EFFORT_ORDER.map(v => ({ value: v || EFFORT_DEFAULT, label: effortLabelOf(t, v) }))
}
