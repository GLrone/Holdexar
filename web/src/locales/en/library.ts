/* English 词典 · library（与 zh-CN/library.ts 同构，key 必须逐一对齐）。

   空态两支是**重写**不是直译：中文原句以「」引页面名，英文里换成直白的
   page 名（Tasks / Me），句式也按英文习惯断开。 */

import type { MessageKey } from '../zh-CN'

const library: Partial<Record<MessageKey, string>> = {
  'library.notes.title': 'Private note',
  'library.notes.departure': 'Leaving US PC Game Pass on {date} · Read announcement',
  'library.notes.fromFile': 'Imported locally',
  'library.notes.catalog': 'US PC Game Pass · Ends {time} Beijing time · Xbox catalog',
  'library.notes.recent': 'Recently added to US PC Game Pass · {time} · Xbox catalog',
  'library.notes.upcoming': 'Coming to US PC Game Pass · {time} · Xbox catalog',
  'library.notes.arrivalTime': '{time} Beijing time',
  'library.notes.noArrivalTime': 'Start time unavailable',
  'library.notes.local': 'This device',
  'library.notes.edit': 'Edit private note for {name}',
  'library.notes.hint': 'Saved for {owner}. Notes are excluded from shares and notifications. Clear and save to delete.',
  'library.notes.example': 'For example, wait for friends to join',
  'library.notes.failed': 'Could not load your note',
  'library.notes.saved': 'Private note updated',
  'library.aliases.title': 'Private aliases and shortcuts',
  'library.aliases.hint': 'Search by pinyin or Chinese and English initials. Add your own shortcuts too. For example, save “Black Monkey” and search for “BM”. Each game can have 32 aliases of up to 64 characters each. Aliases stay local. Shared games use the original titles.',
  'library.aliases.example': 'For example, Monkey or WK99',
  'library.aliases.input': 'Alias {n}',
  'library.aliases.add': 'Add alias',
  'library.aliases.remove': 'Remove',
  'library.aliases.removeLabel': 'Remove alias {n}',
  'library.aliases.saved': 'Private aliases saved',
  'library.find.title': 'Find features and games',
  'library.find.input': 'Search features, titles, pinyin, initials or aliases',
  'library.find.empty': 'No matching features or games. Try another keyword.',
  'library.find.failed': 'Could not search local games. Please try again.',
  'library.charts': 'Steam charts',
  'library.deals': 'Price drops',
  'library.chart.specials': 'Specials',
  'library.chart.topsellers': 'Top sellers',
  'library.chart.popularnew': 'New & trending',
  'library.chart.comingsoon': 'Upcoming',
  'library.chart.note': 'Games in your catalog keep their Steam rank even when filtered.',
  'library.chart.regions': 'All regions',
  'library.chart.available': 'Priced here',
  'library.chart.discount': 'On sale only',
  'library.deals.new': 'New lows only',
  'library.deals.updated': 'Latest changes',
  'library.deals.discount': 'Biggest discounts',
  'library.deals.note': 'Sales, record lows and recent permanent price drops in the China store.',
  'library.discover.failed': 'Could not update the list. Try again.',
  'library.discover.empty': 'No matching games',
  'library.discover.more': 'Load more',
  'library.discover.refresh': 'Refresh list',
  'library.discover.loading': 'Loading {page}',
  'library.removed.progress': 'Removing games · {done}/{total} checked',
  'library.restored.progress': 'Restoring games · {done}/{total} checked',
  'library.removed.partial': 'Removed {n}/{total} games. Check the updated list',
  'library.restored.partial': 'Restored {n}/{total} games. Check the updated list',
  'library.stats': '{total} titles · {loaded} loaded',

  'library.error.title': 'Could not load the library',
  'library.error.network': 'Cannot reach the server',

  /* Empty state A: no games in the catalog — user actions and results
     only; adding shares the dashboard paste flow, bulk import lives on Following */
  /* Empty state B: just added, prices not in yet (freshly imported rows appear
     after the first fetch completes) — the system has it handled, say so */
  'library.empty.library.pending': 'Fetching prices',
  'library.empty.library.pendingHint': 'Added — the game will show up here on its own.',
  'library.empty.library.title': 'No games yet',
  'library.empty.library.hint': 'Add a game and the system will fetch prices for every region automatically.',
  'library.empty.library.paste': 'Paste game links',
  'library.empty.library.import': 'Import a game list',

  /* Empty state C: search/filter active but nothing matched (distinct from “no games”) */
  'library.empty.filter.title': 'No games match these conditions',
  'library.empty.filter.hint': 'Try a different search term, or clear the filters.',
  'library.empty.filter.clear': 'Clear search & filters',
  'library.empty.filter.add': 'No match? Paste a link to add',
  'library.empty.filter.addHint':
    'Your search term is prefilled, but this box takes store links — replace it with the Steam store page URL of the game, then add.',

  'library.loadingMore': 'Loading more...',
  'library.end': 'You have reached the end',

  /* Catalog removal (soft delete): per-card removal while browsing + bulk
     tidy-up + a Removed view for restoring. User-facing words are
     “remove / restore” only; ledger and exclusion internals stay internal */
  'library.manage': 'Tidy up',
  'library.manage.done': 'Done',
  'library.manage.selected': '{n} selected',
  'library.manage.selectAll': 'Select loaded',
  'library.manage.unselectAll': 'Deselect all',
  'library.manage.clearSelection': 'Clear selection',
  'library.manage.removeSelected': 'Remove selected',
  'library.manage.removeConfirm': 'Remove {n} selected games? You can restore them any time under “Removed”.',
  'library.manage.hint': 'Click cards to select, then remove the ones you no longer want in one go.',
  'library.removed.view': 'Removed',
  'library.removed.empty': 'Nothing removed yet',
  'library.removed.emptyHint': 'Games you remove while browsing are kept here and can be restored any time.',
  'library.removed.toast': 'Removed {n}',
  'library.removed.restoreResult': 'Restored {n}',
  'library.removed.fail': 'Remove failed — try again',
  'library.removed.restoreFail': 'Restore failed — try again',

  /* Display-only report import (HTML / Excel) */
  'library.import.open': 'Import data',
  'library.import.title': 'Import HTML / Excel report',
  'library.import.noticeTitle': 'For Game Store browsing only',
  'library.import.noticeBody': 'Imported games are NOT monitored, NOT auto-refreshed, trigger NO price alerts, and never overwrite existing live game data.',
  'library.import.chooseFile': 'Choose file',
  'library.import.fileHint': 'Supports .html / .htm / .xlsx',
  'library.import.submit': 'Import',
  'library.import.uploading': 'Importing…',
  'library.import.done': 'Imported {n} games',
  'library.import.cleared': 'Cleared {n} imported games',
  'library.import.resultTitle': 'Imported {name} ({format})',
  'library.import.statParsed': 'Parsed',
  'library.import.statInserted': 'Inserted',
  'library.import.statUpdated': 'Updated',
  'library.import.statSkipped': 'Skipped live',
  'library.import.statPrices': 'Price rows',
  'library.import.statRegions': 'Regions',
  'library.import.currentCount': '{n} imported display-only games in store',
  'library.import.clear': 'Clear imported',
  'library.import.clearConfirm': 'Clear all {n} imported display-only games? Live monitored games are not affected.',
  'library.import.sourceMeta': '{n} games · {time}',
  'library.import.banner': 'Store includes {n} imported games (display-only, unmonitored)',
  'library.import.manage': 'Manage imports',
}

export default library
