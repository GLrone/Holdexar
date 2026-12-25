import { defineStore } from 'pinia'
import { ref, watch } from 'vue'
import { watchPoolApi, type PoolItemPayload, type TrackedAccount } from '@/api/client'
import { message } from '@/components/ui'
import { beginTask, endTask, updateTask } from '@/components/ui/island'
import { errorText } from '@/lib/errorText'
import { useI18n } from '@/locales'

export const useTrackedAccountsStore = defineStore('trackedAccounts', () => {
  const { t } = useI18n()
  const accounts = ref<TrackedAccount[]>([])
  const items = ref<PoolItemPayload[]>([])
  const loading = ref(false)
  let personaRetries = 0
  let request = 0

  async function load() {
    const seq = ++request
    loading.value = true
    const [list, games] = await Promise.allSettled([watchPoolApi.accounts(), watchPoolApi.items()])
    if (seq !== request) return
    loading.value = false
    if (list.status === 'fulfilled') accounts.value = list.value
    if (games.status === 'fulfilled') items.value = games.value
    const failed = [list, games].find(r => r.status === 'rejected')
    if (failed) message.error(errorText(failed.reason))
  }

  // 绑定后的首次同步在切页后仍继续，账号时间戳变化才确认有新快照。
  const task = 'wishlist-sync'
  watch(accounts, (list, previous, onCleanup) => {
    const pending = list.filter(a => a.syncing)
    const active = previous.filter(a => a.syncing)
    if (pending.length) {
      const text = t('pool.account.pending', { n: pending.length })
      if (active.length) updateTask(task, text)
      else beginTask(task, text, { to: '/pool' })
    } else if (active.length) endTask(task)
    const finished = list.filter(a => !a.syncing && active.some(p => p.steamid === a.steamid))
    if (finished.length) {
      const updated = finished.filter(a => a.lastSyncAt && active.some(p => p.steamid === a.steamid && p.lastSyncAt !== a.lastSyncAt))
      if (updated.length === finished.length) message.success(t('pool.account.refreshed', { n: updated.length }), { to: '/pool' })
      else message.warning(t('pool.account.unchanged'), { to: '/pool' })
    }
    if (!pending.length && (personaRetries >= 3 || !list.some(a => !a.personaName))) return
    if (!pending.length) personaRetries++
    let stopped = false
    let timer = setTimeout(refresh, pending.length ? 1500 : 5000)
    onCleanup(() => {
      stopped = true
      clearTimeout(timer)
    })
    async function refresh() {
      const seq = request
      try {
        const next = await watchPoolApi.accounts()
        if (stopped) return
        const finished = pending.some(a => !next.some(n => n.steamid === a.steamid && n.syncing))
        const fresh = finished ? await watchPoolApi.items() : null
        if (stopped) return
        if (seq !== request || loading.value) {
          timer = setTimeout(refresh, 1500)
          return
        }
        if (fresh) items.value = fresh
        accounts.value = next
      } catch {
        if (stopped || !pending.length) return
        updateTask(task, t('pool.account.reconnecting'))
        timer = setTimeout(refresh, 5000)
      }
    }
  })

  return { accounts, items, loading, load }
})
