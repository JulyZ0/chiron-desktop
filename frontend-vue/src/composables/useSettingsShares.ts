import { copyTextOrThrow } from '../utils/clipboard'
import { ref } from 'vue'
import { message } from 'ant-design-vue'
import { useI18n } from 'vue-i18n'
import { api } from '../api'
import { serverErrorMessage } from '../utils/apiError'
import { resolveShareUrl, safeShareUrl, ShareLinkUnavailableError } from '../utils/shareLink'
import { tallyCache, scheduleTally } from '../utils/tallyCache'

export interface ShareItem {
  share_id: string
  session_id: string
  title: string
  message_count: number
  created_at: string
  url?: string
}

export function useSettingsShares() {
  const { t } = useI18n()

  const shares = ref<ShareItem[]>([])
  const sharesLoading = ref(false)
  const revoking = ref('')

  async function fetchShares(): Promise<ShareItem[]> {
    const { data } = await api.get('/v1/shares')
    return data?.data?.items ?? []
  }

  async function loadShares() {
    sharesLoading.value = true
    try {
      shares.value = await tallyCache.load('shares', fetchShares, { force: true })
    } catch (e) {
      message.error(serverErrorMessage(e, t('errors.failed_to_load_shares')))
    } finally {
      sharesLoading.value = false
    }
  }

  function openShares() {
    return scheduleTally(
      tallyCache,
      'shares',
      fetchShares,
      (items) => {
        shares.value = items
        sharesLoading.value = false
      },
      {
        onStart: () => { sharesLoading.value = true },
        onError: (e) => {
          sharesLoading.value = false
          message.error(serverErrorMessage(e, t('errors.failed_to_load_shares')))
        },
      },
    )
  }

  async function handleRevokeShare(item: ShareItem) {
    revoking.value = item.share_id
    try {
      await api.delete(`/v1/conversations/${item.session_id}/share`)
      message.success(t('common.sharing_canceled'))
      await loadShares()
    } catch (e) {
      message.error(serverErrorMessage(e, t('errors.failed_to_cancel_sharing')))
    } finally {
      revoking.value = ''
    }
  }

  function shareURL(item: ShareItem): string {
    return safeShareUrl(item?.url, window.location.origin, item?.share_id || '')
  }

  async function copyShareURL(item: ShareItem) {
    try {
      const url = resolveShareUrl(item?.url, window.location.origin, item?.share_id || '')
      await copyTextOrThrow(url)
      message.success(t('common.share_link_copied'))
    } catch (e) {
      if (e instanceof ShareLinkUnavailableError) {
        message.error(t('errors.share_link_unavailable_please_configure_public_base_url'))
        return
      }
      message.warning(t('errors.copy_failed_please_copy_manually'))
    }
  }

  return {
    shares,
    sharesLoading,
    revoking,
    loadShares,
    openShares,
    handleRevokeShare,
    shareURL,
    copyShareURL,
  }
}
