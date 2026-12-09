import { reactive } from 'vue'
import type { PendingApproval } from '../../composables/useApprovalEdit'

export type TicketKind = 'approval' | 'question'

export interface ScopedApproval extends PendingApproval {
  sessionId: string
  runGen: number
  busy?: boolean
  error?: string
}

export interface ScopedQuestion {
  id: string
  question: string
  options: string[]
  allowFreeText: boolean
  expiresAt: number
  expired?: boolean
  drafting?: boolean
  sessionId: string
  runGen: number
  busy?: boolean
  error?: string
}

export type ClaimResult =
  | { ok: true }
  | { ok: false; reason: 'mismatch' | 'busy' | 'stale-run' | 'missing-owner' }

export interface ClaimContext {
  sessionId: string
  gen: number
}

export function claimTicket(
  owner: { sessionId?: string; runGen?: number; busy?: boolean },
  ctx: ClaimContext,
): ClaimResult {
  if (!owner?.sessionId) return { ok: false, reason: 'missing-owner' }
  if (owner.sessionId !== ctx.sessionId) return { ok: false, reason: 'mismatch' }
  if (typeof owner.runGen === 'number' && owner.runGen !== ctx.gen) {
    return { ok: false, reason: 'stale-run' }
  }
  if (owner.busy) return { ok: false, reason: 'busy' }
  return { ok: true }
}

const EMPTY_APPROVALS: readonly ScopedApproval[] = Object.freeze([])
const EMPTY_QUESTIONS: readonly ScopedQuestion[] = Object.freeze([])

export interface NewApproval {
  id: string
  toolName: string
  arguments: string
  expiresAt: number
  sessionId: string
  runGen: number
}

export interface NewQuestion {
  id: string
  question: string
  options: string[]
  allowFreeText: boolean
  expiresAt: number
  sessionId: string
  runGen: number
}

export interface InteractionScope {
  approvalsOf(sessionId: string): readonly ScopedApproval[]
  questionsOf(sessionId: string): readonly ScopedQuestion[]
  approvalCount(): number
  questionCount(): number
  liveIds(): Set<string>
  addApproval(t: NewApproval): ScopedApproval
  addQuestion(t: NewQuestion): ScopedQuestion
  setBusy(kind: TicketKind, id: string, busy: boolean): void
  markFailed(kind: TicketKind, id: string, reason: string): void
  settle(kind: TicketKind, id: string): void
  sweepApprovals(now: number): number
  sweepQuestions(now: number): boolean
  clearSession(sessionId: string): void
  clear(): void
  isEmpty(): boolean
}

export function createInteractionScope(): InteractionScope {
  const state = reactive({
    approvals: {} as Record<string, ScopedApproval[]>,
    questions: {} as Record<string, ScopedQuestion[]>,
  })

  function approvalsBucket(sid: string, create: boolean): ScopedApproval[] | undefined {
    const existing = state.approvals[sid]
    if (existing || !create) return existing
    const list: ScopedApproval[] = []
    state.approvals[sid] = list
    return list
  }

  function questionsBucket(sid: string, create: boolean): ScopedQuestion[] | undefined {
    const existing = state.questions[sid]
    if (existing || !create) return existing
    const list: ScopedQuestion[] = []
    state.questions[sid] = list
    return list
  }

  function eachApproval(fn: (t: ScopedApproval) => boolean): void {
    for (const sid of Object.keys(state.approvals)) {
      state.approvals[sid] = (state.approvals[sid] || []).filter(fn)
    }
  }

  function eachQuestion(fn: (t: ScopedQuestion) => boolean): void {
    for (const sid of Object.keys(state.questions)) {
      state.questions[sid] = (state.questions[sid] || []).filter(fn)
    }
  }

  const scope: InteractionScope = {
    approvalsOf: (sid) => (sid ? approvalsBucket(sid, false) || EMPTY_APPROVALS : EMPTY_APPROVALS),
    questionsOf: (sid) => (sid ? questionsBucket(sid, false) || EMPTY_QUESTIONS : EMPTY_QUESTIONS),

    approvalCount() {
      let n = 0
      for (const sid of Object.keys(state.approvals)) n += (state.approvals[sid] || []).length
      return n
    },
    questionCount() {
      let n = 0
      for (const sid of Object.keys(state.questions)) n += (state.questions[sid] || []).length
      return n
    },

    liveIds() {
      const out = new Set<string>()
      for (const sid of Object.keys(state.approvals)) {
        for (const t of state.approvals[sid] || []) out.add(t.id)
      }
      for (const sid of Object.keys(state.questions)) {
        for (const t of state.questions[sid] || []) out.add(t.id)
      }
      return out
    },

    addApproval(t) {
      const bucket = approvalsBucket(t.sessionId, true)!
      const ticket: ScopedApproval = {
        id: t.id,
        toolName: t.toolName,
        arguments: t.arguments,
        expiresAt: t.expiresAt,
        sessionId: t.sessionId,
        runGen: t.runGen,
        busy: false,
        error: '',
      }
      const at = bucket.findIndex((x) => x.id === t.id)
      if (at >= 0) {
        const prev = bucket[at]!
        bucket.splice(at, 1, { ...ticket, busy: prev.busy, error: prev.error })
      } else {
        bucket.push(ticket)
      }
      return ticket
    },

    addQuestion(t) {
      const bucket = questionsBucket(t.sessionId, true)!
      const ticket: ScopedQuestion = {
        id: t.id,
        question: t.question,
        options: t.options,
        allowFreeText: t.allowFreeText,
        expiresAt: t.expiresAt,
        sessionId: t.sessionId,
        runGen: t.runGen,
        busy: false,
        error: '',
      }
      const at = bucket.findIndex((x) => x.id === t.id)
      if (at >= 0) {
        const prev = bucket[at]!
        bucket.splice(at, 1, { ...ticket, busy: prev.busy, error: prev.error, drafting: prev.drafting })
      } else {
        bucket.push(ticket)
      }
      return ticket
    },

    setBusy(kind, id, busy) {
      if (kind === 'approval') {
        eachApproval((t) => {
          if (t.id === id) t.busy = busy
          return true
        })
        return
      }
      eachQuestion((t) => {
        if (t.id === id) t.busy = busy
        return true
      })
    },

    markFailed(kind, id, reason) {
      if (kind === 'approval') {
        eachApproval((t) => {
          if (t.id === id) {
            t.busy = false
            t.error = reason
          }
          return true
        })
        return
      }
      eachQuestion((t) => {
        if (t.id === id) {
          t.busy = false
          t.error = reason
        }
        return true
      })
    },

    settle(kind, id) {
      if (kind === 'approval') {
        eachApproval((t) => t.id !== id)
        return
      }
      eachQuestion((t) => t.id !== id)
    },

    sweepApprovals(now) {
      eachApproval((t) => !t.expiresAt || t.expiresAt > now)
      return scope.approvalCount()
    },

    sweepQuestions(now) {
      let anyLive = false
      eachQuestion((t) => {
        if (t.expiresAt <= now && !t.drafting) t.expired = true
        else anyLive = true
        return true
      })
      return anyLive
    },

    clearSession(sid) {
      if (!sid) return
      if (state.approvals[sid]) delete state.approvals[sid]
      if (state.questions[sid]) delete state.questions[sid]
    },

    clear() {
      for (const sid of Object.keys(state.approvals)) delete state.approvals[sid]
      for (const sid of Object.keys(state.questions)) delete state.questions[sid]
    },

    isEmpty() {
      return scope.approvalCount() + scope.questionCount() === 0
    },
  }

  return scope
}
