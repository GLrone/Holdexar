<script setup lang="ts">
import { computed, onMounted, reactive, ref, shallowRef, toRef, watch } from 'vue'
import { watchPoolApi, type TrackedAccount } from '@/api/client'
import { GAME_SORT_OPTIONS, type SortKey } from '@/api/regions'
import { wishesApi, type AccountWishlist, type WishGame } from '@/api/wishes'
import { HlButton, HlEmpty, HlInput, HlNewBadge, HlPagination, HlSelect, HlSwitch, message } from '@/components/ui'
import { newFeatureHintKey, useNewFeatureSeen } from '@/lib/newFeatures'
import { useSettingsStore } from '@/stores/settings'
import { beginTask, endTask } from '@/components/ui/island'
import { useGameMatches } from '@/composables/useGameMatches'
import { errorText } from '@/lib/errorText'
import { emptyFilters, filterWishes, rankWishes } from '@/lib/wishes'
import { useI18n, useLocaleFormat } from '@/locales'
import { useAccountStore } from '@/stores/account'
import { useCrawlStatusStore } from '@/stores/crawlStatus'
import { useFilterStore } from '@/stores/gamesFilter'
import GameIdentity from '@/components/business/GameIdentity.vue'
import { useOwnedLibStore } from '@/stores/ownedLib'
import { useLocalPluginsStore } from '@/stores/localPlugins'
import GlWishCompare from './GlWishCompare.vue'

const { t } = useI18n()
const fmt = useLocaleFormat()
const settings = useSettingsStore()
const { show: showCompareNew, dismiss: dismissCompareNew } = useNewFeatureSeen(
  'gamelib.wishCompare',
  settings,
)
const accounts = useAccountStore()
const store = useFilterStore()
const crawl = useCrawlStatusStore()
const owned = useOwnedLibStore()
const localPlugins = useLocalPluginsStore()
const tracked = shallowRef<TrackedAccount[]>([])
const steam = computed(() => tracked.value.filter(a => a.platform !== 'community' && a.kinds.wishlist))
const sources = computed(() => tracked.value.filter(a => a.platform === 'community' && a.kinds.wishlist))
const sid = ref('')
const account = computed(() => steam.value.find(a => a.steamid === sid.value))
const list = shallowRef<AccountWishlist>()
const games = shallowRef<WishGame[]>([])
const error = ref('')
const loading = ref(false)
const busy = ref(false)
const compare = ref(false)
const importing = reactive(new Set<string>())
const mountedTargets = computed(() => steam.value.filter(a => a.steamid === sid.value || importing.has(a.steamid)))
function setImporting(id: string, active: boolean) {
  if (active) importing.add(id)
  else importing.delete(id)
}
const order = ref('store')
const filters = reactive({ ...emptyFilters })
const advanced = ref(false)
const aliases = useGameMatches(toRef(filters, 'query'))
const page = ref(1)
const size = 40
const numeric = ['price', 'rating', 'reviews', 'discount'] as const
const releases = computed(() => [
  { value: '', label: t('wishes.all') },
  { value: 'released', label: t('wishes.released') },
  { value: 'coming', label: t('wishes.coming') },
])
const orders = computed(() => [
  { value: 'store', label: t('wishes.store') + ' · ' + t(GAME_SORT_OPTIONS.find(o => o.key === store.sortBy)?.labelKey ?? 'navbar.sort.smart') },
  ...(['steam', 'recent', 'cheap', 'positive'] as const).map(value => ({ value, label: t(`wishes.${value}`) })),
  ...GAME_SORT_OPTIONS.map(o => ({ value: o.key, label: o.key === 'new2026' ? t('wishes.year') : t(o.labelKey) })),
])
const sort = computed<SortKey>(() => order.value === 'store' ? store.sortBy : GAME_SORT_OPTIONS.find(o => o.key === order.value)?.key ?? 'default')
const rows = computed(() => rankWishes(list.value?.items ?? [], games.value, order.value))
const filtered = computed(() => filterWishes(rows.value, filters, aliases.value))
const offset = computed(() => (page.value - 1) * size)
const shown = computed(() => filtered.value.slice(offset.value, offset.value + size))
const accountLabel = (a: TrackedAccount) => [a.label || a.personaName, '…' + a.steamid.slice(-4)].filter(Boolean).join(' · ')
const options = computed(() => steam.value.map(a => {
  const label = accountLabel(a)
  const count = a.steamid === list.value?.steamid ? list.value.total : a.wishlistCount
  const fresh = a.steamid === list.value?.steamid ? list.value.newCount : a.newWishlistCount
  return {
    value: a.steamid,
    label: (count == null ? label : t('wishes.accountCount', { label, n: count })) + (fresh ? ' · ' + t('wishes.newCount', { n: fresh }) : ''),
  }
}))
function clearFilters() {
  Object.assign(filters, emptyFilters)
}
let version = 0
async function load(refreshAccounts = true) {
  const current = ++version
  loading.value = true
  error.value = ''
  try {
    if (refreshAccounts) {
      const data = await watchPoolApi.accounts()
      if (current !== version) return
      tracked.value = data
    }
    if (!account.value) {
      sid.value = steam.value.find(a => a.steamid === accounts.active?.steam_id)?.steamid ?? steam.value[0]?.steamid ?? ''
      if (!sid.value) list.value = undefined
      return
    }
    const [snapshot, ranking] = await Promise.all([wishesApi.list(sid.value), wishesApi.ranking(sid.value, sort.value, order.value === 'store')])
    if (current !== version) return
    list.value = snapshot
    games.value = ranking.items
    page.value = Math.min(page.value, Math.max(1, Math.ceil(filtered.value.length / size)))
  } catch (e) {
    if (current === version) error.value = sort.value === 'top100' ? t('wishes.rankError') : errorText(e)
  } finally {
    if (current === version) loading.value = false
  }
}
async function update(read: boolean) {
  if (busy.value || !sid.value || (!read && importing.has(sid.value))) return
  busy.value = true
  const task = 'wishes-refresh-' + sid.value
  if (!read) beginTask(task, t('wishes.refreshing'), { to: '/gamelib?s=wishlist' })
  try {
    if (read) {
      if (list.value?.syncedAt) await wishesApi.markRead(sid.value, list.value.syncedAt)
      filters.fresh = false
    } else {
      const result = await watchPoolApi.sync(sid.value)
      if (result.inflight) message.info(t('wishes.running'))
      if (owned.ready || owned.loading) void owned.load(true)
    }
    await load()
  } catch (e) {
    message.error(errorText(e))
  } finally {
    busy.value = false
    if (!read) endTask(task)
  }
}
watch(sid, () => {
  list.value = undefined
  games.value = []
  clearFilters()
  compare.value = false
})
watch([sid, sort, () => order.value === 'store'], ([id], [before]) => load(!!before && id !== before))
watch(compare, active => { if (!active && list.value) void load() })
watch(() => localPlugins.hasWishlistPlugin, (has) => { if (!has) compare.value = false })
watch([filters, order, sid], () => { page.value = 1 })
watch(() => crawl.dataEpoch, () => {
  if (!busy.value && !compare.value) void load()
})
onMounted(() => {
  void localPlugins.ensureLoaded()
  if (!accounts.loaded) void accounts.load()
  void load()
})
</script>

<template>
  <section class="wishes">
    <header class="wish-tools">
      <label v-if="steam.length" class="wish-account">{{ t('wishes.account') }}
        <HlSelect v-model="sid" :options="options" :disabled="busy" searchable />
      </label>
      <router-link data-jump to="/pool">{{ t('wishes.manage') }}</router-link>
      <div v-if="sid" class="wish-actions">
        <HlButton v-if="!compare" size="sm" :loading="busy" :disabled="loading || importing.has(sid)" @click="update(false)">{{ t('wishes.refresh') }}</HlButton>
        <template v-if="localPlugins.hasWishlistPlugin">
          <HlButton size="sm" :disabled="busy || !list?.syncedAt" :variant="compare ? 'default' : 'primary'" @click="dismissCompareNew(); compare = !compare">
            {{ t(compare ? 'wishes.back' : 'wishes.compare') }}
          </HlButton>
          <HlNewBadge
            v-if="showCompareNew && !compare"
            size="sm"
            :hint="t(newFeatureHintKey('gamelib.wishCompare'))"
          />
        </template>
      </div>
    </header>
    <GlWishCompare
      v-for="target in mountedTargets" :key="target.steamid" :target="target" :target-label="accountLabel(target)"
      :selected="target.steamid === sid" :comparing="localPlugins.hasWishlistPlugin && compare && !!list && !error" :loading="loading" :busy="busy"
      :sources="sources" :rows="target.steamid === sid ? rows : []" :owned-appids="target.steamid === sid ? list?.ownedAppids ?? [] : []"
      @busy="busy = $event" @active="setImporting(target.steamid, $event)"
      @select="sid = target.steamid" @reload="load"
    />
    <div v-if="error" role="alert">
      {{ error }} <HlButton size="sm" @click="load()">{{ t('wishes.retry') }}</HlButton>
      <HlButton v-if="sort === 'top100'" size="sm" @click="order = 'steam'">{{ t('wishes.steam') }}</HlButton>
    </div>
    <HlEmpty v-else-if="!list" icon="" :text="t(loading || sid ? 'wishes.loading' : 'wishes.noAccount')" />
    <template v-else-if="list && account">
      <div class="wish-summary">
        <strong>{{ t('wishes.total', { n: list.total }) }}</strong>
        <b>{{ t('wishes.newCount', { n: list.newCount }) }}</b>
        <span class="wish-sync">{{ list.syncedAt ? t('wishes.last', { time: list.syncedAt.replace('T', ' ').slice(0, 16) }) : t('wishes.needsSync') }}</span>
        <HlButton v-if="list.newCount && !compare" size="sm" :disabled="busy || loading" @click="update(true)">{{ t('wishes.read') }}</HlButton>
        <p v-if="!compare">{{ t('wishes.track') }}</p>
      </div>
      <template v-if="!compare">
        <div class="wish-tools">
          <label class="wish-sort">{{ t('wishes.order') }}<HlSelect v-model="order" :options="orders" /></label>
          <HlInput v-model="filters.query" :placeholder="t('wishes.query')" :aria-label="t('wishes.query')" type="search" />
          <HlSwitch v-model="filters.fresh" accent :label="t('wishes.unread')" />
          <HlButton size="sm" :aria-expanded="advanced" :variant="advanced ? 'primary' : 'default'" @click="advanced = !advanced">{{ t('wishes.filters') }}</HlButton>
          <HlButton v-if="Object.values(filters).some(v => v !== '' && v !== false)" size="sm" @click="clearFilters">{{ t('wishes.reset') }}</HlButton>
        </div>
        <div v-if="advanced" class="wish-filters">
          <label>{{ t('wishes.release') }}<HlSelect v-model="filters.release" :options="releases" /></label>
          <label v-for="key in numeric" :key="key">{{ t(`wishes.${key}`) }}
            <HlInput v-model="filters[key]" :aria-label="t(`wishes.${key}`)" type="number" :placeholder="t('wishes.all')" />
          </label>
        </div>
        <p role="status">{{ loading ? t('wishes.loading') : t('wishes.filtered', { n: filtered.length }) }}</p>
        <div v-if="shown.length" class="wish-scroll">
          <table class="wish-table">
            <thead><tr>
              <th>{{ t('wishes.rank') }}</th><th>{{ t('wishes.game') }}</th><th>{{ t('wishes.added') }}</th>
              <th>{{ t('wishes.review') }}</th><th>{{ t('wishes.cn') }}</th><th>{{ t('wishes.difference') }}</th>
            </tr></thead>
            <tbody><tr v-for="(row, i) in shown" :key="row.appid">
              <td><b>{{ offset + i + 1 }}</b></td>
              <td>
                <div class="wish-game">
                  <router-link data-jump="game" v-if="row.game?.name || row.game?.nameEn" :to="`/game/${row.appid}`">
                    <GameIdentity :game="row.game">
                      <small>
                        {{ row.game.unreleased ? t('wishes.coming') : '' }} {{ row.game.releaseDate?.slice(0, 10) }}
                        {{ row.owned ? t('wishes.owned') : '' }}
                        <template v-if="row.game.boardRank"> · TOP {{ row.game.boardRank }}</template>
                      </small>
                    </GameIdentity>
                  </router-link>
                  <a data-jump="game" v-else :href="`https://store.steampowered.com/app/${row.appid}/`" target="_blank" rel="noopener noreferrer">
                    <GameIdentity :game="{ appid: row.appid, name: '' }" />
                  </a>
                  <b v-if="row.newAt" class="wish-tag" :title="row.newAt.replace('T', ' ').slice(0, 16)">{{ t('wishes.new') }}</b>
                </div>
              </td>
              <td :data-label="t('wishes.added')">{{ row.addedAt?.slice(0, 10) ?? '—' }}</td>
              <td :data-label="t('wishes.review')">{{ row.game?.rating != null ? fmt.fixed(row.game.rating, 1) + '%' : '—' }} · {{ row.game?.reviews != null ? fmt.group(row.game.reviews) : '—' }}</td>
              <td :data-label="t('wishes.cn')"><b v-if="row.game?.discount">−{{ row.game.discount }}% </b>{{ row.game?.price != null ? '¥' + fmt.money(row.game.price / 100) : '—' }}</td>
              <td :data-label="t('wishes.difference')">{{ row.game?.diffFen != null ? '¥' + fmt.money(row.game.diffFen / 100) : '—' }}</td>
            </tr></tbody>
          </table>
        </div>
        <HlEmpty v-else-if="!loading" icon="" :text="t('wishes.empty')" />
        <HlPagination v-if="filtered.length > size" v-model="page" :total="filtered.length" :page-size="size" />
      </template>
    </template>
  </section>
</template>

<style scoped>
.wishes { container-type: inline-size; display: grid; padding: 2px 16px 28px; gap: 16px; min-width: 0; grid-template-columns: minmax(0, 1fr); }
.wish-tools, .wish-actions, .wish-summary { display: flex; align-items: center; flex-wrap: wrap; gap: 12px; }
.wish-tools { align-items: flex-end; }
.wish-tools > :not(label) { margin-bottom: 3px; }
.wish-tools > .hl-input-wrap { width: 190px; }
.wish-actions { margin-left: auto; }
.wishes label { display: grid; gap: 6px; font-size: 12px; color: var(--text-secondary); min-width: 0; }
.wishes label :deep(.hl-select-wrap) { width: 100%; min-width: 0; }
.wish-account { width: min(430px, 100%); }
.wish-sort { width: min(260px, 100%); }
.wish-summary {
  gap: 6px 12px; padding: 14px 18px; border: 1px solid var(--border-soft); border-radius: var(--radius-lg);
  background: linear-gradient(110deg, var(--accent-a10), transparent 64%), var(--bg-card);
}
.wish-summary p { flex-basis: 100%; }
.wish-sync { margin-inline-start: auto; }
.wish-summary strong { font-size: 20px; }
.wish-summary b, .wish-tag { color: var(--accent); background: var(--accent-a15); border-radius: 6px; padding: 3px 7px; }
.wish-tag { font-size: 11px; }
.wish-summary span, .wishes p, .wish-table small { color: var(--text-secondary); font-size: 13px; }
.wishes p { margin: 0; }
.wish-filters { display: grid; gap: 12px; grid-template-columns: repeat(auto-fit, minmax(140px, 1fr)); }
.wish-scroll { overflow-x: auto; border: 1px solid var(--border-soft); border-radius: var(--radius-lg); }
.wish-table tr:last-child td { border-bottom: none; }
.wish-table tbody tr:is(:hover, :focus-within) { background: var(--accent-a08); }
.wish-table td:first-child b {
  display: inline-grid; place-items: center; min-width: 26px; padding: 4px;
  border-radius: var(--radius-sm); background: var(--bg-soft);
}
.wish-table tr:nth-child(-n+3) td:first-child b { background: var(--accent-a15); }
.wish-game { display: flex; align-items: center; gap: 8px; }
.wish-game .wish-tag { flex-shrink: 0; margin-inline-start: auto; }
.wish-table td:nth-child(5) { font-weight: 650; }
.wish-table td:nth-child(5) b { color: var(--success); white-space: nowrap; padding: 3px 5px; margin-right: 6px; background: var(--success-a15); border-radius: var(--radius-sm); }
.wish-table :deep(.game-identity) { --cover-width: 92px; }
.wish-table { border-collapse: collapse; width: 100%; font-size: 13px; font-variant-numeric: tabular-nums; }
.wish-table th, .wish-table td { text-align: right; padding: 12px 10px; border-bottom: 1px solid var(--border-soft); white-space: nowrap; }
.wish-table th { font-weight: 500; color: var(--text-secondary); background: var(--bg-card); }
.wish-table :is(th, td):nth-child(2) { text-align: left; min-width: 170px; white-space: normal; overflow-wrap: anywhere; }
.wish-table tr:nth-child(-n+3) td:first-child { color: var(--accent); }
.wish-table small { font-size: 11px; font-weight: 400; }
.wish-table small:empty { display: none; }
@container (max-width: 860px) {
  .wish-scroll { border: 0; border-radius: 0; }
  .wish-table thead { position: absolute; width: 1px; height: 1px; clip-path: inset(50%); }
  .wish-table, .wish-table tbody { display: grid; gap: 12px; min-width: 0; }
  .wish-table tr {
    display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); padding: 12px; gap: 12px;
    background: var(--bg-card); border: 1px solid var(--border-soft); border-radius: var(--radius-lg);
  }
  .wish-table td { padding: 0; border: 0; text-align: left; white-space: normal; overflow-wrap: anywhere; }
  .wish-table td:first-child { grid-column: 1; grid-row: 1; align-self: center; }
  .wish-table td:nth-child(2) { grid-column: 1 / -1; grid-row: 1; margin-left: 34px; min-width: 0; }
  .wish-table td[data-label]::before { display: block; content: attr(data-label); color: var(--text-muted); font-size: 11px; font-weight: 400; margin-bottom: 5px; }
  .wish-table :deep(.game-identity) { --cover-width: 72px; }
  .wish-tools > .hl-input-wrap, .wish-sort { width: 100%; }
  .wish-summary { padding: 12px; gap: 6px 10px; }
  .wish-summary p { font-size: 12px; }
  .wish-tools { gap: 8px; }
  .wish-actions, .wish-sync { margin-left: 0; }
}
</style>
