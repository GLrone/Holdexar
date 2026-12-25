import type { AccountWish, WishGame } from '../api/wishes'

export interface WishRow extends AccountWish {
  game?: WishGame
}
export const emptyFilters = { query: '', release: '', price: '', reviews: '', rating: '', discount: '', fresh: false }

export function rankWishes(items: AccountWish[], games: WishGame[], order: string) {
  const byId = new Map(games.map((game, rank) => [game.appid, { game, rank }]))
  const rows = items.map(item => ({ ...item, game: byId.get(item.appid)?.game }))
  if (order === 'steam') return rows
  if (order === 'recent') return rows.sort((a, b) => (b.addedAt ?? '').localeCompare(a.addedAt ?? ''))
  if (order === 'cheap') return rows.sort((a, b) => (a.game?.price ?? Infinity) - (b.game?.price ?? Infinity))
  if (order === 'positive') return rows.sort((a, b) => (b.game?.rating ?? -1) - (a.game?.rating ?? -1))
  return rows.sort((a, b) => (byId.get(a.appid)?.rank ?? Infinity) - (byId.get(b.appid)?.rank ?? Infinity))
}

export function filterWishes(rows: WishRow[], filters: typeof emptyFilters, matches: Set<number>) {
  const q = filters.query.trim().toLowerCase()
  return rows.filter(({ appid, game, newAt }) => {
    if (filters.fresh && !newAt) return false
    if (q && !matches.has(appid) && ![String(appid), game?.name, game?.nameEn].some(v => v?.toLowerCase().includes(q))) return false
    if (filters.release === 'coming' && !game?.unreleased) return false
    if (filters.release === 'released' && (!game?.releaseDate || game.unreleased)) return false
    if (filters.price !== '' && (game?.price == null || game.price > Math.round(Number(filters.price) * 100))) return false
    for (const key of ['reviews', 'rating', 'discount'] as const) {
      if (filters[key] !== '' && (game?.[key] == null || game[key] < Number(filters[key]))) return false
    }
    return true
  })
}

export function compareWishes(steam: WishRow[], community: WishRow[], owned: Set<number>) {
  const target = new Set(steam.map(item => item.appid))
  const from = new Set(community.map(item => item.appid))
  const missing: WishRow[] = []
  const purchased: WishRow[] = []
  for (const item of community) {
    if (!target.has(item.appid)) (owned.has(item.appid) ? purchased : missing).push(item)
  }
  return {
    missing,
    shared: steam.filter(item => from.has(item.appid)),
    steamOnly: steam.filter(item => !from.has(item.appid)),
    purchased,
  }
}
