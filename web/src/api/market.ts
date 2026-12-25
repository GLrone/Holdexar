import { request } from './client'
import { chunkIds } from '../lib/catalogBatches.ts'

export interface MarketQuote {
  appid: number
  subId: number | null
  title: string
  price: number | null
  stock: number | null
  url: string
  updatedAt: string
  stale: boolean
  status: 'listed' | 'empty' | 'unavailable' | 'unknown'
  steamFen: number | null
  lowFen: number | null
  cover?: string | null
}

export interface MarketItem extends MarketQuote {
  original: number | null
  current: number | null
  lowest: number | null
}

export interface MarketPage {
  items: MarketItem[]
  page: number
  pages: number
  updatedAt: string
  stale: boolean
}

export type MarketBoardId =
  | 'py_hot'
  | 'py_top'
  | 'cici_recommend'
  | 'cici_hot'
  | 'cici_weekly'
  | 'cici_newest'
  | 'cici_price_asc'
  | 'cici_price_desc'
  | 'cici_range'

export const marketApi = {
  list(page = 1, refresh = false) {
    return request<MarketPage>('GET', `/games/market?page=${page}&refresh=${refresh}`, undefined, { noCache: true })
  },
  boards(board: MarketBoardId, page = 1, refresh = false, min = '', max = '') {
    const q = new URLSearchParams({ board, page: String(page), refresh: String(refresh) })
    if (min) q.set('min', min)
    if (max) q.set('max', max)
    return request<MarketPage>('GET', `/games/market/boards?${q.toString()}`, undefined, { noCache: true })
  },
  async quotes(appids: number[], refresh = false, localOnly = false): Promise<MarketQuote[]> {
    const ids = [...new Set(appids)]
    const batches = chunkIds(ids, 100).map(part => request<{ items: MarketQuote[] }>('POST', '/games/market/quotes', {
      appids: part, refresh, localOnly,
    }, { timeoutMs: 60_000 }))
    return (await Promise.all(batches)).flatMap(batch => batch.items)
  },
}
