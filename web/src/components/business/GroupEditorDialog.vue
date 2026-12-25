<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'

import {
  gamesApi,
  watchPoolApi,
  type GameListItem,
  type GameTagItem,
  type PoolGroupDetail,
  type PoolGroupDraftQuery,
  type PoolGroupDraftResult,
  type PoolGroupSummary,
} from '@/api/client'
import { parseFavoritesRefs } from '@/lib/appidRefs'
import { chunkIds } from '@/lib/catalogBatches'
import { useGameMatches } from '@/composables/useGameMatches'
import { errorText } from '@/lib/errorText'
import { useI18n, type MessageKey } from '@/locales'
import {
  HlButton,
  HlCheckbox,
  HlChip,
  HlDialog,
  HlEmpty,
  HlIcon,
  HlImg,
  HlInput,
  HlPagination,
  HlPopconfirm,
  HlSelect,
  HlSpinner,
  HlTabs,
  HlTextarea,
  message,
  type HlSelectOption,
  type HlTabItem,
} from '@/components/ui'

const props = defineProps<{
  group: PoolGroupSummary | null
}>()

const open = defineModel<boolean>({ default: false })
const emit = defineEmits<{
  changed: []
  openWorkbench: [group: PoolGroupSummary]
  share: [group: PoolGroupSummary]
}>()

const { t } = useI18n()

type EditorTab = 'list' | 'pick' | 'import' | 'draft'

const tab = ref<EditorTab>('list')
const loading = ref(false)
const detail = ref<PoolGroupDetail | null>(null)
const groupKey = computed(() => props.group?.id || '')
const groupGames = computed(() => detail.value?.games ?? [])
const groupAppidSet = computed(() => new Set(groupGames.value.map((g) => g.appid)))

const tabItems = computed<HlTabItem[]>(() => [
  { key: 'list', label: `${t('pool.groupEditor.tabList')} · ${detail.value?.count ?? 0}` },
  { key: 'pick', label: t('pool.groupEditor.tabPick') },
  { key: 'import', label: t('pool.groupEditor.tabImport') },
  { key: 'draft', label: t('pool.groupEditor.tabDraft') },
])

async function loadDetail(showError = true) {
  const id = props.group?.id
  if (!id) return
  loading.value = true
  try {
    detail.value = await watchPoolApi.group(id)
  } catch (e) {
    detail.value = null
    if (showError) message.error(errorText(e))
  } finally {
    loading.value = false
  }
}

async function afterMutated() {
  await loadDetail()
  emit('changed')
}

// ─── 游戏分类标签 ───
const tags = ref<GameTagItem[]>([])
let tagsLoaded = false
let tagsPromise: Promise<void> | null = null

async function ensureTags() {
  if (tagsLoaded) return
  if (!tagsPromise) {
    tagsPromise = gamesApi
      .tags()
      .then((res) => {
        tags.value = res.items
        tagsLoaded = true
      })
      .finally(() => {
        tagsPromise = null
      })
  }
  await tagsPromise
}

// ─── 清单管理 ───
const LIST_PAGE_SIZE = 48
const listSearch = ref('')
const listMatches = useGameMatches(listSearch)
const listPage = ref(1)
const selected = ref<Set<number>>(new Set())
const removing = ref(false)
const clearing = ref(false)

const listFiltered = computed(() => {
  const q = listSearch.value.trim().toLowerCase()
  if (!q) return groupGames.value
  return groupGames.value.filter(
    (g) =>
      listMatches.value.has(g.appid) ||
      (g.name || '').toLowerCase().includes(q) ||
      (g.nameEn || '').toLowerCase().includes(q) ||
      String(g.appid).includes(q),
  )
})
const pagedList = computed(() =>
  listFiltered.value.slice((listPage.value - 1) * LIST_PAGE_SIZE, listPage.value * LIST_PAGE_SIZE),
)
const pageSelectedCount = computed(
  () => pagedList.value.filter((g) => selected.value.has(g.appid)).length,
)
const allPageSelected = computed(
  () => pagedList.value.length > 0 && pageSelectedCount.value === pagedList.value.length,
)

watch([listSearch, detail], () => {
  listPage.value = 1
})
watch(groupGames, (list) => {
  const valid = new Set(list.map((g) => g.appid))
  const next = new Set([...selected.value].filter((id) => valid.has(id)))
  if (next.size !== selected.value.size) selected.value = next
})

function toggleSelect(appid: number) {
  const next = new Set(selected.value)
  if (next.has(appid)) next.delete(appid)
  else next.add(appid)
  selected.value = next
}

function toggleSelectPage() {
  const next = new Set(selected.value)
  if (allPageSelected.value) {
    for (const g of pagedList.value) next.delete(g.appid)
  } else {
    for (const g of pagedList.value) next.add(g.appid)
  }
  selected.value = next
}

async function removeSelected() {
  const ids = [...selected.value]
  if (!ids.length || removing.value) return
  removing.value = true
  try {
    let removed = 0
    for (const batch of chunkIds(ids, 500)) {
      const r = await watchPoolApi.removeGroupItems(groupKey.value, batch)
      removed += r.removed
    }
    message.success(t('pool.groupEditor.removed', { n: removed }))
    selected.value = new Set()
    await afterMutated()
  } catch (e) {
    message.error(errorText(e))
  } finally {
    removing.value = false
  }
}

async function removeOne(appid: number) {
  if (removing.value) return
  removing.value = true
  try {
    await watchPoolApi.removeGroupItems(groupKey.value, [appid])
    message.success(t('pool.groupEditor.removed', { n: 1 }))
    await afterMutated()
  } catch (e) {
    message.error(errorText(e))
  } finally {
    removing.value = false
  }
}

async function clearAll() {
  if (clearing.value) return
  clearing.value = true
  try {
    await watchPoolApi.clearGroupItems(groupKey.value)
    message.success(t('pool.groupEditor.cleared'))
    selected.value = new Set()
    await afterMutated()
  } catch (e) {
    message.error(errorText(e))
  } finally {
    clearing.value = false
  }
}

// ─── 挑选添加 ───
const pickQuery = ref('')
const pickTag = ref<string>('')
const pickSort = ref<string>('smart')
const pickOnlyDiscounted = ref(false)
const pickItems = ref<GameListItem[]>([])
const pickLoading = ref(false)
const pickLoadingMore = ref(false)
const pickHasMore = ref(false)
const pickCursor = ref<string | null>(null)
const pickSelected = ref<Set<number>>(new Set())
const addingPick = ref(false)
let pickTimer: ReturnType<typeof setTimeout> | null = null
let pickSeq = 0

const pickTagOptions = computed<HlSelectOption[]>(() => [
  { value: '', label: t('pool.groupEditor.pickTag') },
  ...tags.value.map((tag) => ({
    value: String(tag.tagid),
    label: tag.nameZh || tag.nameEn || String(tag.tagid),
  })),
])
const pickSortOptions = computed<HlSelectOption[]>(() => [
  { value: 'smart', label: t('pool.groupEditor.pickSortSmart') },
  { value: 'reviews', label: t('pool.groupEditor.pickSortReviews') },
  { value: 'discount', label: t('pool.groupEditor.pickSortDiscount') },
  { value: 'price', label: t('pool.groupEditor.pickSortPrice') },
])

async function loadPick(reset: boolean) {
  if (!groupKey.value) return
  const seq = ++pickSeq
  if (reset) pickLoading.value = true
  else pickLoadingMore.value = true
  try {
    const res = await gamesApi.list({
      q: pickQuery.value.trim() || undefined,
      tag: pickTag.value ? Number(pickTag.value) : undefined,
      onlyDiscounted: pickOnlyDiscounted.value || undefined,
      sort: pickSort.value,
      limit: 40,
      after: reset ? undefined : pickCursor.value || undefined,
      excludeDlc: true,
    })
    if (seq !== pickSeq) return
    if (reset) {
      pickItems.value = res.items
      pickSelected.value = new Set()
    } else {
      const seen = new Set(pickItems.value.map((g) => g.appid))
      pickItems.value = [...pickItems.value, ...res.items.filter((g) => !seen.has(g.appid))]
    }
    pickCursor.value = res.nextCursor
    pickHasMore.value = res.hasMore
  } catch (e) {
    if (seq === pickSeq && reset) pickItems.value = []
    message.error(errorText(e))
  } finally {
    if (seq === pickSeq) {
      pickLoading.value = false
      pickLoadingMore.value = false
    }
  }
}

watch([pickQuery, pickTag, pickSort, pickOnlyDiscounted], () => {
  if (!open.value || tab.value !== 'pick') return
  if (pickTimer) clearTimeout(pickTimer)
  pickTimer = setTimeout(() => {
    pickTimer = null
    void loadPick(true)
  }, 300)
})

function togglePickItem(g: GameListItem) {
  if (groupAppidSet.value.has(g.appid)) return
  const next = new Set(pickSelected.value)
  if (next.has(g.appid)) next.delete(g.appid)
  else next.add(g.appid)
  pickSelected.value = next
}

async function addPicked() {
  const ids = [...pickSelected.value]
  if (!ids.length || addingPick.value) return
  addingPick.value = true
  try {
    let added = 0
    let exists = 0
    for (const batch of chunkIds(ids, 500)) {
      const r = await watchPoolApi.addGroupItems(groupKey.value, batch)
      added += r.added
      exists += r.exists
    }
    message.success(t('pool.groupEditor.addDone', { added, exists }))
    pickSelected.value = new Set()
    await afterMutated()
  } catch (e) {
    message.error(errorText(e))
  } finally {
    addingPick.value = false
  }
}

// ─── 批量导入 ───
const importText = ref('')
const importingGroup = ref(false)
const fillingFollows = ref(false)
const importPreview = computed(() => parseFavoritesRefs(importText.value))

async function fillFromFollows() {
  if (fillingFollows.value) return
  fillingFollows.value = true
  try {
    const res = await watchPoolApi.appids()
    importText.value = res.appids.join('\n')
    message.success(t('pool.groupEditor.importFillDone', { n: res.appids.length }))
  } catch (e) {
    message.error(errorText(e))
  } finally {
    fillingFollows.value = false
  }
}

async function submitImport() {
  const { appids, invalid } = importPreview.value
  if (!appids.length) {
    message.warning(t('pool.groupEditor.importEmpty'))
    return
  }
  if (importingGroup.value) return
  importingGroup.value = true
  try {
    let added = 0
    let exists = 0
    let invalidCount = invalid.length
    for (const batch of chunkIds(appids, 500)) {
      const r = await watchPoolApi.addGroupItems(groupKey.value, batch)
      added += r.added
      exists += r.exists
      invalidCount += r.invalid
    }
    message.success(
      t('pool.groupEditor.importResult', { added, exists, invalid: invalidCount }),
    )
    importText.value = ''
    await afterMutated()
  } catch (e) {
    message.error(errorText(e))
  } finally {
    importingGroup.value = false
  }
}

// ─── 生成底稿 ───
const DRAFT_PRESETS: { key: string; labelKey: MessageKey; descKey: MessageKey }[] = [
  { key: 'hot', labelKey: 'pool.groupEditor.preset.hot', descKey: 'pool.groupEditor.preset.hotDesc' },
  { key: 'deal', labelKey: 'pool.groupEditor.preset.deal', descKey: 'pool.groupEditor.preset.dealDesc' },
  { key: 'indie', labelKey: 'pool.groupEditor.preset.indie', descKey: 'pool.groupEditor.preset.indieDesc' },
  { key: 'acclaim', labelKey: 'pool.groupEditor.preset.acclaim', descKey: 'pool.groupEditor.preset.acclaimDesc' },
  { key: 'budget', labelKey: 'pool.groupEditor.preset.budget', descKey: 'pool.groupEditor.preset.budgetDesc' },
  { key: 'coop', labelKey: 'pool.groupEditor.preset.coop', descKey: 'pool.groupEditor.preset.coopDesc' },
]

const draftTags = ref<Set<number>>(new Set())
const draftTagMode = ref<'any' | 'all'>('any')
const draftOnlyDiscounted = ref(false)
const draftExcludeOwned = ref(false)
const draftMinDiscount = ref('')
const draftMinRating = ref('')
const draftMinReviews = ref('')
const draftMinPrice = ref('')
const draftMaxPrice = ref('')
const draftSort = ref<string>('smart')
const draftLimit = ref<number>(30)
const activePreset = ref('')
const draftLoading = ref(false)
const draftResult = ref<PoolGroupDraftResult | null>(null)
const draftSelected = ref<Set<number>>(new Set())
const draftAdding = ref(false)

const draftSortOptions = computed<HlSelectOption[]>(() => [
  { value: 'smart', label: t('pool.groupEditor.draftSortSmart') },
  { value: 'reviews', label: t('pool.groupEditor.draftSortReviews') },
  { value: 'discount', label: t('pool.groupEditor.draftSortDiscount') },
  { value: 'price', label: t('pool.groupEditor.draftSortPrice') },
  { value: 'rating', label: t('pool.groupEditor.draftSortRating') },
  { value: 'release', label: t('pool.groupEditor.draftSortRelease') },
])
const draftLimitOptions: HlSelectOption[] = [20, 30, 50, 100].map((n) => ({
  value: n,
  label: String(n),
}))

function presetTagIds(ids: number[]): number[] {
  return ids.filter((id) => tags.value.some((tag) => tag.tagid === id))
}

function buildPresetQuery(key: string): PoolGroupDraftQuery {
  const base: PoolGroupDraftQuery = { sort: 'smart', limit: draftLimit.value }
  switch (key) {
    case 'hot':
      return { ...base, minReviews: 10000, minRating: 80 }
    case 'deal':
      return {
        ...base,
        onlyDiscounted: true,
        minDiscount: 50,
        minRating: 80,
        minReviews: 500,
        sort: 'discount',
      }
    case 'indie':
      return {
        ...base,
        tags: presetTagIds([492]),
        minRating: 90,
        minReviews: 500,
        sort: 'rating',
      }
    case 'acclaim':
      return { ...base, minRating: 95, minReviews: 2000, sort: 'reviews' }
    case 'budget':
      return { ...base, maxPriceFen: 1500, minRating: 80, minReviews: 500, sort: 'price' }
    case 'coop':
      return {
        ...base,
        tags: presetTagIds([3859, 3843, 3841, 1685, 128, 7368]),
        tagMode: 'any',
        minRating: 80,
        minReviews: 500,
      }
  }
  return base
}

function optionalInt(raw: string, min = 0, max?: number): number | undefined {
  const s = raw.trim()
  if (!s) return undefined
  const n = Number(s)
  if (!Number.isFinite(n)) return undefined
  const v = Math.round(n)
  if (v < min || (max !== undefined && v > max)) return undefined
  return v
}

function yuanToFen(raw: string): number | undefined {
  const s = raw.trim()
  if (!s) return undefined
  const n = Number(s)
  if (!Number.isFinite(n) || n < 0) return undefined
  return Math.round(n * 100)
}

function buildCustomDraftQuery(): PoolGroupDraftQuery {
  const pickedTags = [...draftTags.value]
  return {
    tags: pickedTags.length ? pickedTags : undefined,
    tagMode: pickedTags.length > 1 ? draftTagMode.value : undefined,
    onlyDiscounted: draftOnlyDiscounted.value || undefined,
    minDiscount: optionalInt(draftMinDiscount.value, 0, 100),
    minRating: optionalInt(draftMinRating.value, 0, 100),
    minReviews: optionalInt(draftMinReviews.value),
    minPriceFen: yuanToFen(draftMinPrice.value),
    maxPriceFen: yuanToFen(draftMaxPrice.value),
    excludeOwned: draftExcludeOwned.value || undefined,
    sort: draftSort.value as PoolGroupDraftQuery['sort'],
    limit: draftLimit.value,
  }
}

function toggleDraftTag(tagid: number) {
  const next = new Set(draftTags.value)
  if (next.has(tagid)) next.delete(tagid)
  else next.add(tagid)
  draftTags.value = next
}

async function runDraft(query: PoolGroupDraftQuery, presetKey: string) {
  if (draftLoading.value) return
  activePreset.value = presetKey
  draftLoading.value = true
  try {
    const res = await watchPoolApi.draftGroup(query)
    draftResult.value = res
    draftSelected.value = new Set(
      res.items.filter((g) => !groupAppidSet.value.has(g.appid)).map((g) => g.appid),
    )
  } catch (e) {
    draftResult.value = null
    draftSelected.value = new Set()
    message.error(errorText(e))
  } finally {
    draftLoading.value = false
  }
}

async function applyPreset(key: string) {
  if (key === 'indie' || key === 'coop') {
    try {
      await ensureTags()
    } catch (e) {
      message.error(errorText(e))
      return
    }
  }
  const query = buildPresetQuery(key)
  if ((key === 'indie' || key === 'coop') && (!query.tags || query.tags.length === 0)) {
    message.warning(t('pool.groupEditor.draftNoTags'))
    return
  }
  await runDraft(query, key)
}

function runCustomDraft() {
  void runDraft(buildCustomDraftQuery(), '')
}

const draftSelectable = computed(() =>
  (draftResult.value?.items ?? []).filter((g) => !groupAppidSet.value.has(g.appid)),
)
const allDraftSelected = computed(
  () =>
    draftSelectable.value.length > 0 &&
    draftSelectable.value.every((g) => draftSelected.value.has(g.appid)),
)

function toggleDraftSelect(appid: number) {
  if (groupAppidSet.value.has(appid)) return
  const next = new Set(draftSelected.value)
  if (next.has(appid)) next.delete(appid)
  else next.add(appid)
  draftSelected.value = next
}

function toggleAllDraft() {
  draftSelected.value = allDraftSelected.value
    ? new Set()
    : new Set(draftSelectable.value.map((g) => g.appid))
}

async function addDraftSelected() {
  const ids = [...draftSelected.value]
  if (!ids.length || draftAdding.value) return
  draftAdding.value = true
  try {
    let added = 0
    for (const batch of chunkIds(ids, 500)) {
      const r = await watchPoolApi.addGroupItems(groupKey.value, batch)
      added += r.added
    }
    message.success(t('pool.groupEditor.draftAdded', { n: added }))
    draftSelected.value = new Set()
    await afterMutated()
  } catch (e) {
    message.error(errorText(e))
  } finally {
    draftAdding.value = false
  }
}

// ─── 展示辅助 ───
function formatYuan(fen?: number | null): string {
  if (fen === null || fen === undefined) return '—'
  const yuan = fen / 100
  return `¥${Number.isInteger(yuan) ? yuan : yuan.toFixed(2)}`
}

function formatCount(n: number): string {
  return Number(n || 0).toLocaleString('zh-CN')
}

function resetState() {
  tab.value = 'list'
  detail.value = null
  listSearch.value = ''
  listPage.value = 1
  selected.value = new Set()
  pickQuery.value = ''
  pickTag.value = ''
  pickSort.value = 'smart'
  pickOnlyDiscounted.value = false
  pickItems.value = []
  pickSelected.value = new Set()
  pickCursor.value = null
  pickHasMore.value = false
  importText.value = ''
  draftTags.value = new Set()
  draftTagMode.value = 'any'
  draftOnlyDiscounted.value = false
  draftExcludeOwned.value = false
  draftMinDiscount.value = ''
  draftMinRating.value = ''
  draftMinReviews.value = ''
  draftMinPrice.value = ''
  draftMaxPrice.value = ''
  draftSort.value = 'smart'
  draftLimit.value = 30
  activePreset.value = ''
  draftResult.value = null
  draftSelected.value = new Set()
}

watch(tab, (next) => {
  if (next === 'pick' && !pickItems.value.length && !pickLoading.value) {
    void loadPick(true)
  }
})

watch(
  [open, groupKey],
  ([isOpen, id]) => {
    if (!isOpen || !id) return
    resetState()
    void loadDetail()
    void ensureTags().catch((e) => message.error(errorText(e)))
  },
  { immediate: true },
)

onBeforeUnmount(() => {
  if (pickTimer) clearTimeout(pickTimer)
})
</script>

<template>
  <HlDialog
    v-model="open"
    :title="t('pool.groupEditor.title', { name: group?.name || '' })"
    :width="960"
  >
    <div class="ge">
      <HlTabs v-model="tab" :tabs="tabItems">
        <template #default="{ active }">
          <!-- 清单 -->
          <div v-if="active === 'list'" class="ge-pane">
            <div class="ge-toolbar">
              <HlInput
                v-model="listSearch"
                :placeholder="t('pool.groupEditor.listSearch')"
                prefix-icon="search"
                class="ge-search"
              />
              <HlCheckbox :model-value="allPageSelected" @update:model-value="toggleSelectPage">
                {{ allPageSelected ? t('pool.groupEditor.unselectPage') : t('pool.groupEditor.selectPage') }}
              </HlCheckbox>
              <span v-if="selected.size" class="ge-count">
                {{ t('pool.groupEditor.selected', { n: selected.size }) }}
              </span>
              <HlPopconfirm
                :text="t('pool.groupEditor.removeConfirm', { n: selected.size })"
                :confirm-label="t('common.confirm')"
                :cancel-label="t('common.cancel')"
                @confirm="removeSelected"
              >
                <HlButton size="sm" variant="danger" :disabled="!selected.size" :loading="removing">
                  <HlIcon name="delete" :size="13" />
                  {{ t('pool.groupEditor.removeSelected') }}
                </HlButton>
              </HlPopconfirm>
              <span class="ge-spacer" />
              <HlPopconfirm
                :text="t('pool.groupEditor.clearConfirm', { n: detail?.count || 0 })"
                :confirm-label="t('common.confirm')"
                :cancel-label="t('common.cancel')"
                @confirm="clearAll"
              >
                <HlButton size="sm" variant="text" :disabled="!groupGames.length" :loading="clearing">
                  {{ t('pool.groupEditor.clearAll') }}
                </HlButton>
              </HlPopconfirm>
            </div>
            <p class="ge-hint">{{ t('pool.groupEditor.listHint') }}</p>
            <div v-if="loading" class="ge-loading">
              <HlSpinner :size="24" />
            </div>
            <template v-else-if="listFiltered.length">
              <div class="ge-grid">
                <div
                  v-for="g in pagedList"
                  :key="g.appid"
                  class="ge-card"
                  :class="{ 'is-picked': selected.has(g.appid) }"
                  @click="toggleSelect(g.appid)"
                >
                  <span class="ge-card__cover">
                    <HlImg :src="g.headerImage" :alt="g.name" loading="lazy">
                      <template #fallback>
                        <span class="ge-card__fallback">🎮</span>
                      </template>
                    </HlImg>
                  </span>
                  <span class="ge-card__name">{{ g.name }}</span>
                  <span class="ge-card__foot">
                    <span class="ge-card__check" @click.stop>
                      <HlCheckbox
                        :model-value="selected.has(g.appid)"
                        @update:model-value="toggleSelect(g.appid)"
                      />
                    </span>
                    <span class="ge-card__appid">AppID {{ g.appid }}</span>
                    <button
                      type="button"
                      class="ge-card__remove"
                      :title="t('pool.groupEditor.removeOne')"
                      @click.stop="removeOne(g.appid)"
                    >
                      <HlIcon name="close" :size="12" />
                    </button>
                  </span>
                </div>
              </div>
              <HlPagination
                v-if="listFiltered.length > LIST_PAGE_SIZE"
                v-model="listPage"
                :total="listFiltered.length"
                :page-size="LIST_PAGE_SIZE"
              />
            </template>
            <HlEmpty
              v-else
              icon=""
              :text="groupGames.length ? t('pool.groupEditor.listNoMatch') : t('pool.groupEditor.listEmpty')"
            />
          </div>

          <!-- 挑选添加 -->
          <div v-else-if="active === 'pick'" class="ge-pane">
            <div class="ge-toolbar">
              <HlInput
                v-model="pickQuery"
                :placeholder="t('pool.groupEditor.pickSearch')"
                prefix-icon="search"
                class="ge-search"
              />
              <HlSelect v-model="pickTag" :options="pickTagOptions" class="ge-select" />
              <HlSelect v-model="pickSort" :options="pickSortOptions" class="ge-select ge-select--sm" />
              <label class="ge-check">
                <HlCheckbox v-model="pickOnlyDiscounted" />
                {{ t('pool.groupEditor.pickOnlyDiscounted') }}
              </label>
            </div>
            <div v-if="pickLoading" class="ge-loading">
              <HlSpinner :size="24" />
            </div>
            <template v-else-if="pickItems.length">
              <div class="ge-grid">
                <button
                  v-for="g in pickItems"
                  :key="g.appid"
                  type="button"
                  class="ge-card ge-card--pick"
                  :class="{
                    'is-picked': pickSelected.has(g.appid),
                    'is-disabled': groupAppidSet.has(g.appid),
                  }"
                  :disabled="groupAppidSet.has(g.appid)"
                  @click="togglePickItem(g)"
                >
                  <span class="ge-card__cover">
                    <HlImg :src="g.headerImage" :alt="g.name" loading="lazy">
                      <template #fallback>
                        <span class="ge-card__fallback">🎮</span>
                      </template>
                    </HlImg>
                    <span v-if="pickSelected.has(g.appid)" class="ge-card__tick">
                      <HlIcon name="check" :size="12" />
                    </span>
                    <span v-if="groupAppidSet.has(g.appid)" class="ge-card__badge">
                      {{ t('pool.groupEditor.alreadyIn') }}
                    </span>
                  </span>
                  <span class="ge-card__name">{{ g.name }}</span>
                  <span class="ge-card__meta">
                    {{ formatYuan(g.basePriceFen) }}<template v-if="g.discount > 0"> · -{{ g.discount }}%</template><template v-if="g.positiveRate != null"> · {{ Math.round(g.positiveRate) }}%</template>
                  </span>
                </button>
              </div>
              <div v-if="pickHasMore" class="ge-more">
                <HlButton size="sm" :loading="pickLoadingMore" @click="loadPick(false)">
                  {{ t('pool.groupEditor.pickLoadMore') }}
                </HlButton>
              </div>
            </template>
            <HlEmpty v-else icon="" :text="t('pool.groupEditor.pickNoMatch')" />
            <div class="ge-actionbar">
              <span class="ge-count">{{ t('pool.groupEditor.selected', { n: pickSelected.size }) }}</span>
              <HlButton
                variant="primary"
                size="sm"
                :disabled="!pickSelected.size"
                :loading="addingPick"
                @click="addPicked"
              >
                {{ t('pool.groupEditor.addSelected', { n: pickSelected.size }) }}
              </HlButton>
            </div>
          </div>

          <!-- 批量导入 -->
          <div v-else-if="active === 'import'" class="ge-pane">
            <p class="ge-hint">{{ t('pool.groupEditor.importHint') }}</p>
            <HlTextarea
              v-model="importText"
              :rows="9"
              :placeholder="t('pool.groupEditor.importPlaceholder')"
            />
            <div class="ge-toolbar ge-toolbar--between">
              <div class="ge-inline">
                <HlButton size="sm" :loading="fillingFollows" @click="fillFromFollows">
                  <HlIcon v-if="!fillingFollows" name="download" :size="13" />
                  {{ t('pool.groupEditor.importFromFollows') }}
                </HlButton>
                <span v-if="importPreview.appids.length || importPreview.invalid.length" class="ge-count">
                  {{ t('crawl.import.detected', { n: importPreview.appids.length }) }}<template v-if="importPreview.invalid.length"> · {{ t('crawl.import.detectedInvalid', { n: importPreview.invalid.length }) }}</template>
                </span>
              </div>
              <HlButton
                variant="primary"
                size="sm"
                :disabled="!importPreview.appids.length"
                :loading="importingGroup"
                @click="submitImport"
              >
                {{ t('pool.groupEditor.importSubmit') }}
              </HlButton>
            </div>
          </div>

          <!-- 生成底稿 -->
          <div v-else-if="active === 'draft'" class="ge-pane">
            <p class="ge-hint">{{ t('pool.groupEditor.draftIntro') }}</p>
            <div class="ge-section-title">{{ t('pool.groupEditor.draftPresets') }}</div>
            <div class="ge-presets">
              <button
                v-for="p in DRAFT_PRESETS"
                :key="p.key"
                type="button"
                class="ge-preset"
                :class="{ 'is-on': activePreset === p.key }"
                :disabled="draftLoading"
                @click="applyPreset(p.key)"
              >
                <span class="ge-preset__name">{{ t(p.labelKey) }}</span>
                <span class="ge-preset__desc">{{ t(p.descKey) }}</span>
              </button>
            </div>

            <div class="ge-section-title">{{ t('pool.groupEditor.draftCustom') }}</div>
            <div class="ge-form">
              <div class="ge-form__row">
                <span class="ge-form__label">{{ t('pool.groupEditor.draftLimit') }}</span>
                <HlSelect v-model="draftLimit" :options="draftLimitOptions" class="ge-select ge-select--xs" />
                <span class="ge-form__label">{{ t('pool.groupEditor.draftSort') }}</span>
                <HlSelect v-model="draftSort" :options="draftSortOptions" class="ge-select" />
                <label class="ge-check">
                  <HlCheckbox v-model="draftOnlyDiscounted" />
                  {{ t('pool.groupEditor.draftOnlyDiscounted') }}
                </label>
                <label class="ge-check">
                  <HlCheckbox v-model="draftExcludeOwned" />
                  {{ t('pool.groupEditor.draftExcludeOwned') }}
                </label>
              </div>
              <div class="ge-form__row">
                <span class="ge-form__label">{{ t('pool.groupEditor.draftMinDiscount') }}</span>
                <HlInput v-model="draftMinDiscount" type="number" inputmode="numeric" class="ge-num" placeholder="0" />
                <span class="ge-form__label">{{ t('pool.groupEditor.draftMinRating') }}</span>
                <HlInput v-model="draftMinRating" type="number" inputmode="numeric" class="ge-num" placeholder="0" />
                <span class="ge-form__label">{{ t('pool.groupEditor.draftMinReviews') }}</span>
                <HlInput v-model="draftMinReviews" type="number" inputmode="numeric" class="ge-num" placeholder="0" />
                <span class="ge-form__label">{{ t('pool.groupEditor.draftPriceRange') }}</span>
                <HlInput v-model="draftMinPrice" type="number" inputmode="decimal" class="ge-num" placeholder="0" />
                <span class="ge-form__sep">—</span>
                <HlInput v-model="draftMaxPrice" type="number" inputmode="decimal" class="ge-num" placeholder="∞" />
              </div>
              <div class="ge-form__tags">
                <div class="ge-form__tags-head">
                  <span class="ge-form__label">{{ t('pool.groupEditor.draftTags') }}</span>
                  <template v-if="draftTags.size > 1">
                    <HlChip shape="soft" :on="draftTagMode === 'any'" @click="draftTagMode = 'any'">
                      {{ t('pool.groupEditor.draftTagModeAny') }}
                    </HlChip>
                    <HlChip shape="soft" :on="draftTagMode === 'all'" @click="draftTagMode = 'all'">
                      {{ t('pool.groupEditor.draftTagModeAll') }}
                    </HlChip>
                  </template>
                </div>
                <div class="ge-tag-cloud">
                  <HlChip
                    v-for="tag in tags"
                    :key="tag.tagid"
                    shape="soft"
                    :on="draftTags.has(tag.tagid)"
                    @click="toggleDraftTag(tag.tagid)"
                  >
                    {{ tag.nameZh || tag.nameEn || tag.tagid }}
                  </HlChip>
                </div>
              </div>
              <div class="ge-form__actions">
                <HlButton variant="primary" size="sm" :loading="draftLoading" @click="runCustomDraft">
                  <HlIcon v-if="!draftLoading" name="zap" :size="14" />
                  {{ t('pool.groupEditor.draftGenerate') }}
                </HlButton>
              </div>
            </div>

            <div v-if="draftResult" class="ge-draft-result">
              <div class="ge-draft-head">
                <span class="ge-count">
                  {{ t('pool.groupEditor.draftResult', { total: draftResult.total, shown: draftResult.items.length }) }}
                </span>
                <div v-if="draftSelectable.length" class="ge-inline">
                  <HlCheckbox :model-value="allDraftSelected" @update:model-value="toggleAllDraft">
                    {{ allDraftSelected ? t('pool.groupEditor.draftDeselectAll') : t('pool.groupEditor.draftSelectAll') }}
                  </HlCheckbox>
                  <HlButton
                    variant="primary"
                    size="sm"
                    :disabled="!draftSelected.size"
                    :loading="draftAdding"
                    @click="addDraftSelected"
                  >
                    {{ t('pool.groupEditor.draftAddSelected', { n: draftSelected.size }) }}
                  </HlButton>
                </div>
              </div>
              <div v-if="draftResult.items.length" class="ge-draft-list">
                <button
                  v-for="g in draftResult.items"
                  :key="g.appid"
                  type="button"
                  class="ge-draft-row"
                  :class="{
                    'is-picked': draftSelected.has(g.appid),
                    'is-disabled': groupAppidSet.has(g.appid),
                  }"
                  :disabled="groupAppidSet.has(g.appid)"
                  @click="toggleDraftSelect(g.appid)"
                >
                  <span class="ge-tick">
                    <HlIcon
                      v-if="draftSelected.has(g.appid) || groupAppidSet.has(g.appid)"
                      name="check"
                      :size="11"
                    />
                  </span>
                  <span class="ge-draft-cover">
                    <HlImg :src="g.headerImage" :alt="g.name" loading="lazy" />
                  </span>
                  <span class="ge-draft-name">
                    {{ g.name }}<span class="ge-muted"> · AppID {{ g.appid }}</span>
                  </span>
                  <span class="ge-draft-meta">
                    {{ formatYuan(g.priceFen) }}<template v-if="g.discount > 0"> · -{{ g.discount }}%</template>
                    <template v-if="g.positiveRate != null"> · {{ t('gameDetail.rating.positive', { rate: Math.round(g.positiveRate) }) }}</template>
                    · {{ t('gameDetail.rating.reviews', { n: formatCount(g.reviewCount) }) }}
                  </span>
                  <span v-if="groupAppidSet.has(g.appid)" class="ge-draft-in">
                    {{ t('pool.groupEditor.alreadyIn') }}
                  </span>
                </button>
              </div>
              <HlEmpty v-else icon="" :text="t('pool.groupEditor.draftNone')" />
            </div>
          </div>
        </template>
      </HlTabs>
    </div>
    <template #footer>
      <div class="ge-foot">
        <div class="ge-foot__left">
          <HlButton
            v-if="props.group"
            size="sm"
            @click="() => { if (props.group) { open = false; emit('openWorkbench', props.group) } }"
          >
            <HlIcon name="sliders" :size="13" />
            {{ t('pool.groups.openWorkbench') }}
          </HlButton>
          <HlButton
            v-if="props.group"
            size="sm"
            :disabled="!(detail?.count ?? props.group.count)"
            @click="() => { if (props.group) { open = false; emit('share', props.group) } }"
          >
            <HlIcon name="share" :size="13" />
            {{ t('pool.groups.share') }}
          </HlButton>
        </div>
        <HlButton variant="primary" size="sm" @click="open = false">{{ t('common.close') }}</HlButton>
      </div>
    </template>
  </HlDialog>
</template>

<style scoped>
.ge {
  display: flex;
  flex-direction: column;
  min-height: 420px;
}

.ge-pane {
  display: flex;
  flex-direction: column;
  gap: 10px;
  max-height: 68vh;
  overflow-y: auto;
  padding: 2px;
}

.ge-toolbar {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}

.ge-toolbar--between {
  justify-content: space-between;
}

.ge-inline {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}

.ge-spacer {
  flex: 1 1 auto;
}

.ge-search {
  flex: 1 1 220px;
  min-width: 180px;
  max-width: 320px;
}

.ge-select {
  width: 168px;
}

.ge-select--sm {
  width: 140px;
}

.ge-select--xs {
  width: 92px;
}

.ge-num {
  width: 84px;
}

.ge-check {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  font-size: 12.5px;
  color: var(--text-secondary);
}

.ge-hint {
  margin: 0;
  font-size: 12.5px;
  color: var(--text-muted);
  line-height: 1.6;
}

.ge-count {
  font-size: 12px;
  color: var(--text-muted);
}

.ge-muted {
  color: var(--text-muted);
  font-weight: 400;
  font-size: 12px;
}

.ge-loading {
  display: flex;
  justify-content: center;
  padding: 32px 0;
}

.ge-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(164px, 1fr));
  gap: 10px;
}

.ge-card {
  position: relative;
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding: 0 0 8px;
  border: 1px solid var(--border-soft);
  border-radius: var(--radius);
  background: var(--bg-soft);
  overflow: hidden;
  cursor: pointer;
  text-align: left;
  color: inherit;
  transition: border-color var(--transition), background var(--transition);
}

.ge-card.is-picked {
  border-color: var(--accent);
  background: var(--accent-a10);
}

.ge-card.is-disabled {
  opacity: 0.62;
  cursor: default;
}

.ge-card__cover {
  position: relative;
  display: block;
  aspect-ratio: 460 / 215;
  background: var(--bg-card);
  overflow: hidden;
}

.ge-card__cover :deep(img) {
  width: 100%;
  height: 100%;
  object-fit: cover;
  display: block;
}

.ge-card__fallback {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 100%;
  height: 100%;
  font-size: 22px;
}

.ge-card__name {
  padding: 0 8px;
  font-size: 12.5px;
  font-weight: 600;
  color: var(--text-primary);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.ge-card__meta {
  padding: 0 8px;
  font-size: 11px;
  color: var(--text-muted);
  font-family: var(--font-mono);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.ge-card__foot {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 4px;
  padding: 0 6px 0 8px;
}

.ge-card__appid {
  flex: 1 1 auto;
  font-size: 11px;
  color: var(--text-muted);
  font-family: var(--font-mono);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.ge-card__remove {
  border: none;
  background: transparent;
  color: var(--text-muted);
  cursor: pointer;
  padding: 2px;
  border-radius: 4px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
}

.ge-card__remove:hover {
  color: var(--danger);
}

.ge-card__tick {
  position: absolute;
  top: 6px;
  right: 6px;
  width: 20px;
  height: 20px;
  border-radius: 50%;
  background: var(--accent);
  color: var(--ink-on-fill);
  display: inline-flex;
  align-items: center;
  justify-content: center;
}

.ge-card__badge {
  position: absolute;
  top: 6px;
  right: 6px;
  padding: 1px 6px;
  border-radius: 4px;
  background: var(--bg-card);
  color: var(--text-secondary);
  border: 1px solid var(--border-soft);
  font-size: 10.5px;
}

.ge-more {
  display: flex;
  justify-content: center;
}

.ge-actionbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding-top: 8px;
  margin-top: auto;
  border-top: 1px solid var(--border-soft);
  position: sticky;
  bottom: 0;
  background: var(--bg-card);
}

.ge-section-title {
  font-size: 12px;
  font-weight: 600;
  color: var(--text-secondary);
}

.ge-presets {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(176px, 1fr));
  gap: 8px;
}

.ge-preset {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: 2px;
  text-align: left;
  padding: 8px 10px;
  border: 1px solid var(--border-soft);
  border-radius: var(--radius);
  background: var(--bg-soft);
  color: inherit;
  cursor: pointer;
  transition: border-color var(--transition), background var(--transition);
}

.ge-preset:hover {
  border-color: var(--accent);
}

.ge-preset.is-on {
  border-color: var(--accent);
  background: var(--accent-a10);
}

.ge-preset__name {
  font-size: 12.5px;
  font-weight: 600;
  color: var(--text-primary);
}

.ge-preset__desc {
  font-size: 11px;
  color: var(--text-muted);
  line-height: 1.4;
}

.ge-form {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 10px;
  border: 1px solid var(--border-soft);
  border-radius: var(--radius);
  background: var(--bg-soft);
}

.ge-form__row {
  display: flex;
  align-items: center;
  gap: 6px 8px;
  flex-wrap: wrap;
}

.ge-form__label {
  font-size: 12px;
  color: var(--text-secondary);
}

.ge-form__sep {
  color: var(--text-muted);
}

.ge-form__tags {
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.ge-form__tags-head {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
}

.ge-tag-cloud {
  display: flex;
  flex-wrap: wrap;
  gap: 5px;
  max-height: 84px;
  overflow-y: auto;
  padding: 2px;
}

.ge-form__actions {
  display: flex;
  justify-content: flex-start;
}

.ge-draft-result {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.ge-draft-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  flex-wrap: wrap;
}

.ge-draft-list {
  display: flex;
  flex-direction: column;
  gap: 4px;
  max-height: 280px;
  overflow-y: auto;
}

.ge-draft-row {
  display: grid;
  grid-template-columns: 20px 92px minmax(0, 1.3fr) minmax(0, 1fr) auto;
  align-items: center;
  gap: 8px;
  padding: 5px 8px;
  border: 1px solid var(--border-soft);
  border-radius: var(--radius-sm);
  background: var(--bg-soft);
  color: inherit;
  text-align: left;
  cursor: pointer;
}

.ge-draft-row.is-picked {
  border-color: var(--accent);
  background: var(--accent-a10);
}

.ge-draft-row.is-disabled {
  opacity: 0.65;
  cursor: default;
}

.ge-draft-cover {
  display: block;
  width: 92px;
  height: 43px;
  border-radius: 4px;
  overflow: hidden;
  background: var(--bg-card);
}

.ge-draft-cover :deep(img) {
  width: 100%;
  height: 100%;
  object-fit: cover;
  display: block;
}

.ge-tick {
  width: 16px;
  height: 16px;
  border-radius: 4px;
  border: 1px solid var(--border-strong);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  color: var(--ink-on-fill);
}

.ge-draft-row.is-picked .ge-tick,
.ge-draft-row.is-disabled .ge-tick {
  background: var(--accent);
  border-color: var(--accent);
}

.ge-draft-name {
  font-size: 12.5px;
  font-weight: 600;
  color: var(--text-primary);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.ge-draft-meta {
  font-size: 11.5px;
  color: var(--text-muted);
  font-family: var(--font-mono);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.ge-draft-in {
  font-size: 11px;
  color: var(--text-muted);
}

.ge-foot {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 8px;
  width: 100%;
}

.ge-foot__left {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}
</style>
