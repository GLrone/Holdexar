import type { HbOffer, HbStoreGame, OwnershipInfo } from '@/api/client'
import type { MarketQuote } from '@/api/market'

export type OfferTier = HbOffer['tiers'][number]
export interface PriceFacts {
  ownership: Record<number, OwnershipInfo>
  quotes: Record<number, MarketQuote>
  excludeFamily: boolean
}

export function contents(game: HbStoreGame): HbStoreGame[] {
  return game.members?.length ? game.members : [game]
}

function searchKey(name: string) {
  return name.toLowerCase().replace(/[™®©]/g, '').normalize('NFKD').replace(/&/g, 'and').replace(/[^\p{L}\p{N}]+/gu, '')
}

export function filterOffers(offers: HbOffer[], query: string) {
  const key = searchKey(query)
  if (!key) return offers
  const matches = (g: HbStoreGame) => searchKey(g.title).includes(key)
    || (g.steamTitle && searchKey(g.steamTitle).includes(key)) || String(g.appid ?? '') === key
  return offers.filter(o => searchKey(o.title).includes(key)
    || o.tiers.some(t => t.games.some(g => matches(g) || g.members?.some(matches))))
}

export function tierPrice(tier: OfferTier, currency: string) {
  if (currency !== tier.currency && tier.prices?.[currency] != null) {
    return { currency, price: tier.prices[currency] }
  }
  return { currency: tier.currency, price: tier.price }
}

export function costFen(tier: OfferTier, currency: string, rates: Record<string, number>) {
  const chosen = tierPrice(tier, currency)
  const rate = chosen.currency === 'CNY' ? 1 : rates[chosen.currency]
  if (!rate || rate <= 0 || !Number.isFinite(rate) || !Number.isFinite(chosen.price) || chosen.price < 0) return null
  return Math.round(chosen.price * rate * 100)
}

export function keyFen(q?: MarketQuote) {
  return q?.status === 'listed' && !q.stale && q.price != null && q.price > 0 && (q.stock == null || q.stock > 0)
    ? Math.round(q.price * 100) : null
}

function comparePrice(q?: MarketQuote) {
  const steam = q?.steamFen ?? null
  const key = keyFen(q)
  if (key == null || q?.stock == null) return steam
  return steam == null ? key : Math.min(steam, key)
}

function isWished(info?: OwnershipInfo) {
  return info?.type === 'wishlist' || info?.wishlisted === true
}

export function valueOfGames(games: HbStoreGame[], facts: PriceFacts) {
  const seen = new Set<number>()
  const ids: number[] = []
  let excluded = 0, duplicates = 0, unknown = 0, wished = 0, priced = 0, total = 0
  for (const item of games) {
    for (const g of contents(item)) {
      if (g.platform === 'extra' || g.freeStarter) continue
      if (g.editionUnknown) { unknown++; continue }
      const id = g.appid
      if (!id || g.collection) { unknown++; continue }
      if (seen.has(id)) { duplicates++; continue }
      seen.add(id)
      const kind = facts.ownership[id]?.type
      if (kind === 'owned' || (facts.excludeFamily && kind === 'family')) { excluded++; continue }
      ids.push(id)
      if (isWished(facts.ownership[id])) wished++
      const price = comparePrice(facts.quotes[id])
      if (price != null) {
        total += price
        priced++
      }
    }
  }
  return { ids, excluded, duplicates, unknown, wished, priced, total, complete: !unknown && ids.length === priced }
}

// 每选一项都重新扣除重叠成员，合辑仅占一个名额。
export function suggestPicks(tier: OfferTier, facts: PriceFacts) {
  const picked: number[] = []
  if (!tier.pick) return picked
  const used = new Set<number>()
  const candidates = tier.games.map(g => valueOfGames([g], facts))
  while (picked.length < tier.pick && picked.length < tier.games.length) {
    let best = -1
    let score = [-1, -1, -1, -1]
    for (const [index, { ids, unknown }] of candidates.entries()) {
      if (picked.includes(index)) continue
      const fresh = ids.filter(id => !used.has(id))
      const next = [
        fresh.filter(id => isWished(facts.ownership[id])).length,
        fresh.length ? 2 : unknown ? 1 : 0,
        fresh.reduce((sum, id) => sum + (comparePrice(facts.quotes[id]) ?? 0), 0),
        fresh.length,
      ]
      const pos = next.findIndex((v, i) => v !== score[i])
      if (pos >= 0 && next[pos]! > score[pos]!) { best = index; score = next }
    }
    if (best < 0) break
    picked.push(best)
    for (const id of candidates[best]!.ids) used.add(id)
  }
  return picked
}

export function bestTier(tiers: OfferTier[], facts: PriceFacts, currency: string, rates: Record<string, number>) {
  let index = -1, saving = 0
  for (const [i, tier] of tiers.entries()) {
    const games = tier.pick ? suggestPicks(tier, facts).map(n => tier.games[n]!) : tier.games
    const value = valueOfGames(games, facts)
    const cost = costFen(tier, currency, rates)
    if (cost == null || !value.complete || (tier.pick && games.length !== tier.pick)) return -1
    if (value.total - cost > saving) { saving = value.total - cost; index = i }
  }
  return index
}
