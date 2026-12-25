import type { GroupTotal } from '@/api/groupQuotes'

export function comparisonLabel({ reason, savingFen }: Pick<GroupTotal, 'reason' | 'savingFen'>) {
  if (reason) return `pool.buy.compare.${reason}` as const
  if (savingFen === null) return 'pool.buy.compare.current'
  if (savingFen === 0) return 'pool.buy.compare.same'
  return savingFen > 0 ? 'pool.buy.compare.cheaper' : 'pool.buy.compare.costlier'
}
