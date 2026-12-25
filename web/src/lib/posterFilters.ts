import type { GamesListParams } from '../api/client'
import { DEFAULT_GAME_SORT } from '../api/regions.ts'

export const defaultPosterFilters = {
  sort: DEFAULT_GAME_SORT,
  minReviews: '',
  maxReviews: '',
  minRating: '',
  minDiscount: '',
  maxPrice: '',
  minSavings: '',
  flag: '',
  onlyDiscounted: true,
  onlyLowest: false,
  onlyFamilySharing: false,
  onlyTradingCards: false,
  onlyGift: false,
}

export const posterPresets = [
  { label: 'share.poster.popular', values: { minReviews: '10000', minRating: '80', sort: 'reviews' } },
  { label: 'share.poster.acclaimed', values: { minReviews: '2000', minRating: '95', sort: 'rating' } },
  { label: 'share.poster.hidden', values: { minReviews: '100', maxReviews: '1999', minRating: '90', sort: 'rating' } },
  { label: 'share.poster.budget', values: { maxPrice: '15', minReviews: '500', minRating: '80', sort: 'price_asc' } },
  { label: 'share.poster.deep', values: { minDiscount: '75', minReviews: '500', sort: 'discount' } },
  { label: 'share.poster.savings', values: { minSavings: '40', minReviews: '500', sort: 'diff_rate' } },
] as const

export function posterCount(raw: string, min: number, max: number): number | null {
  const value = Number(raw)
  return /^\d+$/.test(raw) && value >= min && value <= max ? value : null
}

type FilterError = 'share.poster.invalidReviews' | 'share.poster.invalidRange' |
  'share.poster.invalidPercent' | 'share.poster.invalidPrice'

export function posterQuery(
  f: typeof defaultPosterFilters, region: string, tags: number[], tagMode: 'any' | 'all',
): { params?: GamesListParams; error?: FilterError } {
  if ((f.minReviews && posterCount(f.minReviews, 0, Number.MAX_SAFE_INTEGER) === null) ||
    (f.maxReviews && posterCount(f.maxReviews, 1, Number.MAX_SAFE_INTEGER) === null)) {
    return { error: 'share.poster.invalidReviews' }
  }
  if (f.maxReviews && Number(f.maxReviews) < Number(f.minReviews)) return { error: 'share.poster.invalidRange' }
  if ([f.minRating, f.minDiscount, f.minSavings].some(v => v && posterCount(v, 0, 100) === null)) {
    return { error: 'share.poster.invalidPercent' }
  }
  const price = Math.round(Number(f.maxPrice) * 100)
  if (f.maxPrice && (!/^\d+(\.\d{1,2})?$/.test(f.maxPrice) || !Number.isSafeInteger(price) || price < 1)) {
    return { error: 'share.poster.invalidPrice' }
  }
  return {
    params: {
      sort: f.sort,
      region: region || undefined,
      filterMode: region && !f.onlyLowest ? 'cheaper' : 'global',
      toleranceFen: region && f.onlyLowest ? 0 : undefined,
      tag: tags.length ? tags : undefined,
      tagMode: tags.length > 1 ? tagMode : undefined,
      excludeDlc: true,
      onlyDiscounted: f.onlyDiscounted || Number(f.minDiscount) > 0 || !!f.flag,
      minReviews: Number(f.minReviews) || undefined,
      maxReviews: Number(f.maxReviews) || undefined,
      minRating: Number(f.minRating) || undefined,
      minDiscount: Number(f.minDiscount) || undefined,
      maxTargetPrice: price || undefined,
      diffMin: Number(f.minSavings) || undefined,
      diffType: Number(f.minSavings) ? 'percent' : undefined,
      flag: f.flag,
      onlyFamilySharing: f.onlyFamilySharing,
      onlyTradingCards: f.onlyTradingCards,
      giftMode: f.onlyGift ? (region ? 'out' : 'in') : undefined,
      giftSender: f.onlyGift && region ? region.toLowerCase() : undefined,
      giftReceivers: f.onlyGift ? 'cn' : undefined,
    },
  }
}
