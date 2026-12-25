/* English 词典 · trendDrawer（与 zh-CN/trendDrawer.ts 同构，key 必须逐一对齐）。 */

import type { MessageKey } from '../zh-CN'

const trendDrawer: Partial<Record<MessageKey, string>> = {
  /* Time-range chips */
  'trendDrawer.range.90d': '90 days',
  'trendDrawer.range.1y': '1 year',
  'trendDrawer.range.3y': '3 years',
  'trendDrawer.range.all': 'All time',

  /* Version labels */
  'trendDrawer.version.standard': 'Standard',
  'trendDrawer.version.unknown': 'Unidentified edition (community data)',
  'trendDrawer.version.gold': 'Gold Edition',

  /* All-time-low event markers */
  'trendDrawer.event.first': 'First',
  'trendDrawer.event.lowest': 'Lowest',
  'trendDrawer.event.drop': 'Drop',

  /* Chart card header and price state */
  'trendDrawer.header.subtitle': 'AppID {appid} · {region} price trend',
  'trendDrawer.price.discount': '▼ -{pct}% · On sale',
  'trendDrawer.price.noDiscount': 'Full price',

  /* Legend and stat labels */
  'trendDrawer.legend.localPrice': 'Steam price',
  'trendDrawer.legend.lowest': 'All-time low',
  'trendDrawer.pattern.latest': '{price} on {date}',
  'trendDrawer.pattern.cn': 'China · {price} or less · {n} sales in the past year',
  'trendDrawer.pattern.lastRound': 'Previous sale first seen {date}',
  'trendDrawer.pattern.lowest': 'Lowest sale price in the past year · {price}',
  'trendDrawer.pattern.previous': 'Last sale price {price}',
  'trendDrawer.pattern.count': 'Sales at or below this price in the past year · {n}',
  'trendDrawer.pattern.interval': 'Median gap · {n} days',
  'trendDrawer.pattern.short': 'At least three sales are needed to measure the gap',
  'trendDrawer.pattern.dates': 'First observation of each sale',
  'trendDrawer.pattern.limit': 'Based on {currency} prices for this item through {date}. Consecutive low prices count once. Gaps in the record may affect the result.',
  'trendDrawer.pattern.buyLow': 'Buy now · At or below the 12-month sale low of {low}',
  'trendDrawer.pattern.buyNear': 'Buy now · Only {gap} above the low, with a median gap of {days} days between comparable sales',
  'trendDrawer.pattern.waitFrequent': 'Wait · {gap} above the low. Comparable sales have a median gap of {days} days',
  'trendDrawer.pattern.waitLow': 'Wait · The 12-month low of {low} would save {gap}',
  'trendDrawer.pattern.waitSale': 'Wait for a sale · The 12-month low of {low} would save {gap}',
  'trendDrawer.pattern.limited': 'Hold off · Only one sale has been recorded',
  'trendDrawer.pattern.refresh': 'Refresh prices before deciding · The current offer needs checking',
  'trendDrawer.pattern.historical': 'History only · No current price confirmed for this edition',
  'trendDrawer.pattern.empty': 'No comparable sales for this edition yet',
  'trendDrawer.stats.current': 'Current',
  'trendDrawer.stats.highest': 'Range high',
  /* lowestHits = 「追平或跌破史低」的事件数，同一促销期内连续快照只计一次
     （api/client.ts:437）。原译 'Low hits' 不是英语说法。 */
  'trendDrawer.stats.lowestHits': 'Times at low',
  'trendDrawer.stats.slices': 'Data points',

  /* Empty state */
  'trendDrawer.empty.noData': 'No price history for this version in this region',
  'trendDrawer.empty.hint': 'Fetch price history for this region or switch to another region.',

  /* All-versions block */
  'trendDrawer.versions.title': 'All versions',
  'trendDrawer.versions.hint': '(current region price · click to switch)',

  /* History backfill (on-demand fetch states for empty charts) */
  'trendDrawer.backfill.import': 'Import from local plugin',
  'trendDrawer.backfill.error': 'Import failed. Check the price history plugin.',
  'trendDrawer.backfill.empty': 'The plugin supplied no new prices',
  'trendDrawer.backfill.islandTask': 'Importing price history · {appid}',
  'trendDrawer.backfill.done': 'Price history updated',

  /* Drawer footer link (the → arrow stays in the component) */
  'trendDrawer.detail.viewFull': 'View full details',
}

export default trendDrawer
