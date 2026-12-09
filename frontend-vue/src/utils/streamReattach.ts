export interface ReconnectPlan {
  refreshHistory: boolean
  reattachStream: boolean
  sinceEventId: string
}

export interface ReconnectState {
  sessionId: string
  wasLoading: boolean
  lastEventId: string
}

export function planReconnect(state: ReconnectState): ReconnectPlan {
  const hasSession = Boolean(state.sessionId)
  if (!hasSession) {
    return { refreshHistory: false, reattachStream: false, sinceEventId: '' }
  }
  return {
    refreshHistory: true,
    reattachStream: Boolean(state.wasLoading),
    sinceEventId: state.wasLoading ? String(state.lastEventId || '') : '',
  }
}
