import assert from 'node:assert/strict'
import test from 'node:test'
import { computeCompletion } from '../src/lib/bundleCalc.ts'

test('bundle completion uses only the selected region and rounds each currency in minor units', () => {
  const cn = { priceMinor: 4000, cnyFen: 4000, baseDiscount: 25, appIds: [1, 3] }
  const ua = { priceMinor: 30000, cnyFen: 4400, baseDiscount: 15, appIds: [1, 2] }
  const bundle = {
    appIds: [1, 2, 3],
    regionPrices: { CN: cn, UA: ua },
    games: [
      { appid: 1, prices: { UA: { priceMinor: 10000, cnyFen: 1500 } } },
      { appid: 2, prices: { UA: { priceMinor: 20503, cnyFen: 2901 } } },
      { appid: 3, prices: { CN: { priceMinor: 700, cnyFen: 700 }, UA: { priceMinor: 999, cnyFen: 100 } } },
    ],
  } as Parameters<typeof computeCompletion>[0]

  assert.deepEqual(computeCompletion(bundle, 'ua', new Set([1])), {
    cnyFen: 2466, foreignMinor: 17428, validCount: 1, official: false,
  })
  assert.deepEqual(computeCompletion(bundle, 'ua', new Set()), {
    cnyFen: 4400, foreignMinor: 30000, validCount: 1, official: true,
  })
  assert.deepEqual(computeCompletion(bundle, 'cn', new Set([3])), {
    cnyFen: null, foreignMinor: null, validCount: 0, official: false,
  })
})
