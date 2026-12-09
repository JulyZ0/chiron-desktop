import { ref, type Ref } from 'vue'
import { message } from 'ant-design-vue'
import type { UploadFile, UploadProps } from 'ant-design-vue'
import { useI18n } from 'vue-i18n'
import { createChunkUpload } from '../utils/uploader'

export type UploadRequestOptions = Parameters<NonNullable<UploadProps['customRequest']>>[0]

interface UploadState {
  progress: number
  status: 'uploading' | 'success' | 'error'
  error?: string
  name?: string
}

export function useMediaUpload(opts: {
  parentId: Ref<string>
  onUploaded: () => void | Promise<void>
}) {
  const { t: tr } = useI18n()

  const uploadFileList = ref<UploadFile[]>([])
  const uploadingFiles = ref<Map<string, UploadState>>(new Map())

  function uploadErrorText(err: unknown, fallback: string): string {
    return err instanceof Error && err.message ? err.message : fallback
  }

  function toUploadError(err: unknown): Error {
    if (err instanceof Error) return err
    return new Error(typeof err === 'string' ? err : String(err))
  }

  function uploadOne(
    file: File,
    extra: {
      parentId?: string
      notify?: boolean
      refresh?: boolean
      onProgress?: (pct: number) => void
    } = {},
  ): Promise<void> {
    const parentId = extra.parentId ?? opts.parentId.value
    const notify = extra.notify !== false
    const refresh = extra.refresh !== false
    const fileId = `${parentId || 'root'}:${file.name}:${file.size}:${file.lastModified}`
    uploadingFiles.value.set(fileId, { progress: 0, status: 'uploading', name: file.name })

    let lastError: unknown = null
    const markError = (fallback: string) =>
      uploadingFiles.value.set(fileId, {
        progress: 0,
        status: 'error',
        name: file.name,
        error: uploadErrorText(lastError, fallback),
      })

    return createChunkUpload(file, { purpose: 'media', parentId })
      .then((handle) => {
        handle.onProgress((p) => {
          extra.onProgress?.(p)
          const current = uploadingFiles.value.get(fileId)
          if (current) uploadingFiles.value.set(fileId, { ...current, progress: p })
        })
        return handle.done
          .then(() => {
            uploadingFiles.value.set(fileId, {
              progress: 100,
              status: 'success',
              name: file.name,
            })
            if (notify) message.success(tr('common.uploaded_name', { name: file.name }))
            setTimeout(() => uploadingFiles.value.delete(fileId), 3000)
          })
          .catch((err: unknown) => {
            lastError = err
            markError(tr('errors.unknown_error'))
            if (notify) {
              message.error(tr('errors.upload_failed_name_reason', {
                name: file.name,
                reason: uploadErrorText(err, tr('errors.unknown_error')),
              }))
            }
            throw err
          })
          .finally(() => { if (refresh) opts.onUploaded() })
      })
      .catch((err: unknown) => {
        lastError = err
        if (uploadingFiles.value.get(fileId)?.status !== 'error') {
          markError(tr('errors.initialization_failed'))
          if (notify) {
            message.error(tr('errors.upload_failed_name_init_failed', { name: file.name }))
          }
        }
        throw err
      })
  }

  function handleUploadRequest(options: UploadRequestOptions) {
    const { file, onProgress, onSuccess, onError } = options
    if (!(file instanceof File)) {
      onError?.(new Error('unsupported upload payload'))
      return
    }
    uploadOne(file, { onProgress: (pct) => onProgress?.({ percent: pct }) })
      .then(() => onSuccess?.(null))
      .catch((err: unknown) => onError?.(toUploadError(err)))
  }

  function pauseAllUploads() {
    message.info(tr('common.pause_feature_in_development'))
  }

  async function retryFailedUploads() {
    const failedEntries = Array.from(uploadingFiles.value.entries())
      .filter(([, state]) => state.status === 'error')

    if (failedEntries.length === 0) {
      message.info(tr('errors.no_failed_upload_tasks'))
      return
    }

    message.info(tr('errors.retrying_n_failed_uploads', { n: failedEntries.length }))

    const uploadWithRetry = async (fileId: string, maxRetries: number = 3) => {
      for (let attempt = 1; attempt <= maxRetries; attempt++) {
        try {
          uploadingFiles.value.set(fileId, {
            progress: 0,
            status: 'uploading',
            error: undefined,
          })

          message.warning(tr('media.please_re_select_the_file_to_retry_id', { id: fileId }))
          return true
        } catch {

          if (attempt < maxRetries) {
            const delay = Math.pow(2, attempt - 1) * 1000
            await new Promise(resolve => setTimeout(resolve, delay))
          }
        }
      }

      uploadingFiles.value.set(fileId, {
        progress: 0,
        status: 'error',
        error: tr('errors.still_failed_after_n_retries', { n: maxRetries }),
      })
      return false
    }

    const results = await Promise.all(
      failedEntries.map(([fileId]) => uploadWithRetry(fileId)),
    )

    const successCount = results.filter(r => r).length
    const failCount = results.length - successCount

    if (successCount > 0) {
      message.success(tr('common.retried_n_uploads_successfully', { n: successCount }))
    }
    if (failCount > 0) {
      message.error(tr('errors.n_uploads_failed_after_retry_please_re_upload_manually', { n: failCount }))
    }
  }

  function clearCompletedUploads() {
    for (const [key, state] of uploadingFiles.value.entries()) {
      if (state.status === 'success') {
        uploadingFiles.value.delete(key)
      }
    }
    message.success(tr('common.completed_upload_records_cleared'))
  }

  return {
    uploadFileList,
    uploadingFiles,
    handleUploadRequest,
    uploadOne,
    pauseAllUploads,
    retryFailedUploads,
    clearCompletedUploads,
  }
}
