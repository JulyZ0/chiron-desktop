export interface SessionMapNode {
  id: string
  session_id?: string
  parent_node_id?: string
  edge_kind?: string
  x: number
  y: number
  title?: string
  color?: string
  collapsed?: boolean
  hidden?: boolean
  pinned?: boolean
  branch_from_seq?: number
  created_at?: string
  updated_at?: string
}

export interface MapViewport {
  x?: number
  y?: number
  zoom?: number
}

export interface SessionMapWorkspace {
  id: string
  name: string
  viewport: MapViewport
  nodes: SessionMapNode[]
  created_at?: string
  updated_at?: string
}

export interface WorkspaceSummary {
  id: string
  name: string
}

export interface SaveWorkspaceResult {
  saved: boolean
  nodes?: number
  degraded?: boolean
}

export interface ForkNodeHint {
  fork_endpoint: string
  from_index: number
  parent_node_id: string
  hint?: string
}

export interface ForkResult {
  session_id: string
  parent_session_id: string
  branch_from_seq: number
  copied: number
}

export interface ForkPoint {
  index: number
  role: string
  preview: string
  created_at: string
}

export interface ForkPointsResult {
  points: ForkPoint[]
  total: number
}

export type BranchMode = 'truncate' | 'condense'

export interface BranchRequest {
  from_index: number
  keep_tail?: number
  mode: BranchMode
  title?: string
}

export interface BranchResult {
  session_id: string
  parent_session_id: string
  branch_from_seq: number
  branch_mode: BranchMode
  branch_state: 'pending' | 'ready' | 'failed' | ''
  copied: number
  condensed: boolean
}


export interface ProjectSummary {
  id: string
  name: string
  root_path: string
  sort_index: number
  session_count: number
  last_active_at: string
  updated_at: string
  provider?: 'server' | 'client'
  device_id?: string
  write_allowed?: boolean
}

export interface ProjectSessionSummary {
  id: string
  title: string
  status: string
  updated_at: string
  pinned: boolean
  bound_at: string
}

export interface ProjectDraft {
  name?: string
  root_path?: string
  sort_index?: number
  provider?: 'server' | 'client'
  device_id?: string
}

export interface ProjectBindConflict {
  owner_project_id: string
}

