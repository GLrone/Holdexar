import assert from 'node:assert/strict'
import { test } from 'node:test'
import { alertEditionQuery, amountToMinor, editionText, minorToInput, rulePayload, rulePriceText } from '../src/lib/notificationForms.ts'

test('notification amounts use exact stored cents for every currency', () => {
  for (const [input, expected] of [['12.34', 1234], ['0.29', 29], ['100', 10000], ['0', 0], [' 1.2 ', 120]] as const) {
    assert.equal(amountToMinor(input), expected)
    assert.equal(amountToMinor(minorToInput(expected)), expected)
  }
})

test('invalid, excessive precision and unsafe notification amounts are rejected', () => {
  for (const input of ['', '-1', '1e3', '1.005', 'NaN', 'Infinity', '1,000', '9007199254740992']) {
    assert.equal(amountToMinor(input), null)
  }
  assert.equal(minorToInput(null), '')
})

const price = { appid: 620, region: 'us', targetType: 'price', amount: '9.99' }
const label = (key: string) => key

test('detail selects the local purchase, including when regional package IDs differ', () => {
  const cell = { cents: 100, formatted: '1', discount: 0, cnyFen: 100 }
  const version = { subId: 400, suffix: 'Gold', editionKey: 'gold', isGold: true, regions: { CN: { ...cell, subId: 400 }, US: { ...cell, subId: 444 } } }
  assert.deepEqual(alertEditionQuery('us', version), { region: 'us', subId: '444', editionLabel: 'Gold' })
  assert.deepEqual(alertEditionQuery('us', { ...version, editionKey: 'standard' }), { region: 'us' })
  assert.equal(alertEditionQuery('jp', version).subId, '-1')
  assert.equal(alertEditionQuery('us', version, 400).subId, '-1')
  assert.equal(alertEditionQuery('us', null, -1).subId, '-1')
  assert.throws(() => rulePayload({ ...price, subId: -1 }, 'USD', label), /editionMissing/)
  assert.equal(editionText({ subId: 444, editionLabel: 'Gold' }), 'Gold #444')
})

test('edition rules preserve the selected purchase and local currency across conditions', () => {
  for (const targetType of ['price', 'pct', 'historic_low', 'new_low']) {
    const payload = rulePayload({ ...price, targetType, amount: '10', subId: 444, editionLabel: 'Deluxe' }, 'USD', label)
    assert.equal(payload.config?.subId, 444)
    assert.equal(payload.config?.editionLabel, 'Deluxe')
    assert.equal(payload.config?.currency, 'USD')
  }
  assert.equal(rulePayload(price, 'USD', label).config?.subId, undefined)
})

test('alert drafts use region currency unless editing a legacy price rule', () => {
  const draft = rulePayload(price, 'USD', label)
  assert.equal(draft.appid, 620)
  assert.equal(draft.region, 'US')
  assert.equal(draft.targetValue, 999)
  assert.equal(draft.config?.currency, 'USD')
  assert.equal(draft.repeatMode, 'once')
  const legacy = rulePayload({ ...price, legacy: true }, 'USD', label)
  assert.equal(legacy.targetValue, 999)
  assert.equal(legacy.config?.currency, undefined)
  assert.throws(() => rulePayload(price, '', label), /unknownCurrency/)
  assert.throws(() => rulePayload({ ...price, amount: '9.999' }, 'USD', label), /invalidAmount/)
  for (const appid of [0, 620.1, Number.MAX_SAFE_INTEGER + 1]) {
    assert.throws(() => rulePayload({ ...price, appid }, 'USD', label), /chooseGameRegion/)
  }
})

test('rule thresholds preserve fractions even where store prices use whole currency units', () => {
  const draft = rulePayload({ ...price, region: 'jp' }, 'JPY', label)
  assert.equal(rulePriceText(draft.targetValue, draft.config?.currency), '9.99 JPY')
  assert.equal(rulePriceText(999), '9.99 CNY')
  assert.equal(rulePriceText(0, 'USD'), '0.00 USD')
})

test('discount requires an explicit percentage and accepts zero', () => {
  const discount = (amount: string) => rulePayload({ ...price, targetType: 'pct', amount }, 'USD', label)
  for (const input of ['', ' ', '1e1', '-1', '0.5', '101']) {
    assert.throws(() => discount(input), /invalidPercent/)
  }
  for (const input of ['0', '50', '100']) {
    assert.equal(discount(input).targetValue, Number(input))
    assert.equal(discount(input).config?.currency, undefined)
  }
})

test('history rules omit stale amounts and retain their window and repeat settings', () => {
  const draft = rulePayload({ ...price, targetType: 'new_low', windowDays: 90, repeatMode: 'cooldown', repeatHours: '12' }, 'USD', label)
  assert.equal(draft.targetValue, undefined)
  assert.equal(draft.config?.windowDays, 90)
  assert.equal(draft.repeatMode, 'cooldown')
  assert.equal(draft.repeatHours, 12)
})
