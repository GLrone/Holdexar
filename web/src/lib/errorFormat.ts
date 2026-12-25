/**
 * 纯函数异常文案格式化器：可供运行期 errorText() 与 Node 单测共用。
 */
const NETWORK_RE =
  /failed to fetch|networkerror|load failed|network request failed|err_(name_not_resolved|connection)/i

function isAbort(cause: unknown): boolean {
  return cause instanceof DOMException && cause.name === 'AbortError'
}

interface HttpLikeError {
  status: number
  message: string
}

function asHttpError(cause: unknown): HttpLikeError | null {
  if (
    cause instanceof Error &&
    'status' in cause &&
    typeof (cause as { status: unknown }).status === 'number'
  ) {
    return {
      status: (cause as { status: number }).status,
      message: cause.message,
    }
  }
  return null
}

export function formatErrorText(cause: unknown, t: (key: string) => string): string {
  const apiErr = asHttpError(cause)
  if (apiErr) {
    if (apiErr.status === 401) return t('common.error.auth')
    if (apiErr.status === 408) return t('common.error.timeout')
    if (apiErr.status === 429) return t('common.error.rateLimit')
    if (apiErr.status === 403) {
      const msg = apiErr.message.trim()
      if (msg && !/^HTTP \d+$/.test(msg)) return t('common.error.prefix') + msg
      return t('common.error.forbidden')
    }
    if (apiErr.status >= 500) return t('common.error.server')
    if (/^HTTP \d+$/.test(apiErr.message)) return t('common.error.request')
    return t('common.error.prefix') + apiErr.message
  }
  const message = cause instanceof Error ? cause.message : String(cause)
  if (isAbort(cause) || NETWORK_RE.test(message)) return t('common.error.network')
  const detail = message.trim()
  return detail ? t('common.error.prefix') + detail : t('common.error.request')
}
