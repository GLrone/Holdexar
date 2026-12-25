/**
 * bundleCalc.ts — 捆绑包补齐计算引擎
 *
 * - calculateBundlePrice 补齐计算（排除后逐游戏求和 × 整包基础折扣）
 *
 * 行为口径说明：游戏现价库内既有外币 minor 原价又有 cny_fen，两币种各自
 * 直接求和，不做外币经汇率逆推（口径更准，判断结论一致）。
 */
import type { BundleDetail, BundleRegionPrice, OwnershipInfo } from '@/api/client'
import { estimateBundleCompletion } from '../../../server-go/internal/htmlreport/assets/bundleCompletion.mjs'

export { formatForeignMinor } from '../../../server-go/internal/htmlreport/assets/bundleCompletion.mjs'

// ── 补齐计算 ──

export interface CompletionResult {
  /** 官方整包价（未排除任何游戏时）或排除后合计（分） */
  cnyFen: number | null
  /** 外币合计（minor 单位，未排除任何游戏时 = 官方原价） */
  foreignMinor: number | null
  /** 求和命中的有效商品数 */
  validCount: number
  /** 是否官方整包价分支 */
  official: boolean
}

/**
 * 补齐计算：
 * - 未排除任何游戏 → 直接用该区官方整包价（原价与 CNY 均来自区域价行）；
 * - 有排除 → 对未排除游戏在该区的现价求和（外币 minor 与 cny_fen 各自独立求和，
 *   无价游戏跳过不计 validCount），再乘 (1 − 整包基础折扣%)。
 */
export function computeCompletion(
  bundle: Pick<BundleDetail, 'appIds' | 'regionPrices' | 'games'>,
  regionCode: string,
  excluded: ReadonlySet<number>,
): CompletionResult {
  const key = regionCode.toUpperCase()
  const rp: BundleRegionPrice | undefined = bundle.regionPrices[key]
  if (!rp) return { cnyFen: null, foreignMinor: null, validCount: 0, official: false }

  if (excluded.size === 0) {
    return {
      cnyFen: rp.cnyFen,
      foreignMinor: rp.priceMinor,
      validCount: 1,
      official: true,
    }
  }

  // 区表成员来自详情载荷（appIds 只在那里下发）；缺表按空集处理
  const regionAids = new Set((rp.appIds ?? []).map(Number))
  const prices: [number | null, number | null][] = []
  for (const game of bundle.games ?? []) {
    if (excluded.has(game.appid) || !regionAids.has(game.appid)) continue
    const price = game.prices[key]
    if (price) prices.push([price.cnyFen, price.priceMinor])
  }
  return { ...estimateBundleCompletion(prices, rp.baseDiscount), official: false }
}

/**
 * 计算器自动排除（预选规则）：
 * 库内无数据的游戏（name 为 null）+ 主账户已拥有的游戏。
 * 家庭共享不算拥有（可玩但仍需购买）。
 */
export function autoExcludedAppIds(
  bundle: Pick<BundleDetail, 'appIds' | 'games'>,
  ownership: Record<number, OwnershipInfo>,
): Set<number> {
  const excluded = new Set<number>()
  for (const game of bundle.games ?? []) {
    if (!game.name || ownership[game.appid]?.type === 'owned') excluded.add(game.appid)
  }
  return excluded
}

/**
 * 全区价格展示顺序：CN 固定第一，其余按服务端区服表顺序，未知区码垫底。
 */
export function orderedRegionCodes(
  codes: string[],
  knownOrder: { code: string }[],
): string[] {
  const upper = [...new Set(codes.map((c) => c.toUpperCase()))]
  const known = knownOrder.map((r) => r.code.toUpperCase())
  const head = known.filter((c) => upper.includes(c) && c !== 'CN')
  const tail = upper.filter((c) => !known.includes(c)).sort()
  return ['CN', ...head, ...tail].filter((c) => upper.includes(c))
}
