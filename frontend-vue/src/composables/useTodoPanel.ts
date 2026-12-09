import { computed, ref } from 'vue'

import {
  EMPTY_BOARD,
  projectTodoBoard,
  shouldApply,
  type TodoBoard,
} from '../components/chat/todoProjection'

const COLLAPSED_STORAGE_KEY = 'chiron.todoPanel.collapsed'

export function useTodoPanel() {
  const boards = ref<Record<string, TodoBoard>>({})

  const collapsed = ref<boolean>(readCollapsed())

  function readCollapsed(): boolean {
    try {
      return window.localStorage.getItem(COLLAPSED_STORAGE_KEY) === '1'
    } catch {
      return false
    }
  }

  function toggleCollapsed(): void {
    collapsed.value = !collapsed.value
    try {
      window.localStorage.setItem(COLLAPSED_STORAGE_KEY, collapsed.value ? '1' : '0')
    } catch {
    }
  }

  function setBoard(sessionId: string, board: TodoBoard, revision = 0): void {
    if (!sessionId || board.rows.length === 0) return
    boards.value = { ...boards.value, [sessionId]: { ...board, revision } }
  }

  function applyEvent(
    sessionId: string,
    todos: unknown,
    revision?: unknown,
  ): boolean {
    if (!sessionId) return false
    const current = boards.value[sessionId]?.revision ?? 0
    if (!shouldApply({ revision }, current)) return false
    const next = projectTodoBoard(todos, Number.isFinite(Number(revision)) ? Number(revision) : current + 1)
    boards.value = { ...boards.value, [sessionId]: next }
    return true
  }

  function clear(sessionId: string): void {
    if (!sessionId || !(sessionId in boards.value)) return
    const next = { ...boards.value }
    delete next[sessionId]
    boards.value = next
  }

  function clearAll(): void {
    boards.value = {}
  }

  function boardOf(sessionId: string): TodoBoard {
    return boards.value[sessionId] ?? EMPTY_BOARD
  }

  function hasTodos(sessionId: string): boolean {
    return boardOf(sessionId).rows.length > 0
  }

  return {
    boards,
    collapsed: computed(() => collapsed.value),
    toggleCollapsed,
    applyEvent,
    setBoard,
    clear,
    clearAll,
    boardOf,
    hasTodos,
  }
}
