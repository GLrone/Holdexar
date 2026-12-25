<script setup lang="ts">
import { computed, defineAsyncComponent, onBeforeUnmount, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import {
  bundlesApi,
  gamesApi,
  type BundleSummary,
  type GameListItem,
  type OwnedLibGame,
} from '@/api/client'
import { formatCnyFen } from '@/api/regions'
import { errorText } from '@/lib/errorText'
import { useOwnedLibStore } from '@/stores/ownedLib'
import { activePageTab, mobileLibraryTab, pageTabs } from '@/stores/pageTabs'
import { useGameMatches } from '@/composables/useGameMatches'
import { useCrawlStatusStore } from '@/stores/crawlStatus'
import { useI18n } from '@/locales'
import { HlButton, HlEmpty, HlIcon, HlImg, HlSelect, HlSkeleton, HlSwitch, message } from '@/components/ui'
import MobileBottomSheet from '../components/MobileBottomSheet.vue'
import MobileGameCard from '../components/MobileGameCard.vue'

defineOptions({ name: 'MobileLibraryView' })

const route = useRoute()
const router = useRouter()
const { t } = useI18n()
const ownedStore = useOwnedLibStore()
const crawlStore = useCrawlStatusStore()

const GlWishlist = defineAsyncComponent(() => import('@/views/gamelib/tabs/GlWishlist.vue'))
const HumbleOffers = defineAsyncComponent(() => import('@/views/bundles/HumbleOffers.vue'))
const SteamMarket = defineAsyncComponent(() => import('@/views/bundles/SteamMarket.vue'))
const ChoiceArchive = defineAsyncComponent(() => import('@/views/bundles/ChoiceArchive.vue'))
const store = ref('steam')
const stores = computed(() => pageTabs['/bundles']!.map(({ labelKey, key }) => ({ label: t(labelKey), value: key })))

type LibTab = NonNullable<ReturnType<typeof mobileLibraryTab>>

const activeTab = ref<LibTab>('all')
const search = ref('')
const onlyDiscounted = ref(false)
const isLowest = ref(false)
const onlyCheaper = ref(false)
const hideOwned = ref(false)
const sortBy = ref('default')
const filterOpen = ref(false)

const items = ref<GameListItem[]>([])
const total = ref(0)
const hasMore = ref(false)
const nextCursor = ref<string | null>(null)
const loading = ref(true)
const loadingMore = ref(false)

const bundles = ref<BundleSummary[]>([])
const bundlesLoading = ref(false)
const bundlesTotal = ref(0)

const ownedSearch = ref('')
const ownedMatches = useGameMatches(ownedSearch)

const tabs = computed<{ id: LibTab; label: string }[]>(() => [
  { id: 'all', label: t('mobile.library.tab.all') },
  { id: 'owned', label: t('mobile.library.tab.owned') },
  { id: 'wishlist', label: t('wishes.tab') },
  { id: 'bundles', label: t('mobile.library.tab.bundles') },
])

const sortOptions = computed<{ id: string; label: string }[]>(() => [
  { id: 'default', label: t('mobile.library.filter.sortDefault') },
  { id: 'discount', label: t('mobile.library.filter.sortDiscount') },
  { id: 'updated', label: t('mobile.library.filter.sortUpdated') },
  { id: 'diff', label: t('mobile.library.filter.sortDiff') },
  { id: 'rate', label: t('mobile.library.filter.sortRate') },
])

const filteredOwned = computed<OwnedLibGame[]>(() => {
  const q = ownedSearch.value.trim().toLowerCase()
  if (!q) return ownedStore.games.slice(0, 80)
  return ownedStore.games
    .filter((g) => ownedMatches.value.has(g.appid) || g.name?.toLowerCase().includes(q) || String(g.appid).includes(q))
    .slice(0, 80)
})

function openTab(tab: LibTab) {
  if (tab === activeTab.value) return
  const path = tab === 'bundles' ? '/bundles' : tab === 'all' ? '/library' : '/gamelib'
  void router.replace({ path, query: tab === 'wishlist' ? { s: 'wishlist' } : {} })
}

function syncFromRoute() {
  const tab = mobileLibraryTab(route.path, route.query)
  if (!tab) return
  activeTab.value = tab
  if (tab === 'bundles') store.value = activePageTab('/bundles', route.query.s)!

  if (route.query.filter === 'discounted') onlyDiscounted.value = true
  if (route.query.filter === 'hl') isLowest.value = true
  if (typeof route.query.q === 'string') search.value = route.query.q
}

let catalogSeq = 0
let bundleSeq = 0

async function loadCatalog(reset = true) {
  const seq = reset ? ++catalogSeq : catalogSeq
  if (reset) loading.value = true
  else loadingMore.value = true
  try {
    const res = await gamesApi.list({
      q: search.value.trim() || undefined,
      sort: sortBy.value,
      onlyDiscounted: onlyDiscounted.value,
      isLowest: isLowest.value,
      strictLowest: onlyCheaper.value || undefined,
      hideOwned: hideOwned.value || undefined,
      limit: 30,
      after: reset ? null : nextCursor.value,
    })
    if (seq !== catalogSeq) return
    items.value = reset ? res.items : [...items.value, ...res.items]
    total.value = res.total
    hasMore.value = res.hasMore
    nextCursor.value = res.nextCursor
  } catch (err) {
    if (seq !== catalogSeq) return
    message.error(errorText(err))
  } finally {
    if (seq === catalogSeq) {
      loading.value = false
      loadingMore.value = false
    }
  }
}

async function loadBundles() {
  const seq = ++bundleSeq
  bundlesLoading.value = true
  try {
    const res = await bundlesApi.list({
      limit: 30,
      query: search.value.trim() || undefined,
      only_discounted: onlyDiscounted.value || undefined,
    })
    if (seq !== bundleSeq) return
    bundles.value = res.bundles
    bundlesTotal.value = res.total
  } catch (err) {
    if (seq !== bundleSeq) return
    message.error(errorText(err))
  } finally {
    if (seq === bundleSeq) bundlesLoading.value = false
  }
}

let searchTimer: ReturnType<typeof setTimeout> | null = null

function clearSearchTimer() {
  if (searchTimer) {
    clearTimeout(searchTimer)
    searchTimer = null
  }
}

watch(() => [route.path, route.query.tab, route.query.s], syncFromRoute, { immediate: true })

function applySearch() {
  if (activeTab.value === 'all') void loadCatalog(true)
  else if (activeTab.value === 'bundles' && store.value === 'steam') void loadBundles()
  else if (activeTab.value === 'owned') ownedSearch.value = search.value
}

function submitSearch() {
  clearSearchTimer()
  applySearch()
}

watch(
  search,
  () => {
    clearSearchTimer()
    searchTimer = setTimeout(() => {
      searchTimer = null
      applySearch()
    }, 300)
  },
  { flush: 'sync' },
)

function onSearchKeyDown(e: KeyboardEvent) {
  if (e.key !== 'Enter') return
  if (e.isComposing || e.keyCode === 229) return
  e.preventDefault()
  submitSearch()
}

function toggleChip(which: 'discounted' | 'hl' | 'cheaper') {
  if (which === 'discounted') onlyDiscounted.value = !onlyDiscounted.value
  else if (which === 'hl') isLowest.value = !isLowest.value
  else onlyCheaper.value = !onlyCheaper.value
  void loadCatalog(true)
}

function resetFilters() {
  onlyDiscounted.value = false
  isLowest.value = false
  onlyCheaper.value = false
  hideOwned.value = false
  sortBy.value = 'default'
  filterOpen.value = false
  void loadCatalog(true)
}

function applyFilters() {
  filterOpen.value = false
  void loadCatalog(true)
}

function bundlePrice(b: BundleSummary): string {
  if (b.cnCnyFen !== null && b.cnCnyFen > 0) return formatCnyFen(b.cnCnyFen)
  if (b.lowestCnyFen !== null && b.lowestCnyFen > 0) return formatCnyFen(b.lowestCnyFen)
  return '—'
}

watch([activeTab, store], ([tab, source]) => {
  clearSearchTimer()
  if (tab === 'all' && items.value.length === 0) void loadCatalog(true)
  if (tab === 'owned' && !ownedStore.ready) void ownedStore.load()
  if (tab === 'bundles' && source === 'steam' && bundles.value.length === 0) void loadBundles()
}, { immediate: true })

watch(() => crawlStore.dataEpoch, () => {
  if (activeTab.value === 'all') void loadCatalog(true)
})

onBeforeUnmount(() => {
  clearSearchTimer()
})

</script>

<template>
  <div class="m-page">
    <div class="m-seg">
      <button
        v-for="tab in tabs"
        :key="tab.id"
        type="button"
        class="m-seg__btn"
        :class="{ 'is-active': activeTab === tab.id }"
        :aria-pressed="activeTab === tab.id"
        @click="openTab(tab.id)"
      >
        {{ tab.label }}
      </button>
    </div>

    <HlSelect
      v-if="activeTab === 'bundles'" :model-value="store" class="ml-stores"
      @update:model-value="value => router.replace({ path: '/bundles', query: { s: String(value) } })"
      :options="stores" :aria-label="t('nav.bundles')"
    />
    <div v-if="activeTab === 'all' || activeTab === 'owned' || (activeTab === 'bundles' && store === 'steam')" class="m-search-bar">
      <HlIcon name="search" :size="16" />
      <input
        v-model="search"
        type="search"
        class="m-search-input"
        :placeholder="t('mobile.discover.searchPlaceholder')"
        @keydown="onSearchKeyDown"
      />
      <HlButton size="sm" variant="primary" @click="submitSearch">
        {{ t('mobile.discover.searchAction') }}
      </HlButton>
    </div>

    <template v-if="activeTab === 'all'">
      <div class="m-chip-row">
        <button type="button" class="m-chip" :class="{ 'is-active': onlyDiscounted }" @click="toggleChip('discounted')">
          {{ t('mobile.library.chip.discounted') }}
        </button>
        <button type="button" class="m-chip" :class="{ 'is-active': isLowest }" @click="toggleChip('hl')">
          {{ t('mobile.library.chip.hl') }}
        </button>
        <button type="button" class="m-chip" :class="{ 'is-active': onlyCheaper }" @click="toggleChip('cheaper')">
          {{ t('mobile.library.chip.cheaper') }}
        </button>
        <button type="button" class="m-chip" @click="filterOpen = true">
          <HlIcon name="filter" :size="14" />
          {{ t('mobile.library.chip.filter') }}
        </button>
      </div>

      <HlSkeleton v-if="loading" variant="card" :count="4" />
      <HlEmpty v-else-if="items.length === 0" :text="t('mobile.discover.empty')" />
      <div v-else class="ml-list">
        <MobileGameCard v-for="g in items" :key="g.appid" :game="g" />
        <HlButton v-if="hasMore" block :loading="loadingMore" @click="loadCatalog(false)">
          {{ t('mobile.library.loadMore') }} ({{ items.length }}/{{ total }})
        </HlButton>
      </div>
    </template>

    <template v-else-if="activeTab === 'owned'">
      <div class="m-section-head">
        <span class="m-section-title">{{ t('mobile.library.ownedCount', { count: ownedStore.games.length }) }}</span>
      </div>
      <HlSkeleton v-if="ownedStore.loading" variant="card" :count="4" />
      <HlEmpty v-else-if="filteredOwned.length === 0" :text="t('mobile.discover.empty')" />
      <div v-else class="ml-list">
        <router-link
          v-for="g in filteredOwned"
          :key="g.appid"
          class="m-card ml-owned-row" data-jump="game"
          :to="`/game/${g.appid}`"
        >
          <HlImg class="ml-owned-row__img" :src="g.headerImage" :alt="g.name ?? String(g.appid)" loading="lazy" />
          <div class="ml-owned-row__body">
            <h3 class="ml-owned-row__title">{{ g.name ?? g.appid }}</h3>
            <div class="ml-owned-row__meta">
              <span v-if="g.cnPriceFen !== null && g.cnPriceFen > 0">{{ formatCnyFen(g.cnPriceFen) }}</span>
              <span v-if="g.owners.some((o) => ownedStore.accountMap.get(o.steamid)?.isPrimary === false)" class="m-badge m-badge--purple">
                {{ t('mobile.library.ownedFamily') }}
              </span>
            </div>
          </div>
        </router-link>
      </div>
    </template>

    <GlWishlist v-else-if="activeTab === 'wishlist'" class="ml-wishes" />
    <SteamMarket v-else-if="store === 'market'" />
    <ChoiceArchive v-else-if="store === 'choice'" />
    <HumbleOffers v-else-if="store === 'humble' || store === 'fanatical' || store === 'gmg'"
      :key="store" :source="store === 'humble' ? 'hb' : store" />
    <template v-else>
      <div class="m-section-head">
        <span class="m-section-title">{{ t('mobile.library.tab.bundles') }}</span>
        <span class="m-badge m-badge--muted">{{ bundlesTotal }}</span>
      </div>
      <HlSkeleton v-if="bundlesLoading" variant="card" :count="4" />
      <HlEmpty v-else-if="bundles.length === 0" :text="t('mobile.discover.empty')" />
      <div v-else class="ml-list">
        <a
          v-for="b in bundles"
          :key="b.bundleId"
          :href="b.url"
          target="_blank"
          rel="noopener noreferrer"
          class="m-card ml-bundle-row" data-jump="game"
        >
          <HlImg class="ml-owned-row__img" :src="b.headerImage" :alt="b.name" loading="lazy" />
          <div class="ml-owned-row__body">
            <h3 class="ml-owned-row__title">{{ b.name }}</h3>
            <div class="ml-owned-row__meta">
              <span class="ml-bundle-price">{{ bundlePrice(b) }}</span>
              <span v-if="b.diffFen > 0" class="m-badge m-badge--success">
                {{ t('mobile.library.bundleSave', { amount: formatCnyFen(b.diffFen) }) }}
              </span>
            </div>
          </div>
        </a>
      </div>
    </template>

    <MobileBottomSheet :open="filterOpen" :title="t('mobile.library.filter.title')" @close="filterOpen = false">
      <div class="ml-sheet-form">
        <div class="ml-sheet-group">
          <div class="ml-sheet-label">{{ t('mobile.library.filter.sort') }}</div>
          <div class="ml-sort-grid">
            <button
              v-for="opt in sortOptions"
              :key="opt.id"
              type="button"
              class="m-chip"
              :class="{ 'is-active': sortBy === opt.id }"
              @click="sortBy = opt.id"
            >
              {{ opt.label }}
            </button>
          </div>
        </div>
        <div class="m-list-row">
          <span class="m-list-row__title">{{ t('mobile.library.filter.hideOwned') }}</span>
          <HlSwitch v-model="hideOwned" />
        </div>
        <div class="ml-sheet-actions">
          <HlButton @click="resetFilters">{{ t('mobile.library.filter.reset') }}</HlButton>
          <HlButton variant="primary" @click="applyFilters">{{ t('mobile.library.filter.apply') }}</HlButton>
        </div>
      </div>
    </MobileBottomSheet>
  </div>
</template>

<style scoped>
.ml-stores, .ml-stores :deep(.hl-select-wrap) { width: 100%; min-width: 0; }
.m-page .ml-wishes { padding-inline: 0; }
.m-seg__btn { min-width: 0; padding: 4px; overflow-wrap: anywhere; }

.ml-list {
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.ml-owned-row,
.ml-bundle-row {
  display: flex;
  align-items: center;
  gap: 10px;
  text-decoration: none;
  color: inherit;
  cursor: pointer;
}

.ml-owned-row__img {
  width: 96px;
  height: 54px;
  border-radius: var(--radius-sm);
  object-fit: cover;
  flex-shrink: 0;
  background: var(--surface-cover-1);
}

.ml-owned-row__body {
  flex: 1;
  min-width: 0;
}

.ml-owned-row__title {
  margin: 0;
  font-size: 14px;
  font-weight: 600;
  color: var(--text-primary);
}

.ml-owned-row__meta {
  display: flex;
  align-items: center;
  gap: 6px;
  margin-top: 4px;
  font-size: 12px;
  color: var(--text-muted);
}

.ml-bundle-price {
  font-weight: 700;
  color: var(--accent);
}

.ml-sheet-form {
  display: flex;
  flex-direction: column;
  gap: 16px;
}

.ml-sheet-label {
  font-size: 13px;
  font-weight: 600;
  color: var(--text-secondary);
  margin-bottom: 8px;
}

.ml-sort-grid {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
}

.ml-sheet-actions {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 10px;
  margin-top: 8px;
}
</style>
