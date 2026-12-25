export function estimateBundleCompletion(prices, baseDiscount) {
  let sumFen = 0
  let sumMinor = 0
  let validCount = 0
  for (const [cnyFen, priceMinor] of prices) {
    if (cnyFen != null) {
      sumFen += cnyFen
      validCount++
    }
    if (priceMinor != null) sumMinor += priceMinor
  }
  if (!validCount) return { cnyFen: null, foreignMinor: null, validCount }

  const percent = 100 - (baseDiscount || 0)
  return {
    cnyFen: Math.round(sumFen * percent / 100),
    foreignMinor: sumMinor > 0 ? Math.round(sumMinor * percent / 100) : null,
    validCount,
  }
}

// ── 外币展示（与后端定价数据表保持一致） ──

const CURRENCY_SYMBOLS = {
  CNY: '¥', RUB: '₽', KZT: '₸', UAH: '₴', USD: '$', VND: '₫', IDR: 'Rp',
  INR: '₹', BRL: 'R$', CLP: '$', JPY: '¥', HKD: 'HK$', PHP: '₱', TWD: 'NT$',
  KWD: 'KD', SAR: 'SR', ZAR: 'R', QAR: 'QR', MYR: 'RM', THB: '฿', PEN: 'S/',
  MXN: 'MX$', SGD: 'S$', AED: 'AED', UYU: '$U', COP: 'COL$', KRW: '₩',
  NZD: 'NZ$', PLN: 'zł', CRC: '₡', CAD: 'C$', AUD: 'A$', EUR: '€', GBP: '£',
  NOK: 'kr', ILS: '₪', CHF: 'CHF',
}

const SUFFIX_CURRENCIES = new Set(['KZT', 'UAH', 'VND', 'NOK', 'ILS', 'PLN'])

// Steam 不显示小数的币种
const ZERO_DECIMALS = new Set(['CLP', 'VND', 'IDR', 'JPY', 'KZT', 'UAH'])

export function formatForeignMinor(amountMinor, currency) {
  if (amountMinor == null) return ''
  const cur = (currency || '').toUpperCase()
  const symbol = CURRENCY_SYMBOLS[cur] ?? ''
  const major = amountMinor / 100
  const formatted = ZERO_DECIMALS.has(cur)
    ? Math.round(major).toLocaleString('en-US')
    : major.toLocaleString('en-US', { minimumFractionDigits: 2, maximumFractionDigits: 2 })
  return SUFFIX_CURRENCIES.has(cur) ? `${formatted} ${symbol}`.trim() : `${symbol}${formatted}`
}
