/* English 词典 · bundles（与 zh-CN/bundles.ts 同构，key 必须逐一对齐）。 */

import type { MessageKey } from '../zh-CN'

const bundles: Partial<Record<MessageKey, string>> = {
  /* Drawer completion bar */
  'bundles.status.owned': '✅ You already own everything',
  'bundles.status.family': '✅ Your family library covers it all',

  /* Must-purchase-as-set labels (card tags + status bar share these) */
  'bundles.mps.completable': '✅ Completable',
  'bundles.mps.setOnly': '❌ Not completable',
  'bundles.mps.unknown': '❓ Unknown',
  'bundles.mps.completableTip':
    'Buy only the missing items and still get the bundle base discount',
  'bundles.mps.setOnlyTip': 'Must be bought as a whole bundle',

  /* Game-name suffixes (leading space is intentional) */
  'bundles.gameTag.owned': ' [Owned]',
  'bundles.gameTag.family': ' [Family: {owners}]',
  'bundles.gameTag.wishlist': ' [Wishlist: {owners}]',

  /* List header */
  'bundles.head.total': '{n} bundles',
  'bundles.head.completable': '· {n} completable',
  'bundles.empty.noData': 'No bundle data',
  'bundles.empty.noDataHint': 'Refresh followed and newly discovered bundles or import a bundle link on the Tasks page.',
  'bundles.empty.noMatch': 'No matching bundles',
  'bundles.empty.filterHint': 'Try a different search term, or clear the filters.',
  'bundles.empty.filterClear': 'Clear search & filters',
  'bundles.error.title': 'Failed to load bundles',
  'bundles.nav.search': 'Search bundles… (Enter)',
  'bundles.refresh.action': 'Refresh bundles',
  'bundles.refresh.busy': 'Refreshing bundles',
  'bundles.refresh.done': 'Updated {updated} of {total} bundles',
  'bundles.refresh.partial': 'Updated {updated} of {total} bundles. Some prices were unavailable.',
  'bundles.refresh.apps': 'Games found with missing details · {count}',
  'bundles.refresh.empty': 'No bundles need an update',
  'bundles.refresh.failed': 'Couldn’t finish refreshing bundles. Try again later.',
  'bundles.refresh.reloadFailed': 'Updated {updated} of {total} bundles, but the list couldn’t be reloaded.',
  'bundles.list.loadingMore': 'Loading more...',
  'bundles.list.end': 'You have reached the end',

  /* Region dimension (diff re-anchored to the selected region) */
  'bundles.regionMode.all': 'All',
  'bundles.regionMode.cheaper': 'Cheaper there',
  'bundles.regionMode.locked': 'Unavailable there',

  /* Advanced filter (only dimensions with a bundle data source) */
  'bundles.filter.section.basic': 'Purchase shape',
  'bundles.filter.followedOnly': 'Followed only',
  'bundles.filter.completableOnly': 'Completable only (no forced full set)',
  'bundles.filter.cnLowestOnly': 'CN is lowest',
  'bundles.filter.section.ownership': 'Ownership match',
  'bundles.filter.hideOwned': 'Hide owned',
  'bundles.filter.hideFamily': 'Hide family-shared',
  'bundles.filter.section.price': 'Price (CN)',
  'bundles.filter.price': 'CN price',
  'bundles.filter.onlyDiscounted': 'Discounted only',
  'bundles.filter.giftOnly': 'Giftable across regions only',
  'bundles.filter.diffType': 'Diff unit',
  'bundles.filter.min': 'min',
  'bundles.filter.max': 'max',
  'bundles.filter.cny': '¥',
  'bundles.filter.diffMinRegionHint': 'Region selected: measured against that region',

  /* Ownership badge on the cover */
  'bundles.badge.me': 'Me',
  'bundles.badge.owned': 'Owned',
  'bundles.badge.family': 'Family',
  'bundles.badge.wishlist': 'Wishlist',

  /* Card price block */
  'bundles.tag.baseDiscount': 'Base discount {pct}%',
  'bundles.link.store': 'Steam Store',
  'bundles.price.none': 'N/A',
  'bundles.price.lowest': 'Lowest',
  'bundles.price.diff': 'Diff',
  'bundles.price.save': 'Save {amt}',
  'bundles.price.noDiff': 'No diff',
  'bundles.action.allRegionPrices': 'All regions',

  /* Detail drawer */
  'bundles.action.steamStore': 'Steam Store',
  'bundles.action.calc': '✨ Calculate bundle price',
  'bundles.action.supplement': 'Add to Following',
  'bundles.action.supplementHint': 'Add the games in this bundle to Following under the “Bundle additions” group',
  'bundles.supplement.done': 'Added to Following: {added} new · {restored} restored · {exists} already followed',
  'bundles.supplement.fail': 'Failed to add to Following',
  'bundles.supplement.progress': 'Adding to Following · {done}/{total} checked',
  'bundles.supplement.partial': 'Confirmed {n}/{total} games in Following. Try again for the rest',
  'bundles.drawer.statusLabel': 'Completion:',
  'bundles.drawer.lockHint': 'ℹ️ A pale yellow background means some games are region-locked',
  'bundles.drawer.detailError': 'Failed to load details: {err}',
  'bundles.drawer.giftTooltip': 'Click to see gifting analysis for {region}',
  'bundles.drawer.lockedTip': '{n} games are region-locked here',
  'bundles.drawer.lockedBadge': '{n} locked',
  'bundles.drawer.locked': 'Region locked',

  /* Promo end (shared by discount badge tooltip + drawer region row) */
  'bundles.promo.endsAt': 'Ends {date}',

  /* Gifting analysis */
  'bundles.gift.head': '🎁 Gifting target: {region}',
  'bundles.gift.collapse': 'Collapse',
  'bundles.gift.canGive': '✅ Can gift to (any unlocked region)',
  'bundles.gift.cannotGive': '⛔ Cannot gift to',
  'bundles.gift.canReceive': '📥 Can receive from',

  /* Games in the bundle */
  'bundles.games.title': '🎮 Games in this bundle',
  'bundles.games.empty': 'No game data',
  'bundles.games.viewAll': 'View all {n} games',

  /* Region AppID differences (AGR) */
  'bundles.agr.title': 'Region AppID differences:',
  'bundles.agr.count': '{n} games',

  /* "All games / AGR" dialog titles */
  'bundles.dialog.allGamesTitle': '🎮 Bundle includes {n} games',
  'bundles.dialog.agrTitle': '🎮 Region variant ({regions}) — {n} games',

  /* Completion calculator */
  'bundles.calc.title': '🧮 Bundle price calculator',
  'bundles.calc.region': 'Region:',
  'bundles.calc.foreignTotal': 'Estimated foreign total:',
  'bundles.calc.cnyTotal': 'Total in CNY:',
  'bundles.calc.run': 'Calculate',
  /* 整句一条，行内强调用 <em> 包在值里（组件侧 v-html）——见 zh-CN/bundles.ts 的说明：
     曾切成 Prefix/Word/Suffix 三段，英文那样拼是残句，缺 "to buy"。 */
  'bundles.calc.excludeHint':
    '💡 Select the games below that you <em class="calc-hint-em">do not want to buy</em>',
  'bundles.calc.autoPreselect':
    '(Games you already own and items with no price data are pre-selected)',
  'bundles.calc.noValidItems': 'No valid items',
  'bundles.calc.noPrice': 'No price yet',
  'bundles.calc.noGames': 'No game details for this region',

  /* Region-lock mask */
  'bundles.mask.regionLocked': '🔒 Locked',

  /* ── Card actions: star follow / remove (soft delete, undoable & restorable) ──
     User-facing words are “follow / remove / restore” only */
  'bundles.follow.tip': 'Follow / unfollow',
  'bundles.follow.fail': 'Failed to update follow',
  'bundles.action.remove': 'Remove this bundle',
  'bundles.action.restore': 'Restore this bundle',
  'bundles.removed.view': 'Removed',
  'bundles.removed.empty': 'Nothing removed yet',
  'bundles.removed.emptyHint': 'Bundles you remove while browsing are kept here and can be restored any time.',
  'bundles.removed.toast': 'Removed {n}',
  'bundles.restored.toast': 'Restored {n}',
  'bundles.removed.fail': 'Remove failed — try again',
  'bundles.restored.fail': 'Restore failed — try again',
  'bundles.restored.protected': 'Excluded manually — not restored',
}

export default bundles
