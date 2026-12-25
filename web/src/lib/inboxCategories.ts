import type { InboxCategory } from '@/api/client'
import type { MessageKey } from '@/locales'

export type InboxKind = Exclude<InboxCategory, 'all'>

/** 收件箱分类的词条表，键的书写顺序即展示顺序；桌面铃铛与手机收件箱共用。 */
export const INBOX_LABEL_KEYS: Record<InboxKind, MessageKey> = {
  new_low: 'shell.inbox.cat.new_low',
  low_match: 'shell.inbox.cat.low_match',
  drop: 'shell.inbox.cat.drop',
  discount: 'shell.inbox.cat.discount',
  free: 'shell.inbox.cat.free',
  watch_update: 'shell.inbox.cat.watch_update',
  system_error: 'shell.inbox.cat.system_error',
}

export const inboxKinds = (): InboxKind[] => Object.keys(INBOX_LABEL_KEYS) as InboxKind[]
