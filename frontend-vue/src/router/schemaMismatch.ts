import type { Router } from 'vue-router'
import { probeSchemaMismatch, type SchemaMismatchInfo } from '../api/schemaMismatch'

export const SCHEMA_MISMATCH_ROUTE = 'SchemaMismatch'

export const MIN_PROBE_INTERVAL_MS = 15_000

export function buildSchemaMismatchQuery(info: SchemaMismatchInfo): Record<string, string> {
  const query: Record<string, string> = { fix: info.fix }
  if (info.expected) query.expected = info.expected
  if (info.actual) query.actual = info.actual
  if (info.reason) query.reason = info.reason
  if (info.missing && info.missing.length > 0) query.missing = info.missing.join(',')
  return query
}

export interface SchemaMismatchWatchDeps {
  probe?: () => Promise<SchemaMismatchInfo | null>
  now?: () => number
}

export function setupSchemaMismatchWatch(router: Router, deps: SchemaMismatchWatchDeps = {}) {
  const probe = deps.probe || probeSchemaMismatch
  const now = deps.now || (() => Date.now())

  let inFlight = false
  let lastProbedAt = 0

  const check = (options: { force?: boolean } = {}): void => {
    if (inFlight) return
    if (router.currentRoute.value.name === SCHEMA_MISMATCH_ROUTE) return
    if (!options.force && now() - lastProbedAt < MIN_PROBE_INTERVAL_MS) return

    inFlight = true
    lastProbedAt = now()
    void probe()
      .then(info => {
        inFlight = false
        if (!info) return
        if (router.currentRoute.value.name === SCHEMA_MISMATCH_ROUTE) return
        void router.replace({
          name: SCHEMA_MISMATCH_ROUTE,
          query: buildSchemaMismatchQuery(info),
        })
      })
      .catch(() => {
        inFlight = false
      })
  }

  router.afterEach(() => {
    check()
  })
  check({ force: true })

  return { check }
}
