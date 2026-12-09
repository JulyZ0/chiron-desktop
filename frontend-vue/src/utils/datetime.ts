import dayjs from 'dayjs'

type DateInput = string | number | Date | null | undefined

function parse(value: DateInput): dayjs.Dayjs | null {
  if (value === null || value === undefined || value === '') return null
  const d = dayjs(value)
  return d.isValid() ? d : null
}

export function formatDateTime(value: DateInput, fallback = '-'): string {
  const d = parse(value)
  return d ? d.format('YYYY-MM-DD HH:mm') : fallback
}

export function formatDate(value: DateInput, fallback = '-'): string {
  const d = parse(value)
  return d ? d.format('YYYY-MM-DD') : fallback
}

export function formatTime(value: DateInput, fallback = '-'): string {
  const d = parse(value)
  return d ? d.format('HH:mm') : fallback
}

export function formatMonthDay(value: DateInput, fallback = '-'): string {
  const d = parse(value)
  return d ? d.format('MMM D') : fallback
}

export function formatSmart(value: DateInput, fallback = '-'): string {
  const d = parse(value)
  if (!d) return fallback
  return d.isSame(dayjs(), 'day') ? d.format('HH:mm') : d.format('MMM D HH:mm')
}
