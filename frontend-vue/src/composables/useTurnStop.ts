export interface TurnRef {
  sessionId: string
  clientMsgId: string
}

export type StopPhase = 'stopping' | 'failed'

export interface TurnStopState {
  sessionId: string
  clientMsgId: string
  phase: StopPhase
  error?: string
  attempts: number
}

export interface TurnStopDeps {
  activeSessionId: () => string
  turnOf: (sid: string) => TurnRef | undefined
  stopOf: (sid: string) => TurnStopState | undefined
  setStop: (sid: string, stop: TurnStopState | undefined) => void
  clearTurn: (sid: string) => void
  interrupt: (sessionId: string) => Promise<boolean>
  onStopped: (sid: string) => void
  onFailed: (reason: StopPhase, sid: string) => void
}

export const STOP_NOT_CONFIRMED = 'interrupt_not_confirmed'

export async function requestTurnStop(deps: TurnStopDeps): Promise<boolean> {
  const sid = deps.activeSessionId()
  if (!sid) return false

  const current = deps.stopOf(sid)
  if (current?.phase === 'stopping') return false

  const turn = deps.turnOf(sid)
  const target = turn?.sessionId || sid
  const state: TurnStopState = {
    sessionId: target,
    clientMsgId: turn?.clientMsgId || '',
    phase: 'stopping',
    attempts: (current?.attempts ?? 0) + 1,
  }
  deps.setStop(sid, state)

  let confirmed = false
  try {
    confirmed = (await deps.interrupt(target)) === true
  } catch {
    confirmed = false
  }

  if (!confirmed) {
    deps.setStop(sid, { ...state, phase: 'failed', error: STOP_NOT_CONFIRMED })
    deps.onFailed('failed', sid)
    return false
  }

  deps.setStop(sid, undefined)
  deps.clearTurn(sid)
  deps.onStopped(sid)
  return true
}
