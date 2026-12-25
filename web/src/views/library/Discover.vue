<script setup lang="ts">
import { computed, nextTick, onActivated, onBeforeUnmount, ref, shallowRef, watch } from 'vue'
import { onBeforeRouteLeave, useRoute, useRouter } from 'vue-router'

import { gamesApi, type GameListItem } from '@/api/client'
import { regionSelectOptions } from '@/api/selectOptions'
import HlGameCard from '@/components/business/HlGameCard.vue'
import { HlButton, HlChip, HlEmpty, HlIcon, HlSelect, HlSpinner, message } from '@/components/ui'
import { charts, discoveryFilters } from '@/lib/discovery'
import { useI18n, useLocaleFormat } from '@/locales'
import { useRegionsStore } from '@/stores/regions'

defineOptions({ name: 'StoreDiscovery' })
const route = useRoute()
const router = useRouter()
const { t } = useI18n()
const fmt = useLocaleFormat()
const regions = useRegionsStore()
const filters = shallowRef(discoveryFilters(route.path, route.query))
const regionOptions = computed(() => [
  { value: '', label: t('library.chart.regions') },
  ...regionSelectOptions(regions.enabledCodes),
])
const modes = [
  ['', 'library.chart.available'],
  ['cheaper', 'navbar.filterMode.cheaper'],
  ['global', 'navbar.filterMode.global'],
  ['highdiff', 'navbar.filterMode.highDiff'],
] as const

const games = shallowRef<GameListItem[]>([])
const total = ref(0)
const after = ref<string | null>(null)
const busy = ref(false)
const failed = ref<'refresh' | 'more' | null>(null)
let request: AbortController | undefined
let savedTop = 0

async function load(more = false, manual = false) {
  if (more && (!after.value || busy.value)) return
  request?.abort()
  const current = new AbortController()
  request = current
  failed.value = null
  busy.value = true
  const show = () => message.loading(t('library.discover.loading', {
    page: t(filters.value.board ? 'library.charts' : 'library.deals'),
  }))
  let close = manual ? show() : undefined
  const timer = manual ? undefined : setTimeout(() => { close = show() }, 500)
  function finish() {
    clearTimeout(timer)
    close?.()
  }
  current.signal.addEventListener('abort', finish, { once: true })
  try {
    const page = await gamesApi.list({
      ...filters.value, after: more ? after.value : null, limit: 40,
    }, current.signal)
    if (current.signal.aborted) return
    games.value = more ? [...games.value, ...page.items] : page.items
    total.value = page.total
    after.value = page.nextCursor
    if (close) message.success(t('library.stats', { total: fmt.group(total.value), loaded: fmt.group(games.value.length) }), { replaceKey: 'library-discover' })
  } catch {
    if (!current.signal.aborted) {
      failed.value = more ? 'more' : 'refresh'
      if (close) message.error(t('library.discover.failed'))
    }
  } finally {
    if (!current.signal.aborted) {
      current.signal.removeEventListener('abort', finish)
      finish()
      busy.value = false
    }
  }
}

function update(query: Record<string, string | undefined>) {
  void router.replace({ query: { ...route.query, ...query } })
}

function retry(manual = false) {
  return load(failed.value === 'more', manual)
}

function goBack() {
  if (window.history.state?.back) router.back()
  else void router.push(filters.value.board ? '/library' : '/dashboard')
}

watch(() => route.fullPath, () => {
  if (route.path !== '/library/boards' && route.path !== '/price-events') return
  const next = discoveryFilters(route.path, route.query)
  if (request && JSON.stringify(filters.value) === JSON.stringify(next)) return
  filters.value = next
  savedTop = 0
  games.value = []
  after.value = null
  total.value = 0
  void load(false, !!request)
}, { immediate: true })

onBeforeRouteLeave((to) => {
  if (!to.path.startsWith('/game/')) {
    request?.abort()
    request = undefined
  }
  savedTop = document.querySelector('.view-container')?.scrollTop ?? 0
})
onActivated(async () => {
  await nextTick()
  const el = document.querySelector('.view-container')
  if (el) el.scrollTop = savedTop
})
onBeforeUnmount(() => request?.abort())
</script>

<template>
  <section class="container discover">
    <header class="discover-row">
      <HlButton data-jump="back" size="sm" @click="goBack">
        {{ t('gameDetail.header.back') }}
      </HlButton>
      <h2><HlIcon :name="filters.board ? 'trophy' : 'tag'" :size="21" aria-hidden="true" /> {{ t(filters.board ? 'library.charts' : 'library.deals') }}</h2>
      <span v-if="games.length" class="discover-meta" aria-live="polite">
        {{ t('library.stats', { total: fmt.group(total), loaded: fmt.group(games.length) }) }}
      </span>
      <HlButton class="refresh" size="sm" :disabled="busy" @click="load(false, true)">
        <HlIcon name="refresh" :size="14" aria-hidden="true" /> {{ t('library.discover.refresh') }}
      </HlButton>
    </header>
    <p class="discover-meta">{{ t(filters.board ? 'library.chart.note' : 'library.deals.note') }}</p>
    <div v-if="filters.board" class="discover-row board-tools">
      <HlChip
        v-for="key in charts"
        :key="key"
        :on="filters.board === key"
        :aria-pressed="filters.board === key"
        @click="update({ board: key })"
      >{{ t(`library.chart.${key}`) }}</HlChip>
      <HlSelect
        class="region-select"
        :model-value="filters.region"
        :options="regionOptions"
        searchable
        @update:model-value="update({ region: String($event) || undefined, filterMode: undefined })"
      />
      <HlChip
        shape="soft"
        :on="filters.onlyDiscounted"
        :aria-pressed="filters.onlyDiscounted"
        @click="update({ onlyDiscounted: filters.onlyDiscounted ? undefined : '1' })"
      >{{ t('library.chart.discount') }}</HlChip>
    </div>
    <div v-else class="discover-row">
      <HlChip :on="filters.flag === 'deals'" :aria-pressed="filters.flag === 'deals'" @click="update({ flag: undefined })">
        {{ t('common.all') }}
      </HlChip>
      <HlChip :on="filters.flag === 'deals_new'" :aria-pressed="filters.flag === 'deals_new'" @click="update({ flag: 'new' })">
        {{ t('library.deals.new') }}
      </HlChip>
      <div class="discover-row sort">
        <HlChip
          v-for="sort in (['updated', 'discount'] as const)"
          :key="sort"
          shape="soft"
          :on="filters.sort === sort"
          :aria-pressed="filters.sort === sort"
          @click="update({ sort })"
        >{{ t(`library.deals.${sort}`) }}</HlChip>
      </div>
    </div>
    <div v-if="filters.region && filters.region !== 'cn'" class="discover-row">
      <HlChip
        v-for="[key, label] in modes"
        :key="key"
        :on="filters.filterMode === key"
        :aria-pressed="filters.filterMode === key"
        @click="update({ filterMode: key || undefined })"
      >{{ t(label) }}</HlChip>
    </div>
    <div v-if="games.length" class="card-grid" :aria-busy="busy">
      <div v-for="game in games" :key="game.appid" class="discover-item">
        <div v-if="game.boardRank" class="rank">
          <strong>#{{ game.boardRank }}</strong>
          <span v-if="filters.region">
            {{ regions.regionName(filters.region) }} · {{ game.priceMatrix[filters.region.toUpperCase()]?.[0] }}
          </span>
        </div>
        <HlGameCard :game="game" layout-mode="grid" :enabled-regions="regions.enabledCodes" />
      </div>
    </div>
    <HlEmpty v-else-if="!busy && !failed" icon="" :text="t('library.discover.empty')" />
    <footer v-if="failed || busy || after" class="discover-row feedback" aria-live="polite">
      <template v-if="failed">
        {{ t('library.discover.failed') }}
        <HlButton size="sm" @click="retry(true)">{{ t('common.retry') }}</HlButton>
      </template>
      <template v-else-if="busy">
        <HlSpinner /> {{ t('common.loading') }}
      </template>
      <HlButton v-else @click="load(true, true)">{{ t('library.discover.more') }}</HlButton>
    </footer>
  </section>
</template>

<style scoped>
.discover { display: flex; flex-direction: column; gap: 16px; }
.discover-row, .rank { display: flex; align-items: center; flex-wrap: wrap; gap: 10px; }
.discover h2 { display: flex; align-items: center; gap: 10px; margin: 0; font-size: 22px; font-weight: 700; color: var(--text-primary); }
.discover h2 :deep(svg) { color: var(--accent); }
.discover > .discover-meta { margin-top: -6px; }
.discover > div.discover-row {
  padding: 12px 14px; border: 1px solid var(--border-soft); border-radius: var(--radius-lg); background: var(--bg-card);
}
.sort { margin-inline-start: auto; }
@media (max-width: 640px) {
  .discover h2, header .discover-meta { order: 1; }
  .discover h2 { flex-basis: 100%; }
  .sort { margin-inline-start: 0; }
  .board-tools { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); }
  .board-tools :deep(.hl-chip) { justify-content: center; white-space: normal; padding: 6px; min-height: 34px; }
  .board-tools :deep(.hl-select-wrap) { min-width: 0; width: 100%; }
}
.discover-meta { margin: 0; font-size: 13px; color: var(--text-secondary); }
.refresh { margin-left: auto; }
.region-select { width: min(180px, 100%); }
.discover-item { display: flex; flex-direction: column; gap: 6px; min-width: 0; }
.discover-item :deep(.game-card) { flex: 1; }
.rank { font-size: 13px; font-variant-numeric: tabular-nums; }
.rank::after { content: ''; flex: 1; height: 1px; background: var(--border-soft); }
.rank strong { padding: 3px 9px; border-radius: var(--radius-sm); background: var(--accent-a15); color: var(--accent); font-size: 16px; }
.feedback { justify-content: center; padding: 14px; }
</style>
