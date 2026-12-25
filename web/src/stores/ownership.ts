import { defineStore } from 'pinia'
import { ref, watch } from 'vue'

import { ownershipApi, type OwnershipInfo } from '@/api/client'
import { useAccountStore } from '@/stores/account'
import { useCrawlStatusStore } from '@/stores/crawlStatus'

const BATCH_SIZE = 200
const MAX_TRACKED = 500

export const useOwnershipStore = defineStore('ownership', () => {
  const map = ref<Record<number, OwnershipInfo>>({})
  const requested = new Set<number>()
  let pending: number[] = []
  let flushTimer: number | null = null

  async function load(appids: number[]) {
    const target = map.value
    try {
      const res = await ownershipApi.batch(appids)
      if (target === map.value) Object.assign(target, res.ownerships)
    } catch {
      if (target === map.value) appids.forEach(id => requested.delete(id))
    }
  }

  function flush() {
    flushTimer = null
    const batch = pending.filter(id => requested.has(id))
    pending = []
    for (let i = 0; i < batch.length; i += BATCH_SIZE) {
      void load(batch.slice(i, i + BATCH_SIZE))
    }
  }

  function ensure(appid: number) {
    if (requested.has(appid)) {
      requested.delete(appid)
      requested.add(appid)
      return
    }
    requested.add(appid)
    while (requested.size > MAX_TRACKED) {
      const oldest = requested.values().next().value!
      requested.delete(oldest)
      delete map.value[oldest]
    }
    pending.push(appid)
    flushTimer ??= window.setTimeout(flush, 32)
  }

  // 切换快照时也重查在途和此前无归属的游戏。
  function refresh() {
    if (!requested.size) return
    map.value = {}
    pending = [...requested]
    flushTimer ??= window.setTimeout(flush, 32)
  }

  const crawl = useCrawlStatusStore()
  const account = useAccountStore()
  watch([
    () => crawl.dataEpoch,
    () => account.accounts.map(a =>
      [a.steam_id, a.is_primary, a.is_active, a.bound_at, a.game_count, a.wishlist_count].join(':')).join('|'),
  ], refresh)

  return { map, ensure, refresh }
})
