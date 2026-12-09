import { message } from 'ant-design-vue'

export const NOTIFY_OK_DURATION = 2.5
export const NOTIFY_ERROR_DURATION = 4

export const notify = {
  success: (content: string) => message.success({ content, duration: NOTIFY_OK_DURATION }),
  warning: (content: string) => message.warning({ content, duration: NOTIFY_OK_DURATION }),
  info: (content: string) => message.info({ content, duration: NOTIFY_OK_DURATION }),
  error: (content: string) => message.error({ content, duration: NOTIFY_ERROR_DURATION }),
}
