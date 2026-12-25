<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref, shallowRef, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import {
  ApiError,
  gamesApi,
  posterListsApi,
  ratesApi,
  systemApi,
  watchPoolApi,
  type GameListItem,
  type GameTagItem,
  type PosterList,
  type RateItem,
} from '@/api/client'
import { compactRegionName } from '@/api/regions'
import { regionSelectOptions } from '@/api/selectOptions'
import { useRegionsStore } from '@/stores/regions'
import { useLocaleStore } from '@/stores/locale'
import { useI18n } from '@/locales'
import { useGameMatches } from '@/composables/useGameMatches'
import { errorText } from '@/lib/errorText'
import GroupShareDialog from './GroupShareDialog.vue'
import PosterGamePicker from './PosterGamePicker.vue'
import PosterLists, { type LinkedFollowGroup } from './PosterLists.vue'
import { defaultPosterFilters, posterCount, posterPresets, posterQuery } from '@/lib/posterFilters'
import {
  buildPosterRows,
  formatLowestCell,
  isLowestBadgeHighlighted,
  movePosterRow,
  paginatePosterRows,
  pinPosterRowsByAppids,
  POSTER_PROMO_TONES,
  removePosterRowsByAppids,
  posterAppids,
  posterFileName,
  renderPosterPage,
  restorePosterRows,
  uniquePosterGames,
  type HiddenPick,
  type PosterRenderOptions,
  type PosterRow,
  type PosterTheme,
} from '@/lib/posterRenderer'
import {
  HlButton,
  HlChip,
  HlEmpty,
  HlIcon,
  HlInput,
  HlPagination,
  HlPopconfirm,
  HlSegmented,
  HlSelect,
  HlSwitch,
  message,
} from '@/components/ui'

const AUTHOR_STORAGE_KEY = 'holdexar.share.poster.author'
const AUTOSAVE_STORAGE_KEY = 'holdexar.share.poster.autosave.v1'
const AUTOSAVE_INTERVAL_MS = 10_000
const FAMILY_ICON_URL = '/assets/logo_family.png'
const CARD_ICON_URL = '/assets/logo_card.png'

const regionsStore = useRegionsStore()
const route = useRoute()
const router = useRouter()
const { t } = useI18n()
const language = useLocaleStore()

const mode = ref('auto')
const manualOnly = computed(() => mode.value === 'manual')

// 两种选品方式各自保留本次编辑的内容。
function draftField<T>(initial: () => T) {
  const automatic = shallowRef<T>(initial())
  const manual = shallowRef<T>(initial())
  return computed<T>({
    get: () => manualOnly.value ? manual.value : automatic.value,
    set: value => {
      if (manualOnly.value) manual.value = value
      else automatic.value = value
    },
  })
}

const region = draftField(() => 'ua')
const highlightRegion = draftField(() => '')
const panel = ref('filters')
const layout = draftField<PosterList['layout']>(() => 'full')
const compact = computed(() => layout.value === 'compact')
const tags = ref<number[]>([])
const tagMode = ref<'any' | 'all'>('any')
const filters = reactive({ ...defaultPosterFilters })
const query = computed(() => posterQuery(filters, region.value, tags.value, tagMode.value))
const activePreset = computed(() => posterPresets.find(preset => {
  const values = { ...defaultPosterFilters, ...preset.values }
  return (Object.keys(values) as (keyof typeof values)[]).every(key => filters[key] === values[key])
}))
const reviewPresets = [2000, 5000, 10000]
const thresholds = [
  { key: 'minRating', label: 'share.poster.minRating' },
  { key: 'maxPrice', label: 'share.poster.maxPrice' },
  { key: 'minDiscount', label: 'share.poster.minDiscount' },
  { key: 'minSavings', label: 'share.poster.minSavings' },
] as const
const discountsOnly = computed({
  get: () => query.value.params?.onlyDiscounted ?? filters.onlyDiscounted,
  set: (on: boolean) => {
    filters.onlyDiscounted = on
    if (!on) {
      filters.minDiscount = ''
      filters.flag = ''
    }
  },
})
const limitInput = ref('2000')
const fetchLimit = computed(() => posterCount(limitInput.value, 1, 2000))
const perPageInput = draftField(() => '25')
const perPage = computed(() => posterCount(perPageInput.value, 0, 500))
const inputError = computed(() => {
  if (!manualOnly.value && query.value.error) return t(query.value.error)
  if (!manualOnly.value && fetchLimit.value == null) return t('share.poster.invalidLimit')
  if (perPage.value == null) return t('share.poster.invalidPageSize')
  return ''
})
const theme = draftField<PosterTheme>(() => 'light')
/** 预览层的促销标签取色变量，与导出 PNG 共用同一份四档配色 */
const promoSheetVars = computed(() => {
  const tones = POSTER_PROMO_TONES[theme.value]
  return {
    '--ps-promo1-from': tones[1].from,
    '--ps-promo1-to': tones[1].to,
    '--ps-promo1-fg': tones[1].text,
    '--ps-promo2-from': tones[2].from,
    '--ps-promo2-to': tones[2].to,
    '--ps-promo2-fg': tones[2].text,
    '--ps-promo3-from': tones[3].from,
    '--ps-promo3-to': tones[3].to,
    '--ps-promo3-fg': tones[3].text,
    '--ps-promo4-from': tones[4].from,
    '--ps-promo4-to': tones[4].to,
    '--ps-promo4-fg': tones[4].text,
  }
})
const customTitle = draftField(() => '')
const author = ref(localStorage.getItem(AUTHOR_STORAGE_KEY) || '')
const queueKeyword = draftField(() => '')
const queueMatches = useGameMatches(queueKeyword)
const gameSearch = draftField(() => '')
const searchTerm = computed(() => gameSearch.value.trim())
const loadError = draftField(() => '')

function resetFilters() {
  Object.assign(filters, defaultPosterFilters)
  tags.value = []
  tagMode.value = 'any'
  queueKeyword.value = ''
}

const loadingQueue = draftField(() => false)
const loadedCount = ref(0)
const queueProgress = computed(() =>
  loadedCount.value
    ? t('share.poster.loadingQueueProgress', { n: loadedCount.value })
    : t('share.poster.loadingQueue'),
)
const exporting = ref(false)
const initialQueue = ref<PosterRow[]>([])
const queue = draftField<PosterRow[]>(() => [])
const manualRows = computed(() => queue.value.filter(row => row.manual))
const hiddenPicks = draftField<HiddenPick[]>(() => [])
const savedNames = reactive({ manual: '', auto: '' })
const savedName = computed(() => manualOnly.value ? savedNames.manual : savedNames.auto)
const linkedGroup = ref<LinkedFollowGroup | null>(null)
const shareGroupOpen = ref(false)
const shareDefaultName = computed(() =>
  customTitle.value.trim() || linkedGroup.value?.name || savedName.value || effectiveTitle.value,
)
const changedQueue = computed(() => hiddenPicks.value.length > 0 || queue.value.length !== initialQueue.value.length ||
  queue.value.some((row, i) => row.manual || row.appid !== initialQueue.value[i]?.appid))
const selectedAppids = draftField(() => new Set<number>())
const activePageIdx = draftField(() => 0)
const rates = ref<RateItem[]>([])
const tagList = ref<GameTagItem[]>([])
const brokenCovers = reactive<Record<number, boolean>>({})
let loadSeq = 0

watch(author, (v) => {
  try {
    localStorage.setItem(AUTHOR_STORAGE_KEY, v)
  } catch {
    /* 忽略本地存储受限 */
  }
})

const regionOptions = computed(() => {
  const codes = regionsStore.metas
    .filter((r) => r.code !== 'CN' && regionsStore.enabledCodes.includes(r.code.toLowerCase()))
    .map((r) => r.code)
  return [
    { value: '', label: t('share.poster.regionGlobal'), icon: 'globe' },
    ...regionSelectOptions(codes),
  ]
})

const highlightRegionOptions = computed(() => {
  const codes = regionsStore.metas
    .filter((r) => r.code !== 'CN' && regionsStore.enabledCodes.includes(r.code.toLowerCase()))
    .map((r) => r.code)
  return [
    { value: '', label: t('share.poster.highlightAuto') },
    ...regionSelectOptions(codes),
  ]
})

const scopeLegendText = computed(() => {
  const names = regionsStore.metas
    .filter((r) => regionsStore.enabledCodes.includes(r.code.toLowerCase()))
    .map((r) => r.name)
  if (!names.length) return ''
  const sep = language.locale === 'en' ? ', ' : '、'
  return t('share.poster.scopeLegend', { regions: names.join(sep) })
})

const tagOptions = computed(() => {
  const isEn = language.locale === 'en'
  return tagList.value.map((tg) => ({
    value: tg.tagid,
    label: isEn ? tg.nameEn || tg.nameZh : tg.nameZh || tg.nameEn,
    meta: String(tg.count),
  }))
})

const sortOptions = computed(() => [
  { value: 'smart', label: t('share.poster.sortSmart') },
  { value: 'reviews', label: t('share.poster.sortReviews') },
  { value: 'rating', label: t('share.poster.sortRating') },
  { value: 'release', label: t('share.poster.sortRelease') },
  { value: 'diff_rate', label: t('share.poster.sortRatio') },
  { value: 'diff', label: t('share.poster.sortDiff') },
  { value: 'tag', label: t('share.poster.sortTag') },
  { value: 'discount', label: t('share.poster.sortDiscount') },
  { value: 'price_asc', label: t('share.poster.sortPriceAsc') },
  { value: 'rate', label: t('share.poster.sortRate') },
  { value: 'top100', label: t('share.poster.sortTop100') },
  { value: 'new2026', label: t('share.poster.sortNew2026') },
])

const limitPresets = [10, 30, 50, 100, 200, 500, 1000, 2000]
const pageSizePresets = [25, 50, 100, 200, 0] as const

const themeOptions = computed(() => [
  { value: 'light', label: t('share.poster.themeLight') },
  { value: 'dark', label: t('share.poster.themeDark') },
])

const regionLabel = computed(() => {
  if (!region.value) return t('share.poster.regionGlobal')
  return regionsStore.regionName(region.value)
})

const effectiveTitle = computed(() => {
  const v = customTitle.value.trim()
  if (v) return v
  const title = region.value ? t('share.poster.defaultTitle', { region: regionLabel.value }) : t('share.poster.globalTitle')
  if (manualOnly.value) return title
  const category = tagOptions.value.filter(o => tags.value.includes(o.value)).map(o => o.label)
    .join(tagMode.value === 'all' ? ' + ' : ' / ')
  return [title, category, activePreset.value && t(activePreset.value.label)].filter(Boolean).join(' · ')
})

const draft = computed<PosterList>(() => ({
  appids: posterAppids(queue.value, hiddenPicks.value),
  title: customTitle.value.trim() || (!manualOnly.value && (tags.value.length || activePreset.value) ? effectiveTitle.value : ''),
  region: region.value,
  highlightRegion: highlightRegion.value,
  perPage: perPage.value ?? 25,
  layout: layout.value,
  theme: theme.value,
}))
const manualDirty = ref(false)
let savedManual = ''
let savedListVersion: string | null = null
const autoSavedAt = ref('')
let lastAutoSavedRaw = ''
let autoSaving = false
let restoringAutosave = false
let autoSaveTimer: number | undefined
watch(draft, value => {
  if (manualOnly.value) manualDirty.value = !!value.appids.length && JSON.stringify(value) !== savedManual
})

function formatClock(d: Date): string {
  const p = (n: number) => String(n).padStart(2, '0')
  return `${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())}`
}

interface PosterAutosaveSnapshot {
  mode: string
  region: string
  highlightRegion: string
  layout: PosterList['layout']
  theme: PosterTheme
  perPageInput: string
  customTitle: string
  savedName: string
  linkedGroup: LinkedFollowGroup | null
  manualAppids: number[]
  filters: typeof defaultPosterFilters
  tags: number[]
  tagMode: 'any' | 'all'
  limitInput: string
}

function buildAutosaveSnapshot(): PosterAutosaveSnapshot {
  return {
    mode: mode.value,
    region: region.value,
    highlightRegion: highlightRegion.value,
    layout: layout.value,
    theme: theme.value,
    perPageInput: perPageInput.value,
    customTitle: customTitle.value,
    savedName: savedName.value,
    linkedGroup: linkedGroup.value,
    manualAppids: manualOnly.value
      ? posterAppids(queue.value, hiddenPicks.value)
      : posterAppids(manualRows.value, hiddenPicks.value),
    filters: { ...filters },
    tags: [...tags.value],
    tagMode: tagMode.value,
    limitInput: limitInput.value,
  }
}

function writeLocalAutosave(raw: string): boolean {
  try {
    localStorage.setItem(AUTOSAVE_STORAGE_KEY, raw)
    lastAutoSavedRaw = raw
    autoSavedAt.value = formatClock(new Date())
    return true
  } catch {
    return false
  }
}

function flushLocalAutosave(): void {
  if (restoringAutosave) return
  const raw = JSON.stringify(buildAutosaveSnapshot())
  if (raw !== lastAutoSavedRaw) writeLocalAutosave(raw)
}

async function runAutoSave(includeRemote = true): Promise<void> {
  if (restoringAutosave || autoSaving) return
  const snapshot = buildAutosaveSnapshot()
  const raw = JSON.stringify(snapshot)
  const localChanged = raw !== lastAutoSavedRaw
  const hasRemoteTarget = includeRemote
    && manualOnly.value
    && manualDirty.value
    && !loadingQueue.value
    && !exporting.value
    && !inputError.value
    && draft.value.appids.length > 0
    && (linkedGroup.value?.kind === 'custom' || (Boolean(savedName.value) && !linkedGroup.value))
  if (!localChanged && !hasRemoteTarget) return

  if (localChanged) writeLocalAutosave(raw)
  if (!hasRemoteTarget) return

  autoSaving = true
  try {
    const payload = draft.value
    const payloadJson = JSON.stringify(payload)
    if (linkedGroup.value?.kind === 'custom') {
      await watchPoolApi.replaceGroupItems(linkedGroup.value.id, payload.appids)
      savedManual = payloadJson
      manualDirty.value = JSON.stringify(draft.value) !== savedManual
      autoSavedAt.value = formatClock(new Date())
    } else if (savedName.value && !linkedGroup.value) {
      const targetName = savedName.value
      if (savedListVersion === null) {
        const res = await posterListsApi.list()
        savedListVersion = res.lists.find((item) => item.name === targetName)?.version ?? ''
      }
      await posterListsApi.save(targetName, payload, savedListVersion || undefined)
      savedManual = payloadJson
      manualDirty.value = JSON.stringify(draft.value) !== savedManual
      const refreshed = await posterListsApi.list()
      savedListVersion = refreshed.lists.find((item) => item.name === targetName)?.version ?? ''
      autoSavedAt.value = formatClock(new Date())
    }
  } catch (e) {
    // 远端版本冲突时仅停用本次静默覆写，保留本地草稿，避免覆盖他人或别页改动。
    if (e instanceof ApiError && e.status === 409) {
      savedListVersion = null
    }
  } finally {
    autoSaving = false
  }
}

async function restoreAutosave(): Promise<void> {
  if (typeof route.query.group === 'string' && route.query.group.trim()) return
  let raw: string | null
  try {
    raw = localStorage.getItem(AUTOSAVE_STORAGE_KEY)
  } catch {
    return
  }
  if (!raw) return
  let data: Partial<PosterAutosaveSnapshot>
  try {
    data = JSON.parse(raw) as Partial<PosterAutosaveSnapshot>
  } catch {
    return
  }
  restoringAutosave = true
  try {
    if (data.filters && typeof data.filters === 'object') Object.assign(filters, defaultPosterFilters, data.filters)
    if (Array.isArray(data.tags)) tags.value = data.tags.filter((id): id is number => typeof id === 'number')
    if (data.tagMode === 'any' || data.tagMode === 'all') tagMode.value = data.tagMode
    if (typeof data.limitInput === 'string' && data.limitInput) limitInput.value = data.limitInput
    mode.value = data.mode === 'manual' ? 'manual' : 'auto'
    if (typeof data.region === 'string') region.value = data.region
    if (typeof data.highlightRegion === 'string') highlightRegion.value = data.highlightRegion
    if (data.layout === 'full' || data.layout === 'compact') layout.value = data.layout
    if (data.theme === 'light' || data.theme === 'dark') theme.value = data.theme
    if (typeof data.perPageInput === 'string') perPageInput.value = data.perPageInput
    if (typeof data.customTitle === 'string') customTitle.value = data.customTitle
    if (data.linkedGroup && typeof data.linkedGroup.id === 'string') {
      linkedGroup.value = data.linkedGroup
    }
    if (typeof data.savedName === 'string' && data.savedName) {
      savedNames[manualOnly.value ? 'manual' : 'auto'] = data.savedName
      savedListVersion = null
    }
    const ids = Array.isArray(data.manualAppids)
      ? data.manualAppids.filter((id): id is number => typeof id === 'number' && id > 0)
      : []
    if (ids.length) {
      try {
        const { items } = await posterListsApi.items(ids)
        restoreGames(ids, items)
        if (!manualOnly.value && initialQueue.value.length) {
          queue.value = uniquePosterGames([...queue.value, ...initialQueue.value])
        }
      } catch {
        /* 无法拉取目录时保留空态，不阻断工作台 */
      }
    }
    if (manualOnly.value && (savedNames.manual || linkedGroup.value)) {
      savedManual = JSON.stringify(draft.value)
      manualDirty.value = false
    }
    lastAutoSavedRaw = JSON.stringify(buildAutosaveSnapshot())
  } finally {
    restoringAutosave = false
  }
}

function forgetList(name: string) {
  if (savedNames.auto === name) savedNames.auto = ''
  if (savedNames.manual === name) {
    savedNames.manual = ''
    savedManual = ''
    savedListVersion = null
    manualDirty.value = true
  }
}

function markSaved(name: string, version?: string) {
  savedListVersion = version !== undefined ? version : null
  if (manualOnly.value) {
    savedNames.manual = name
    savedManual = JSON.stringify(draft.value)
    manualDirty.value = false
  } else {
    forgetList(name)
    savedNames.auto = name
  }
}

function restoreGames(ids: number[], items: GameListItem[]) {
  const { rows, hidden } = restorePosterRows(ids, items, region.value, c => regionsStore.regionName(c))
  queue.value = rows
  hiddenPicks.value = hidden
}

function openList(name: string, data: PosterList & { items: GameListItem[]; version?: string }) {
  mode.value = 'manual'
  linkedGroup.value = null
  region.value = data.region
  highlightRegion.value = data.highlightRegion
  customTitle.value = data.title
  perPageInput.value = String(data.perPage)
  layout.value = data.layout
  theme.value = data.theme
  queueKeyword.value = ''
  gameSearch.value = ''
  activePageIdx.value = 0
  clearSelection()
  restoreGames(data.appids, data.items)
  markSaved(name, data.version)
  message.success(t('share.poster.listLoaded', { name }))
}

function markGroupSaved(group: LinkedFollowGroup) {
  linkedGroup.value = group
  if (manualOnly.value) {
    savedNames.manual = group.name
    savedManual = JSON.stringify(draft.value)
    manualDirty.value = false
  } else {
    savedNames.auto = group.name
  }
}

function openGroup(group: LinkedFollowGroup, appids: number[], items: GameListItem[]) {
  mode.value = 'manual'
  linkedGroup.value = group
  customTitle.value = group.name
  queueKeyword.value = ''
  gameSearch.value = ''
  activePageIdx.value = 0
  clearSelection()
  restoreGames(appids, items)
  markGroupSaved(group)
  message.success(t('share.poster.groupLoaded', { name: group.name }))
}

async function loadFollowGroupById(id: string) {
  mode.value = 'manual'
  loadingQueue.value = true
  try {
    const detail = await watchPoolApi.group(id)
    const appids = detail.games.map(g => g.appid)
    if (!appids.length) {
      linkedGroup.value = { id: detail.id, name: detail.name, kind: detail.kind }
      customTitle.value = detail.name
      queue.value = []
      hiddenPicks.value = []
      savedNames.manual = detail.name
      savedManual = JSON.stringify(draft.value)
      manualDirty.value = false
      message.info(t('share.poster.groupEmpty', { name: detail.name }))
      return
    }
    const { items } = await posterListsApi.items(appids)
    openGroup({ id: detail.id, name: detail.name, kind: detail.kind }, appids, items)
  } catch (e) {
    message.error(errorText(e))
  } finally {
    loadingQueue.value = false
  }
}

watch(
  () => route.query.group,
  (raw) => {
    const id = typeof raw === 'string' ? raw.trim() : ''
    if (!id) return
    const nextQuery = { ...route.query }
    delete nextQuery.group
    void router.replace({ query: nextQuery })
    void loadFollowGroupById(id)
  },
  { immediate: true },
)

const logoUrl = computed(() =>
  theme.value === 'dark' ? '/assets/logo_dark.ico' : '/assets/logo_light.ico',
)

const filteredQueue = computed(() => {
  const kw = queueKeyword.value.trim().toLowerCase()
  return queue.value
    .map((row, globalIdx) => ({ row, globalIdx }))
    .filter(({ row }) => {
      if (!kw) return true
      return (
        queueMatches.value.has(row.appid) ||
        row.name.toLowerCase().includes(kw) ||
        row.nameEn.toLowerCase().includes(kw) ||
        String(row.appid).includes(kw)
      )
    })
})

const pages = computed(() => perPage.value == null ? [] : paginatePosterRows(filteredQueue.value, perPage.value))
const totalPages = computed(() => pages.value.length)
const currentPageRows = computed(() => pages.value[activePageIdx.value] ?? pages.value[0] ?? [])
const currentStartRank = computed(() => {
  if (!perPage.value) return 1
  return activePageIdx.value * perPage.value + 1
})

watch(totalPages, (n) => {
  if (activePageIdx.value >= n) activePageIdx.value = Math.max(0, n - 1)
})

const rateMap = computed(() => {
  const m = new Map<string, number>()
  for (const r of rates.value) m.set(r.currency.toUpperCase(), r.rateToCny)
  return m
})

const fxRateLine = computed(() => {
  const parts: string[] = []
  const codesToShow: string[] = []
  if (region.value) {
    const meta = regionsStore.metas.find((r) => r.code.toLowerCase() === region.value)
    if (meta?.currency) codesToShow.push(meta.currency.toUpperCase())
  } else {
    const seen = new Set<string>()
    for (const r of queue.value) {
      const meta = regionsStore.metas.find((m) => m.code.toLowerCase() === r.targetRegionCode.toLowerCase())
      if (meta?.currency && !seen.has(meta.currency.toUpperCase())) {
        seen.add(meta.currency.toUpperCase())
        codesToShow.push(meta.currency.toUpperCase())
        if (codesToShow.length >= 3) break
      }
    }
  }
  for (const cur of codesToShow) {
    const rate = rateMap.value.get(cur)
    if (rate && rate > 0) {
      parts.push(`1 ${cur} ≈ ¥${rate.toFixed(4)}`)
    }
  }
  return parts.length ? t('share.poster.ratePrefix', { rates: parts.join(' · ') }) : ''
})

const subtitleText = computed(() => {
  const sortLabel = manualRows.value.length ? t('share.poster.manualOrder') :
    sortOptions.value.find((o) => o.value === filters.sort)?.label ?? t('share.poster.sortSmart')
  const count = filteredQueue.value.length
  if (fxRateLine.value) {
    return t('share.poster.rateSummary', { rateText: fxRateLine.value, sort: sortLabel, count })
  }
  return t('share.poster.rateFallback', { sort: sortLabel, count })
})

const targetColLabel = computed(() =>
  region.value
    ? t('share.poster.colTargetRegion', { region: regionLabel.value })
    : t('share.poster.colTargetLowest'),
)

const nowTimestamp = computed(() => {
  const d = new Date()
  const p = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`
})

const footerAuthorText = computed(() => {
  const a = author.value.trim()
  return a ? t('share.poster.footerAuthor', { author: a }) : ''
})

function formatLowestBadge(row: PosterRow): string {
  const short = compactRegionName(
    (row.isLowestRegion ? row.targetRegionName : row.globalLowestName) || row.targetRegionName,
    t('common.regionSuffix'),
  )
  return formatLowestCell(row, short)
}

function fmtFen(fen: number): string {
  return `¥${(fen / 100).toFixed(2)}`
}

function formatReviews(count: number): string {
  if (language.locale !== 'en') {
    if (count >= 10000) {
      const wan = count / 10000
      return t('share.poster.reviewsWan', { n: wan >= 10 ? wan.toFixed(0) : wan.toFixed(1) })
    }
    return t('share.poster.reviewsCount', { n: count.toLocaleString('zh-CN') })
  }
  if (count >= 1000000) return `${(count / 1000000).toFixed(1)}M`
  if (count >= 1000) return `${(count / 1000).toFixed(count >= 10000 ? 0 : 1)}k`
  return count.toLocaleString('en-US')
}

function ratingClass(rate: number | null): string {
  if (rate == null || rate <= 0) return 'is-none'
  if (rate >= 80) return 'is-high'
  if (rate >= 70) return 'is-mid'
  return 'is-low'
}

const selectedCount = computed(() => selectedAppids.value.size)

const isCurrentPageAllSelected = computed(() => {
  if (currentPageRows.value.length === 0) return false
  return currentPageRows.value.every((e) => selectedAppids.value.has(e.row.appid))
})

function toggleRowSelect(appid: number) {
  const next = new Set(selectedAppids.value)
  if (next.has(appid)) next.delete(appid)
  else next.add(appid)
  selectedAppids.value = next
}

function toggleSelectCurrentPage() {
  const next = new Set(selectedAppids.value)
  if (isCurrentPageAllSelected.value) {
    for (const e of currentPageRows.value) next.delete(e.row.appid)
  } else {
    for (const e of currentPageRows.value) next.add(e.row.appid)
  }
  selectedAppids.value = next
}

function selectAllQueue() {
  selectedAppids.value = new Set(filteredQueue.value.map((e) => e.row.appid))
}

function clearSelection() {
  selectedAppids.value = new Set()
}

function addGames(rows: PosterRow[], skipped: number) {
  if (!rows.length || loadingQueue.value || exporting.value || inputError.value) return
  const previous = queue.value.length
  queue.value = uniquePosterGames([...rows, ...queue.value])
  if (hiddenPicks.value.length) {
    const added = new Set(rows.map(row => row.appid))
    hiddenPicks.value = hiddenPicks.value.filter(pick => !added.has(pick.appid))
      .map(pick => ({ ...pick, before: pick.before + queue.value.length - previous }))
  }
  queueKeyword.value = ''
  activePageIdx.value = 0
  const n = queue.value.length - previous
  message.success(skipped ? t('share.poster.addedWithSkips', { n, skipped }) : t('share.poster.addedGames', { n }))
}

function removeGames(ids: Set<number>) {
  if (!ids.size) return
  if (hiddenPicks.value.length) {
    const kept = [0]
    for (const row of queue.value) kept.push(kept[kept.length - 1]! + Number(!ids.has(row.appid)))
    hiddenPicks.value = hiddenPicks.value.map(pick => ({ ...pick, before: kept[pick.before]! }))
  }
  queue.value = removePosterRowsByAppids(queue.value, ids)
  const next = new Set(selectedAppids.value)
  for (const id of ids) next.delete(id)
  selectedAppids.value = next
}

function batchPinSelected() {
  if (selectedAppids.value.size === 0) return
  queue.value = pinPosterRowsByAppids(queue.value, selectedAppids.value)
  activePageIdx.value = 0
}

function batchRemoveFiltered() {
  if (!queueKeyword.value.trim() || filteredQueue.value.length === 0) return
  const matched = new Set(filteredQueue.value.map((e) => e.row.appid))
  removeGames(matched)
  queueKeyword.value = ''
}

function markCoverBroken(appid: number) {
  brokenCovers[appid] = true
}

async function loadRates() {
  try {
    const res = await ratesApi.list()
    rates.value = res.rates || []
  } catch {
    /* 汇率加载失败不阻断工作台 */
  }
}

async function loadTags() {
  try {
    const res = await gamesApi.tags()
    tagList.value = res.items || []
  } catch {
    /* 分类加载失败不阻断工作台 */
  }
}

async function loadQueue(manual = false) {
  if (manualOnly.value) return
  const { params } = query.value
  const target = fetchLimit.value
  if (!params || !target) return
  const mySeq = ++loadSeq
  const progress = manual ? message.progress(t('share.poster.reading', { n: 0 })) : null
  loadError.value = ''
  loadingQueue.value = true
  loadedCount.value = 0
  activePageIdx.value = 0
  selectedAppids.value = new Set()
  try {
    const rows: PosterRow[] = []
    let cursor: string | null = null
    while (rows.length < target) {
      const res = await gamesApi.list({ ...params, limit: 100, after: cursor })
      if (mySeq !== loadSeq) return
      const batch = buildPosterRows(res.items, region.value, (c) => regionsStore.regionName(c))
        .filter(row => (!filters.onlyGift || row.canGiftCnLow) && (!filters.onlyLowest || row.isLowestRegion)
          && (!filters.flag || row.promoTier === 1 || row.promoTier === 2))
      rows.push(...batch.slice(0, target - rows.length))
      loadedCount.value = rows.length
      progress?.update(t('share.poster.reading', { n: rows.length }))
      if (!res.hasMore || !res.nextCursor || res.nextCursor === cursor || res.items.length === 0) break
      cursor = res.nextCursor
    }
    initialQueue.value = uniquePosterGames(rows)
    queue.value = uniquePosterGames([...manualRows.value, ...initialQueue.value])
    if (manual) message.success(t('share.poster.readDone', { n: queue.value.length }))
  } catch (e) {
    if (mySeq === loadSeq) {
      loadError.value = errorText(e)
      if (manual) message.error(loadError.value)
    }
  } finally {
    progress?.close()
    if (mySeq === loadSeq) loadingQueue.value = false
  }
}

watch([manualOnly, region, query, fetchLimit], ([manual], [wasManual, lastRegion], onCleanup) => {
  let timer: number | undefined
  onCleanup(() => {
    window.clearTimeout(timer)
    loadSeq++
  })
  // 切回已编辑的榜单时，只续载切换前尚未返回的自动选品。
  const switched = wasManual !== undefined && wasManual !== manual
  if (switched && !loadingQueue.value) return
  loadError.value = ''
  loadingQueue.value = !manual && !!query.value.params && !!fetchLimit.value
  loadedCount.value = 0
  if (!manual) initialQueue.value = []
  const kept = manualRows.value
  if (!switched && lastRegion !== region.value) {
    const picks = [...kept.map(row => row.manual!), ...hiddenPicks.value.flatMap(p => p.game ? [p.game] : [])]
    restoreGames(posterAppids(kept, hiddenPicks.value), picks)
  } else {
    queue.value = kept
  }
  selectedAppids.value = new Set()
  activePageIdx.value = 0
  if (loadingQueue.value) timer = window.setTimeout(loadQueue, wasManual === undefined ? 0 : 280)
}, { immediate: true })

watch([regionOptions, manualOnly], ([options]) => {
  if (regionsStore.loaded && region.value && !options.some(o => o.value === region.value)) {
    region.value = options[1]?.value ?? ''
  }
}, { immediate: true })

onMounted(() => {
  void loadRates()
  void loadTags()
  void restoreAutosave()
  autoSaveTimer = window.setInterval(() => void runAutoSave(true), AUTOSAVE_INTERVAL_MS)
  window.addEventListener('beforeunload', flushLocalAutosave)
})

onBeforeUnmount(() => {
  flushLocalAutosave()
  if (autoSaveTimer !== undefined) {
    window.clearInterval(autoSaveTimer)
    autoSaveTimer = undefined
  }
  window.removeEventListener('beforeunload', flushLocalAutosave)
})

function removeRow(globalIdx: number) {
  const removed = queue.value[globalIdx]
  if (removed) removeGames(new Set([removed.appid]))
}

function moveRow(globalIdx: number, dir: 'up' | 'down' | 'top') {
  queue.value = movePosterRow(queue.value, globalIdx, dir)
}

function resetQueue() {
  savedNames[manualOnly.value ? 'manual' : 'auto'] = ''
  if (manualOnly.value) {
    savedManual = ''
    linkedGroup.value = null
  }
  queue.value = manualOnly.value ? [] : initialQueue.value.slice()
  hiddenPicks.value = []
  activePageIdx.value = 0
  queueKeyword.value = ''
  selectedAppids.value = new Set()
}

const desktop = (window as Window & { __hlxHostBridge?: number }).__hlxHostBridge === 1
const exportProgress = ref('')

function downloadError(e: unknown): string {
  return e instanceof ApiError && e.status >= 500 ? t('share.poster.folderError') : errorText(e)
}

async function openFolder() {
  try {
    await systemApi.openPosterFolder()
  } catch (e) {
    message.error(downloadError(e))
  }
}

function browserDownload(blob: Blob, filename: string) {
  const a = document.createElement('a')
  const url = URL.createObjectURL(blob)
  a.href = url
  a.download = filename
  a.click()
  window.setTimeout(() => URL.revokeObjectURL(url), 60_000)
}

async function exportPages(pageIndices: number[]) {
  if (exporting.value || loadingQueue.value || !pageIndices.length) return
  exporting.value = true
  const progress = message.progress(t('share.poster.progress', { page: 1, total: pageIndices.length }))
  let saved = 0
  try {
    const d = new Date()
    const p = (n: number) => String(n).padStart(2, '0')
    const fullTime = `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`
    const total = pages.value.length
    const jobs = pageIndices.map((idx) => {
      const rows = pages.value[idx]!.map((x) => x.row)
      const startRank = idx * (perPage.value ?? 0) + 1
      const opts: PosterRenderOptions = {
        title: effectiveTitle.value,
        subtitle: subtitleText.value,
        labels: {
          colGame: t('share.poster.colGame'),
          colRating: t('share.poster.colRating'),
          colCn: t('share.poster.colCn'),
          colTarget: targetColLabel.value,
          colIsLowest: t('share.poster.colIsLowest'),
          colPct: t('share.poster.colPct'),
          colFold: t('share.poster.colFold'),
          colGiftCn: t('share.poster.colGiftCn'),
          giftYes: t('share.poster.giftYes'),
          giftNo: t('share.poster.giftNo'),
          giftLegend: t('share.poster.giftLegend'),
          scopeLegend: scopeLegendText.value,
          ratingNone: t('share.poster.ratingNone'),
          pageSuffix: total > 1 ? t('share.poster.pageSuffix', { cur: idx + 1, total }) : '',
          pageFooter: t('share.poster.pageFooter', { cur: idx + 1, total }),
          footerTime: t('share.poster.footerTime', { time: fullTime }),
          footerAuthor: footerAuthorText.value,
          formatPromo: (disc) => t('share.poster.badgePromo', { d: disc }),
          formatReviews: (cnt) => formatReviews(cnt),
          formatLowest: (row) => formatLowestBadge(row),
          formatFold: (fold, pct) => t('share.poster.foldDisplay', { fold, pct }),
          formatSave: (amount) => t('share.poster.saveDisplay', { amount }),
        },
        theme: theme.value,
        compact: compact.value,
        startRank,
        highlightRegion: highlightRegion.value,
        logoUrl: logoUrl.value,
        familyIconUrl: FAMILY_ICON_URL,
        cardIconUrl: CARD_ICON_URL,
        coverUrlOf: systemApi.posterCoverUrl,
      }
      return { rows, opts, filename: posterFileName(d, idx + 1, total) }
    })

    let files = new FormData()
    let bytes = 0
    // 每张 200 行画布约占 208 MiB，逐页释放画布，压缩后的图片分批写入。
    for (const [i, job] of jobs.entries()) {
      exportProgress.value = t('share.poster.progress', { page: i + 1, total: jobs.length })
      progress.update(exportProgress.value)
      const blob = await renderPosterPage(job.rows, job.opts).catch(() => {
        throw new Error(t('share.poster.renderFailed'))
      })
      if (!desktop) {
        browserDownload(blob, job.filename)
        continue
      }
      files.append(job.filename, blob)
      bytes += blob.size
      if (bytes >= 32 * 1024 * 1024 || i === jobs.length - 1) {
        progress.update(t('share.poster.writing', { saved, total: jobs.length }))
        const result = await systemApi.savePosters(files)
        saved += result.saved
        files = new FormData()
        bytes = 0
      }
    }
    message.success(desktop
      ? t('share.poster.saved', { pages: saved })
      : t('share.poster.exportDone', { pages: jobs.length }))
  } catch (e) {
    message.error(desktop
      ? t('share.poster.saveFailed', { saved, total: pageIndices.length, error: downloadError(e) })
      : errorText(e))
  } finally {
    progress.close()
    exporting.value = false
  }
}
</script>

<template>
  <div class="wb-layout">
    <!-- 左栏：实时所见即所得海报画布（直接在预览中精修调序/删除） -->
    <div class="wb-stage">
      <div class="wb-stage-sticky">
        <div class="wb-stage-bar">
          <div class="wb-page-tabs">
            <HlPagination
              v-if="totalPages > 1"
              :model-value="activePageIdx + 1"
              :total="totalPages"
              :page-size="1"
              @update:model-value="activePageIdx = $event - 1"
            />
            <span v-if="loadingQueue" class="wb-hint" role="status">{{ queueProgress }}</span>
            <span v-else class="wb-hint">
              {{ t('share.poster.queueSummary', { count: filteredQueue.length, pages: totalPages }) }}
            </span>
            <span
              v-if="autoSavedAt"
              class="wb-autosave"
              role="status"
              :title="t('share.poster.autoSaveTitle')"
            >
              {{ t('share.poster.autoSaved', { time: autoSavedAt }) }}
            </span>
          </div>
          <div class="wb-export-btns">
            <HlButton v-if="desktop" variant="ghost" size="sm" @click="openFolder">
              {{ t('share.poster.openFolder') }}
            </HlButton>
            <HlButton v-if="exporting" size="sm" loading role="status">
              {{ exportProgress }}
            </HlButton>
            <template v-else>
              <HlButton
                art="outline"
                size="sm"
                :disabled="loadingQueue || !!inputError || draft.appids.length === 0"
                @click="shareGroupOpen = true"
              >
                <HlIcon name="share" :size="14" />
                {{ t('share.poster.shareGroup') }}
              </HlButton>
              <HlButton
                tone="blue"
                size="sm"
                :disabled="loadingQueue || !!inputError || currentPageRows.length === 0"
                @click="exportPages([activePageIdx])"
              >
                <HlIcon name="download" :size="14" />
                {{ t('share.poster.downloadPage') }}
              </HlButton>
              <HlButton
                v-if="totalPages > 1"
                art="outline"
                tone="blue"
                size="sm"
                :disabled="loadingQueue || !!inputError"
                @click="exportPages(pages.map((_, i) => i))"
              >
                {{ t('share.poster.downloadAll', { pages: totalPages }) }}
              </HlButton>
            </template>
          </div>
      </div>

      <!-- 批量精修操作条（仅交互态可见，不进入导出 PNG） -->
      <div v-if="filteredQueue.length > 0" class="wb-batch-bar">
        <div class="wb-batch-bar__left">
          <HlButton art="outline" size="sm" @click="toggleSelectCurrentPage">
            {{ t('share.poster.batchSelectPage') }}
          </HlButton>
          <HlButton art="outline" size="sm" @click="selectAllQueue">
            {{ t('share.poster.batchSelectAll') }}
          </HlButton>
          <HlButton v-if="selectedCount > 0" variant="text" size="sm" @click="clearSelection">
            {{ t('share.poster.batchClear') }}
          </HlButton>
          <span v-if="selectedCount > 0" class="wb-batch-hint">
            {{ t('share.poster.batchSelectedHint', { n: selectedCount }) }}
          </span>
        </div>
        <div class="wb-batch-bar__right">
          <HlButton
            art="outline"
            tone="blue"
            size="sm"
            :disabled="selectedCount === 0"
            @click="batchPinSelected"
          >
            {{ t('share.poster.batchPin', { n: selectedCount }) }}
          </HlButton>
          <HlButton
            art="outline"
            tone="red"
            size="sm"
            :disabled="selectedCount === 0"
            @click="removeGames(selectedAppids)"
          >
            {{ t('share.poster.batchRemove', { n: selectedCount }) }}
          </HlButton>
          <HlButton
            v-if="queueKeyword.trim() && filteredQueue.length > 0"
            art="outline"
            tone="red"
            size="sm"
            @click="batchRemoveFiltered"
          >
            {{ t('share.poster.batchRemoveFiltered', { n: filteredQueue.length }) }}
          </HlButton>
        </div>
      </div>
      </div>

      <div class="wb-canvas-scroll">
        <div v-if="currentPageRows.length > 0" class="poster-sheet" :class="[`is-${theme}`, { 'is-compact': compact }]" :style="promoSheetVars">
          <div class="poster-head">
            <div class="poster-head__left">
              <div class="poster-title">
                {{ effectiveTitle }}<template v-if="totalPages > 1">{{ t('share.poster.pageSuffix', { cur: activePageIdx + 1, total: totalPages }) }}</template>
              </div>
              <div class="poster-sub">{{ subtitleText }}</div>
            </div>
            <div class="poster-brand">
              <img :src="logoUrl" alt="Holdexar" class="poster-brand__logo" />
              <span class="poster-brand__name">Holdexar</span>
            </div>
          </div>

          <div class="poster-table-wrap">
            <table class="poster-table">
              <thead>
                <tr>
                  <th class="poster-col-check">
                    <input
                      type="checkbox"
                      class="poster-chk"
                      :checked="isCurrentPageAllSelected"
                      @change="toggleSelectCurrentPage"
                    />
                  </th>
                  <th style="width: 30px">#</th>
                  <th>{{ t('share.poster.colGame') }}</th>
                  <th class="is-center poster-col-badges"></th>
                  <th class="is-num" style="width: 72px">{{ t('share.poster.colRating') }}</th>
                  <th class="is-num" style="width: 68px">{{ t('share.poster.colCn') }}</th>
                  <th class="is-num" style="width: 82px">{{ targetColLabel }}</th>
                  <th v-if="!compact" class="is-center" style="width: 108px">{{ t('share.poster.colIsLowest') }}</th>
                  <th class="is-num" style="width: 72px">{{ t('share.poster.colPct') }}</th>
                  <th v-if="!compact" class="is-num" style="width: 72px">{{ t('share.poster.colFold') }}</th>
                  <th v-if="!compact" class="is-center" style="width: 82px">{{ t('share.poster.colGiftCn') }}</th>
                </tr>
              </thead>
              <tbody>
                <tr
                  v-for="(entry, rowIdx) in currentPageRows"
                  :key="entry.row.appid"
                  class="poster-row"
                  :class="{ 'is-selected': selectedAppids.has(entry.row.appid) }"
                >
                  <td class="poster-col-check">
                    <input
                      type="checkbox"
                      class="poster-chk"
                      :checked="selectedAppids.has(entry.row.appid)"
                      @change="toggleRowSelect(entry.row.appid)"
                    />
                  </td>
                  <td class="poster-rank">{{ currentStartRank + rowIdx }}</td>
                  <td>
                    <div class="poster-game">
                      <img
                        v-if="!brokenCovers[entry.row.appid]"
                        class="poster-cover"
                        :src="systemApi.posterCoverUrl(entry.row.appid)"
                        :alt="entry.row.name"
                        loading="lazy"
                        @error="markCoverBroken(entry.row.appid)"
                      />
                      <span v-else class="poster-cover-fallback">
                        {{ entry.row.name.slice(0, 1).toUpperCase() }}
                      </span>
                      <div class="poster-game__text">
                        <div class="poster-game__line">
                          <span class="poster-game__name" :title="entry.row.name">{{ entry.row.name }}</span>
                          <span
                            v-if="entry.row.discount > 0"
                            class="poster-promo"
                            :class="`poster-promo--t${entry.row.promoTier}`"
                          >
                            {{ t('share.poster.badgePromo', { d: entry.row.discount }) }}
                          </span>
                        </div>
                        <div v-if="entry.row.nameEn" class="poster-game__en">{{ entry.row.nameEn }}</div>
                      </div>
                    </div>
                  </td>
                  <td class="is-center poster-col-badges">
                    <div v-if="entry.row.familySharing || entry.row.tradingCards" class="poster-badges">
                      <span
                        v-if="entry.row.familySharing"
                        class="poster-badge poster-badge--family"
                        :title="t('share.poster.badgeFamily')"
                      >
                        <img :src="FAMILY_ICON_URL" :alt="t('share.poster.badgeFamily')" />
                      </span>
                      <span
                        v-if="entry.row.tradingCards"
                        class="poster-badge poster-badge--card"
                        :title="t('share.poster.badgeCards')"
                      >
                        <img :src="CARD_ICON_URL" :alt="t('share.poster.badgeCards')" />
                      </span>
                    </div>
                  </td>
                  <td class="is-num">
                    <template v-if="entry.row.positiveRate != null && entry.row.positiveRate > 0">
                      <div class="poster-rating" :class="ratingClass(entry.row.positiveRate)">
                        {{ Math.round(entry.row.positiveRate) }}%
                      </div>
                      <div v-if="entry.row.reviewCount && entry.row.reviewCount > 0" class="poster-subnum">
                        {{ formatReviews(entry.row.reviewCount) }}
                      </div>
                    </template>
                    <span v-else class="poster-gift-no">{{ t('share.poster.ratingNone') }}</span>
                  </td>
                  <td class="is-num poster-cn">{{ fmtFen(entry.row.cnFen) }}</td>
                  <td class="is-num">
                    <div class="poster-target">{{ fmtFen(entry.row.targetFen) }}</div>
                    <div v-if="entry.row.targetNativePrice" class="poster-subnum">
                      {{ entry.row.targetNativePrice }}
                    </div>
                  </td>
                  <td v-if="!compact" class="is-center">
                    <span
                      class="poster-lowest"
                      :class="isLowestBadgeHighlighted(entry.row, highlightRegion) ? 'is-yes' : 'is-no'"
                    >
                      {{ formatLowestBadge(entry.row) }}
                    </span>
                  </td>
                  <td v-if="!compact" class="is-num poster-good">{{ entry.row.savePctText }}</td>
                  <td v-if="!compact" class="is-num">
                    <div class="poster-good">
                      {{ t('share.poster.foldDisplay', { fold: entry.row.fold, pct: entry.row.savePctText }) }}
                    </div>
                    <div class="poster-save">{{ t('share.poster.saveDisplay', { amount: entry.row.diffYuan }) }}</div>
                  </td>
                  <td class="poster-gift-cell" :class="compact ? 'is-num' : 'is-center'">
                    <template v-if="compact">
                      <div class="poster-good">{{ entry.row.savePctText }}</div>
                      <div class="poster-save">{{ t('share.poster.saveDisplay', { amount: entry.row.diffYuan }) }}</div>
                    </template>
                    <span v-else-if="entry.row.canGiftCnLow" class="poster-gift-yes">{{ t('share.poster.giftYes') }}</span>
                    <span v-else class="poster-gift-no">{{ t('share.poster.giftNo') }}</span>
                    <!-- 悬浮精修操作条（仅交互态可见，不进入导出 PNG） -->
                    <div class="poster-row-ops">
                      <button
                        type="button"
                        class="poster-op"
                        :disabled="entry.globalIdx === 0"
                        :title="t('share.poster.opTop')"
                        @click="moveRow(entry.globalIdx, 'top')"
                      >
                        ⤒
                      </button>
                      <button
                        type="button"
                        class="poster-op"
                        :disabled="entry.globalIdx === 0"
                        :title="t('share.poster.opUp')"
                        @click="moveRow(entry.globalIdx, 'up')"
                      >
                        ↑
                      </button>
                      <button
                        type="button"
                        class="poster-op"
                        :disabled="entry.globalIdx === queue.length - 1"
                        :title="t('share.poster.opDown')"
                        @click="moveRow(entry.globalIdx, 'down')"
                      >
                        ↓
                      </button>
                      <button
                        type="button"
                        class="poster-op is-del"
                        :title="t('share.poster.opRemove')"
                        @click="removeRow(entry.globalIdx)"
                      >
                        ✕
                      </button>
                    </div>
                  </td>
                </tr>
              </tbody>
            </table>
          </div>

          <div class="poster-foot">
            <div v-if="!compact" class="poster-foot__legend">{{ t('share.poster.giftLegend') }}</div>
            <div v-if="!compact && scopeLegendText" class="poster-foot__legend">{{ scopeLegendText }}</div>
            <div class="poster-foot__meta">
              <span>{{ t('share.poster.footerTime', { time: nowTimestamp }) }}</span>
              <span>
                <template v-if="footerAuthorText">{{ footerAuthorText }} · </template>
                {{ t('share.poster.pageFooter', { cur: activePageIdx + 1, total: totalPages }) }}
              </span>
            </div>
          </div>
        </div>
        <HlEmpty v-else-if="manualOnly && !inputError" icon="">
          {{ queueKeyword.trim() ? t('share.poster.noMatches') : hiddenPicks.length
            ? t('share.poster.unavailableAfterRegion', { n: hiddenPicks.length }) : t('share.poster.manualEmpty') }}
        </HlEmpty>
        <HlEmpty v-else icon="" :text="inputError || loadError || (loadingQueue ? queueProgress : t('share.poster.emptyQueue'))" />
      </div>
    </div>

    <aside class="wb-sidebar card">
      <div class="wb-sidebar__title">
        <span class="wb-sidebar__name" :title="searchTerm ? '' : savedName">
          {{ searchTerm ? t('share.poster.addGames') : savedName || t('share.poster.panelTitle') }}
        </span>
        <HlButton v-if="searchTerm" variant="text" size="sm" @click="gameSearch = ''">
          {{ t('share.poster.backToEditor') }}
        </HlButton>
        <HlPopconfirm
          v-else-if="manualOnly && (queue.length || hiddenPicks.length)"
          :text="t('share.poster.clearConfirm', { n: queue.length + hiddenPicks.length })"
          :confirm-label="t('common.confirm')" :cancel-label="t('common.cancel')" @confirm="resetQueue"
        >
          <HlButton variant="text" size="sm">{{ t('share.poster.clearManual') }}</HlButton>
        </HlPopconfirm>
        <HlButton v-else-if="!manualOnly && panel === 'filters'" variant="text" size="sm" @click="resetFilters">
          {{ t('share.poster.resetFilters') }}
        </HlButton>
      </div>
      <HlSegmented v-model="mode" :options="[
        { value: 'auto', label: t('share.poster.modeAuto') },
        { value: 'manual', label: t('share.poster.modeManual') },
      ]" />
      <PosterLists
        :draft="draft" :saved-name="savedName" :linked-group="linkedGroup" :dirty="manualDirty" :exporting="exporting"
        :disabled="loadingQueue || !!inputError" @saved="markSaved" @saved-group="markGroupSaved" @load="openList"
        @load-group="openGroup" @removed="forgetList"
      />
      <HlInput
        v-model="gameSearch" class="wb-search" type="search" prefix-icon="search" autocomplete="off"
        :placeholder="t('share.poster.findGames')" :aria-label="t('share.poster.addGames')"
        @keydown.esc="gameSearch = ''"
      />
      <div v-if="inputError" role="alert" class="wb-error">{{ inputError }}</div>
      <div v-else-if="loadError && manualRows.length" role="alert" class="wb-error">{{ loadError }}</div>
      <PosterGamePicker
        v-if="searchTerm" :key="mode" :keyword="searchTerm" :region="region" :queue="queue"
        :disabled="!!inputError || loadingQueue || exporting" @add="addGames"
      />
      <HlSegmented v-else-if="!manualOnly" v-model="panel" :options="[
        { value: 'filters', label: t('share.poster.panelFilters') },
        { value: 'design', label: t('share.poster.panelDesign') },
      ]" />
      <div v-if="!searchTerm" :key="mode + panel" class="wb-form-grid">
        <div v-if="!manualOnly && panel === 'filters'" class="wb-field">
          <span class="wb-label">{{ t('share.poster.presets') }}</span>
          <div class="wb-templates">
            <HlChip
              v-for="preset in posterPresets" :key="preset.label" shape="soft"
              :on="activePreset === preset"
              @click="Object.assign(filters, defaultPosterFilters, preset.values)"
            >{{ t(preset.label) }}</HlChip>
          </div>
        </div>
        <div v-if="manualOnly || panel === 'filters'" class="wb-field">
          <label class="wb-label">{{ t('share.poster.fieldRegion') }}</label>
          <HlSelect v-model="region" :options="regionOptions" />
          <span v-if="hiddenPicks.length" class="wb-hint" role="status">
            {{ t('share.poster.unavailableAfterRegion', { n: hiddenPicks.length }) }}
          </span>
        </div>
        <template v-if="!manualOnly && panel === 'filters'">
          <div class="wb-field">
            <label class="wb-label">{{ t('share.poster.fieldCategory') }}</label>
            <HlSelect v-model="tags" :options="tagOptions" :placeholder="t('share.poster.categoryAll')" multiple searchable />
            <HlSegmented v-if="tags.length > 1" v-model="tagMode" :options="[
              { value: 'any', label: t('share.poster.matchAny') },
              { value: 'all', label: t('share.poster.matchAll') },
            ]" />
          </div>
          <div class="wb-field">
            <label class="wb-label">{{ t('share.poster.fieldSort') }}</label>
            <HlSelect v-model="filters.sort" :options="sortOptions" />
          </div>
          <div class="wb-pair">
            <label class="wb-field">
              <span class="wb-label">{{ t('share.poster.minReviews') }}</span>
              <HlInput v-model="filters.minReviews" inputmode="numeric" :placeholder="t('share.poster.any')" />
            </label>
            <label class="wb-field">
              <span class="wb-label">{{ t('share.poster.maxReviews') }}</span>
              <HlInput v-model="filters.maxReviews" inputmode="numeric" :placeholder="t('share.poster.any')" />
            </label>
            <div class="wb-presets wb-field--full">
              <HlChip shape="soft" :on="!filters.minReviews && !filters.maxReviews"
                @click="filters.minReviews = filters.maxReviews = ''">{{ t('share.poster.any') }}</HlChip>
              <HlChip v-for="n in reviewPresets" :key="n" shape="soft" :on="filters.minReviews === String(n)"
                @click="filters.minReviews = String(n)">{{ n }}+</HlChip>
            </div>
          </div>
          <div class="wb-pair">
            <label v-for="field in thresholds" :key="field.key" class="wb-field">
              <span class="wb-label">{{ t(field.label) }}</span>
              <HlInput v-model="filters[field.key]" :inputmode="field.key === 'maxPrice' ? 'decimal' : 'numeric'"
                :placeholder="t('share.poster.any')" />
            </label>
          </div>
          <div class="wb-field">
            <label class="wb-label">{{ t('share.poster.lowType') }}</label>
            <HlSelect v-model="filters.flag" :options="[
              { value: '', label: t('share.poster.any') },
              { value: 'hl', label: t('share.poster.historicalLow') },
              { value: 'new', label: t('share.poster.newLow') },
              { value: 'flat', label: t('share.poster.flatLow') },
            ]" />
          </div>
          <HlSwitch v-model="discountsOnly" :label="t('share.poster.onlyDiscounted')" />
          <HlSwitch v-if="region" v-model="filters.onlyLowest" :label="t('share.poster.onlyLowest')" />
          <HlSwitch v-model="filters.onlyFamilySharing" :label="t('share.poster.onlyFamilySharing')" />
          <HlSwitch v-model="filters.onlyTradingCards" :label="t('share.poster.onlyTradingCards')" />
          <HlSwitch v-model="filters.onlyGift" :label="t('share.poster.onlyGift')" />
          <div class="wb-field">
            <label class="wb-label">{{ t('share.poster.fieldLimit') }}</label>
            <HlInput v-model="limitInput" inputmode="numeric" :aria-label="t('share.poster.fieldLimit')" />
            <div class="wb-presets wb-limit-presets">
              <HlChip v-for="n in limitPresets" :key="n" shape="soft" :on="fetchLimit === n"
                @click="limitInput = String(n)">{{ n }}</HlChip>
            </div>
          </div>
        </template>
        <template v-else>
          <label class="wb-field">
            <span class="wb-label">{{ t('share.poster.fieldTitle') }}</span>
            <HlInput v-model="customTitle" :placeholder="t('share.poster.titlePlaceholder', { title: effectiveTitle })" />
          </label>
          <div class="wb-field">
            <label class="wb-label">{{ t('share.poster.layout') }}</label>
            <HlSegmented v-model="layout" :options="[
              { value: 'full', label: t('share.poster.full') },
              { value: 'compact', label: t('share.poster.compact') },
            ]" />
          </div>
          <div class="wb-field">
            <label class="wb-label">{{ t('share.poster.fieldPageSize') }}</label>
            <HlInput
              v-model="perPageInput"
              inputmode="numeric"
              :aria-label="t('share.poster.fieldPageSize')"
              :placeholder="t('share.poster.pageSizePlaceholder')"
            />
            <div class="wb-presets">
              <HlChip
                v-for="p in pageSizePresets"
                :key="p"
                shape="soft"
                :on="perPage === p"
                @click="perPageInput = String(p)"
              >
                {{ p === 0 ? t('share.poster.pagePresetSingle') : t('share.poster.pagePresetN', { n: p }) }}
              </HlChip>
            </div>
          </div>
          <div class="wb-field wb-field--full">
            <label class="wb-label">{{ t('share.poster.fieldTheme') }}</label>
            <HlSelect v-model="theme" :options="themeOptions" />
          </div>
          <div v-if="!compact" class="wb-field">
            <label class="wb-label">{{ t('share.poster.fieldHighlightRegion') }}</label>
            <HlSelect v-model="highlightRegion" :options="highlightRegionOptions" />
          </div>
          <div class="wb-field wb-field--full">
            <label class="wb-label">{{ t('share.poster.fieldAuthor') }}</label>
            <HlInput
              v-model="author"
              type="text"
              :placeholder="t('share.poster.authorPlaceholder')"
            />
          </div>
        </template>
        <label v-if="manualOnly || panel === 'filters'" class="wb-field">
          <span class="wb-label">{{ t('share.poster.fieldSearch') }}</span>
          <HlInput v-model="queueKeyword" :placeholder="t('share.poster.filterPlaceholder')" />
        </label>
      </div>

      <div v-if="!manualOnly && !searchTerm" class="wb-sidebar__actions">
        <HlButton
          art="outline"
          tone="blue"
          size="sm"
          :loading="loadingQueue"
          :disabled="loadingQueue || !!inputError"
          @click="loadQueue(true)"
        >
          {{ loadingQueue ? queueProgress : t('share.poster.loadQueue') }}
        </HlButton>
        <HlButton
          v-if="changedQueue && !loadingQueue"
          variant="text"
          size="sm"
          @click="resetQueue"
        >
          {{ t('share.poster.resetQueue') }}
        </HlButton>
      </div>
    </aside>
    <GroupShareDialog
      v-model="shareGroupOpen"
      :appids="draft.appids"
      :default-group-name="shareDefaultName"
      :default-sharer-name="author"
    />
  </div>
</template>

<style scoped>
.wb-layout {
  display: grid;
  grid-template-columns: minmax(0, 1fr) 288px;
  gap: 16px;
  align-items: start;
}
.wb-stage {
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 10px;
}
.wb-stage-sticky {
  position: sticky;
  top: 0;
  z-index: 12;
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 4px 0 6px;
  background: var(--bg-base);
}
.wb-stage-bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  flex-wrap: wrap;
  padding: 10px 12px;
  border-radius: var(--radius);
  background: var(--bg-card);
  border: 1px solid var(--row-border);
}
.wb-page-tabs,
.wb-export-btns {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}
.wb-hint {
  font-size: 12px;
  color: var(--text-muted);
}
.wb-autosave {
  font-size: 11.5px;
  color: var(--text-dim);
  margin-left: 4px;
  white-space: nowrap;
}
.wb-batch-bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  flex-wrap: wrap;
  padding: 8px 12px;
  border-radius: var(--radius);
  background: var(--bg-card);
  border: 1px solid var(--row-border);
}
.wb-batch-bar__left,
.wb-batch-bar__right {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
}
.wb-batch-hint {
  font-size: 12px;
  font-weight: 600;
  color: var(--text-secondary);
}
.wb-presets {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
  margin-top: 2px;
}
.wb-canvas-scroll {
  overflow-x: auto;
  padding: 14px;
  border-radius: var(--radius);
  background: var(--surface-panel);
  border: 1px solid var(--row-border);
}

/* 与导出 PNG 1:1 同构的交互式海报画布 */
.poster-sheet {
  --ps-card: rgb(255, 255, 255);
  --ps-zebra: #f8fafc;
  --ps-head: #f8fafc;
  --ps-border: #e2e8f0;
  --ps-title: #0f172a;
  --ps-text: #1e293b;
  --ps-muted: #64748b;
  --ps-price-accent: #0369a1;
  --ps-good: #15803d;
  --ps-good-bg: #dcfce7;
  --ps-warn: #b45309;
  --ps-bad: #b91c1c;
  --ps-gift-fg: #0f766e;
  --ps-gift-bg: #ccfbf1;
  --ps-family-bg: #7c3aed;
  --ps-family-border: #6d28d9;
  --ps-card-bg: #0284c7;
  --ps-card-border: #0369a1;
  --ps-sel-bg: rgba(37, 99, 235, 0.08);
  --ps-check-accent: #2563eb;
  --ps-badge-bg: #e2e8f0;
  --ps-badge-fg: #475569;
  --ps-fb-bg: #dbeafe;
  --ps-fb-fg: #1d4ed8;
  min-width: 940px;
  border-radius: 12px;
  background: var(--ps-card);
  border: 1px solid var(--ps-border);
  color: var(--ps-text);
  overflow: hidden;
  box-shadow: 0 8px 24px rgba(0, 0, 0, 0.14);
}
.poster-sheet.is-compact {
  min-width: 640px;
}
.poster-sheet.is-dark {
  --ps-card: #131f2e;
  --ps-zebra: #172536;
  --ps-head: #182738;
  --ps-border: #24364d;
  --ps-title: #f1f5f9;
  --ps-text: #dbe7f3;
  --ps-muted: #8da2bc;
  --ps-price-accent: #38bdf8;
  --ps-good: #4ade80;
  --ps-good-bg: rgba(34, 197, 94, 0.16);
  --ps-warn: #fbbf24;
  --ps-bad: #f87171;
  --ps-gift-fg: #2dd4bf;
  --ps-gift-bg: rgba(20, 184, 166, 0.18);
  --ps-family-bg: rgba(155, 89, 182, 0.24);
  --ps-family-border: rgba(192, 132, 252, 0.42);
  --ps-card-bg: rgba(56, 189, 248, 0.2);
  --ps-card-border: rgba(56, 189, 248, 0.4);
  --ps-sel-bg: rgba(56, 189, 248, 0.14);
  --ps-check-accent: #0284c7;
  --ps-badge-bg: #1e3046;
  --ps-badge-fg: #94a3b8;
  --ps-fb-bg: #1e3a5f;
  --ps-fb-fg: #7dd3fc;
}

.poster-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
  padding: 18px 20px 14px;
}
.poster-head__left {
  min-width: 0;
}
.poster-title {
  font-size: 20px;
  font-weight: 700;
  color: var(--ps-title);
  line-height: 1.3;
}
.poster-sub {
  margin-top: 5px;
  font-size: 12px;
  color: var(--ps-muted);
}
.poster-brand {
  display: inline-flex;
  align-items: center;
  gap: 9px;
  flex-shrink: 0;
}
.poster-brand__logo {
  width: 34px;
  height: 34px;
  border-radius: 7px;
  object-fit: contain;
}
.poster-brand__name {
  font-size: 19px;
  font-weight: 700;
  color: var(--ps-title);
}

.poster-table-wrap {
  width: 100%;
}
.poster-table {
  width: 100%;
  table-layout: fixed;
  border-collapse: collapse;
  font-size: 12.5px;
}
.poster-table th,
.poster-table td {
  padding: 8px 6px;
  border-top: 1px solid var(--ps-border);
  text-align: left;
  vertical-align: middle;
}
.poster-table th:first-child,
.poster-table td:first-child {
  padding-left: 14px;
}
.poster-table th:last-child,
.poster-table td:last-child {
  padding-right: 14px;
}
.poster-table th {
  background: var(--ps-head);
  color: var(--ps-muted);
  font-size: 11.5px;
  font-weight: 600;
  white-space: nowrap;
}
.poster-table .is-num {
  text-align: right;
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
}
.poster-table .is-center {
  text-align: center;
  white-space: nowrap;
}
.poster-table th:is(.is-center, .is-num) {
  white-space: normal;
}
.poster-row:nth-child(even) {
  background: var(--ps-zebra);
}
.poster-row.is-selected {
  background: var(--ps-sel-bg);
}
.poster-col-check {
  width: 28px;
  text-align: center;
  padding-right: 2px;
}
.poster-chk {
  cursor: pointer;
  accent-color: var(--ps-check-accent);
}
.poster-col-badges {
  width: 52px;
}
.poster-badges {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 4px;
}
.poster-badge {
  width: 20px;
  height: 20px;
  border-radius: 5px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  box-sizing: border-box;
}
.poster-badge img {
  width: 14px;
  height: 14px;
  object-fit: contain;
  display: block;
}
.poster-badge--family {
  background: var(--ps-family-bg);
  border: 1px solid var(--ps-family-border);
}
.poster-badge--card {
  background: var(--ps-card-bg);
  border: 1px solid var(--ps-card-border);
}
.poster-rating {
  font-weight: 700;
  font-size: 12.5px;
}
.poster-rating.is-high {
  color: var(--ps-good);
}
.poster-rating.is-mid {
  color: var(--ps-warn);
}
.poster-rating.is-low {
  color: var(--ps-bad);
}
.poster-subnum {
  font-size: 10px;
  color: var(--ps-muted);
  line-height: 1.25;
}
.poster-rank {
  color: var(--ps-muted);
  font-weight: 600;
}
.poster-game {
  display: flex;
  align-items: center;
  gap: 10px;
  min-width: 0;
}
.poster-cover,
.poster-cover-fallback {
  width: 64px;
  height: 30px;
  border-radius: 4px;
  flex-shrink: 0;
}
.poster-cover {
  object-fit: cover;
  display: block;
}
.poster-cover-fallback {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  background: var(--ps-fb-bg);
  color: var(--ps-fb-fg);
  font-weight: 700;
  font-size: 13px;
}
.poster-game__text {
  min-width: 0;
  flex: 1;
}
.poster-game__line {
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
}
.poster-game__name {
  font-weight: 600;
  color: var(--ps-title);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.poster-promo {
  flex-shrink: 0;
  padding: 1px 6px;
  border-radius: 4px;
  font-size: 10px;
  font-weight: 700;
  background: linear-gradient(135deg, var(--ps-promo1-from), var(--ps-promo1-to));
  color: var(--ps-promo1-fg);
}
.poster-promo--t2,
.poster-promo--t4 {
  background: linear-gradient(135deg, var(--ps-promo2-from), var(--ps-promo2-to));
  color: var(--ps-promo2-fg);
}
.poster-promo--t3 {
  background: linear-gradient(135deg, var(--ps-promo3-from), var(--ps-promo3-to));
  color: var(--ps-promo3-fg);
}
.poster-game__en {
  font-size: 11px;
  color: var(--ps-muted);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.poster-cn {
  color: var(--ps-title);
  font-weight: 700;
}
.poster-target {
  color: var(--ps-price-accent);
  font-weight: 700;
}
.poster-lowest {
  display: inline-block;
  padding: 2px 8px;
  border-radius: 999px;
  font-size: 11px;
  font-weight: 600;
  white-space: nowrap;
}
.poster-lowest.is-yes {
  background: var(--ps-good-bg);
  color: var(--ps-good);
}
.poster-lowest.is-no {
  background: var(--ps-badge-bg);
  color: var(--ps-badge-fg);
}
.poster-good {
  color: var(--ps-good);
  font-weight: 700;
}
.poster-save {
  font-size: 10px;
  color: var(--ps-muted);
}
.poster-gift-cell {
  position: relative;
}
.poster-gift-yes {
  display: inline-block;
  min-width: 24px;
  padding: 2px 7px;
  border-radius: 999px;
  font-size: 11px;
  font-weight: 700;
  background: var(--ps-gift-bg);
  color: var(--ps-gift-fg);
}
.poster-gift-no {
  color: var(--ps-muted);
}
.poster-row-ops {
  position: absolute;
  right: 8px;
  top: 50%;
  transform: translateY(-50%);
  display: inline-flex;
  gap: 3px;
  padding: 3px 4px;
  border-radius: 6px;
  background: var(--ps-card);
  border: 1px solid var(--ps-border);
  box-shadow: 0 4px 12px rgba(0, 0, 0, 0.16);
  opacity: 0;
  pointer-events: none;
  transition: opacity 0.14s;
}
.poster-row:hover .poster-row-ops,
.poster-row:focus-within .poster-row-ops {
  opacity: 1;
  pointer-events: auto;
}
.poster-op {
  width: 22px;
  height: 22px;
  border-radius: 4px;
  border: 1px solid var(--ps-border);
  background: var(--ps-head);
  color: var(--ps-title);
  cursor: pointer;
  font-size: 11px;
  line-height: 1;
  padding: 0;
}
.poster-op:disabled {
  opacity: 0.35;
  cursor: default;
}
.poster-op.is-del:hover {
  border-color: var(--danger);
  color: var(--danger);
}

.poster-foot {
  display: flex;
  flex-direction: column;
  gap: 5px;
  padding: 11px 20px;
  border-top: 1px solid var(--ps-border);
  font-size: 11px;
  color: var(--ps-muted);
}
.poster-foot__legend {
  line-height: 1.4;
}
.poster-foot__meta {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
}

/* 右侧参数面板：固定停靠在右侧栏，长图滚动时始终可见 */
.wb-sidebar {
  position: sticky;
  top: 12px;
  max-height: calc(100vh - 144px);
  min-width: 0;
  padding: 16px;
  display: flex;
  flex-direction: column;
  gap: 14px;
}
.wb-search {
  flex-shrink: 0;
  min-width: 0;
}
.wb-sidebar__title {
  display: flex;
  align-items: center;
  justify-content: space-between;
  min-height: 28px;
  font-size: 14px;
  font-weight: 700;
  color: var(--text-primary);
}
.wb-sidebar__name {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.wb-sidebar__title :deep(.hl-popconfirm) {
  inset: calc(100% + 6px) 0 auto auto;
  font-weight: 400;
}
.wb-sidebar__title :deep(.hl-popconfirm:not(.is-show)) {
  opacity: 0;
  pointer-events: none;
}
.wb-form-grid {
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  overflow-y: auto;
  padding: 2px 6px 2px 2px;
  gap: 12px;
}
.wb-sidebar :deep(.hl-segmented__item) {
  flex: 1;
}
.wb-pair,
.wb-templates {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 10px;
}
.wb-templates {
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 6px;
}
.wb-templates :deep(.hl-chip) {
  padding: 6px 2px;
  justify-content: center;
  white-space: normal;
}
.wb-error {
  color: var(--danger);
  font-size: 12px;
}
.wb-field {
  display: flex;
  flex-direction: column;
  gap: 5px;
  min-width: 0;
}
.wb-field :deep(.hl-select-wrap),
.wb-field :deep(.hl-input-wrap),
.wb-field :deep(input) {
  width: 100%;
  min-width: 0;
}
.wb-search:focus-within,
.wb-field :deep(.hl-input-wrap:focus-within) {
  box-shadow: 0 0 0 1px var(--accent) inset;
}
.wb-pair .wb-presets,
.wb-limit-presets {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
}
.wb-pair .wb-presets :deep(.hl-chip),
.wb-limit-presets :deep(.hl-chip) {
  padding-inline: 2px;
  justify-content: center;
}
.wb-field--full {
  grid-column: 1 / -1;
}
.wb-label {
  font-size: 11.5px;
  font-weight: 600;
  color: var(--text-muted);
}
.wb-sidebar__actions {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
  padding-top: 6px;
  border-top: 1px solid var(--row-border);
}

@media (max-width: 860px) {
  .wb-layout {
    grid-template-columns: 1fr;
  }
  .wb-sidebar {
    grid-row: 1;
    position: static;
    max-height: none;
    overflow-y: visible;
  }
}
</style>
