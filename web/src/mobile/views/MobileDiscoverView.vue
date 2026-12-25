<script setup lang="ts">
import { computed, onActivated, onMounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import {
  discoveryApi,
  gamesApi,
  inboxApi,
  metadataApi,
  watchPoolApi,
  type DiscoveryCandidate,
  type EpicOffer,
  type GameListItem,
  type HbChoiceGame,
  type SteamFreeOffer,
} from '@/api/client'
import { formatCnyFen } from '@/api/regions'
import { errorText } from '@/lib/errorText'
import { useCrawlStatusStore } from '@/stores/crawlStatus'
import { useI18n } from '@/locales'
import { HlButton, HlEmpty, HlIcon, HlImg, HlSkeleton, message } from '@/components/ui'
import MobileGameCard from '../components/MobileGameCard.vue'

defineOptions({ name: 'MobileDiscoverView' })

const router = useRouter()
const { t } = useI18n()
const crawlStore = useCrawlStatusStore()

const RECENT_KEY = 'holdexar-mobile-recent-appids'

const searchInput = ref('')
const committedQuery = ref('')
const searchResults = ref<GameListItem[]>([])
const searching = ref(false)

const loading = ref(true)
const totalGames = ref(0)
const watchedCount = ref(0)
const eventsCount = ref(0)

const spotlights = ref<GameListItem[]>([])
const priceDrops = ref<GameListItem[]>([])
const epicOffers = ref<EpicOffer[]>([])
const steamFree = ref<SteamFreeOffer[]>([])
const hbGames = ref<HbChoiceGame[]>([])
const hbLabel = ref('')
const discoveries = ref<DiscoveryCandidate[]>([])
const recentGames = ref<GameListItem[]>([])

const quickChips = computed(() => [
  { id: 'specials', label: t('mobile.discover.chip.specials'), to: '/library?filter=discounted' },
  { id: 'hl', label: t('mobile.discover.chip.hl'), to: '/library?filter=hl' },
  { id: 'free', label: t('mobile.discover.chip.free'), anchor: 'm-free-sec' },
  { id: 'epic', label: t('mobile.discover.chip.epic'), anchor: 'm-free-sec' },
  { id: 'hb', label: t('mobile.discover.chip.hb'), anchor: 'm-hb-sec' },
  { id: 'bundles', label: t('mobile.discover.chip.bundles'), to: '/library?tab=bundles' },
])

function readRecentIds(): number[] {
  try {
    const raw = localStorage.getItem(RECENT_KEY)
    const parsed = raw ? JSON.parse(raw) : []
    return Array.isArray(parsed) ? parsed.filter((x) => typeof x === 'number' && x > 0).slice(0, 12) : []
  } catch {
    return []
  }
}

async function loadRecent() {
  const ids = readRecentIds()
  if (ids.length === 0) {
    recentGames.value = []
    return
  }
  const byId = new Map<number, GameListItem>()
  for (const g of [...spotlights.value, ...priceDrops.value]) byId.set(g.appid, g)
  const missing = ids.filter((id) => !byId.has(id)).slice(0, 6)
  await Promise.allSettled(
    missing.map(async (id) => {
      const d = await gamesApi.detail(id)
      byId.set(id, d)
    }),
  )
  recentGames.value = ids.map((id) => byId.get(id)).filter((x): x is GameListItem => Boolean(x))
}

async function loadHome() {
  loading.value = true
  try {
    const [allRes, spotRes, dropRes, poolRes, inboxRes, epicRes, steamRes, hbRes, discRes] =
      await Promise.allSettled([
        gamesApi.list({ limit: 1 }),
        gamesApi.list({ flag: 'hl', sort: 'discount', limit: 6 }),
        gamesApi.list({ flag: 'any', sort: 'updated', limit: 8 }),
        watchPoolApi.appids(),
        inboxApi.list('all', 20),
        metadataApi.epicOffers(),
        metadataApi.steamFreeOffers(),
        metadataApi.hbChoiceOffers(),
        discoveryApi.candidates({ stage: 'admitted', limit: 6 }),
      ])
    if (allRes.status === 'fulfilled') totalGames.value = allRes.value.total
    if (spotRes.status === 'fulfilled') spotlights.value = spotRes.value.items
    if (dropRes.status === 'fulfilled') priceDrops.value = dropRes.value.items
    if (poolRes.status === 'fulfilled') watchedCount.value = poolRes.value.total
    if (inboxRes.status === 'fulfilled') eventsCount.value = inboxRes.value.unreadCount
    if (epicRes.status === 'fulfilled') epicOffers.value = epicRes.value.offers.filter((o) => !o.upcoming).slice(0, 6)
    if (steamRes.status === 'fulfilled') steamFree.value = steamRes.value.offers.slice(0, 6)
    if (hbRes.status === 'fulfilled' && hbRes.value.ok) {
      hbGames.value = hbRes.value.games.slice(0, 8)
      hbLabel.value = hbRes.value.label
    }
    if (discRes.status === 'fulfilled') discoveries.value = discRes.value.items
    await loadRecent()
  } finally {
    loading.value = false
  }
}

async function runSearch() {
  const q = searchInput.value.trim()
  committedQuery.value = q
  if (!q) {
    searchResults.value = []
    return
  }
  searching.value = true
  try {
    const res = await gamesApi.list({ q, limit: 40 })
    searchResults.value = res.items
  } catch (err) {
    message.error(errorText(err))
  } finally {
    searching.value = false
  }
}

function clearSearch() {
  searchInput.value = ''
  committedQuery.value = ''
  searchResults.value = []
}

function onSearchKeyDown(e: KeyboardEvent) {
  if (e.key !== 'Enter') return
  if (e.isComposing || e.keyCode === 229) return
  e.preventDefault()
  void runSearch()
}

function onChipClick(chip: { to?: string; anchor?: string }) {
  if (chip.to) {
    void router.push(chip.to)
    return
  }
  if (chip.anchor) {
    document.getElementById(chip.anchor)?.scrollIntoView({ behavior: 'smooth', block: 'start' })
  }
}

onMounted(() => void loadHome())
onActivated(() => void loadRecent())
watch(() => crawlStore.dataEpoch, () => void loadHome())
</script>

<template>
  <div class="m-page">
    <div class="m-search-bar">
      <HlIcon name="search" :size="16" />
      <input
        v-model="searchInput"
        type="search"
        class="m-search-input"
        :placeholder="t('mobile.discover.searchPlaceholder')"
        @keydown="onSearchKeyDown"
      />
      <HlButton v-if="committedQuery" size="sm" variant="ghost" @click="clearSearch">
        {{ t('mobile.discover.clearSearch') }}
      </HlButton>
      <HlButton size="sm" variant="primary" :loading="searching" @click="runSearch">
        {{ t('mobile.discover.searchAction') }}
      </HlButton>
    </div>

    <template v-if="committedQuery">
      <div class="m-section-head">
        <h2 class="m-section-title">{{ t('mobile.discover.searchResults', { count: searchResults.length }) }}</h2>
      </div>
      <HlSkeleton v-if="searching" variant="card" :count="4" />
      <HlEmpty v-else-if="searchResults.length === 0" :text="t('mobile.discover.empty')" />
      <div v-else class="mdv-list">
        <MobileGameCard v-for="g in searchResults" :key="g.appid" :game="g" />
      </div>
    </template>

    <template v-else>
      <div class="m-kpi-row">
        <div class="m-kpi" @click="router.push('/library')">
          <span class="m-kpi__val">{{ totalGames }}</span>
          <span class="m-kpi__lbl">{{ t('mobile.discover.statLibrary') }}</span>
        </div>
        <div class="m-kpi" @click="router.push('/pool')">
          <span class="m-kpi__val">{{ watchedCount }}</span>
          <span class="m-kpi__lbl">{{ t('mobile.discover.statWatched') }}</span>
        </div>
        <div class="m-kpi" @click="router.push('/alerts')">
          <span class="m-kpi__val">{{ eventsCount }}</span>
          <span class="m-kpi__lbl">{{ t('mobile.discover.statEvents') }}</span>
        </div>
      </div>

      <div class="m-chip-row">
        <button
          v-for="chip in quickChips"
          :key="chip.id"
          type="button"
          class="m-chip"
          @click="onChipClick(chip)"
        >
          {{ chip.label }}
        </button>
      </div>

      <HlSkeleton v-if="loading" variant="card" :count="3" />

      <template v-else>
        <section v-if="spotlights.length > 0" class="mdv-sec">
          <div class="m-section-head">
            <h2 class="m-section-title">{{ t('mobile.discover.section.spotlight') }}</h2>
            <HlButton data-jump size="sm" @click="router.push('/library?filter=hl')">
              {{ t('mobile.discover.more') }}
            </HlButton>
          </div>
          <div class="mdv-list">
            <MobileGameCard v-for="g in spotlights" :key="g.appid" :game="g" />
          </div>
        </section>

        <section v-if="priceDrops.length > 0" class="mdv-sec">
          <div class="m-section-head">
            <h2 class="m-section-title">{{ t('mobile.discover.section.drops') }}</h2>
            <HlButton data-jump size="sm" @click="router.push('/library?filter=discounted')">
              {{ t('mobile.discover.more') }}
            </HlButton>
          </div>
          <div class="mdv-list">
            <MobileGameCard v-for="g in priceDrops" :key="g.appid" :game="g" compact />
          </div>
        </section>

        <section v-if="epicOffers.length > 0 || steamFree.length > 0" id="m-free-sec" class="mdv-sec">
          <div class="m-section-head">
            <h2 class="m-section-title">{{ t('mobile.discover.section.free') }}</h2>
          </div>
          <div class="mdv-hscroll">
            <a
              v-for="eo in epicOffers"
              :key="'epic-' + eo.title"
              :href="eo.url"
              target="_blank"
              rel="noopener noreferrer"
              class="m-card mdv-mini-card"
            >
              <HlImg class="mdv-mini-card__img" :src="eo.image" :alt="eo.titleCn || eo.title" loading="lazy" />
              <span data-jump><span class="mdv-mini-card__title">{{ eo.titleCn || eo.title }}</span></span>
              <span class="m-badge m-badge--success">{{ t('mobile.discover.chip.epic') }}</span>
            </a>
            <router-link
              v-for="sf in steamFree"
              :key="'sf-' + sf.appid"
              class="m-card mdv-mini-card"
              :to="`/game/${sf.appid}`"
            >
              <HlImg class="mdv-mini-card__img" :src="sf.headerImage || ''" :alt="sf.name" loading="lazy" />
              <span data-jump><span class="mdv-mini-card__title">{{ sf.name }}</span></span>
              <span class="m-badge m-badge--accent">{{ t('mobile.card.free') }}</span>
            </router-link>
          </div>
        </section>

        <section v-if="hbGames.length > 0" id="m-hb-sec" class="mdv-sec">
          <div class="m-section-head">
            <h2 class="m-section-title">{{ hbLabel || t('mobile.discover.section.hb') }}</h2>
          </div>
          <div class="mdv-hscroll">
            <component
              :is="hg.appid > 0 ? 'router-link' : 'article'"
              v-for="hg in hbGames"
              :key="'hb-' + hg.name"
              class="m-card mdv-mini-card"
              :to="hg.appid > 0 ? `/game/${hg.appid}` : undefined"
            >
              <HlImg class="mdv-mini-card__img" :src="hg.headerImage || ''" :alt="hg.name" loading="lazy" />
              <span :data-jump="hg.appid > 0 ? '' : null"><span class="mdv-mini-card__title">{{ hg.name }}</span></span>
              <span v-if="hg.lowestCnyFen" class="m-badge m-badge--muted">{{ formatCnyFen(hg.lowestCnyFen) }}</span>
            </component>
          </div>
        </section>

        <section v-if="discoveries.length > 0" class="mdv-sec">
          <div class="m-section-head">
            <h2 class="m-section-title">{{ t('mobile.discover.section.discovery') }}</h2>
          </div>
          <div class="mdv-hscroll">
            <router-link
              v-for="dc in discoveries"
              :key="dc.appid"
              class="m-card mdv-mini-card"
              :to="`/game/${dc.appid}`"
            >
              <HlImg class="mdv-mini-card__img" :src="dc.headerImage" :alt="dc.name" loading="lazy" />
              <span data-jump><span class="mdv-mini-card__title">{{ dc.name }}</span></span>
              <span v-if="dc.positiveRate !== null" class="m-badge m-badge--accent">
                {{ Math.round(dc.positiveRate > 100 ? dc.positiveRate / 100 : dc.positiveRate) }}%
              </span>
            </router-link>
          </div>
        </section>

        <section v-if="recentGames.length > 0" class="mdv-sec">
          <div class="m-section-head">
            <h2 class="m-section-title">{{ t('mobile.discover.section.recent') }}</h2>
          </div>
          <div class="mdv-hscroll">
            <router-link
              v-for="rg in recentGames"
              :key="rg.appid"
              class="m-card mdv-mini-card"
              :to="`/game/${rg.appid}`"
            >
              <HlImg class="mdv-mini-card__img" :src="rg.headerImage" :alt="rg.name" loading="lazy" />
              <span data-jump><span class="mdv-mini-card__title">{{ rg.name }}</span></span>
              <span v-if="rg.basePriceFen !== null" class="m-badge m-badge--muted">{{ formatCnyFen(rg.basePriceFen) }}</span>
            </router-link>
          </div>
        </section>
      </template>
    </template>
  </div>
</template>

<style scoped>
.mdv-sec {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.mdv-list {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.mdv-hscroll {
  display: flex;
  gap: 10px;
  overflow-x: auto;
  scrollbar-width: none;
  padding-bottom: 4px;
}

.mdv-hscroll::-webkit-scrollbar {
  display: none;
}

.mdv-mini-card {
  width: 156px;
  padding: 8px;
  flex-shrink: 0;
  display: flex;
  flex-direction: column;
  gap: 6px;
  text-decoration: none;
  color: inherit;
  text-align: start;
}

.mdv-mini-card [data-jump] { padding-inline: 6px; justify-content: space-between; text-align: start; }

.mdv-mini-card__img {
  width: 100%;
  height: 76px;
  border-radius: var(--radius-sm);
  object-fit: cover;
  background: var(--surface-cover-1);
}

.mdv-mini-card__title {
  font-size: 13px;
  font-weight: 600;
  color: var(--text-primary);
  display: -webkit-box;
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
  overflow: hidden;
}
</style>
