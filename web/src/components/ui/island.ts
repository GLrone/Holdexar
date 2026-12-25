import { activityManager } from './activity/activityManager.ts'
import { islandController } from './activity/islandController.ts'

export type IslandTone = 'success' | 'error' | 'warning' | 'info' | 'progress'

export interface IslandNotice {
  id: number
  tone: IslandTone
  text: string
  detail: string
  sticky: boolean
  duration: number
  retry: (() => void) | null
  to: string
  toLabel: string
  iconImageUrl?: string
  replaceKey?: string
}

const QUEUE_MAX = 4
let seq = 0

export function pushNotice(notice: Omit<IslandNotice, 'id'>): number {
  const id = ++seq
  const replaceKey = notice.tone === 'success' ? notice.replaceKey : undefined
  if (replaceKey) {
    const previous = activityManager.activities.find(item =>
      item.source === 'notice' && item.tone === 'success' && item.metadata?.replaceKey === replaceKey,
    )
    if (previous) activityManager.remove(previous.id)
  }
  activityManager.register({
    id: `notice:${id}`,
    source: 'notice',
    kind: 'notice',
    status: notice.tone === 'error' ? 'failed' : (notice.sticky ? 'running' : 'success'),
    title: notice.text,
    metadata: replaceKey ? { replaceKey } : undefined,
    detail: notice.detail,
    iconImageUrl: notice.iconImageUrl,
    tone: notice.tone,
    duration: notice.sticky ? 0 : notice.duration,
    retry: notice.retry,
    to: notice.to,
    toLabel: notice.toLabel,
    needsAttention: notice.tone === 'error',
  })
  const notices = activityManager.activities.filter(a => a.source === 'notice' && a.status !== 'running')
  if (notices.length > QUEUE_MAX) {
    const overflow = notices.find(a => !a.needsAttention && a.id !== islandController.pinnedId && a.id !== islandController.expandedId)
    activityManager.remove((overflow ?? notices[0]).id)
  }
  return id
}

export function dropNotice(id: number) {
  activityManager.remove(`notice:${id}`)
}

export function updateNotice(id: number, text: string) {
  activityManager.update(`notice:${id}`, { title: text })
}

export function setExpanded(on: boolean) {
  islandController.requestExpanded(on)
}

export function beginTask(key: string, text: string, opts?: {
  background?: boolean
  percent?: number | null; to?: string; toLabel?: string; cancel?: (() => void) | null; cancelLabel?: string
}) {
  activityManager.register({
    id: `task:${key}`,
    source: key.split('-')[0] || 'task',
    kind: 'task',
    status: 'running',
    metadata: { background: !!opts?.background },
    title: text,
    progress: opts?.percent ?? null,
    to: opts?.to ?? '',
    toLabel: opts?.toLabel,
    cancel: opts?.cancel,
    cancelLabel: opts?.cancelLabel,
    needsAttention: false,
  })
}

export function updateTask(key: string, text: string, percent?: number | null) {
  activityManager.update(`task:${key}`, {
    title: text,
    ...(percent !== undefined ? { progress: percent } : {}),
  })
}

export function endTask(key: string) {
  activityManager.remove(`task:${key}`)
}
