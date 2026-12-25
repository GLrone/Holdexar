/* English 词典 · about（与 zh-CN/about.ts 同构，key 必须逐一对齐）。

   hero.desc 与各 feature.desc 是**重写**的英文句子，不是逐字对译：这一页是
   项目自述，英文读者要的是读得通的话。 */

import type { MessageKey } from '../zh-CN'

const about: Partial<Record<MessageKey, string>> = {
  /* Hero */
  'about.hero.desc':
    'A local desktop tool for tracking Steam regional prices, wishlists, family libraries, purchase history, and network routing. Personal data stays in a local SQLite database with no central server. Outbound requests go straight to Steam and any public data sources you leave enabled.',
  'about.checkUpdate': 'Check for updates',

  /* Uptime value in the footer */
  'about.uptime.seconds': '{n} sec',
  'about.uptime.minutes': '{n} min',
  'about.uptime.hours': '{h} hr {m} min',
  'about.uptime.days': '{d} d {h} hr',

  /* Section titles */
  'about.section.features': 'Features',
  'about.section.tech': 'Tech stack',
  'about.section.sources': 'Data sources',
  'about.section.privacy': 'Privacy & disclaimer',
  'about.section.credits': 'Credits',

  /* GitHub repo and QQ group links beside the project name in hero */
  'about.githubRepo': 'GitHub repository',
  'about.qqGroup': 'Join QQ Group',

  /* Hero logo = replay entry for the getting-started tour */
  'about.logo.tourTitle': 'Replay the getting-started tour',

  /* Feature cards */
  'about.feature.multiRegion.title': 'Multi-region price matrix',
  'about.feature.multiRegion.desc':
    '41 regions with live prices, all-time lows and discounts, auto-converted to CNY for side-by-side comparison',
  'about.feature.wishlist.title': 'Following',
  'about.feature.wishlist.desc':
    'Wishlist and owned games auto-sync into Following, with watched-region prices refreshed every 6 hours',
  'about.feature.alerts.title': 'Price alerts',
  'about.feature.alerts.desc':
    'In-app inbox alerts for price drops and new all-time lows, with optional email notifications',
  'about.feature.rates.title': 'Exchange rates',
  'about.feature.rates.desc':
    'Multi-currency rate charts to help estimate real purchase costs across regions',
  'about.feature.bundles.title': 'Bundles',
  'about.feature.bundles.desc':
    'Cross-region bundle pricing and completion estimates based on owned and family-shared games',
  'about.feature.family.title': 'Family library',
  'about.feature.family.desc':
    'Aggregated family-shared library analytics: contribution split, acquisition heatmap, value insights, member activity',
  'about.feature.bills.title': 'Purchase history',
  'about.feature.bills.desc':
    'Multi-currency purchases, all converted to CNY at the rate of the posting date',
  'about.feature.proxies.title': 'Network manager',
  'about.feature.proxies.desc':
    'Defaults to direct or accelerator traffic; optionally import proxy subscriptions and check node reachability',
  'about.feature.tasks.title': 'Task center',
  'about.feature.tasks.desc':
    'Manual price updates, batch game link import, and background progress tracking',
  'about.feature.toolbox.title': 'Toolbox',
  'about.feature.toolbox.desc': 'Bulk CDK activation and quick account spending summaries',

  /* Tech stack */
  'about.tech.frontend.label': 'Frontend',
  'about.tech.frontend.desc':
    'Vue 3 + TypeScript + Vite + Pinia + ECharts, with a homemade Hl* component system (dark / light)',
  'about.tech.backend.label': 'Backend',
  'about.tech.backend.desc': 'Native Go local service + local SQLite database',
  'about.tech.desktop.label': 'Desktop',
  'about.tech.desktop.desc': 'Native Windows host (WebView2)',
  'about.tech.proxy.label': 'Proxy chain',
  'about.tech.proxy.desc': 'mihomo (Clash core) + automatic network routing',

  /* Data sources */
  'about.source.price.label': 'Prices',
  'about.source.price.desc':
    'Public Steam store prices across 41 countries and regions updated on schedule',
  'about.source.account.label': 'Account',
  'about.source.account.desc': 'Official Steam interfaces (reading data for accounts you bind)',
  'about.source.network.label': 'Egress',
  'about.source.network.desc':
    'Connects directly or via your chosen proxy subscription',
  'about.source.flags.label': 'Flags',
  'about.source.flags.desc': 'bundled artwork;',
  'about.source.rates.label': 'Rates',
  'about.source.rates.desc': 'third-party exchange-rate API',

  /* Privacy & disclaimer */
  'about.privacy.localOnly':
    'Personal data (cookies, bills, notes, family library) is stored only in a local SQLite file and is not sent to any project-hosted server. Network requests go directly to Steam and the public third-party APIs you enable',
  'about.privacy.noBypass':
    'No Steam privacy setting is bypassed; other users profiles can only be read when they are public',
  'about.privacy.disclaimer':
    'Prices and statistics are for reference only; always confirm on the Steam store page before buying',
  'about.privacy.personalUse':
    'Distributed under the GNU GPL-3.0 license; not affiliated with or endorsed by Valve / Steam, Epic Games, or Humble Bundle',

  /* Credits (project names and links stay in the component) */
  'about.sponsorLink': 'Support & donations',
  'about.credits.oss': 'GitHub open-source projects & lists',
  'about.credits.data': 'FX & community data sources',
  'about.credit.mihomo': 'Clash proxy core (GPL-3.0, subscription import and node management)',
  'about.credit.pinyin': 'Local Chinese pinyin search conversion and lexicon (MIT)',
  'about.credit.augmentedSteam': 'Community open-source Steam enhancement project',
  'about.credit.steamBuff': 'GPL-3.0-or-later; inspiration for edition alerts, discount analysis, review filtering and buying hints',
  'about.credit.holdexarPlus': 'GPL-3.0 independent fork of Holdexar (direct-connection fixes, multi-fetch, leaderboards and diagnostics)',
  'about.credit.epicHistory': 'Open-source Epic historical free-game list on GitHub',
  'about.credit.humbleHistory': 'Open-source Humble Choice archive on GitHub',
  'about.credit.humbleMonthlies': 'Community-maintained Humble monthly archive',
  'about.credit.frankfurter': 'Open-source historical FX rate API (api.frankfurter.dev)',
  'about.credit.scriptFamilyAnalysis': 'SmallRob · GPL-3.0; family library analytics and value insights',
  'about.credit.scriptRedeemKeys': 'Makazeu; batch web key redemption',
  'about.credit.augmentedRates': 'Primary live multi-currency exchange-rate API',
  'about.credit.erApi': 'Fallback live multi-currency exchange-rate API',
  'about.credit.barter': 'Community bundle appearance statistics',
  'about.credit.gamerPower': 'Mobile / Android giveaway feed',

  /* Runtime footer */
  'about.env.version': 'Version v{v}',
  'about.env.dataDir': 'Data {path}',
  'about.env.uptime': 'Uptime {d}',
  'about.env.disconnected': 'Backend not connected — runtime info unavailable',
}

export default about
