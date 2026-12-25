import { ownershipApi, request, type OwnershipInfo } from './client'
import { chunkIds } from '../lib/catalogBatches.ts'

interface LanguageSupport {
  supported: boolean | null
  subtitles: boolean | null
  full_audio: boolean | null
}

interface BuyingInfo {
  appid: number
  region: string
  currency: string
  simplified: LanguageSupport
  traditional: LanguageSupport
  account: string
  drm: string
  workshop: boolean | null
  partial: boolean
  dlc: Array<{
    appid: number
    name: string
    nameEn?: string
    headerImage?: string
    priceMinor: number | null
    cnyFen: number | null
  }> | null
}

export function gameResources(appid: number) {
  return {
    guides: `https://steamcommunity.com/app/${appid}/guides/`,
    workshop: `https://steamcommunity.com/app/${appid}/workshop/`,
    wiki: `https://pcgamingwiki.com/api/appid.php?appid=${appid}`,
    proton: `https://www.protondb.com/app/${appid}`,
  }
}

export async function getBuyingInfo(appid: number, region: string, signal: AbortSignal) {
  // 商店资料和 DLC 批次先后加载，各自可能重试。
  const data = await request<BuyingInfo>('GET', `/games/${appid}/buying-info?${new URLSearchParams({ region })}`, undefined, { signal, noCache: true, timeoutMs: 90_000 })
  const ids = (data.dlc ?? []).map(item => item.appid)
  const batches = chunkIds(ids, 200).map(part => ownershipApi.batch(part, 'primary').catch(() => null))
  const accounts = await Promise.all(batches)
  const owners: Record<string, OwnershipInfo> = {}
  for (const batch of accounts) {
    if (batch?.primaryBound) Object.assign(owners, batch.ownerships)
  }
  const dlc = data.dlc?.map(item => {
    const ownership = owners[item.appid]?.type
    const include = (ownership === 'family' || ownership === 'wishlist') && item.priceMinor != null
    return { ...item, ownership, include }
  })
  const missing = dlc?.filter(item => item.include) ?? []
  return {
    ...data, dlc, partial: data.partial || accounts.includes(null),
    bound: accounts.some(batch => batch?.primaryBound),
    count: missing.length,
    subtotal: missing.reduce((sum, item) => sum + (item.priceMinor ?? 0), 0),
  }
}
