import { request } from './client.ts'
import type { SortKey } from './regions'

export interface AccountWish {
  appid: number
  priority: number | null
  addedAt: string | null
  newAt: string | null
  owned: boolean
  active: boolean
}

export interface AccountWishlist {
  steamid: string
  syncedAt: string | null
  total: number
  newCount: number
  ownedAppids: number[]
  items: AccountWish[]
}

export interface WishGame {
  appid: number
  name: string
  nameEn: string
  price: number | null
  discount: number | null
  reviews: number | null
  rating: number | null
  releaseDate: string | null
  unreleased: boolean
  diffFen: number | null
  boardRank: number | null
}

export interface WishImport {
  jobId: string
  source: string
  status: 'running' | 'waiting' | 'paused' | 'completed' | 'cancelled'
  total: number
  batchSize: number
  message: string
  nextRetryAt?: string
  added: number[]
  skipped: number[]
  pending: number[]
  verified: boolean
  saved: boolean
}

const path = (id: string) => `/accounts/${encodeURIComponent(id)}/wishlist`

export const wishesApi = {
  list: (id: string) => request<AccountWishlist>('GET', path(id), undefined, { noCache: true }),
  ranking: (steamid: string, sort: SortKey, followStore = false) =>
    request<{ items: WishGame[] }>('GET', `/games/wishlist-ranking?${new URLSearchParams({ steamid, sort, followStore: String(followStore) })}`, undefined, { noCache: true, timeoutMs: 120_000 }),
  following: (source: string) => request<{ appids: number[] }>('GET', path(source) + '/following', undefined, { noCache: true, timeoutMs: 120_000 }),
  markRead: (id: string, through: string) => request<{ marked: number }>('POST', path(id) + '/read', { through }),
  importStatus: (id: string) => request<WishImport | null>('GET', path(id) + '/import', undefined, { noCache: true }),
  addMissing: (id: string, source: string, appids: number[]) =>
    request<WishImport>('POST', path(id) + '/import', { source, appids }, { timeoutMs: 120_000 }),
  cancelImport: (id: string, jobId: string) => request<WishImport>('POST', path(id) + '/import/cancel?jobId=' + encodeURIComponent(jobId)),
  resumeImport: (id: string, jobId: string) => request<WishImport>('POST', path(id) + '/import/resume?jobId=' + encodeURIComponent(jobId)),
}
