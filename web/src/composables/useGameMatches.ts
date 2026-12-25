import { ref, shallowRef, watch, type Ref } from 'vue'
import { gamesApi } from '@/api/client'

export const aliasRevision = ref(0)

const DEBOUNCE_MS = 180

export function useGameMatches(query: Ref<string>) {
  const matches = shallowRef(new Set<number>())
  watch([query, aliasRevision], ([input], _, cleanup) => {
    matches.value = new Set()
    const q = input.trim()
    if (!q) return
    const ctrl = new AbortController()
    const timer = setTimeout(async () => {
      try {
        const { appids } = await gamesApi.nameMatches(q, ctrl.signal)
        if (!ctrl.signal.aborted) matches.value = new Set(appids)
      } catch {
        // 查询中断时保留列表已有的名称和编号筛选。
      }
    }, DEBOUNCE_MS)
    cleanup(() => {
      clearTimeout(timer)
      ctrl.abort()
    })
  }, { immediate: true })
  return matches
}
