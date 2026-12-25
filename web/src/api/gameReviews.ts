import { request } from './client'

export interface ReviewFilters {
  language: 'schinese' | 'tchinese' | 'english' | 'all'
  sentiment: 'negative' | 'positive' | 'all'
  minHours: number
}

export type ReviewTopic = 'stability' | 'performance' | 'network' | 'bugs' | 'controls' | 'language' | 'value'

export interface GameReviewPage {
  appid: number
  items: Array<{
    id: string
    text: string
    language: string
    positive: boolean
    minutes: number
    createdAt: number
    textKey: string
    lowInfo: boolean
    topics?: ReviewTopic[]
  }>
  nextCursor: string
}

export function getGameReviews(appid: number, filters: ReviewFilters, cursor: string, signal: AbortSignal) {
  const query = new URLSearchParams({
    language: filters.language,
    sentiment: filters.sentiment,
    min_hours: String(filters.minHours),
  })
  if (cursor) {
    query.set('cursor', cursor)
    query.set('batch', '100')
  }
  return request<GameReviewPage>('GET', `/games/${appid}/reviews?${query}`, undefined, { signal, noCache: true, timeoutMs: 45_000 })
}
