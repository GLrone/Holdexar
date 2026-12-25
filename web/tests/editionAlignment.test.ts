import assert from 'node:assert/strict'
import { test } from 'node:test'

import type { GameVersionPrices } from '../src/api/client.ts'
import {
  isStandardVersion,
  logicalEditionLabel,
  resolveRegionSubId,
} from '../src/lib/versions.ts'
import enTrend from '../src/locales/en/trendDrawer.ts'
import zhTrend from '../src/locales/zh-CN/trendDrawer.ts'

function makeT(dict: Record<string, string>) {
  return (key: string) => dict[key] ?? key
}

const sampleVersions: GameVersionPrices[] = [
  {
    editionKey: 'standard',
    label: null,
    subId: 54143,
    suffix: null,
    isGold: false,
    regions: {
      CN: { cents: 2960, formatted: '¥29.60', discount: 80, cnyFen: 2960, subId: 54143, regionVariant: 'CN' },
      KZ: { cents: 146900, formatted: '1,469 ₸', discount: 80, cnyFen: 2204, subId: 54144, regionVariant: 'RU/CIS' },
      UA: { cents: 9100, formatted: '91 ₴', discount: 80, cnyFen: 1547, subId: 54144, regionVariant: 'RU/CIS' },
    },
  },
  {
    editionKey: 'gold',
    label: 'Gold Edition',
    subId: 54146,
    suffix: 'Gold Edition',
    isGold: true,
    regions: {
      CN: { cents: 5960, formatted: '¥59.60', discount: 80, cnyFen: 5960, subId: 54146, regionVariant: 'CN' },
      KZ: { cents: 293900, formatted: '2,939 ₸', discount: 80, cnyFen: 4409, subId: 54147, regionVariant: 'RU/CIS' },
    },
  },
]

test('logicalEditionLabel uses canonical editionKey and localized standard label', () => {
  const tZh = makeT(zhTrend as Record<string, string>)
  const tEn = makeT(enTrend as Record<string, string>)
  assert.equal(isStandardVersion(sampleVersions[0]), true)
  assert.equal(isStandardVersion(sampleVersions[1]), false)
  assert.equal(logicalEditionLabel(sampleVersions[0], tZh), '标准版')
  assert.equal(logicalEditionLabel(sampleVersions[0], tEn), 'Standard')
  assert.equal(logicalEditionLabel(sampleVersions[1], tZh), 'Gold Edition')
  assert.equal(logicalEditionLabel(sampleVersions[1], tEn, 2), 'Gold Edition #54146')
})

test('resolveRegionSubId maps logical edition across differing regional subIds', () => {
  assert.equal(resolveRegionSubId(sampleVersions, 'standard', 'cn'), 54143)
  assert.equal(resolveRegionSubId(sampleVersions, 'standard', 'kz'), 54144)
  assert.equal(resolveRegionSubId(sampleVersions, 'gold', 'CN'), 54146)
  assert.equal(resolveRegionSubId(sampleVersions, 'gold', 'kz'), 54147)
  // Missing UA in gold falls back to representative subId rather than standard subId
  assert.equal(resolveRegionSubId(sampleVersions, 'gold', 'ua'), 54146)
  assert.equal(resolveRegionSubId(sampleVersions, 'deluxe', 'cn'), null)
})
