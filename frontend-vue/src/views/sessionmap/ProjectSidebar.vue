<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { Button, Empty, Input, Modal, message } from 'ant-design-vue'
import {
  DownOutlined,
  FolderAddOutlined,
  FolderOpenOutlined,
  LoadingOutlined,
  PlusOutlined,
  RightOutlined,
} from '@ant-design/icons-vue'

import { describeApiError } from '../../utils/apiError'
import { currentDeviceMode } from '../../stores/device'
import { formatRelativeTime } from '../../components/chat/chat-types'
import {
  bindConflictOwner,
  createProject,
  deleteProject,
  listProjectSessions,
  listProjects,
  listUnassignedSessions,
  setDeviceWriteLease,
} from './projectsApi'
import type { ProjectSessionSummary, ProjectSummary } from './types'

const emit = defineEmits<{
  (e: 'open-session', id: string, projectId?: string): void
  (e: 'create-session', projectId: string): void
  (e: 'open-canvas', projectId: string): void
  (e: 'binding-changed'): void
}>()

const { t } = useI18n()

const loading = ref(false)
const projects = ref<ProjectSummary[]>([])
const unassigned = ref<ProjectSessionSummary[]>([])
const sessionsByProject = ref<Record<string, ProjectSessionSummary[]>>({})
const expanded = ref<Set<string>>(new Set())
const loadingProject = ref<string>('')
const creating = ref(false)
const newName = ref('')
const createOpen = ref(false)

const hasAnything = computed(() => projects.value.length > 0 || unassigned.value.length > 0)

const folderPickerAvailable =
  typeof (
    globalThis as { chironDesktop?: { pickDirectory?: unknown } }
  ).chironDesktop?.pickDirectory === 'function'

const tr = (key: string, params?: Record<string, unknown>) => t(key, params ?? {})

async function refresh() {
  loading.value = true
  try {
    const [p, u] = await Promise.all([listProjects(), listUnassignedSessions()])
    projects.value = p
    unassigned.value = u
    await Promise.all([...expanded.value].map(id => loadSessions(id)))
  } catch (err) {
    message.error(describeApiError(err, tr('chat.projects_load_failed')))
  } finally {
    loading.value = false
  }
}

async function loadSessions(projectId: string) {
  loadingProject.value = projectId
  try {
    const list = await listProjectSessions(projectId)
    sessionsByProject.value = { ...sessionsByProject.value, [projectId]: list }
  } catch (err) {
    message.error(describeApiError(err, tr('chat.projects_sessions_load_failed')))
  } finally {
    loadingProject.value = ''
  }
}

async function toggle(projectId: string) {
  const next = new Set(expanded.value)
  if (next.has(projectId)) {
    next.delete(projectId)
  } else {
    next.add(projectId)
    if (!sessionsByProject.value[projectId]) await loadSessions(projectId)
  }
  expanded.value = next
}

function openCreate() {
  newName.value = ''
  createOpen.value = true
}

function afterCreated(project: ProjectSummary) {
  createOpen.value = false
  projects.value = [...projects.value, project]
  expanded.value = new Set([...expanded.value, project.id])
  sessionsByProject.value = { ...sessionsByProject.value, [project.id]: [] }
}

async function createManagedProject() {
  creating.value = true
  try {
    const project = await createProject({
      name: newName.value.trim() || tr('chat.projects_default_name'),
      root_path: '',
    })
    afterCreated(project)
  } catch (err) {
    message.error(describeApiError(err, tr('chat.projects_create_failed')))
  } finally {
    creating.value = false
  }
}

function submitCreate() {
  return folderPickerAvailable ? pickAndCreate() : createManagedProject()
}

async function pickAndCreate() {
  const bridge = (
    globalThis as {
      chironDesktop?: {
        pickDirectory?: () => Promise<{ path: string; name: string } | null>
        getDeviceId?: () => Promise<string | null>
      }
    }
  ).chironDesktop
  if (!bridge?.pickDirectory) {
    message.info(tr('chat.projects_desktop_only'))
    return
  }
  const remote = currentDeviceMode() === 'cloud'
  if (remote) {
    message.warning(tr('chat.projects_remote_path_hint'))
  }
  let deviceId = ''
  if (remote) {
    deviceId = String((await bridge.getDeviceId?.().catch(() => '')) || '')
    if (!deviceId) {
      message.error(tr('chat.projects_device_not_ready'))
      return
    }
  }
  const picked = await bridge.pickDirectory()
  if (!picked) return
  creating.value = true
  try {
    const project = await createProject({
      root_path: picked.path,
      name: newName.value.trim() || picked.name,
      ...(remote ? { provider: 'client' as const, device_id: deviceId } : {}),
    })
    afterCreated(project)
  } catch (err) {
    message.error(describeApiError(err, tr('chat.projects_create_failed')))
  } finally {
    creating.value = false
  }
}

async function assign(sessionId: string, projectId: string) {
  const { bindSession } = await import('./projectsApi')
  try {
    await bindSession(projectId, sessionId, false)
    await refresh()
    await loadSessions(projectId)
    emit('binding-changed')
    return
  } catch (err) {
    const owner = bindConflictOwner(err)
    if (!owner) {
      message.error(describeApiError(err, tr('chat.projects_bind_failed')))
      return
    }
    const ownerName = projects.value.find(p => p.id === owner)?.name || owner
    Modal.confirm({
      title: tr('chat.projects_move_title'),
      content: tr('chat.projects_move_body', { project: ownerName }),
      okText: tr('chat.projects_move_ok'),
      cancelText: tr('common.cancel'),
      onOk: async () => {
        await bindSession(projectId, sessionId, true)
        await refresh()
        await loadSessions(projectId)
        emit('binding-changed')
      },
    })
  }
}

async function removeFromProject(projectId: string, sessionId: string) {
  const { unbindSession } = await import('./projectsApi')
  await unbindSession(projectId, sessionId)
  await refresh()
  await loadSessions(projectId)
  emit('binding-changed')
  message.success(tr('chat.projects_unbind_done'))
}

function removeProject(project: ProjectSummary) {
  Modal.confirm({
    title: tr('chat.projects_delete_title', { name: project.name }),
    content: tr('chat.projects_delete_body'),
    okText: tr('common.delete'),
    okType: 'danger',
    cancelText: tr('common.cancel'),
    onOk: async () => {
      await deleteProject(project.id)
      const next = new Set(expanded.value)
      next.delete(project.id)
      expanded.value = next
      await refresh()
      message.success(tr('chat.projects_delete_done'))
    },
  })
}

async function toggleDeviceWrite(project: ProjectSummary) {
  if (project.provider !== 'client') return
  if (!project.write_allowed) {
    Modal.confirm({
      title: tr('chat.projects_write_title', { name: project.name }),
      content: tr('chat.projects_write_body'),
      okText: tr('chat.projects_write_allow'),
      cancelText: tr('common.cancel'),
      onOk: async () => {
        try {
          const allowed = await setDeviceWriteLease(project.id, true)
          applyWriteAllowed(project.id, allowed)
          message.success(tr('chat.projects_write_done'))
        } catch (err) {
          message.error(describeApiError(err, tr('chat.projects_write_failed')))
          throw err
        }
      },
    })
    return
  }
  Modal.confirm({
    title: tr('chat.projects_write_revoke'),
    content: tr('chat.projects_write_revoke_body'),
    okText: tr('chat.projects_write_revoke'),
    okType: 'danger',
    cancelText: tr('common.cancel'),
    onOk: async () => {
      try {
        const allowed = await setDeviceWriteLease(project.id, false)
        applyWriteAllowed(project.id, allowed)
        message.success(tr('chat.projects_write_revoked'))
      } catch (err) {
        message.error(describeApiError(err, tr('chat.projects_write_failed')))
        throw err
      }
    },
  })
}

function applyWriteAllowed(id: string, allowed: boolean) {
  projects.value = projects.value.map(p => (p.id === id ? { ...p, write_allowed: allowed } : p))
}

function relative(iso: string) {
  return iso ? formatRelativeTime(iso, (k: string, p?: Record<string, unknown>) => t(k, p ?? {})) : ''
}

onMounted(refresh)

defineExpose({ refresh })
</script>

<template>
  <div class="proj-panel">
    <div class="proj-toolbar">
      <span class="proj-heading">{{ tr('chat.projects_title') }}</span>
      <Button
        type="text"
        size="small"
        class="proj-add"
        :title="tr('chat.projects_new')"
        @click="openCreate"
      >
        <template #icon>
          <FolderAddOutlined />
        </template>
      </Button>
    </div>

    <div class="proj-scroll scroll-fade">
      <div
        v-if="loading && !hasAnything"
        class="proj-empty"
      >
        <LoadingOutlined /> {{ tr('common.loading') }}
      </div>
      <div
        v-else-if="!hasAnything"
        class="proj-empty"
      >
        <Empty
          :image="Empty.PRESENTED_IMAGE_SIMPLE"
          :description="tr('chat.projects_empty')"
        />
      </div>

      <template v-else>
        <div
          v-for="p in projects"
          :key="p.id"
          class="proj-group"
        >
          <div
            class="proj-row"
            role="button"
            tabindex="0"
            :aria-expanded="expanded.has(p.id)"
            @click="toggle(p.id)"
            @keydown.enter.prevent="toggle(p.id)"
            @keydown.space.prevent="toggle(p.id)"
          >
            <component
              :is="expanded.has(p.id) ? DownOutlined : RightOutlined"
              class="proj-caret"
            />
            <FolderOpenOutlined class="proj-icon" />
            <div class="proj-info">
              <span class="proj-name">{{ p.name }}</span>
              <span
                class="proj-path"
                :title="p.root_path"
              >{{ p.root_path }}</span>
            </div>
            <span class="proj-count">{{ p.session_count }}</span>
            <Button
              type="text"
              size="small"
              class="proj-act"
              :title="tr('chat.projects_open_canvas')"
              @click.stop="emit('open-canvas', p.id)"
            >
              {{ tr('common.map') }}
            </Button>
            <Button
              v-if="p.provider === 'client'"
              type="text"
              size="small"
              class="proj-act"
              :title="p.write_allowed ? tr('chat.projects_write_revoke_body') : tr('chat.projects_write_allow')"
              @click.stop="toggleDeviceWrite(p)"
            >
              {{ p.write_allowed ? tr('chat.projects_write_writable') : tr('chat.projects_write_readonly') }}
            </Button>
            <Button
              type="text"
              size="small"
              class="proj-act is-danger"
              :title="tr('chat.projects_delete')"
              @click.stop="removeProject(p)"
            >
              {{ tr('common.delete') }}
            </Button>
          </div>

          <div
            v-if="expanded.has(p.id)"
            class="proj-children"
          >
            <div
              v-if="loadingProject === p.id && !sessionsByProject[p.id]"
              class="proj-empty is-inline"
            >
              <LoadingOutlined /> {{ tr('common.loading') }}
            </div>
            <div
              v-else-if="!(sessionsByProject[p.id] || []).length"
              class="proj-empty is-inline"
            >
              {{ tr('chat.projects_no_sessions') }}
            </div>
            <div
              v-for="s in sessionsByProject[p.id] || []"
              :key="s.id"
              class="proj-session"
              role="button"
              tabindex="0"
              @click="emit('open-session', s.id, p.id)"
              @keydown.enter.prevent="emit('open-session', s.id, p.id)"
            >
              <span class="proj-session-title">{{ s.title || tr('chat.new_conversation') }}</span>
              <span class="proj-session-time">{{ relative(s.updated_at) }}</span>
              <Button
                type="text"
                size="small"
                class="proj-act"
                :title="tr('chat.projects_unbind')"
                @click.stop="removeFromProject(p.id, s.id)"
              >
                {{ tr('chat.projects_unbind_short') }}
              </Button>
            </div>
            <Button
              type="link"
              size="small"
              class="proj-new-session"
              @click="emit('create-session', p.id)"
            >
              <template #icon>
                <PlusOutlined />
              </template>
              {{ tr('chat.new_conversation') }}
            </Button>
          </div>
        </div>

        <div
          v-if="unassigned.length"
          class="proj-group is-unassigned"
        >
          <div class="proj-row is-static">
            <span class="proj-caret" />
            <div class="proj-info">
              <span class="proj-name">{{ tr('chat.projects_unassigned') }}</span>
            </div>
            <span class="proj-count">{{ unassigned.length }}</span>
          </div>
          <div class="proj-children">
            <div
              v-for="s in unassigned"
              :key="s.id"
              class="proj-session"
              role="button"
              tabindex="0"
              @click="emit('open-session', s.id)"
              @keydown.enter.prevent="emit('open-session', s.id)"
            >
              <span class="proj-session-title">{{ s.title || tr('chat.new_conversation') }}</span>
              <span class="proj-session-time">{{ relative(s.updated_at) }}</span>
              <select
                class="proj-assign"
                :aria-label="tr('chat.projects_assign_to')"
                :value="''"
                @click.stop
                @change="(e: Event) => assign(s.id, (e.target as HTMLSelectElement).value)"
              >
                <option value="">
                  {{ tr('chat.projects_assign_to') }}
                </option>
                <option
                  v-for="p in projects"
                  :key="p.id"
                  :value="p.id"
                >
                  {{ p.name }}
                </option>
              </select>
            </div>
          </div>
        </div>
      </template>
    </div>

    <Modal
      v-model:open="createOpen"
      :title="tr('chat.projects_new')"
      :ok-text="folderPickerAvailable ? tr('chat.projects_pick_folder') : tr('common.create')"
      :cancel-text="tr('common.cancel')"
      :confirm-loading="creating"
      @ok="submitCreate"
    >
      <Input
        v-model:value="newName"
        :placeholder="tr('chat.projects_name_placeholder')"
        :aria-label="tr('chat.projects_name_placeholder')"
      />
      <p class="proj-hint">
        {{ folderPickerAvailable ? tr('chat.projects_pick_hint') : tr('chat.projects_managed_hint') }}
      </p>
    </Modal>
  </div>
</template>

<style scoped>
.proj-panel { display: flex; flex-direction: column; min-height: 0; flex: 1; }
.proj-toolbar { flex: none; display: flex; align-items: center; justify-content: space-between; padding: 6px 12px 2px; }
.proj-heading { font-size: var(--fs-sm); font-weight: 600; color: var(--text-secondary); text-transform: uppercase; letter-spacing: 0.04em; }
.proj-scroll { flex: 1; overflow-y: auto; padding: 4px 6px 12px; scrollbar-width: thin; scrollbar-color: var(--text-disabled) transparent; }
.proj-empty { padding: 16px 10px; text-align: center; color: var(--text-tertiary); font-size: var(--fs-sm); }
.proj-empty.is-inline { padding: 8px 10px; text-align: start; }
.proj-group { margin-bottom: 2px; }
.proj-row { display: flex; align-items: center; gap: 6px; padding: 6px 8px; border-radius: var(--radius-sm, 6px); cursor: pointer; }
.proj-row:hover { background: var(--bg-hover); }
.proj-row.is-static { cursor: default; }
.proj-caret { width: 12px; flex: none; font-size: var(--fs-xs); color: var(--text-tertiary); }
.proj-icon { flex: none; color: var(--text-secondary); }
.proj-info { display: flex; flex-direction: column; min-width: 0; flex: 1; }
.proj-name { font-size: var(--fs-sm); color: var(--text-primary); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.proj-path { font-size: var(--fs-xs); color: var(--text-tertiary); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; direction: ltr; }
.proj-count { flex: none; font-size: var(--fs-xs); color: var(--text-tertiary); min-width: 16px; text-align: center; }
.proj-act { flex: none; font-size: var(--fs-xs); padding: 0 4px; color: var(--text-secondary); }
.proj-act.is-danger { color: var(--color-danger, var(--text-secondary)); }
.proj-children { padding-inline-start: 24px; }
.proj-session { display: flex; align-items: center; gap: 6px; padding: 5px 8px; border-radius: var(--radius-sm, 6px); cursor: pointer; }
.proj-session:hover { background: var(--bg-hover); }
.proj-session-title { flex: 1; min-width: 0; font-size: var(--fs-sm); color: var(--text-primary); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.proj-session-time { flex: none; font-size: var(--fs-xs); color: var(--text-tertiary); }
.proj-new-session { padding-inline-start: 4px; font-size: var(--fs-sm); }
.proj-assign { flex: none; max-width: 84px; font-size: var(--fs-xs); color: var(--text-secondary); background: transparent; border: 1px solid var(--border-color); border-radius: var(--radius-sm, 6px); padding: 1px 2px; }
.proj-hint { margin-top: 8px; font-size: var(--fs-sm); color: var(--text-tertiary); }
</style>
