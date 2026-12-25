import { useI18n, type MessageKey } from '@/locales'

const kinds: Record<string, MessageKey> = {
  manual: 'crawl.kind.manual',
  scheduled: 'crawl.kind.scheduled',
  wishlist_sync: 'crawl.kind.wishlistSync',
  wishlist_sync_owned: 'crawl.kind.ownedSync',
  missing: 'crawl.kind.missing',
  repair: 'crawl.kind.repair',
  backfill: 'crawl.kind.backfill',
  import: 'crawl.kind.import',
  fav_import: 'crawl.kind.favImport',
  pool_add: 'crawl.kind.poolAdd',
  family_wishlist: 'crawl.kind.familyWishlist',
  removed_retry: 'crawl.kind.removedRetry',
  comingsoon_retry: 'crawl.kind.comingsoonRetry',
  free_promo_retry: 'crawl.kind.freePromoRetry',
  top100_backfill: 'crawl.kind.top100Backfill',
  popularnew_backfill: 'crawl.kind.popularnewBackfill',
  specials: 'crawl.kind.specialsBackfill',
  specials_backfill: 'crawl.kind.specialsBackfill',
  comingsoon_backfill: 'crawl.kind.comingsoonBackfill',
  discounts: 'crawl.kind.discounts',
  discovery_admit: 'crawl.kind.discoveryAdmit',
  pool: 'crawl.kind.pool',
  catalog: 'crawl.kind.catalog',
  wishlist: 'crawl.kind.wishlist',
  wishlist_only: 'crawl.kind.wishlistOnly',
  owned: 'crawl.kind.owned',
  catalog_restore: 'crawl.kind.catalogRestore',
  hb_backfill: 'crawl.kind.hbBackfill',
  bundle_apps: 'crawl.kind.bundleApps',
}

const statuses: Record<string, MessageKey> = {
  done: 'crawl.status.done',
  running: 'crawl.status.running',
  failed: 'crawl.status.failed',
  stopped: 'crawl.status.stopped',
  interrupted: 'crawl.status.interrupted',
  pending: 'crawl.history.state.pending',
}

export function useCrawlLabels() {
  const { t } = useI18n()
  const kindLabel = (kind: string) => t(kinds[kind] ?? 'nav.crawl')
  const statusLabel = (status: string) => t(statuses[status] ?? 'historyTasks.unknown')
  return { kindLabel, statusLabel }
}
