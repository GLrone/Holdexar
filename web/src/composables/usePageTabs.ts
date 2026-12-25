import { computed, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from '@/locales'
import { pageTabHash } from '@/lib/navSearch'
import { hasNewTab, markNewTabSeen, newFeatureHintKey, pageTabNewMeta } from '@/lib/newFeatures'
import { activePageTab, pageTabs, type TabbedPage } from '@/stores/pageTabs'
import { useSettingsStore } from '@/stores/settings'

export function usePageTabs(path: TabbedPage) {
  const route = useRoute()
  const router = useRouter()
  const { t } = useI18n()
  const settings = useSettingsStore()
  const activeTab = ref(activePageTab(path, route.query.s)!)
  /** 首次进入页面时当前页签的 NEW 只保留到本次切换前；已看记录立即落盘，下次启动不再显示 */
  const keptShown = ref<Set<string>>(new Set())
  if (route.path === path && hasNewTab(path, activeTab.value, settings.showNewBadges, settings.appVersion)) {
    keptShown.value = new Set([activeTab.value])
    markNewTabSeen(path, activeTab.value, settings.appVersion)
  }
  function dropKept(key: string) {
    if (!keptShown.value.has(key)) return
    const next = new Set(keptShown.value)
    next.delete(key)
    keptShown.value = next
  }
  const tabItems = computed(() =>
    pageTabs[path]!.map(({ key, labelKey }) => {
      const meta = pageTabNewMeta(path, key)
      const fresh = meta ? hasNewTab(path, key, settings.showNewBadges, settings.appVersion) : false
      const show = fresh || keptShown.value.has(key)
      return {
        key,
        label: t(labelKey),
        isNew: show,
        newHint: show && meta ? t(newFeatureHintKey(meta.feature)) : undefined,
        markNew: meta ? () => { dropKept(key); markNewTabSeen(path, key, settings.appVersion) } : undefined,
      }
    }),
  )

  watch(() => route.query.s, section => {
    if (route.path === path) activeTab.value = activePageTab(path, section)!
  })
  watch(activeTab, key => {
    if (route.path !== path) return
    keptShown.value = new Set()
    markNewTabSeen(path, key, settings.appVersion)
    if (key !== activePageTab(path, route.query.s)) {
      void router.replace({ query: { ...route.query, s: key }, hash: pageTabHash(path) })
    }
  })
  return { tabItems, activeTab }
}
