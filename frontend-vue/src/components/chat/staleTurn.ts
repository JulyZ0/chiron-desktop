// 「这一轮是不是已经死掉了」的判定。
//
// 背景（这是桌面端长期存在的两个症状的共同根因）：
//   - agent 已经答完，界面却一直显示「生成中」；
//   - 同一段时间里 markdown 一直不渲染（MessageItem 在 item.streaming 为真时
//     走纯文本快路径）。
// 两者都由同一个标记驱动：`loading`（跑状态）与 `item.streaming`（流式项）。
// 而它们**只由终态事件翻转**——`done` / `turn_done` / `error` / `guardrail_blocked`。
//
// 桌面模式走 Wails 事件桥（见 api/sseBridge.ts）：`openEventStream` 一旦走桥就
// 直接 return，外层那套「心跳看门狗 + autoReconnect + onError」**全部被跳过**，
// 而桥本身没有任何静默检测。于是只要丢一帧终态事件，就真的永久卡住。
//
// 这里给出一个不依赖传输的兜底判定：静默够久、且没有任何「正在等东西」的迹象时，
// 认为这一轮已经结束，让调用方补一次收尾。
//
// 保守性是第一位的——宁可多转一会儿，也不能把正在跑的回合掐死：
//   - 还有工具在跑（tool_call.status === 'running'）→ 不收尾，工具可能正跑几分钟；
//   - 还有待审批/待回答 → 不收尾，那是人在拖时间，不是事件丢了；
//   - 从未收到过任何帧（lastFrameAt <= 0）→ 不收尾，交给建流/建会话的错误路径。
export const TURN_SILENCE_FINALIZE_MS = 20_000

export interface StaleTurnProbe {
  /** 该会话是否处于「生成中」。 */
  loading: boolean
  /** 最近一帧事件的时间戳（ms）；0 表示这一轮还没收到任何帧。 */
  lastFrameAt: number
  /** 当前时间戳（ms）。 */
  now: number
  /** 仍在运行中的工具调用数量。 */
  runningTools: number
  /** 待审批 + 待回答的数量。 */
  pendingInteractions: number
}

export function shouldFinalizeStaleTurn(probe: StaleTurnProbe): boolean {
  if (!probe.loading) return false
  if (probe.pendingInteractions > 0) return false
  if (probe.runningTools > 0) return false
  if (!Number.isFinite(probe.lastFrameAt) || probe.lastFrameAt <= 0) return false
  if (!Number.isFinite(probe.now)) return false
  return probe.now - probe.lastFrameAt >= TURN_SILENCE_FINALIZE_MS
}
