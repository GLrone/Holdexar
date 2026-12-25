/**
 * 异常 → 用户可读文案：catch 出口的统一收敛层（message.error(errorText(e))）。
 *
 * 已知类别（网络/401/403/408/429/5xx）映射词典词条（结果+影响+下一步）；其余错误保留
 * 原始 message 但加统一前缀——不吞异常细节，高级用户仍可从后半句排障。
 */
import { useI18n } from '@/locales'
import { formatErrorText } from './errorFormat'

export function errorText(cause: unknown): string {
  const { t } = useI18n()
  return formatErrorText(cause, (key) => t(key as Parameters<typeof t>[0]))
}
