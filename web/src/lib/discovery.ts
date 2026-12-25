import type { GamesListParams } from '@/api/client'

export const charts = ['specials', 'topsellers', 'popularnew', 'comingsoon'] as const

export function discoveryFilters(path: string, query: Record<string, unknown>): GamesListParams {
  if (path === '/price-events') {
    return {
      flag: query.flag === 'new' ? 'deals_new' : 'deals',
      sort: query.sort === 'discount' ? 'discount' : 'updated',
    }
  }
  const region = typeof query.region === 'string' && /^[a-z]{2}$/i.test(query.region)
    ? query.region.toLowerCase() : ''
  return {
    board: charts.find((key) => key === query.board) ?? 'specials',
    region,
    onlyDiscounted: query.onlyDiscounted === '1',
    filterMode: region && region !== 'cn' && ['global', 'cheaper', 'highdiff'].includes(String(query.filterMode))
      ? String(query.filterMode) : '',
  }
}
