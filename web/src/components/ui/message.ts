import { dropNotice, pushNotice, updateNotice } from './island'

export type MessageType = 'success' | 'error' | 'warning' | 'info'

/** 结果消息的可选补充：展开面正文、原地重试、详情跳转 */
export interface MessageOptions {
  /** 显示时长（ms） */
  duration?: number
  /** 展开态正文，一句话说清发生了什么 */
  detail?: string
  /** 展开态「重试」动作的回调；不给则该按钮不出现 */
  retry?: () => void
  /** 展开态详情动作的跳转目标路由；不给则按语义给默认落点 */
  to?: string
  /** 详情动作按钮文案 */
  toLabel?: string
  /** 消息明确对应单款游戏时使用的封面图 */
  iconImageUrl?: string
  /** 同一操作只展示最近一次成功的结果。 */
  replaceKey?: string
}

const DEFAULT_DURATION = 2400

function normalize(opts?: number | MessageOptions): MessageOptions {
  return typeof opts === 'number' ? { duration: opts } : (opts ?? {})
}

function show(type: MessageType, text: string, opts?: number | MessageOptions): number {
  const o = normalize(opts)
  return pushNotice({
    tone: type,
    text,
    detail: o.detail ?? '',
    sticky: false,
    duration: o.duration ?? DEFAULT_DURATION,
    retry: o.retry ?? null,
    to: o.to ?? '',
    toLabel: o.toLabel ?? '',
    iconImageUrl: o.iconImageUrl,
    replaceKey: o.replaceKey,
  })
}

/** 进行中提示由发起方在 finally 调用返回的关闭函数。 */
function showLoading(text: string, detail = ''): () => void {
  const id = pushNotice({
    tone: 'progress',
    text,
    detail,
    sticky: true,
    duration: 0,
    retry: null,
    to: '',
    toLabel: '',
  })
  return () => dropNotice(id)
}

/** 进度气泡句柄：update 换文案（轮询方携带实时数字），close 主动收场 */
export interface ProgressToast {
  update: (text: string) => void
  close: () => void
}

/** 进度气泡：可更新文本的进行中项，占住展示槽位直至主动收场 */
function showProgress(text: string, detail = ''): ProgressToast {
  const id = pushNotice({
    tone: 'progress',
    text,
    detail,
    sticky: true,
    duration: 0,
    retry: null,
    to: '',
    toLabel: '',
  })
  return {
    update: (next: string) => updateNotice(id, next),
    close: () => dropNotice(id),
  }
}

export const message = {
  /** 末位传 number 为显示时长；传对象可附带详情 / 重试 / 跳转 */
  success: (text: string, opts?: number | MessageOptions) => show('success', text, opts),
  error: (text: string, opts?: number | MessageOptions) => show('error', text, opts),
  warning: (text: string, opts?: number | MessageOptions) => show('warning', text, opts),
  info: (text: string, opts?: number | MessageOptions) => show('info', text, opts),
  loading: showLoading,
  progress: showProgress,
}
