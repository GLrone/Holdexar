export interface PriceDiffRatio {
  /** 便宜百分比（保留 1 位小数，用于 tooltip） */
  savePctExact: string
  /** 便宜百分比取整（1..99，用于英文 -35% 等紧凑展示） */
  savePct: number
  /** 相对国区折数（0.1..9.9，保留 1 位小数，如 "6.5"） */
  fold: string
}

/**
 * 计算目标价相对国区价的折价比例；国区无价/免费或目标价不低于国区时返回 null。
 */
export function calcPriceDiffRatio(cnFen: number, targetFen: number): PriceDiffRatio | null {
  if (cnFen <= 0 || targetFen <= 0 || targetFen >= cnFen) return null
  const exact = ((cnFen - targetFen) / cnFen) * 100
  const savePct = Math.max(1, Math.min(99, Math.round(exact)))
  const rawFold = (targetFen / cnFen) * 10
  const fold = Math.max(0.1, Math.min(9.9, Math.round(rawFold * 10) / 10)).toFixed(1)
  return {
    savePctExact: exact.toFixed(1),
    savePct,
    fold,
  }
}

/**
 * 计算目标价相对国区价的溢价百分比（仅当目标价高于国区价且四舍五入后 ≥ 1% 时返回正整数）。
 */
export function calcPricePremiumPct(cnFen: number, targetFen: number): number | null {
  if (cnFen <= 0 || targetFen <= cnFen) return null
  const pct = Math.round(((targetFen - cnFen) / cnFen) * 100)
  return pct > 0 ? pct : null
}
