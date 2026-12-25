import { computed, ref, shallowRef, watch } from 'vue'
import { request } from '@/api/client'
import { useAccountStore } from '@/stores/account'

export interface PersonalGame {
  note: string
  departure?: { date: string; url: string; mode: string; expiresAt?: string }
  arrival?: { kind: 'recent' | 'upcoming'; url: string; startsAt?: string }
  groups: { id: number; name: string }[] | null
}

const revision = ref(0)
export const noteScope = ref<string>()
export function refreshPersonalGames() { revision.value++ }

export function usePersonalGames(ids: () => number[], scope?: (() => string | undefined) | 'groupsOnly') {
  const accounts = useAccountStore()
  const account = computed(() => scope === 'groupsOnly' ? '' : scope?.() ?? noteScope.value ?? accounts.active?.steam_id ?? '')
  const ready = computed(() => scope === 'groupsOnly' || accounts.loaded)
  watch(() => accounts.active?.steam_id, (_, before) => { if (before) noteScope.value = undefined })
  const entries = shallowRef<Record<number, PersonalGame>>({})
  const failed = ref(false)
  watch([ids, account, revision, ready], async ([appids, owner, version, loaded], previous, cleanup) => {
    const ctrl = new AbortController()
    cleanup(() => ctrl.abort())
    const [prevIds = [], prevOwner, prevVersion] = previous
    const append = prevOwner === owner && prevVersion === version && prevIds.length < appids.length &&
      prevIds.every((id, index) => id === appids[index] && entries.value[id])
    if (!append) entries.value = {}
    failed.value = false
    if (!appids.length || !loaded) return
    const batches = []
    for (let i = append ? prevIds.length : 0; i < appids.length; i += 500) {
      batches.push(request<Record<number, PersonalGame>>(
        'POST', '/games/personal?' + (scope === 'groupsOnly' ? 'groupsOnly=1' : 'account=' + encodeURIComponent(owner)),
        { appids: appids.slice(i, i + 500) }, { signal: ctrl.signal, noCache: true },
      ))
    }
    try {
      const data = await Promise.all(batches)
      if (!ctrl.signal.aborted) entries.value = Object.assign({}, entries.value, ...data)
    } catch {
      if (!ctrl.signal.aborted) failed.value = true
    }
  }, { immediate: true })
  return { account, entries, failed, reload: refreshPersonalGames }
}

export async function saveGameNote(appid: number, account: string, note: string) {
  await request('PUT', `/games/${appid}/note`, { account, note })
  refreshPersonalGames()
}
