export function localDayIndex(date: Date): number {
  return Math.floor(Date.UTC(date.getFullYear(), date.getMonth(), date.getDate()) / 86_400_000)
}

export function pickDailyQuote(quotes: readonly string[], date: Date): string {
  const list = quotes.map(q => q.trim()).filter(Boolean)
  if (!list.length) return ''
  return list[localDayIndex(date) % list.length]
}
