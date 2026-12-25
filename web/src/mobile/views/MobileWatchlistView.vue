<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { gamesApi, watchPoolApi, type GameListItem, type PoolGroupGame } from '@/api/client'
import { formatCnyFen } from '@/api/regions'
import { errorText } from '@/lib/errorText'
import { useCrawlStatusStore } from '@/stores/crawlStatus'
import { useI18n } from '@/locales'
import { useGameMatches } from '@/composables/useGameMatches'
import DiscountPattern from '@/components/business/DiscountPattern.vue'
import { HlButton, HlEmpty, HlIcon, HlSelect, HlSkeleton, message } from '@/components/ui'
import GroupShortlist from '@/views/pool/GroupShortlist.vue'
import MobileGameCard from '../components/MobileGameCard.vue'

defineOptions({ name: 'MobileWatchlistView' })

const { t } = useI18n()
const crawlStore = useCrawlStatusStore()

type FollowFilter = '' | 'dropped' | 'hl' | 'changed' | 'history_missing'

const statusFilter = ref<FollowFilter>('')
const items = ref<GameListItem[]>([])
const total = ref(0)
const hasMore = ref(false)
const nextCursor = ref<string | null>(null)
const loading = ref(true)
const loadingMore = ref(false)
const searchText = ref('')
const matches = useGameMatches(searchText)
const patterns = ref<Awaited<ReturnType<typeof gamesApi.discountPatterns>>>({})
const buying = ref(false)
const groups = ref<{ label: string; value: string }[]>([])
const groupId = ref('')
const groupGames = ref<PoolGroupGame[]>([])
const groupLoading = ref(false)

watch([buying, groupId], async ([open, id], _, cleanup) => {
  let stale = false
  cleanup(() => { stale = true })
  groupGames.value = []
  if (!open) {
    groupId.value = ''
    groups.value = []
    return
  }
  groupLoading.value = true
  try {
    if (!id) {
      const result = await watchPoolApi.groups()
      if (stale) return
      groups.value = result.groups.filter(g => g.count > 0).map(g => ({ label: g.name, value: g.id }))
      groupId.value = groups.value[0]?.value ?? ''
    } else {
      const detail = await watchPoolApi.group(id)
      if (!stale) groupGames.value = detail.games
    }
  } catch (err) {
    if (!stale) {
      message.error(errorText(err))
      buying.value = false
    }
  } finally {
    if (!stale) groupLoading.value = false
  }
})

const chips = computed<{ id: FollowFilter; label: string }[]>(() => [
  { id: '', label: t('mobile.watch.all') },
  { id: 'dropped', label: t('mobile.watch.dropped') },
  { id: 'hl', label: t('mobile.watch.hl') },
  { id: 'changed', label: t('mobile.watch.changed') },
  { id: 'history_missing', label: t('mobile.watch.historyMissing') },
])

function filtered<T extends Pick<PoolGroupGame, 'appid' | 'name' | 'nameEn'>>(games: T[]) {
  const q = searchText.value.trim().toLowerCase()
  if (!q) return games
  return games.filter(
    (g) =>
      matches.value.has(g.appid) ||
      (g.name ?? '').toLowerCase().includes(q) ||
      (g.nameEn ?? '').toLowerCase().includes(q) ||
      String(g.appid).includes(q),
  )
}
const visibleItems = computed(() => filtered(items.value))
const visibleGroup = computed(() => filtered(groupGames.value))

async function load(reset = true) {
  if (reset) {
    loading.value = true
  } else {
    loadingMore.value = true
  }
  try {
    const res = await gamesApi.list({
      monitoredOnly: true,
      followStatus: statusFilter.value,
      sort: 'updated',
      limit: 40,
      after: reset ? null : nextCursor.value,
    })
    items.value = reset ? res.items : [...items.value, ...res.items]
    if (reset) patterns.value = {}
    const current = patterns.value
    if (res.items.length) {
      void gamesApi.discountPatterns(res.items.map(g => g.appid))
        .then(result => Object.assign(current, result))
        .catch(() => {})
    }
    total.value = res.total
    hasMore.value = res.hasMore
    nextCursor.value = res.nextCursor
  } catch (err) {
    message.error(errorText(err))
  } finally {
    loading.value = false
    loadingMore.value = false
  }
}

function selectChip(id: FollowFilter) {
  if (statusFilter.value === id) return
  statusFilter.value = id
  void load(true)
}

onMounted(() => void load(true))
watch(() => crawlStore.dataEpoch, () => void load(true))
</script>

<template>
  <div class="m-page">
    <div class="m-search-bar">
      <HlIcon name="search" :size="16" />
      <input
        v-model="searchText"
        type="search"
        class="m-search-input"
        :placeholder="t('mobile.discover.searchPlaceholder')"
      />
      <HlButton v-if="searchText" size="sm" variant="ghost" @click="searchText = ''">
        {{ t('mobile.discover.clearSearch') }}
      </HlButton>
    </div>

    <div class="m-chip-row">
      <button type="button" class="m-chip" :class="{ 'is-active': buying }" :aria-expanded="buying" @click="buying = !buying">
        {{ t(buying ? 'common.close' : 'pool.buy.open') }}
      </button>
      <button
        v-for="c in buying ? [] : chips"
        :key="c.id"
        type="button"
        class="m-chip"
        :class="{ 'is-active': statusFilter === c.id }"
        @click="selectChip(c.id)"
      >
        {{ c.label }}
      </button>
    </div>

    <div v-if="buying" class="mw-list">
      <HlSelect v-if="groups.length" v-model="groupId" searchable :options="groups" :aria-label="t('pool.section.groups')" />
      <HlSkeleton v-if="groupLoading" variant="card" :count="2" />
      <GroupShortlist v-else-if="groupGames.length" :games="groupGames" :filtered="visibleGroup" :page-size="20" />
      <HlEmpty v-else :text="t('pool.buy.noGroups')" />
    </div>
    <template v-else>
      <div class="m-section-head">
        <span class="m-section-title">{{ t('mobile.nav.watchlist') }}</span>
        <span class="m-badge m-badge--muted">{{ total }}</span>
      </div>

      <HlSkeleton v-if="loading" variant="card" :count="4" />
      <HlEmpty v-else-if="visibleItems.length === 0" :text="t('mobile.watch.empty')" />

      <div v-else class="mw-list">
        <div v-for="g in visibleItems" :key="g.appid" class="mw-item-wrap">
          <MobileGameCard :game="g" show-history-badge />
          <DiscountPattern compact :pattern="patterns[g.appid]" />
          <div class="mw-meta-strip">
            <span v-if="g.lowestPriceFen !== null && g.lowestPriceFen > 0">
              {{ t('mobile.card.lowestRef', { price: formatCnyFen(g.lowestPriceFen) }) }}
            </span>
            <span v-if="g.updatedAt">{{ g.updatedAt.slice(0, 10) }}</span>
          </div>
        </div>

        <HlButton
          v-if="hasMore"
          block
          :loading="loadingMore"
          @click="load(false)"
        >
          {{ t('mobile.library.loadMore') }}
        </HlButton>
      </div>
    </template>
  </div>
</template>

<style scoped>
.mw-list {
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.mw-item-wrap {
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.mw-meta-strip {
  display: flex;
  justify-content: space-between;
  padding: 0 6px;
  font-size: 11px;
  color: var(--text-muted);
}
</style>
