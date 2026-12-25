import { request } from './client'

export type GroupQuote = { appid: number; family?: boolean } & (
  | { status: 'priced'; subId: number; price: number; original?: number; endTs?: number; duplicate?: boolean }
  | { status: 'owned' | 'missing' | 'unavailable' | 'unknown' | 'expired' | 'free' | 'conflict' }
)

export interface GroupTotal {
  region: string
  currency: string
  count: number
  excluded: number
  duplicates: number
  family: number
  amount: number
  original: number | null
  saved: number | null
  cnyFen: number | null
  savingFen: number | null
  reason: '' | 'baseline' | 'incomplete' | 'rate' | 'edition' | 'conflict'
  best: boolean
}

export interface GroupQuotes {
  currency: string
  primaryBound: boolean
  items: GroupQuote[]
  totals: GroupTotal[]
  endTs?: number
}

export function groupQuotes(region: string, appids: number[], selected: number[], signal: AbortSignal) {
  return request<GroupQuotes>('POST', '/pool/group-quotes', { region, appids, selected }, { signal })
}
