/* English 词典 · bills —— views/bills/Index.vue + LedgerTab + CdkTab + TopupTab（与 zh-CN/bills.ts 同构，key 必须逐一对齐）。
   不变量：金额留在组件侧 useLocaleFormat() 格式化后作 {amount} 传入（词条里 ¥ 是标签的一部分、不带数字）；
   带行内标记的词条 HTML 与 zh 侧对齐、组件侧 v-html 渲染，词句按英文重写不逐字对译；
   zh 量词（笔 / 条 / 个）按被数对象写成 transactions / orders / top-ups / entries。 */

import type { MessageKey } from '../zh-CN'

const bills: Partial<Record<MessageKey, string>> = {
  /* Shared across files */
  'bills.fxMissing': 'No FX rate',
  'bills.year.all': 'All years',
  'bills.currencyValue': '{name} ({code})',

  /* Section anchors (data-section carries these keys verbatim) */
  'bills.section.overview': 'Account overview',
  'bills.section.stats': 'Spending stats',
  'bills.section.chart': 'Spending trend',
  'bills.section.profile': 'Annual spending profile',
  'bills.section.ledger': 'Transaction ledger',

  'bills.profile.year': 'Year',
  'bills.profile.ingame': 'In-game purchases',
  'bills.profile.share': 'In-game share',
  'bills.profile.note': 'The share uses purchases before refunds, including gifts. Wallet top-ups, Community Market trades and product keys are excluded. Amounts use CNY rates on the transaction date.',
  'bills.profile.missing': 'Missing exchange rates exclude {count} transactions from totals and shares, including {ingame} in-game purchases.',
  'bills.profile.empty': 'No game spending yet',
  'bills.discount.title': 'Purchase discounts',
  'bills.discount.note': 'Regular purchases only. Combined orders count once at the order discount. Missing discounts are unknown.',
  'bills.discount.full': 'Full price',
  'bills.discount.under25': '1–24% off',
  'bills.discount.from25': '25–49% off',
  'bills.discount.from50': '50–74% off',
  'bills.discount.from75': '75–100% off',
  'bills.discount.unknown': 'Unknown',
  'bills.discount.orders': '{count}',
  'bills.discount.empty': 'No regular purchases yet',
  'bills.market.title': 'Community Market',
  'bills.market.note': 'Wallet changes by currency are separate from spending totals. Combined entries cannot show profit per item.',
  'bills.market.resync': 'This older statement has no market data. Sync your bills again.',
  'bills.market.empty': 'No market activity',
  'bills.market.excluded': 'Rows excluded due to unclear amount, currency or direction: {count}.',
  'bills.market.income': 'Income',
  'bills.market.expense': 'Expenses',
  'bills.market.net': 'Net',

  /* Tabs */
  'bills.tab.ledger': 'Transactions',
  'bills.tab.topup': 'Top-ups',
  'bills.tab.cdk': 'Licenses',

  /* Sync */
  'bills.sync.inProgress': 'Syncing…',
  'bills.sync.cta': 'Sync bills now',
  'bills.sync.ctaShort': 'Sync bills',
  'bills.sync.success':
    'Synced “{nickname}”: {bills} transactions · {cdk} CDK/gift entries ({rows} records)',
  'bills.sync.finished': 'Bills synced',
  'bills.sync.checkResult': 'Bill check ended. Review the latest sync.',
  'bills.sync.reconnecting': 'Bill progress unavailable, reconnecting',
  'bills.sync.autoRunning': 'Auto-sync in progress…',
  'bills.sync.lastFailed': 'Last sync failed',
  'bills.sync.errorRetry': '{error} (retrying every 30 min)',
  /* Progress bubble stages (Steam cursor pagination discloses no page total) */
  'bills.sync.stageIdentity': 'Verifying account…',
  'bills.sync.stageHistory': 'Fetching transactions · page {pages} · {rows} rows',
  'bills.sync.stageLicenses': 'Fetching licenses…',
  'bills.sync.stageImport': 'Saving to database…',

  /* Delete a bill */
  'bills.delete.success': 'Deleted the bill for “{nickname}”',
  'bills.action.delete': 'Delete',

  /* Empty state */
  'bills.empty.title': 'No bills yet',
  'bills.empty.desc':
    'Sign in on the <b>Steam Account</b> page and bills will sync automatically (full purchase and license history, no browser extension needed).<br />Every line is converted to CNY at the <b>exchange rate of the transaction date</b>: refunds are credited back, wallet top-ups get their own stream, and gifts/CDKs are priced by hand.',
  'bills.empty.goBind': 'Bind Steam account',

  /* Account header */
  'bills.hero.syncedAt': 'Synced {date}',
  'bills.hero.txCount': '{count} transactions',
  'bills.hero.txCountTip': 'Transaction count parsed by the server',
  'bills.hero.fxMissing': '{count} missing FX rates',
  'bills.hero.valueLabel': 'Account value',
  'bills.hero.valueFormula': '= self-purchases + CDK/gifts',
  'bills.hero.selfNet': 'Self-purchases {amount}',
  'bills.hero.cdkTotal': 'CDK/gifts {amount}',

  /* Stat cards */
  'bills.stats.net.label': 'Net spending',
  'bills.stats.net.sub': 'Purchases − refunds',
  'bills.stats.spend.label': 'Total purchases',
  'bills.stats.spend.sub': '{count} orders',
  'bills.stats.refund.label': 'Total refunds',
  'bills.stats.refund.sub': 'Refund rate {rate}',
  'bills.stats.quota.label': 'Gifting quota',
  'bills.stats.quota.sub': 'Self-purchases − gifts sent',
  'bills.stats.quota.tip':
    'Self-purchases {self} − gifts sent {gift}; a negative value means gifts exceed what you kept',
  'bills.stats.topup.label': 'Net top-ups',
  'bills.stats.topup.sub': '{count} top-ups',

  /* Account switch chips */
  'bills.accounts.fallbackName': 'Bill #{id}',
  'bills.accounts.confirmDelete': 'Delete the bill for “{nickname}” and all of its transactions?',
  'bills.accounts.deleteTip': 'Delete this bill',

  /* Spending trend card */
  'bills.chart.title': 'Spending trend',
  'bills.chart.desc': 'Bars = net spending per month (refunds shown negative), line = cumulative net spend.',
  'bills.chart.empty': 'No data for this year',
  /* Legend entries. Wording is kept identical to bills.chart.desc above
     ("net spending per month" / "cumulative net spend") so the legend and the
     caption name the same two series the same way. */
  'bills.chart.legend.net': 'Net spending',
  'bills.chart.legend.cum': 'Cumulative net spend',
  'bills.year.value': '{year}',

  /* Shared filter chip */
  'bills.filter.all': 'All',

  /* ═══ Transaction ledger (LedgerTab.vue) ═══ */
  'bills.ledger.warn.more': 'and {count} more',
  'bills.ledger.type.purchase': 'Purchases',
  'bills.ledger.type.gift': 'Gifts',
  'bills.ledger.type.ingame': 'In-game',
  'bills.ledger.type.refund': 'Refunds',
  'bills.ledger.search': 'Search games…',
  'bills.ledger.count': '{count} transactions',
  'bills.ledger.empty': 'No matching transactions',
  'bills.ledger.year.sum': 'Net <b>¥{net}</b> · {count} transactions',
  'bills.ledger.year.sumRefund':
    'Net <b>¥{net}</b> · refunds <span class="neg">-¥{refund}</span> · {count} transactions',
  'bills.ledger.month.label': '{month}',
  'bills.ledger.month.net': '¥{amount} · {count} transactions',
  'bills.ledger.detail.type': 'Type',
  'bills.ledger.detail.currency': 'Currency',
  'bills.ledger.detail.amount': 'Amount',
  'bills.ledger.detail.rate': 'Exchange rate',
  'bills.ledger.detail.rateValue': '1 {code} = {rate} CNY',
  'bills.ledger.detail.discount': 'Discount',
  'bills.ledger.detail.origPrice': 'Original price',
  'bills.ledger.detail.basePrice': 'Base price',
  'bills.ledger.detail.walletBalance': 'Wallet balance',
  'bills.ledger.detail.payment': 'Payment method',
  'bills.ledger.detail.paymentSplit': 'Payment split',
  'bills.ledger.detail.ownership': 'Source',
  'bills.ledger.detail.giftRefund': 'Gift refund',
  'bills.ledger.detail.giftTo': 'Sent to',

  /* ── Hit strips (shared by CdkTab + LedgerTab: family-library match + price context) ── */
  'bills.hit.stat': 'Library hits',
  'bills.hit.atPrice': 'At the time {amount}',
  'bills.hit.lowest': 'Lowest before {amount}',
  'bills.hit.atLowest': 'Historic low at the time {amount}',
  'bills.hit.openDetail': 'Open game details',

  /* ═══ Licenses (CdkTab.vue; the family page's "Library licenses" module merged in) ═══ */
  'bills.cdk.stats.priced': 'Priced',
  'bills.cdk.stats.total': 'Total priced',
  'bills.cdk.hint':
    'Entries with no amount in the bill (retail CDKs and received gifts) can be priced here — account value updates with them. Free licenses are listed only and never priced.',
  'bills.cdk.type.cdk': 'CDK {count}',
  'bills.cdk.type.gift': 'Gifts {count}',
  'bills.cdk.type.free': 'Free {count}',
  'bills.cdk.type.unpriced': 'Not priced',
  'bills.cdk.search': 'Search names…',
  'bills.cdk.count': '{count} entries',
  'bills.cdk.empty':
    'No license entries recorded (Steam Store purchases live under Transactions and are not duplicated)',
  'bills.cdk.price.placeholder': 'Not priced',
  'bills.cdk.price.unit': '¥ paid',
  'bills.cdk.free.mark': 'Free · display only',
  'bills.cdk.link.store': 'Store',
  'bills.cdk.save.success': 'Priced “{name}” at ¥{amount}',

  /* ═══ Wallet top-ups (TopupTab.vue) ═══ */
  'bills.topup.stats.total': 'Total top-ups',
  'bills.topup.stats.refund': 'Top-up refunds',
  'bills.topup.stats.net': 'Net top-ups',
  'bills.topup.stats.currencies': 'Currencies',
  'bills.topup.card.sub': '≈ ¥{amount} · {count} top-ups',
  'bills.topup.empty': 'No wallet top-ups for this account',
  'bills.topup.year.sum': 'Net <b>¥{amount}</b> · {count} top-ups',
  'bills.topup.badge.refund': 'Refund',
  'bills.topup.desc.default': 'Wallet top-up',
}

export default bills
