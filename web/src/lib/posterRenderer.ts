import type { GameListItem } from '@/api/client'
import { onSenderTrack } from './gifting.ts'
import { calcPriceDiffRatio } from './priceDiff.ts'

export type PosterTheme = 'light' | 'dark'
export type PosterPromoTier = 0 | 1 | 2 | 3 | 4

export interface PosterRow {
  appid: number
  /** 手动添加的游戏保留原价格矩阵，切换地区时重新选价。 */
  manual?: GameListItem
  name: string
  nameEn: string
  cnFen: number
  targetFen: number
  targetNativePrice: string
  targetRegionCode: string
  targetRegionName: string
  isLowestRegion: boolean
  globalLowestCode: string
  globalLowestName: string
  globalLowestFen: number
  discount: number
  /** 促销标签分档：0=无折扣 1=新史低 2=平史低 3=打折非史低 4=史低态缺失（同商店折扣徽章） */
  promoTier: PosterPromoTier
  familySharing: boolean
  tradingCards: boolean
  positiveRate: number | null
  reviewCount: number | null
  diffYuan: number
  savePctText: string
  fold: string
  canGiftCnLow: boolean
}

export interface PosterLabels {
  colGame: string
  colRating: string
  colCn: string
  colTarget: string
  colIsLowest: string
  colPct: string
  colFold: string
  colGiftCn: string
  giftYes: string
  giftNo: string
  giftLegend: string
  scopeLegend: string
  ratingNone: string
  pageSuffix: string
  pageFooter: string
  footerTime: string
  footerAuthor: string
  formatPromo: (discount: number) => string
  formatReviews: (count: number) => string
  formatLowest: (row: PosterRow) => string
  formatFold: (fold: string, savePctText: string) => string
  formatSave: (yuan: number) => string
}

export interface PosterRenderOptions {
  title: string
  subtitle: string
  labels: PosterLabels
  theme: PosterTheme
  compact?: boolean
  startRank: number
  highlightRegion?: string
  logoUrl: string
  familyIconUrl: string
  cardIconUrl: string
  coverUrlOf: (appid: number) => string
}

/** 标题含 VR 版本标记（如「Fruit Ninja VR」「Spice&WolfVR」「VRChat」）；避开 Victor Vran、VRacer。 */
const VR_EDITION_RE = /(?:(?<![A-Za-z])|(?<=[a-z]))VR(?![a-z])/

export function isVrEditionName(name: string): boolean {
  return VR_EDITION_RE.test(name)
}

/** 促销标签分档（同商店折扣徽章）：1=新史低 2=平史低 3=打折非史低 4=史低态缺失；无折扣为 0。
 *  史低态缺失（unknown/未重算）时走第四档：同平史低配色、不带状态文字。 */
export function resolvePromoTier(
  discount: number,
  hlFlag: number,
  historyLowState?: string | null,
): PosterPromoTier {
  if (discount <= 0) return 0
  if (hlFlag === 2) return 2
  if (hlFlag !== 1) return 3
  if (historyLowState === undefined || historyLowState === null || historyLowState === 'unknown') {
    return 4
  }
  return 1
}

/** 榜单「最低价区」列文案：最低行只显示地区简写；非最低行追加该区换算价（印尼 · ¥70.71）。 */
export function formatLowestCell(row: PosterRow, shortName: string): string {
  if (row.isLowestRegion || row.globalLowestFen <= 0) return shortName
  return `${shortName} · ¥${(row.globalLowestFen / 100).toFixed(2)}`
}

/**
 * 从游戏列表提取榜单行数据；同时计算全区最低价与「是否最低价区」标记。
 * 仅保留国区与目标区均有正价且目标区低于国区的条目；VR 版游戏不进入榜单。
 */
export function buildPosterRows(
  items: GameListItem[],
  regionCode: string,
  regionNameOf: (code: string) => string,
): PosterRow[] {
  const wanted = regionCode.trim().toLowerCase()
  const rows: PosterRow[] = []

  for (const g of items) {
    if (isVrEditionName(g.name) || (g.nameEn ? isVrEditionName(g.nameEn) : false)) continue
    const cnFen = g.basePriceFen ?? 0
    if (cnFen <= 0) continue

    let globalLowestCode = ''
    let globalLowestFen = 0
    let globalLowestNative = ''
    for (const [rawCode, cell] of Object.entries(g.priceMatrix || {})) {
      const code = rawCode.toLowerCase()
      if (code === 'cn' || !cell || cell[1] <= 0 || cell[2] === 0) continue
      if (globalLowestFen === 0 || cell[1] < globalLowestFen) {
        globalLowestFen = cell[1]
        globalLowestCode = code
        globalLowestNative = typeof cell[0] === 'string' ? cell[0] : ''
      }
    }

    let targetCode: string
    let targetFen: number
    let targetNativePrice: string
    if (wanted) {
      const cell = g.priceMatrix?.[wanted.toUpperCase()] ?? g.priceMatrix?.[wanted]
      if (!cell || cell[1] <= 0 || cell[2] === 0) continue
      targetCode = wanted
      targetFen = cell[1]
      targetNativePrice = typeof cell[0] === 'string' ? cell[0] : ''
    } else {
      targetCode = globalLowestCode
      targetFen = globalLowestFen
      targetNativePrice = globalLowestNative
    }

    if (targetFen <= 0 || targetFen >= cnFen) continue
    const ratio = calcPriceDiffRatio(cnFen, targetFen)
    if (!ratio) continue

    // 仅目标区价不高于全区最低时才视为最低价区（并列最低算在内，不设差价宽容）
    const isLowestRegion = !wanted || globalLowestFen <= 0 || targetFen <= globalLowestFen
    const diffYuan = Math.max(1, Math.round((cnFen - targetFen) / 100))

    rows.push({
      appid: g.appid,
      name: g.name,
      nameEn: g.nameEn && g.nameEn !== g.name ? g.nameEn : '',
      cnFen,
      targetFen,
      targetNativePrice,
      targetRegionCode: targetCode.toUpperCase(),
      targetRegionName: regionNameOf(targetCode),
      isLowestRegion,
      globalLowestCode: globalLowestCode.toUpperCase(),
      globalLowestName: regionNameOf(globalLowestCode),
      globalLowestFen,
      discount: g.discount ?? 0,
      promoTier: resolvePromoTier(g.discount ?? 0, g.hlFlag, g.historyLowState),
      familySharing: Boolean(g.familySharing),
      tradingCards: Boolean(g.tradingCards),
      positiveRate: typeof g.positiveRate === 'number' ? g.positiveRate : null,
      reviewCount: typeof g.reviewCount === 'number' ? g.reviewCount : null,
      diffYuan,
      savePctText: `-${ratio.savePctExact}%`,
      fold: ratio.fold,
      canGiftCnLow: onSenderTrack(targetFen, cnFen),
    })
  }
  return rows
}

export function uniquePosterGames<T extends { appid: number }>(games: T[]): T[] {
  const seen = new Set<number>()
  return games.filter(({ appid }) => {
    if (seen.has(appid)) return false
    seen.add(appid)
    return true
  })
}

export function buildManualPosterRows(
  games: GameListItem[],
  region: string,
  regionNameOf: (code: string) => string,
): PosterRow[] {
  const source = new Map(games.map(game => [game.appid, game]))
  return buildPosterRows(games, region, regionNameOf).map(row => ({ ...row, manual: source.get(row.appid) }))
}

export interface HiddenPick {
  appid: number
  before: number
  game?: GameListItem
}

// 暂无可比价格的游戏仍保留在原来的位置。
export function posterAppids(rows: PosterRow[], hidden: HiddenPick[]): number[] {
  const ids: number[] = []
  let index = 0
  for (const pick of hidden) {
    while (index < rows.length && index < pick.before) ids.push(rows[index++]!.appid)
    ids.push(pick.appid)
  }
  while (index < rows.length) ids.push(rows[index++]!.appid)
  return ids
}

export function restorePosterRows(appids: number[], games: GameListItem[], region: string, nameOf: (code: string) => string) {
  const byId = new Map(games.map(game => [game.appid, game]))
  const eligible = new Map(buildManualPosterRows(games, region, nameOf).map(row => [row.appid, row]))
  const rows: PosterRow[] = []
  const hidden: HiddenPick[] = []
  for (const appid of new Set(appids)) {
    const row = eligible.get(appid)
    if (row) rows.push(row)
    else hidden.push({ appid, before: rows.length, game: byId.get(appid) })
  }
  return { rows, hidden }
}

export function posterFileName(time: Date, page: number, total: number): string {
  const two = (value: number) => String(value).padStart(2, '0')
  const date = `${time.getFullYear()}${two(time.getMonth() + 1)}${two(time.getDate())}`
  const clock = `${two(time.getHours())}${two(time.getMinutes())}${two(time.getSeconds())}`
  const ms = String(time.getMilliseconds()).padStart(3, '0')
  const number = String(page).padStart(Math.max(2, String(total).length), '0')
  return `Holdexar-${date}-${clock}.${ms}-p${number}.png`
}

/**
 * 按每页条数切分榜单队列；perPage <= 0 时合并为单页长图。
 */
export function paginatePosterRows<T>(rows: T[], perPage: number): T[][] {
  if (rows.length === 0) return []
  if (perPage <= 0 || rows.length <= perPage) return [rows.slice()]
  const pages: T[][] = []
  for (let i = 0; i < rows.length; i += perPage) {
    pages.push(rows.slice(i, i + perPage))
  }
  return pages
}

/**
 * 在精修队列中调整条目顺序（direction: 'up' | 'down' | 'top'）。
 */
export function movePosterRow<T>(rows: T[], index: number, direction: 'up' | 'down' | 'top'): T[] {
  if (index < 0 || index >= rows.length) return rows
  const next = rows.slice()
  const [item] = next.splice(index, 1)
  if (item === undefined) return rows
  if (direction === 'top') {
    next.unshift(item)
  } else if (direction === 'up') {
    next.splice(Math.max(0, index - 1), 0, item)
  } else {
    next.splice(Math.min(next.length, index + 1), 0, item)
  }
  return next
}

/** 批量移除指定 appid 的队列条目，不修改原数组。 */
export function removePosterRowsByAppids<T extends { appid: number }>(
  rows: T[],
  appids: ReadonlySet<number>,
): T[] {
  if (appids.size === 0) return rows
  return rows.filter((r) => !appids.has(r.appid))
}

/** 将选中的条目按原相对顺序批量置顶，不修改原数组。 */
export function pinPosterRowsByAppids<T extends { appid: number }>(
  rows: T[],
  appids: ReadonlySet<number>,
): T[] {
  if (appids.size === 0) return rows
  const pinned: T[] = []
  const rest: T[] = []
  for (const r of rows) {
    if (appids.has(r.appid)) pinned.push(r)
    else rest.push(r)
  }
  return [...pinned, ...rest]
}

/**
 * 判断「是否最低价区」徽章是否按高亮态着色：
 * 指定常用地区时，仅当最低价区就是该地区才高亮，其余一律置灰。
 */
export function isLowestBadgeHighlighted(row: PosterRow, highlightRegion?: string): boolean {
  const wanted = (highlightRegion || '').trim().toLowerCase()
  if (!wanted) return row.isLowestRegion
  if (row.globalLowestCode) {
    return row.globalLowestCode.toLowerCase() === wanted
  }
  return row.isLowestRegion && row.targetRegionCode.toLowerCase() === wanted
}

interface Palette {
  bg: string
  cardBg: string
  zebraBg: string
  headerBg: string
  border: string
  title: string
  text: string
  muted: string
  targetPrice: string
  good: string
  goodBg: string
  warn: string
  bad: string
  giftText: string
  giftBg: string
  familyBg: string
  familyBorder: string
  cardBgTint: string
  cardBorder: string
  promo: Record<Exclude<PosterPromoTier, 0>, PosterPromoColors>
  badgeBg: string
  badgeText: string
  coverFallback: string
  coverFallbackText: string
}

export type PosterPromoColors = { from: string; to: string; text: string }

/** 促销标签四档配色（同商店折扣徽章 hl-type-*）：1=新史低 2=平史低 3=打折非史低 4=史低态缺失（同 2）。 */
export const POSTER_PROMO_TONES: Record<PosterTheme, Palette['promo']> = {
  light: {
    1: { from: '#005bb5', to: '#00448a', text: '#ffffff' },
    2: { from: '#4d7300', to: '#3d5c00', text: '#ffffff' },
    3: { from: '#b45309', to: '#92400e', text: '#ffffff' },
    4: { from: '#4d7300', to: '#3d5c00', text: '#ffffff' },
  },
  dark: {
    1: { from: '#0073e6', to: '#005bb5', text: '#ffffff' },
    2: { from: '#4d7c0f', to: '#3f6212', text: '#ffffff' },
    3: { from: '#c2410c', to: '#9a3412', text: '#ffffff' },
    4: { from: '#4d7c0f', to: '#3f6212', text: '#ffffff' },
  },
}

const PALETTES: Record<PosterTheme, Palette> = {
  light: {
    bg: '#f1f5f9',
    cardBg: 'rgb(255, 255, 255)',
    zebraBg: '#f8fafc',
    headerBg: '#f8fafc',
    border: '#e2e8f0',
    title: '#0f172a',
    text: '#1e293b',
    muted: '#64748b',
    targetPrice: '#0369a1',
    good: '#15803d',
    goodBg: '#dcfce7',
    warn: '#b45309',
    bad: '#b91c1c',
    giftText: '#0f766e',
    giftBg: '#ccfbf1',
    familyBg: '#7c3aed',
    familyBorder: '#6d28d9',
    cardBgTint: '#0284c7',
    cardBorder: '#0369a1',
    promo: POSTER_PROMO_TONES.light,
    badgeBg: '#e2e8f0',
    badgeText: '#475569',
    coverFallback: '#dbeafe',
    coverFallbackText: '#1d4ed8',
  },
  dark: {
    bg: '#0b1220',
    cardBg: '#131f2e',
    zebraBg: '#172536',
    headerBg: '#182738',
    border: '#24364d',
    title: '#f1f5f9',
    text: '#dbe7f3',
    muted: '#8da2bc',
    targetPrice: '#38bdf8',
    good: '#4ade80',
    goodBg: 'rgba(34, 197, 94, 0.16)',
    warn: '#fbbf24',
    bad: '#f87171',
    giftText: '#2dd4bf',
    giftBg: 'rgba(20, 184, 166, 0.18)',
    familyBg: 'rgba(155, 89, 182, 0.24)',
    familyBorder: 'rgba(192, 132, 252, 0.42)',
    cardBgTint: 'rgba(56, 189, 248, 0.2)',
    cardBorder: 'rgba(56, 189, 248, 0.4)',
    promo: POSTER_PROMO_TONES.dark,
    badgeBg: '#1e3046',
    badgeText: '#94a3b8',
    coverFallback: '#1e3a5f',
    coverFallbackText: '#7dd3fc',
  },
}

function loadImage(url: string): Promise<HTMLImageElement | null> {
  return new Promise((resolve) => {
    const img = new Image()
    img.crossOrigin = 'anonymous'
    const timer = window.setTimeout(() => resolve(null), 5000)
    img.onload = () => {
      window.clearTimeout(timer)
      resolve(img)
    }
    img.onerror = () => {
      window.clearTimeout(timer)
      resolve(null)
    }
    img.src = url
  })
}

async function loadCoversBatch(
  appids: number[],
  coverUrlOf: (appid: number) => string,
  concurrency = 6,
): Promise<Map<number, HTMLImageElement | null>> {
  const unique = Array.from(new Set(appids))
  const map = new Map<number, HTMLImageElement | null>()
  let cursor = 0
  async function worker() {
    while (cursor < unique.length) {
      const id = unique[cursor++]!
      map.set(id, await loadImage(coverUrlOf(id)))
    }
  }
  await Promise.all(Array.from({ length: Math.min(concurrency, unique.length) }, () => worker()))
  return map
}

function roundRectPath(
  ctx: CanvasRenderingContext2D,
  x: number,
  y: number,
  w: number,
  h: number,
  r: number,
) {
  ctx.beginPath()
  ctx.moveTo(x + r, y)
  ctx.lineTo(x + w - r, y)
  ctx.quadraticCurveTo(x + w, y, x + w, y + r)
  ctx.lineTo(x + w, y + h - r)
  ctx.quadraticCurveTo(x + w, y + h, x + w - r, y + h)
  ctx.lineTo(x + r, y + h)
  ctx.quadraticCurveTo(x, y + h, x, y + h - r)
  ctx.lineTo(x, y + r)
  ctx.quadraticCurveTo(x, y, x + r, y)
  ctx.closePath()
}

function truncateText(ctx: CanvasRenderingContext2D, text: string, maxWidth: number): string {
  if (ctx.measureText(text).width <= maxWidth) return text
  let lo = 0
  let hi = text.length
  while (lo < hi) {
    const mid = Math.ceil((lo + hi) / 2)
    if (ctx.measureText(text.slice(0, mid) + '…').width <= maxWidth) lo = mid
    else hi = mid - 1
  }
  return text.slice(0, lo) + '…'
}

function fmtFen(fen: number): string {
  return `¥${(fen / 100).toFixed(2)}`
}

/**
 * 使用 Canvas 2D 渲染单页 PNG，超长单图按画布高度上限缩放。
 */
export async function renderPosterPage(
  rows: PosterRow[],
  opts: PosterRenderOptions,
): Promise<Blob> {
  const W = opts.compact ? 960 : 1280
  const PAD = 24
  const HEAD_H = 86
  const TH_H = 38
  const ROW_H = 52
  const FOOT_H = opts.compact ? 42 : 78
  const H = PAD * 2 + HEAD_H + TH_H + rows.length * ROW_H + FOOT_H

  const dpr = Math.min(2, 32760 / H)
  const canvas = document.createElement('canvas')
  canvas.width = W * dpr
  canvas.height = H * dpr
  const ctx = canvas.getContext('2d')
  if (!ctx) throw new Error('Canvas 2D context unavailable')
  ctx.scale(dpr, dpr)

  const pal = PALETTES[opts.theme]
  const fontSans = '-apple-system, BlinkMacSystemFont, "Segoe UI", "PingFang SC", "Microsoft YaHei", sans-serif'
  const [covers, logoImg, familyImg, cardImg] = await Promise.all([
    loadCoversBatch(rows.map((r) => r.appid), opts.coverUrlOf),
    opts.logoUrl ? loadImage(opts.logoUrl) : Promise.resolve(null),
    opts.familyIconUrl ? loadImage(opts.familyIconUrl) : Promise.resolve(null),
    opts.cardIconUrl ? loadImage(opts.cardIconUrl) : Promise.resolve(null),
  ])

  // 外背景 + 卡片容器
  ctx.fillStyle = pal.bg
  ctx.fillRect(0, 0, W, H)

  const cardX = PAD
  const cardY = PAD
  const cardW = W - PAD * 2
  const cardH = H - PAD * 2
  roundRectPath(ctx, cardX, cardY, cardW, cardH, 12)
  ctx.fillStyle = pal.cardBg
  ctx.fill()
  ctx.strokeStyle = pal.border
  ctx.lineWidth = 1
  ctx.stroke()

  // 顶部标题 + 汇率副标题
  ctx.fillStyle = pal.title
  ctx.font = `700 22px ${fontSans}`
  ctx.textBaseline = 'middle'
  ctx.textAlign = 'left'
  const title = truncateText(ctx, opts.title, cardW - 210 - ctx.measureText(opts.labels.pageSuffix).width)
  ctx.fillText(title + opts.labels.pageSuffix, cardX + 22, cardY + 32)

  ctx.fillStyle = pal.muted
  ctx.font = `500 12px ${fontSans}`
  ctx.fillText(truncateText(ctx, opts.subtitle, cardW - 44), cardX + 22, cardY + 60)

  // 右上品牌 Logo + Holdexar（放大醒目）
  const brandRightX = cardX + cardW - 22
  const brandCenterY = cardY + 38
  ctx.fillStyle = pal.title
  ctx.font = `700 19px ${fontSans}`
  ctx.textAlign = 'right'
  ctx.fillText('Holdexar', brandRightX, brandCenterY)
  if (logoImg) {
    const brandW = ctx.measureText('Holdexar').width
    const logoSize = 34
    const logoX = brandRightX - brandW - logoSize - 9
    const logoY = brandCenterY - logoSize / 2
    ctx.save()
    roundRectPath(ctx, logoX, logoY, logoSize, logoSize, 7)
    ctx.clip()
    ctx.drawImage(logoImg, logoX, logoY, logoSize, logoSize)
    ctx.restore()
  }

  // 游戏名称后为无标题徽章列。
  const colRankX = cardX + 20
  const colGameX = cardX + 52
  const colBadgeX = cardX + 492
  const colRatingX = cardX + 576
  const colCnX = cardX + 672
  const colTargetX = cardX + 780
  const colLowestX = cardX + 894
  const colPctX = cardX + (opts.compact ? 890 : 1002)
  const colFoldX = cardX + 1094
  const colGiftX = cardX + 1172

  // 表头
  const thY = cardY + HEAD_H
  ctx.fillStyle = pal.headerBg
  ctx.fillRect(cardX + 1, thY, cardW - 2, TH_H)
  ctx.strokeStyle = pal.border
  ctx.beginPath()
  ctx.moveTo(cardX, thY)
  ctx.lineTo(cardX + cardW, thY)
  ctx.moveTo(cardX, thY + TH_H)
  ctx.lineTo(cardX + cardW, thY + TH_H)
  ctx.stroke()

  ctx.fillStyle = pal.muted
  ctx.font = `600 12px ${fontSans}`
  ctx.textAlign = 'left'
  ctx.fillText('#', colRankX, thY + TH_H / 2)
  ctx.fillText(opts.labels.colGame, colGameX, thY + TH_H / 2)
  ctx.textAlign = 'right'
  ctx.fillText(opts.labels.colRating, colRatingX, thY + TH_H / 2)
  ctx.fillText(opts.labels.colCn, colCnX, thY + TH_H / 2)
  ctx.fillText(opts.labels.colTarget, colTargetX, thY + TH_H / 2)
  ctx.fillText(opts.labels.colPct, colPctX, thY + TH_H / 2)
  if (!opts.compact) {
    ctx.fillText(opts.labels.colFold, colFoldX, thY + TH_H / 2)
    ctx.textAlign = 'center'
    ctx.fillText(opts.labels.colIsLowest, colLowestX, thY + TH_H / 2)
    ctx.fillText(opts.labels.colGiftCn, colGiftX, thY + TH_H / 2)
  }

  // 数据行
  for (let i = 0; i < rows.length; i++) {
    const row = rows[i]!
    const y = thY + TH_H + i * ROW_H
    const cy = y + ROW_H / 2

    if (i % 2 === 1) {
      ctx.fillStyle = pal.zebraBg
      ctx.fillRect(cardX + 1, y, cardW - 2, ROW_H)
    }

    ctx.strokeStyle = pal.border
    ctx.beginPath()
    ctx.moveTo(cardX, y + ROW_H)
    ctx.lineTo(cardX + cardW, y + ROW_H)
    ctx.stroke()

    // 排名
    ctx.fillStyle = pal.muted
    ctx.font = `600 12px ${fontSans}`
    ctx.textAlign = 'left'
    ctx.fillText(String(opts.startRank + i), colRankX, cy)

    // 封面缩略图（缺失时绘制首字占位，不留破图）
    const thumbX = colGameX
    const thumbY = y + 9
    const thumbW = 68
    const thumbH = 32
    const img = covers.get(row.appid) ?? null
    ctx.save()
    roundRectPath(ctx, thumbX, thumbY, thumbW, thumbH, 4)
    ctx.clip()
    if (img) {
      ctx.drawImage(img, thumbX, thumbY, thumbW, thumbH)
    } else {
      ctx.fillStyle = pal.coverFallback
      ctx.fillRect(thumbX, thumbY, thumbW, thumbH)
      ctx.fillStyle = pal.coverFallbackText
      ctx.font = `700 13px ${fontSans}`
      ctx.textAlign = 'center'
      ctx.fillText(row.name.slice(0, 1).toUpperCase(), thumbX + thumbW / 2, cy)
    }
    ctx.restore()

    // 游戏标题 + 促销标签 + 英文副标题
    const titleX = thumbX + thumbW + 10
    let promoW = 0
    let promoTag = ''
    if (row.discount > 0) {
      promoTag = opts.labels.formatPromo(row.discount)
      ctx.font = `700 10px ${fontSans}`
      promoW = ctx.measureText(promoTag).width + 10
    }
    const titleMaxW = colBadgeX - 30 - titleX - (promoW ? promoW + 8 : 0)

    ctx.textAlign = 'left'
    ctx.fillStyle = pal.title
    ctx.font = `600 13px ${fontSans}`
    const mainTitle = truncateText(ctx, row.name, Math.max(80, titleMaxW))
    const titleY = row.nameEn ? cy - 8 : cy
    ctx.fillText(mainTitle, titleX, titleY)

    if (promoTag) {
      const tw = ctx.measureText(mainTitle).width
      const pillX = titleX + tw + 6
      const pillY = titleY - 9
      const tone = pal.promo[row.promoTier || 3]
      roundRectPath(ctx, pillX, pillY, promoW, 17, 4)
      const grad = ctx.createLinearGradient(pillX, pillY, pillX + promoW, pillY + 17)
      grad.addColorStop(0, tone.from)
      grad.addColorStop(1, tone.to)
      ctx.fillStyle = grad
      ctx.fill()
      ctx.fillStyle = tone.text
      ctx.font = `700 10px ${fontSans}`
      ctx.textAlign = 'center'
      ctx.fillText(promoTag, pillX + promoW / 2, titleY)
    }

    if (row.nameEn) {
      ctx.textAlign = 'left'
      ctx.fillStyle = pal.muted
      ctx.font = `400 11px ${fontSans}`
      ctx.fillText(truncateText(ctx, row.nameEn, Math.max(80, colBadgeX - 30 - titleX)), titleX, cy + 9)
    }

    // 无标题徽章列（家庭共享、集换式卡牌：有则显，无则留空）
    const badges: Array<{ bg: string; border: string; img: HTMLImageElement | null; fallback: string }> = []
    if (row.familySharing) {
      badges.push({ bg: pal.familyBg, border: pal.familyBorder, img: familyImg, fallback: 'F' })
    }
    if (row.tradingCards) {
      badges.push({ bg: pal.cardBgTint, border: pal.cardBorder, img: cardImg, fallback: 'C' })
    }
    if (badges.length > 0) {
      const bSize = 20
      const bGap = 4
      const totalW = badges.length * bSize + (badges.length - 1) * bGap
      let bx = colBadgeX - totalW / 2
      const by = cy - bSize / 2
      for (const b of badges) {
        roundRectPath(ctx, bx, by, bSize, bSize, 5)
        ctx.fillStyle = b.bg
        ctx.fill()
        ctx.strokeStyle = b.border
        ctx.lineWidth = 1
        ctx.stroke()
        if (b.img) {
          ctx.drawImage(b.img, bx + 3, by + 3, bSize - 6, bSize - 6)
        } else {
          ctx.fillStyle = pal.title
          ctx.font = `700 10px ${fontSans}`
          ctx.textAlign = 'center'
          ctx.fillText(b.fallback, bx + bSize / 2, cy)
        }
        bx += bSize + bGap
      }
    }

    // 好评率 + 总测评数
    ctx.textAlign = 'right'
    if (row.positiveRate != null && row.positiveRate > 0) {
      ctx.fillStyle =
        row.positiveRate >= 80 ? pal.good : row.positiveRate >= 70 ? pal.warn : pal.bad
      ctx.font = `700 13px ${fontSans}`
      const hasReviews = row.reviewCount != null && row.reviewCount > 0
      ctx.fillText(`${Math.round(row.positiveRate)}%`, colRatingX, hasReviews ? cy - 7 : cy)
      if (hasReviews) {
        ctx.fillStyle = pal.muted
        ctx.font = `500 10px ${fontSans}`
        ctx.fillText(opts.labels.formatReviews(row.reviewCount!), colRatingX, cy + 9)
      }
    } else {
      ctx.fillStyle = pal.muted
      ctx.font = `500 12px ${fontSans}`
      ctx.fillText(opts.labels.ratingNone, colRatingX, cy)
    }

    // 国区价（加粗）
    ctx.textAlign = 'right'
    ctx.fillStyle = pal.title
    ctx.font = `700 13px ${fontSans}`
    ctx.fillText(fmtFen(row.cnFen), colCnX, cy)

    // 目标区价（区分色加粗 + 下行原货币价格）
    const hasNative = Boolean(row.targetNativePrice)
    ctx.fillStyle = pal.targetPrice
    ctx.font = `700 13px ${fontSans}`
    ctx.fillText(fmtFen(row.targetFen), colTargetX, hasNative ? cy - 7 : cy)
    if (hasNative) {
      ctx.fillStyle = pal.muted
      ctx.font = `500 10px ${fontSans}`
      ctx.fillText(truncateText(ctx, row.targetNativePrice, 92), colTargetX, cy + 9)
    }

    if (opts.compact) {
      ctx.fillStyle = pal.good
      ctx.font = `700 13px ${fontSans}`
      ctx.fillText(row.savePctText, colPctX, cy - 7)
      ctx.fillStyle = pal.muted
      ctx.font = `500 10px ${fontSans}`
      ctx.fillText(opts.labels.formatSave(row.diffYuan), colPctX, cy + 9)
      continue
    }

    // 最低价区：地区简写；非最低行追加该区换算价
    const lowestHighlighted = isLowestBadgeHighlighted(row, opts.highlightRegion)
    const lowestLabel = truncateText(ctx, opts.labels.formatLowest(row), 104)
    ctx.font = `600 11px ${fontSans}`
    const lw = ctx.measureText(lowestLabel).width + 14
    roundRectPath(ctx, colLowestX - lw / 2, cy - 10, lw, 20, 10)
    ctx.fillStyle = lowestHighlighted ? pal.goodBg : pal.badgeBg
    ctx.fill()
    ctx.fillStyle = lowestHighlighted ? pal.good : pal.badgeText
    ctx.textAlign = 'center'
    ctx.fillText(lowestLabel, colLowestX, cy)

    // 比国区便宜百分比
    ctx.textAlign = 'right'
    ctx.fillStyle = pal.good
    ctx.font = `700 13px ${fontSans}`
    ctx.fillText(row.savePctText, colPctX, cy)

    // 相当于国区折数 + 省钱金额
    ctx.fillStyle = pal.good
    ctx.font = `700 13px ${fontSans}`
    ctx.fillText(opts.labels.formatFold(row.fold, row.savePctText), colFoldX, cy - 7)
    ctx.fillStyle = pal.muted
    ctx.font = `500 10px ${fontSans}`
    ctx.fillText(opts.labels.formatSave(row.diffYuan), colFoldX, cy + 9)

    // 可低价赠送国区标识（国区价 ≤ 该区价 × 1.15）
    if (row.canGiftCnLow) {
      ctx.font = `700 11px ${fontSans}`
      const gw = Math.max(26, ctx.measureText(opts.labels.giftYes).width + 14)
      roundRectPath(ctx, colGiftX - gw / 2, cy - 10, gw, 20, 10)
      ctx.fillStyle = pal.giftBg
      ctx.fill()
      ctx.fillStyle = pal.giftText
      ctx.textAlign = 'center'
      ctx.fillText(opts.labels.giftYes, colGiftX, cy)
    } else {
      ctx.fillStyle = pal.muted
      ctx.font = `500 12px ${fontSans}`
      ctx.textAlign = 'center'
      ctx.fillText(opts.labels.giftNo, colGiftX, cy)
    }
  }

  const footTop = thY + TH_H + rows.length * ROW_H
  ctx.fillStyle = pal.muted
  ctx.font = `500 11px ${fontSans}`
  ctx.textAlign = 'left'
  if (!opts.compact) {
    ctx.fillText(truncateText(ctx, opts.labels.giftLegend, cardW - 44), cardX + 20, footTop + 18)
    ctx.fillText(truncateText(ctx, opts.labels.scopeLegend, cardW - 44), cardX + 20, footTop + 36)
  }

  const metaY = footTop + FOOT_H - 20
  ctx.fillText(opts.labels.footerTime, cardX + 20, metaY)

  const authorWidth = cardW - ctx.measureText(opts.labels.footerTime + opts.labels.pageFooter).width - 76
  const author = opts.labels.footerAuthor ? truncateText(ctx, opts.labels.footerAuthor, authorWidth) + ' · ' : ''
  ctx.textAlign = 'right'
  ctx.fillText(author + opts.labels.pageFooter, cardX + cardW - 20, metaY)

  return new Promise<Blob>((resolve, reject) => {
    canvas.toBlob((blob) => {
      canvas.width = canvas.height = 0
      if (blob) resolve(blob)
      else reject(new Error('PNG encoding failed'))
    }, 'image/png')
  })
}
