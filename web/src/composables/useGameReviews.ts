import { computed, onScopeDispose, reactive, ref, shallowRef, watch, type Ref } from 'vue'
import type { GameReviewPage, getGameReviews, ReviewFilters, ReviewTopic } from '@/api/gameReviews'

const pageSize = 20

export function useGameReviews(appid: Ref<number>, fetchPage: typeof getGameReviews) {
  const open = ref(false)
  const filters = reactive<ReviewFilters>({ language: 'schinese', sentiment: 'negative', minHours: 2 })
  const keyword = ref('')
  const hideShort = ref(false)
  const hideDuplicates = ref(true)
  const topic = ref<ReviewTopic>()
  const page = shallowRef<GameReviewPage>()
  const pageNo = ref(1)
  const failed = ref(false)
  const loading = ref(false)
  const cursors = new Set<string>()
  const ids = new Set<string>()
  let pending: AbortController | undefined

  const sample = computed(() => {
    const needle = keyword.value.trim().toLowerCase()
    const seen = new Set<string>()
    const counts = new Map<ReviewTopic, number>()
    const items = (page.value?.items ?? []).filter(item => {
      if ((hideShort.value && item.lowInfo) || !item.text.toLowerCase().includes(needle)) return false
      const key = item.positive + '/' + (item.textKey || item.id)
      if (seen.has(key)) return !hideDuplicates.value
      seen.add(key)
      if (!item.positive) {
        for (const issue of item.topics ?? []) counts.set(issue, (counts.get(issue) ?? 0) + 1)
      }
      return true
    })
    return { items, issues: [...counts.entries()].sort((a, b) => b[1] - a[1]) }
  })
  const matches = computed(() => {
    const selected = topic.value
    if (!selected) return sample.value.items
    return sample.value.items.filter(item => !item.positive && item.topics?.includes(selected))
  })
  const totalPages = computed(() => Math.ceil(matches.value.length / pageSize))
  const visible = computed(() => matches.value.slice((pageNo.value - 1) * pageSize, pageNo.value * pageSize))
  const searching = computed(() => !!(keyword.value.trim() || topic.value))

  async function load() {
    const cursor = page.value?.nextCursor ?? ''
    if (loading.value || cursors.has(cursor)) return
    const controller = new AbortController()
    pending = controller
    loading.value = true
    failed.value = false
    try {
      const result = await fetchPage(appid.value, filters, cursor, controller.signal)
      if (controller.signal.aborted) return
      if (result.appid !== appid.value) {
        failed.value = true
        return
      }
      cursors.add(cursor)
      const items = page.value?.items.slice() ?? []
      for (const item of result.items) {
        if (ids.has(item.id)) continue
        ids.add(item.id)
        items.push(item)
      }
      page.value = { ...result, items, nextCursor: cursors.has(result.nextCursor) ? '' : result.nextCursor }
      return true
    } catch {
      if (!controller.signal.aborted) failed.value = true
    } finally {
      if (!controller.signal.aborted) loading.value = false
    }
  }

  watch([keyword, hideShort], () => { topic.value = undefined })
  watch([keyword, hideShort, hideDuplicates, topic], () => { pageNo.value = 1 })
  watch([page, searching, open], () => {
    // 关键词不发给 Steam，同一批结果可供后续检索直接复用。
    if (open.value && searching.value && page.value?.nextCursor && cursors.size === 1 && !failed.value) void load()
  })
  watch([appid, filters], ([id], [old]) => {
    pending?.abort()
    page.value = undefined
    loading.value = failed.value = false
    cursors.clear()
    ids.clear()
    topic.value = undefined
    pageNo.value = 1
    if (id !== old) {
      open.value = false
      keyword.value = ''
      hideShort.value = false
      hideDuplicates.value = true
    } else if (open.value) {
      void load()
    }
  })
  onScopeDispose(() => pending?.abort())

  function toggle() {
    open.value = !open.value
    if (open.value && !page.value) return load()
    if (!open.value) {
      pending?.abort()
      loading.value = false
    }
  }

  async function next() {
    if (loading.value) return
    if (pageNo.value >= totalPages.value) {
      const current = pageNo.value
      if (!page.value?.nextCursor || !await load() || searching.value || current !== pageNo.value) return
    }
    if (pageNo.value < totalPages.value) pageNo.value++
  }

  function previous() {
    if (pageNo.value > 1) pageNo.value--
  }

  return {
    open, filters, keyword, hideShort, hideDuplicates, topic, sample, matches, searching,
    page, visible, pageNo, totalPages, failed, loading, toggle, load, next, previous,
  }
}
