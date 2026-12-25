/* English 词典 · crawl —— views/crawl/Index.vue（与 zh-CN/crawl.ts 同构，key 必须逐一对齐）。
   措辞沿用既有译法：Wishlist / Owned / crawl / sync / bind / sale pre-check / friend code。
   不变量：汇总行（progress.meta / import.* 计数 / jobs.statsText）为参数化整句，· 与 / 分隔符留在词条内；
   含两枚 <code> 的分节说明写进词条值由组件侧 v-html 渲染，不按标记切分。 */

import type { MessageKey } from '../zh-CN'

const crawl: Partial<Record<MessageKey, string>> = {
  /* Section anchors (data-section value, shared with the visible heading).
     Watched-region management moved to the Watch pool page (pool.section.regions). */
  'crawl.section.start': 'Start a crawl',
  'crawl.section.bundleImport': 'Bundle import',
  'crawl.section.localData': 'Local game data',
  'localData.desc': 'Fetch bundle counts online or import giveaway, monthly bundle and subscription labels from local files for existing games.',
  'localData.bundles': 'Bundle counts',
  'localData.refreshBundles': 'Update bundle counts',
  'localData.passUpdate': 'Update Game Pass lists',
  'localData.passTitle': 'Game Pass · US PC',
  'localData.passHint': 'Updates every 6 hours. Recently added shows games on the official Xbox list that joined in the last 90 days. Turn on arrival and departure reminders for favorites and wishlist games in notification settings.',
  'localData.passRecent': 'Recently added ({n})',
  'localData.passUpcoming': 'Coming soon ({n})',
  'localData.passLeaving': 'Leaving soon ({n})',
  'localData.passStart': 'Joins Game Pass at {time} Beijing time ({n})',
  'localData.passUnscheduled': 'Start time unconfirmed ({n})',
  'localData.passDate': 'Leaving Game Pass ({n})',
  'localData.passLastFullDay': 'Last full day to play (US Pacific) · {n}',
  'localData.passExpiry': 'Expires {time} Beijing time',
  'localData.passCatalog': 'Official Xbox catalog',
  'localData.passSource': 'View on Xbox',
  'localData.passImported': 'Imported locally',
  'localData.passUnmatched': 'No Steam match yet',
  'localData.passEmpty': 'No confirmed departures yet.',
  'localData.passRecentEmpty': 'No recent additions yet.',
  'localData.passUpcomingEmpty': 'No upcoming additions confirmed yet.',
  'localData.passReadError': 'Could not load the latest Game Pass lists.',
  'localData.passPending': 'Waiting for the first automatic sync. Use the button above to update now.',
  'localData.passLoading': 'Updating Game Pass lists',
  'localData.passUpdated': '{recent} recently added, {upcoming} coming soon. Matched {count} local games out of {total} leaving soon.',
  'localData.passUpdatedLocal': '{recent} recently added, {upcoming} coming soon. Matched {count} local games out of {total} in the imported departure list.',
  'localData.passArrivalsError': 'Updated departures. Could not update arrivals. Previous arrival records are intact.',
  'localData.passDepartureError': '{recent} recently added, {upcoming} coming soon. Could not update departures. Previous departure records are intact.',
  'localData.passOnline': 'Matched {count} local games out of {total} on the official departure list.',
  'localData.passLocal': 'Matched {count} local games out of {total} in the imported announcement.',
  'localData.passError': 'Could not update Game Pass lists. Previous records are intact. Check your connection and try again.',
  'localData.fetching': 'Updating game bundle counts',
  'localData.bundleError': 'Could not confirm the update. Check your connection and try again.',
  'localData.last': 'Last updated {time} (UTC+8)',
  'localData.never': 'No updates yet',
  'localData.view': 'View data and import',
  'localData.reading': 'Importing {name} data',
  'localData.refreshing': 'Checking catalog labels',
  'localData.updated': 'Catalog counts updated',
  'localData.count': '{name} · {n} games',
  'localData.import': 'Import {name}',
  'localData.done': '{name} · Updated {n} games',
  'localData.failed': 'Could not read game data. Try again.',
  'localData.unavailable': 'Could not import {name}. Check that its files exist and can be read in the listed folder.',
  'localData.recheck': 'Data updated. Refresh to check the updated counts.',
  'localData.folder': 'Data folder is {dir}',
  'localData.working': 'Place the files below in the app’s working directory before importing.',
  'tracking.title': 'Price tracking',
  'tracking.overview': 'View tracking and refresh results',
  'tracking.scope': 'Current tracking scope',
  'tracking.totals': 'Tracking {active} · Paused {excluded} · Stopped {released}',
  'tracking.round': 'Price refresh #{id}',
  'tracking.games': 'Checked {targetsDone} of {targetsTotal} targets',
  'tracking.regions': 'Of {expectedUnits} regional prices, {ok} returned, {locked} region-locked, {missing} missing, {blocked} blocked, {unobserved} unchecked.',
  'tracking.saving': 'Saving price tracking',
  'tracking.loading': 'Checking price tracking',
  'tracking.loaded': 'Tracking details loaded',
  'tracking.failed': 'Could not confirm tracking status. Try again.',
  'tracking.readAfterSave': 'Tracking saved. Refresh to view its current status.',
  'tracking.active': 'Price tracking is on',
  'tracking.manualRemoved': 'Manual tracking removed. Other sources are still tracking this game.',
  'tracking.paused': 'Price tracking paused',
  'tracking.inactive': 'Price tracking is off',
  'tracking.help': 'Pausing skips future automatic updates and keeps your follows and price history. Removing manual tracking leaves other sources active.',
  'tracking.add': 'Track manually',
  'tracking.remove': 'Remove manual tracking',
  'tracking.pause': 'Pause tracking',
  'tracking.resume': 'Resume tracking',
  'tracking.last': 'Last successful check by region',
  'tracking.empty': 'No record',
  'tracking.wait': 'Waiting',
  'tracking.stale': 'Update due',
  'tracking.fresh': 'Up to date',
  'tracking.locked': 'Region locked',
  'tracking.reload': 'Refresh status',
  'crawl.section.bulkImport': 'Bulk import',
  'crawl.section.favImport': 'Favorites import',
  'crawl.section.owned': 'Owned games crawl',
  'crawl.section.jobs': 'Job history',
  'crawl.section.queue': 'Queue composition',
  'crawl.section.discovery': 'Auto-discovery & cleaning',

  /* Start a crawl */
  'crawl.start.desc':
    'All games updates your enabled watchlist and game catalog before checking for missing prices. Choose regions under Following.',
  'crawl.start.scopeAll': 'All games',
  'crawl.start.scopeWishlist': 'Wishlist and followed',
  'crawl.start.scopeAppids': 'Specific AppIDs',
  'crawl.start.appidsPlaceholder': 'e.g. 620,105600',
  'crawl.start.button': 'Start task',
  'crawl.start.running': 'Running…',
  'crawl.discovery.cleaningNow': 'Checking game candidates and watch rules',
  'crawl.start.preparing': 'Preparing price updates',
  'crawl.jobs.updated': 'Task history refreshed · {n} entries',
  'crawl.stop.failed': 'Could not stop the task. Check progress and try again.',
  'crawl.result.done': 'Finished processing {plan}',
  'crawl.result.partial': 'Some prices are missing. They will be checked first next time.',
  'crawl.result.failed': 'Price update failed. Check the task history.',
  'crawl.result.stopped': 'Price update stopped',
  'crawl.start.invalidAppids': 'Enter valid AppIDs (comma-separated)',
  'crawl.start.started': 'Job #{id} started ({count} games)',
  'crawl.start.startedQueue': 'Full crawl started: {n} games queued this round',
  'crawl.start.repair': 'Retry failed regions now',
  'crawl.start.repairTip':
    'Check regions with missing prices or failed updates now. Any remaining failures will be retried automatically.',
  'crawl.start.repairEmpty': 'No regions need a retry right now',
  'crawl.start.repairStarted': 'Retry job #{id} started ({count} region batches)',
  'crawl.stop.button': 'Stop',
  'crawl.stop.requested': 'Stop requested',
  'crawl.stop.none': 'No job is running',
  'crawl.jobs.refresh': 'Refresh job history',

  /* Live progress (SSE). done/total counts batches (1 batch = 1 region × ≤300 apps);
     during a price round they accumulate across its chained segments as one total
     queue; ok/fail/qsize/speed stay per-segment live counts. Speed is per minute */
  'crawl.progress.meta':
    'Processed {done}/{total} batches · This stage has {ok} successful, {fail} failed and {qsize} pending · {speed} batches/min',
  // Expected finish time ({time} from format.ts: `14:30` zh-CN / `02:30 PM` en-US);
  // omitted entirely when speed is unknown or nothing is left
  'crawl.progress.eta': 'ETA {time}',

  /* System-side activity (not a job; invisible in the job list). probed counts the
     L2 layer (node connectivity); probedCount is the cumulative fallback when the
     backend sends no totals (separate keys: the placeholder gate requires every
     call site to supply all placeholders); exitCheck is the L1 phase. */
  'crawl.sys.starting': 'Preparing the game list and network connection…',
  'crawl.sys.maintenance':
    'System health check in progress: proxy channels are being tested one by one; price crawling yields automatically — no action needed',
  'crawl.sys.exitCheck': 'verifying exit identities',
  'crawl.sys.probed': '{n}/{total} nodes checked',
  'crawl.sys.probedCount': '{n} nodes checked',
  'crawl.sys.rebuild':
    'Rebuilding proxy channels: exits are being reorganized; price crawling yields automatically — no action needed',
  'crawl.sys.throttled':
    'The request limit has been reached. {n} requests are waiting and will resume automatically.',

  /* Auto price chain */
  'crawl.autoPrice.label': 'Auto price updates',
  'crawl.autoPrice.badgeOn': 'Auto on',
  'crawl.autoPrice.badgeOff': 'Manual',
  'crawl.autoPrice.tip':
    'Turn this off to stop scheduled price updates: the 6-hourly refresh (bundles included), failed-price repair and first-crawl of new entries. Board backfill and manual crawls are unaffected (account sync keeps membership in sync only).',
  'crawl.autoPrice.on': 'Auto price updates on: prices are crawled every 6 hours on the anchor grid',
  'crawl.autoPrice.off': 'Auto price updates off: scheduled price refresh stopped — prices update manually',
  'crawl.autoPrice.failed': 'Could not save the setting — please try again',

  /* Bundle import */
  'crawl.bundle.desc':
    'Paste a Steam store / SteamDB bundle or Sub link (or a bare ID). Games inside the bundle join the crawl queue automatically; bundles already in the library are refreshed.',
  'crawl.bundle.import': 'Import',
  'crawl.bundle.refreshed': 'Refreshed: {name}',
  'crawl.bundle.imported': 'Imported: {name}',

  /* Bulk import (joins the watch pool, then a first crawl) */
  'crawl.bulk.desc':
    'Paste Steam store / SteamDB game links or bare AppIDs (separated by spaces, commas or newlines; duplicates are removed). Importing adds new games to the Store and fetches their first round of prices (to keep refreshing every 6 hours, star them on Store or add them on Following).',
  'crawl.bulk.import': 'Import & fetch prices',
  'crawl.bulk.moreHidden':
    '{n} more entries omitted — see the Store page for the full list',

  /* Favorites import (FAVORITES channel) — the two <code> tags live inside the
     value and are rendered with v-html (same device as bundles.calc.excludeHint).
     A three-way split was tried first and reverted: pinning both identifiers at
     fixed positions left no room for "the favorites JSON inside FAVORITES_RESPONSE"
     and it came out as "FAVORITES_RESPONSE → favorites" — a transformation, which
     is not what the Chinese says. */
  'crawl.fav.desc':
    'Paste the whole favorites list exported from the browser console (the <code>favorites</code> JSON inside <code>FAVORITES_RESPONSE</code> — an array of IDs or objects). Importing adds new games to the Store and fetches their first round of prices (star them if you want continuous 6-hour updates).',
  'crawl.fav.import': 'Import favorites',
  'crawl.fav.placeholder':
    '[2561580,1173800,1173820,3837340]\nor [{"appid":620,"name":"Portal 2"},…]',
  /* Tutorial dialog: the data comes from a browser userscript, so the dialog
     ships the script source and the console command (the script is served with
     the frontend build; see crawl/Index.vue). */
  'crawl.fav.tutorial': 'How to import',
  'crawl.fav.tutTitle': 'Favorites import guide',
  'crawl.fav.tut.step1': 'Install the Tampermonkey extension and add the script below (or download the file and drop it into the extension dashboard).',
  'crawl.fav.tut.step2': 'Open a page where the script is active (local HTML report / Steam favorites page) — the script stores your favorites locally.',
  'crawl.fav.tut.step3': 'Open the console (F12), paste and run the command below — the favorites list is copied to your clipboard as JSON.',
  'crawl.fav.tut.step4': 'Paste it into the box above and press "Import favorites": new games are added to Store and fetched once.',
  'crawl.fav.tut.console': 'Console command (run it on a page where the script is active)',
  'crawl.fav.tut.script': 'Userscript: Steam helper',
  'crawl.fav.tut.copy': 'Copy',
  'crawl.fav.tut.copied': 'Copied',
  'crawl.fav.tut.download': 'Download script',
  'crawl.fav.tut.scriptEmpty': 'Script not loaded — reopen this dialog, or use the download link above',

  /* Shared by both import boxes */
  'crawl.import.importing': 'Importing…',
  'crawl.import.needBundle': 'Paste a Steam bundle link first.',
  'crawl.import.needFavorites': 'Paste your favorites list first.',
  'crawl.import.needGames': 'Paste game links or AppIDs first.',
  'crawl.import.detected': 'Detected {n} AppIDs',
  'crawl.import.detectedInvalid': '{n} unrecognized',
  'crawl.import.added': '{n} newly imported',
  'crawl.import.alreadyTracked': '{n} already in library',
  'crawl.import.poolAdded': '{n} added to the pool',
  'crawl.import.unrecognized': 'Unrecognized {n}',
  'crawl.import.invalid': 'Invalid {n}',
  'crawl.import.checking': 'Checking games {done}/{total}',
  'crawl.import.starting': 'Starting price checks for {n} games',
  'crawl.import.busy': 'Price checks are busy. Your input is saved here. Please retry shortly.',
  'crawl.import.noValidAppid': 'No AppID found — could not parse: {list}',
  'crawl.import.noValidAppidMore': 'No AppID found — could not parse: {list} (and more)',
  'crawl.import.noValidItems': 'No valid entries found — could not parse: {list}',
  'crawl.import.noValidItemsMore':
    'No valid entries found — could not parse: {list} (and more)',

  /* Shared actions (select-all moved with the regions section: common.selectAll) */
  'crawl.action.clear': 'Clear',
  'crawl.action.save': 'Save',

  /* Region-count sentence (the owned-games section's "custom" badge).
     The full watched-regions section moved to the Watch pool page (pool.regions.*). */
  'crawl.regions.selected': 'Selected {n} / {total} regions',

  /* Owned-games crawl regions (a subset independent of the watched regions;
     the watched-regions picker itself moved to the Watch pool page) */
  'crawl.owned.desc':
    'Use Account settings to toggle owned-library sync per account (turn it off for very large libraries and watch wishlists only). Owned games join the pool with each wishlist sync; their regions follow the watched regions by default (picked on the Watch pool page), or a subset you choose to save quota.',
  'crawl.owned.acctSet': 'Account settings',
  'crawl.owned.acctSetTip': 'Toggle owned-library sync per account',
  'crawl.owned.follow': 'Follow watched regions',
  'crawl.owned.hintFollow': 'Owned games share the watched regions (picked on the Watch pool page)',
  'crawl.owned.hintCustom': 'Owned games are crawled only in the regions checked below (at least one)',
  'crawl.owned.savedFollow': 'Saved: owned games follow the watched regions',
  'crawl.owned.savedCustom': 'Saved: owned games will be crawled in {n} regions',
  'crawl.owned.emptyWarn':
    'Owned-game regions cannot be empty: check at least one region, or switch back to “Follow watched regions”',

  /* Owned-sync accounts dialog */
  'crawl.acct.title': 'Owned-sync accounts',
  'crawl.acct.hint':
    'On = this account’s owned library joins the watch pool. Turn it off for very large libraries and sync the wishlist only. Changes apply on the next sync.',
  'crawl.acct.meta': 'Friend code {code} · {n} owned',
  'crawl.acct.empty': 'No accounts bound yet — bind one or sync a family group on the Watch pool page.',
  'crawl.acct.ownedOn': 'Owned sync enabled for {name} — applies on the next sync',
  'crawl.acct.ownedOff': 'Owned sync disabled for {name} — applies on the next sync',

  /* Job history table */
  'crawl.jobs.kind': 'Type',
  'crawl.jobs.status': 'Status',
  'crawl.jobs.regions': 'Regions',
  'crawl.jobs.stats': 'Stats',
  'crawl.jobs.startedAt': 'Started',
  'crawl.jobs.statsText': '{ok} OK / {fail} failed / {skip} pre-check skips · {secs}s',

  /* Job statuses */
  'crawl.status.done': 'Done',
  'crawl.status.running': 'Running',
  'crawl.status.failed': 'Failed',
  'crawl.status.stopped': 'Stopped',
  'crawl.status.interrupted': 'Interrupted',

  /* Job kinds (unknown kinds fall back to the raw value) */
  'crawl.kind.manual': 'Manual',
  'crawl.kind.scheduled': 'Scheduled',
  'crawl.kind.wishlistSync': 'Wishlist sync',
  'crawl.kind.ownedSync': 'Owned sync',
  'crawl.kind.missing': 'Missing backfill',
  'crawl.kind.repair': 'Failure repair',
  'crawl.kind.backfill': 'Orphan backfill',
  'crawl.kind.import': 'Bulk import',
  'crawl.kind.favImport': 'Favorites import',
  'crawl.kind.poolAdd': 'Pool add',
  'crawl.kind.familyWishlist': 'Family wishlist sync',
  'crawl.kind.removedRetry': 'Delisted retry',
  'crawl.kind.comingsoonRetry': 'Coming soon re-probe',
  'crawl.kind.freePromoRetry': 'Free promo retry',
  'crawl.kind.top100Backfill': 'Top sellers backfill',
  'crawl.kind.popularnewBackfill': 'New releases backfill',
  'crawl.kind.specialsBackfill': 'Specials backfill',
  'crawl.kind.comingsoonBackfill': 'Coming soon backfill',
  'crawl.kind.discounts': 'Discount queue',
  'crawl.kind.discoveryAdmit': 'Auto-discovery crawl',
  'crawl.kind.pool': 'Watched & monitored',
  'crawl.kind.catalog': 'Library catalog',
  'crawl.kind.wishlist': 'Wishlist',
  'crawl.kind.wishlistOnly': 'Wishlist only',
  'crawl.kind.owned': 'Owned games',
  'crawl.kind.catalogRestore': 'Catalog restore',
  'crawl.kind.hbBackfill': 'Humble bundle backfill',
  'crawl.kind.bundleApps': 'Bundle apps crawl',

  /* Queue composition card (flowing-lines view). Data source = GET
     /crawl/queue-specs (next-round composition in queueing order); the
     specials tail has no independent switch (it follows the catalog layer).
     Disabled segments render grey. */
  'crawl.queue.desc':
    'Choose what to check during the next automatic price update. Manually starting All games always includes the game catalog.',
  'crawl.queue.seg.missing': 'Missing backfill',
  'crawl.queue.seg.missingDesc': 'Regions that failed last time, retried automatically',
  'crawl.queue.seg.pool': 'Watched & monitored',
  'crawl.queue.seg.poolDesc': 'Wishlist, starred and manually added games',
  'crawl.queue.seg.discounts': 'Discount board',
  'crawl.queue.seg.discountsDesc':
    'Lightweight fallback when catalog is off: refreshes the full Steam specials board and discovers new titles',
  'crawl.queue.seg.catalog': 'Library catalog',
  'crawl.queue.seg.catalogDesc': 'Rotate through prices and game details according to catalog rules.',
  'crawl.queue.seg.specials': 'Board newcomers',
  'crawl.queue.seg.specialsDesc': 'New titles on the Steam specials board not yet in the library',
  'crawl.queue.followCatalog': 'Follows catalog',
  'crawl.queue.poolOffWarn': 'When off, games you follow will not refresh prices automatically',
  'crawl.queue.total': 'Next automatic update',
  'crawl.queue.stateRunning': 'See current progress above',
  'crawl.queue.stateIdle': 'Updates run in the order shown',
  'crawl.queue.emptyAll': 'All queues are off — price updates would have nothing to crawl',
  'crawl.queue.savedNextRound': 'Saved — takes effect next round',

  /* Auto-discovery & queue cleaning card */
  'crawl.discovery.desc': 'Configure automatic observation, catalog admission, bundle monitoring and critic ratings. Personal follows refresh every cycle.',
  'crawl.discovery.enabled': 'Daily auto-clean',
  'crawl.discovery.shadowMode': 'Shadow preview mode',
  'crawl.discovery.badgeShadow': 'Preview only',
  'crawl.discovery.badgeLive': 'Live mode',
  'crawl.discovery.runDry': 'Run preview',
  'crawl.discovery.runLive': 'Run clean now',
  'crawl.discovery.running': 'Cleaning…',
  'crawl.discovery.maxAutoPool': 'Auto-pool cap',
  'crawl.discovery.exploreRatio': 'New-release share (%)',
  'crawl.discovery.saveBudget': 'Save budget',
  'crawl.discovery.budgetSaved': 'Budget saved',
  'crawl.discovery.statPool': 'Auto-monitored',
  'crawl.discovery.statPoolSub': 'Cap {max}',
  'crawl.discovery.statCandidates': 'Candidates & observing',
  'crawl.discovery.statCandidatesSub': '{total} total tracked',
  'crawl.discovery.statAdmit': 'Admitted',
  'crawl.discovery.statAdmitShadow': 'Would admit',
  'crawl.discovery.statAdmitSub': '{n} new-release slots',
  'crawl.discovery.statRetire': 'Retired',
  'crawl.discovery.statRetireShadow': 'Would retire',
  'crawl.discovery.statRetireSub': '{n} owned retired',
  'crawl.discovery.lastRunSummary':
    'Last run: {time} · sampled {sampled} · probed {probed} · evaluated {evaluated}',
  'crawl.discovery.previewAdmitTab': 'Admit preview ({n})',
  'crawl.discovery.previewRetireTab': 'Retire preview ({n})',
  'crawl.discovery.previewEmpty': 'No preview items for this run.',
  'crawl.discovery.cleanDoneShadow': 'Preview complete: would admit {admit}, would retire {retire} (list unchanged)',
  'crawl.discovery.cleanDoneLive': 'Clean complete: admitted {admit}, retired {retire}',
  'crawl.discovery.openRules': 'Configure rules',

  /* History collection tasks (persistent ledger projection) */
  'crawl.section.historyTasks': 'Price history collection',
  'crawl.section.historyTasksDesc': 'Turning this off pauses automatic collection across restarts. You can still view charts and request history for individual games.',
  'crawl.section.historyTasksEmpty': 'No history collection tasks yet.',
  'crawl.history.col.task': 'Task',
  'crawl.history.col.state': 'State',
  'crawl.history.col.games': 'Games',
  'crawl.history.col.rows': 'Price records',
  'crawl.history.col.updated': 'Last update',
  'crawl.history.state.pending': 'Pending',
  'crawl.history.state.running': 'Collecting',
  'crawl.history.state.partial': 'Partial · will resume',
  'crawl.history.state.completed': 'Completed',
  'crawl.history.state.retry_pending': 'Retrying',
  'crawl.history.state.failed': 'Failed',
}

export default crawl
