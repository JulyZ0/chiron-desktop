import zhCN from 'ant-design-vue/es/locale/zh_CN'
import enUS from 'ant-design-vue/es/locale/en_US'
import arEG from 'ant-design-vue/es/locale/ar_EG'

export type LocaleCode = 'zh-CN' | 'en-US' | 'ar'

export interface LanguageMeta {
  code: LocaleCode
  nativeName: string
  dir: 'ltr' | 'rtl'
  antd: typeof zhCN
  dayjs: string
}

export const DEFAULT_LOCALE = 'zh-CN'

export const LANGUAGES: LanguageMeta[] = [
  { code: 'zh-CN', nativeName: '简体中文', dir: 'ltr', antd: zhCN, dayjs: 'zh-cn' },
  { code: 'en-US', nativeName: 'English', dir: 'ltr', antd: enUS, dayjs: 'en' },
  { code: 'ar', nativeName: 'العربية', dir: 'rtl', antd: arEG, dayjs: 'ar' },
]

export function languageMeta(code: string | undefined | null): LanguageMeta {
  return LANGUAGES.find(l => l.code === code) ?? LANGUAGES[0]
}

export function isSupported(code: string | undefined | null): boolean {
  return !!code && LANGUAGES.some(l => l.code === code)
}
