import { computed, ref, watch } from 'vue'
import type { LocationQuery } from 'vue-router'
import { gamesApi, type GameVersionPrices } from '@/api/client'
import { editionText } from '@/lib/notificationForms'
import { historyRegionParam } from '@/lib/priceRefresh'
import { isStandardVersion, logicalEditionLabel } from '@/lib/versions'
import { useI18n } from '@/locales'

export function useAlertEditions(draft: { appid: number; region: string; subId: number; editionLabel: string }) {
  const { t } = useI18n()
  const versions = ref<GameVersionPrices[]>([])
  const unavailable = ref(false)
  watch(() => draft.appid, async (id, _, onCleanup) => {
    versions.value = []
    unavailable.value = false
    if (!id) return
    let stale = false
    onCleanup(() => { stale = true })
    try {
      const result = await gamesApi.versions(id)
      if (!stale) versions.value = result.versions.filter(v => !isStandardVersion(v))
    } catch {
      if (!stale) unavailable.value = true
    }
  })
  const editionOptions = computed(() => {
    const options = [{ value: 0, label: t('trendDrawer.version.standard') }]
    for (const v of versions.value) {
      const subId = v.regions[draft.region.toUpperCase()]?.subId
      if (subId && subId > 0) options.push({ value: subId, label: editionText({ subId, editionLabel: logicalEditionLabel(v, t) }) })
    }
    if (draft.subId && !options.some(o => o.value === draft.subId)) {
      options.push({ value: draft.subId, label: draft.subId < 0 ? t('alerts.center.editionMissing') : editionText(draft) })
    }
    return options
  })
  function selectEdition(id: number) {
    draft.subId = id
    const version = versions.value.find(v => v.regions[draft.region.toUpperCase()]?.subId === id)
    draft.editionLabel = version ? logicalEditionLabel(version, t) : ''
  }
  function selectRegion(region: string) {
    if (draft.region === region) return
    const version = versions.value.find(v => v.regions[draft.region.toUpperCase()]?.subId === draft.subId)
    draft.region = region
    if (draft.subId) selectEdition(version?.regions[region.toUpperCase()]?.subId || -1)
  }
  function prefill(query: LocationQuery) {
    draft.region = historyRegionParam(query.region) || draft.region
    draft.subId = query.subId == null ? 0 : Number(query.subId) || -1
    draft.editionLabel = String(query.editionLabel || '')
  }
  return { editionOptions, selectEdition, selectRegion, prefill, unavailable }
}
