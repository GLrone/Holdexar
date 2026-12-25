<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { RouterLink } from 'vue-router'
import { invalidateGetCache, metadataApi, request } from '@/api/client'
import { useNow } from '@/composables/useNow'
import { refreshPersonalGames } from '@/composables/usePersonalGames'
import { HlButton, HlChip, HlNewBadge, message } from '@/components/ui'
import { newFeatureHintKey, useNewFeatureSeen } from '@/lib/newFeatures'
import { useI18n } from '@/locales'
import { beijingShort } from '@/locales/format'
import { useSettingsStore } from '@/stores/settings'
import GameIdentity from './GameIdentity.vue'

const { t } = useI18n()
const settings = useSettingsStore()
const { show: showPassNew, dismiss: dismissPassNew } = useNewFeatureSeen('crawl.gamepass', settings)
const sources = [
  { key: 'epic', name: 'Epic', count: 'isEpic', file: 'epic' },
  { key: 'hb', name: 'Humble', count: 'isHb', file: 'hb' },
  { key: 'xgp', name: 'Game Pass', count: 'xgpTier', file: 'xgpTiered' },
] as const
type Source = (typeof sources)[number]
const status = ref<Awaited<ReturnType<typeof metadataApi.status>>>()
const busy = ref('')
const result = ref('')
const failed = ref(false)

type Announcement = { leavesOn: string; sourceUrl: string; mode: 'online' | 'local'; expiresAt?: string }
type PassGame = { appid: number; name: string; nameEn: string; headerImage: string; hasLocal?: boolean }
type Arrival = PassGame & { startsAt: string; sourceUrl: string }
type Lineup = { items: (PassGame & Announcement)[] | null; recent?: Arrival[] | null; upcoming?: Arrival[] | null }
const updateMessages = {
  pending: 'localData.passPending',
  running: 'localData.passLoading',
  failed: 'localData.passError',
  arrivalsError: 'localData.passArrivalsError',
  departureError: 'localData.passDepartureError',
} as const
type UpdateState = keyof typeof updateMessages | 'ok'
type PassGroup = { key: string; sourceUrl: string; catalog: boolean; games: PassGame[] } & (
  | (Announcement & { expiry: string })
  | { startsAt: string; time: string }
)
type PassUpdate = {
  matched: number; listed: number; mode: string
  recent?: number; upcoming?: number; arrivalsError?: string; departureError?: string
}
const categories = [
  { key: 'recent', label: 'localData.passRecent', empty: 'localData.passRecentEmpty' },
  { key: 'upcoming', label: 'localData.passUpcoming', empty: 'localData.passUpcomingEmpty' },
  { key: 'items', label: 'localData.passLeaving', empty: 'localData.passEmpty' },
] as const
const groups = ref<Record<keyof Lineup, PassGroup[]>>()
const selected = ref<keyof Lineup>()
const active = computed(() => categories.find(c => selected.value ? c.key === selected.value : groups.value?.[c.key].length) ?? categories[0])
const passState = ref<UpdateState>()
const readFailed = ref(false)
const reload = ref(0)
const passFailed = computed(() => passState.value === 'failed' || passState.value === 'arrivalsError' || passState.value === 'departureError')
const passResult = computed(() => {
  const state = passState.value
  if (!state || state === 'ok' || busy.value === 'pass' || readFailed.value) return ''
  if (state === 'pending' && categories.some(c => groups.value?.[c.key].length)) return ''
  return t(updateMessages[state], { recent: countGames('recent'), upcoming: countGames('upcoming') })
})

function countGames(key: keyof Lineup) {
  return groups.value?.[key].reduce((n, group) => n + group.games.length, 0) ?? '—'
}

function localTime(utc?: string) {
  const ts = utc ? Date.parse(utc) : NaN
  return Number.isFinite(ts) ? beijingShort(ts) : ''
}

function arrivalGroups(games: Arrival[] | null | undefined, newestFirst: boolean) {
  const batches = new Map<string, PassGroup & { time: string }>()
  for (const { startsAt, sourceUrl, ...game } of games ?? []) {
    const time = localTime(startsAt)
    const key = [time, sourceUrl].join('|')
    const group = batches.get(key)
    if (group) group.games.push(game)
    else batches.set(key, { key, startsAt, sourceUrl, time, catalog: true, games: [game] })
  }
  return Array.from(batches.values()).sort((a, b) => {
    if (!a.time || !b.time) return Number(!!b.time) - Number(!!a.time)
    return newestFirst ? b.time.localeCompare(a.time) : a.time.localeCompare(b.time)
  })
}

watch([useNow(30_000), reload], async (_, __, cleanup) => {
  const controller = new AbortController()
  cleanup(() => controller.abort())
  try {
    const { items, recent, upcoming, updateState } = await request<Lineup & { updateState?: UpdateState }>(
      'GET', '/metadata/xgp/departures', undefined, { noCache: true, signal: controller.signal },
    )
    if (controller.signal.aborted) return
    const departures = new Map<string, PassGroup>()
    for (const { leavesOn, sourceUrl, mode, expiresAt, ...game } of items ?? []) {
      const catalog = sourceUrl === 'https://www.xbox.com/en-US/xbox-game-pass/games'
      const expiry = catalog ? localTime(expiresAt) : ''
      const key = [leavesOn, sourceUrl, mode, expiry].join('|')
      const group = departures.get(key)
      if (group) group.games.push(game)
      else departures.set(key, { key, leavesOn, sourceUrl, mode, catalog, expiry, games: [game] })
    }
    groups.value = {
      items: Array.from(departures.values()),
      recent: arrivalGroups(recent, true),
      upcoming: arrivalGroups(upcoming, false),
    }
    if (busy.value !== 'pass') passState.value = updateState
    readFailed.value = false
  } catch {
    if (!controller.signal.aborted) readFailed.value = true
  }
}, { immediate: true })

async function refreshPass() {
  dismissPassNew()
  if (busy.value) return
  busy.value = 'pass'
  const progress = message.progress(t('localData.passLoading'))
  try {
    const res = await request<PassUpdate>(
      'POST', '/metadata/xgp/departures/refresh', undefined, { timeoutMs: 90_000 },
    )
    passState.value = res.arrivalsError ? 'arrivalsError' : res.departureError ? 'departureError' : 'ok'
    reload.value++
    refreshPersonalGames()
    if (!passFailed.value) {
      const key = res.recent == null || res.upcoming == null
        ? (res.mode === 'local' ? 'localData.passLocal' : 'localData.passOnline')
        : (res.mode === 'local' ? 'localData.passUpdatedLocal' : 'localData.passUpdated')
      message.success(t(key, { count: res.matched, total: res.listed, recent: res.recent ?? 0, upcoming: res.upcoming ?? 0 }))
    }
  } catch {
    passState.value = 'failed'
  } finally {
    busy.value = ''
    progress.close()
  }
}

async function refresh(source?: Source | 'bundles') {
  if (busy.value) return
  failed.value = false
  result.value = ''
  const bundles = source === 'bundles'
  busy.value = bundles ? source : source?.key || 'status'
  const progress = message.progress(bundles ? t('localData.fetching') : source ? t('localData.reading', { name: source.name }) : t('localData.refreshing'))
  let imported = false
  try {
    if (source) {
      const res = bundles ? await metadataApi.refreshBundleCounts() : await metadataApi.importLocal(source.key)
      if (!res.ok || res.updated == null) {
        failed.value = true
        result.value = bundles ? t('localData.bundleError') : t('localData.unavailable', { name: source.name })
        message.error(result.value)
        return
      }
      imported = true
      result.value = t('localData.done', { name: bundles ? t('localData.bundles') : source.name, n: res.updated })
      invalidateGetCache('/games')
      progress.update(t('localData.refreshing'))
    }
    status.value = await metadataApi.status()
    message.success(result.value || t('localData.updated'))
  } catch {
    failed.value = true
    result.value = imported ? t('localData.recheck') : t(bundles ? 'localData.bundleError' : 'localData.failed')
    message.error(result.value)
  } finally {
    progress.close()
    busy.value = ''
  }
}
</script>

<template>
  <div class="card section-card" data-section="crawl.section.localData">
    <div class="section-title">{{ t('crawl.section.localData') }}</div>
    <section class="pass-departures" :aria-label="t('localData.passTitle')">
      <div class="data-source">
        <strong>{{ t('localData.passTitle') }}</strong>
        <HlNewBadge
          v-if="showPassNew"
          size="sm"
          :hint="t(newFeatureHintKey('crawl.gamepass'))"
        />
        <HlButton size="sm" :loading="busy === 'pass'" :disabled="!!busy" @click="refreshPass">
          {{ t('localData.passUpdate') }}
        </HlButton>
      </div>
      <div class="section-desc">{{ t('localData.passHint') }}</div>
      <div v-if="passResult" class="pass-status" :role="passFailed ? 'alert' : 'status'">{{ passResult }}</div>
      <div class="pass-switch" role="group" :aria-label="t('localData.passTitle')">
        <HlChip
          v-for="category in categories" :key="category.key"
          :on="category.key === active.key" :aria-pressed="category.key === active.key"
          :data-kind="category.key" @click="selected = category.key"
        >
          {{ t(category.label, { n: countGames(category.key) }) }}
        </HlChip>
      </div>
      <div v-if="readFailed" class="data-source" role="status">
        {{ t('localData.passReadError') }}
        <HlButton size="sm" @click="reload++">{{ t('common.retry') }}</HlButton>
      </div>
      <div v-else-if="!passResult && busy !== 'pass' && !groups?.[active.key].length" class="pass-status" role="status">
        {{ t(groups ? active.empty : 'common.loading') }}
      </div>
      <div v-for="group in groups?.[active.key]" :key="group.key" class="pass-group">
        <div class="pass-date">
          <template v-if="'leavesOn' in group">
            <time :datetime="group.leavesOn">{{ group.leavesOn }}</time>
            <span>{{ t(group.catalog ? 'localData.passLastFullDay' : 'localData.passDate', { n: group.games.length }) }}</span>
            <span v-if="group.expiry" class="pass-expiry">{{ t('localData.passExpiry', { time: group.expiry }) }}</span>
            <span v-if="group.mode === 'local'">{{ t('localData.passImported') }}</span>
          </template>
          <template v-else-if="group.time">
            <time class="pass-start" :datetime="group.startsAt">{{ group.time.slice(0, 10) }}</time>
            <span>{{ t('localData.passStart', { time: group.time.slice(-5), n: group.games.length }) }}</span>
          </template>
          <span v-else>{{ t('localData.passUnscheduled', { n: group.games.length }) }}</span>
          <a data-jump class="pass-source" :href="group.sourceUrl" target="_blank" rel="noopener noreferrer">
            {{ t(group.catalog ? 'localData.passCatalog' : 'localData.passSource') }}
          </a>
        </div>
        <ul class="pass-grid">
          <li v-for="game in group.games" :key="game.appid || game.name" class="pass-game">
            <a
              v-if="game.appid > 0 && game.hasLocal === false"
              class="pass-identity" :href="`https://store.steampowered.com/app/${game.appid}/`"
              target="_blank" rel="noopener noreferrer"
            >
              <GameIdentity :game="game">
                <span data-jump>{{ t('gameDetail.link.steamStore') }}</span>
              </GameIdentity>
            </a>
            <RouterLink v-else-if="game.appid > 0" class="pass-identity" :to="'/game/' + game.appid">
              <GameIdentity :game="game">
                <span data-jump>{{ t('nav.gameDetail') }}</span>
              </GameIdentity>
            </RouterLink>
            <div v-else class="pass-identity">
              <GameIdentity :game="game">
                <small>{{ t('localData.passUnmatched') }}</small>
              </GameIdentity>
            </div>
          </li>
        </ul>
      </div>
    </section>
    <div class="section-desc">{{ t('localData.desc') }}</div>
    <HlButton size="sm" :loading="busy === 'status'" :disabled="!!busy" @click="refresh()">
      {{ t(status ? 'tracking.reload' : 'localData.view') }}
    </HlButton>
    <template v-if="status">
      <div class="data-source">
        <span>{{ t('localData.count', { name: t('localData.bundles'), n: status.counts.bundleCount }) }}</span>
        <span>{{ status.bartervg.fetchedAt ? t('localData.last', { time: status.bartervg.fetchedAt.slice(0, 16).replace('T', ' ') }) : t('localData.never') }}</span>
        <HlButton size="sm" :disabled="!!busy" :loading="busy === 'bundles'" @click="refresh('bundles')">
          {{ t('localData.refreshBundles') }}
        </HlButton>
      </div>
      <p>{{ status.sourceDir === '.' ? t('localData.working') : t('localData.folder', { dir: status.sourceDir }) }}</p>
      <div v-for="source in sources" :key="source.key" class="data-source">
        <span>{{ t('localData.count', { name: source.name, n: status.counts[source.count] }) }}</span>
        <span>{{ status.files[source.file] }}<template v-if="source.key === 'xgp'"> · {{ status.files.xgpLinks }}</template></span>
        <HlButton size="sm" :disabled="!!busy" :loading="busy === source.key" @click="refresh(source)">
          {{ t('localData.import', { name: source.name }) }}
        </HlButton>
      </div>
    </template>
    <p v-if="result" :role="failed ? 'alert' : 'status'">{{ result }}</p>
  </div>
</template>

<style scoped>
.data-source { display: flex; align-items: center; gap: 12px; flex-wrap: wrap; padding-block: 8px; }
.data-source span + span { flex: 1; color: var(--text-secondary); font-size: 12px; overflow-wrap: anywhere; }
.pass-departures { container-type: inline-size; border-bottom: 1px solid var(--border-soft); padding-bottom: 16px; margin-bottom: 16px; }
.pass-departures > .data-source { justify-content: space-between; font-size: 18px; }
.pass-switch { display: flex; flex-wrap: wrap; gap: 8px; margin-block: 14px 18px; }
.pass-group { display: grid; grid-template-columns: 178px minmax(0, 1fr); gap: 16px; position: relative; padding: 0 0 18px 19px; }
.pass-group:last-child { padding-bottom: 0; }
.pass-group:not(:last-child)::before { content: ''; position: absolute; top: 12px; left: 4px; height: 100%; border-left: 1px solid var(--border-strong); }
.pass-group::after {
  content: ''; position: absolute; top: 9px; left: 0; width: 9px; height: 9px; border-radius: 50%;
  background: var(--accent); box-shadow: 0 0 0 4px var(--accent-a10);
}
.pass-date, .pass-status { color: var(--text-secondary); font-size: 12px; line-height: 1.6; }
.pass-date { display: grid; align-content: start; gap: 5px; padding-top: 3px; font-variant-numeric: tabular-nums; }
.pass-date time { font-weight: 650; font-size: 16px; color: var(--warning); line-height: 1.35; white-space: nowrap; }
.pass-date .pass-start { color: var(--text-primary); }
.pass-source, .pass-identity [data-jump] { justify-self: start; }
.pass-expiry { text-wrap: pretty; }
.pass-grid {
  display: grid; grid-template-columns: repeat(auto-fill, minmax(min(306px, 100%), 1fr));
  gap: 10px; padding: 0; margin: 0; list-style: none;
}
.pass-identity {
  display: grid; align-items: center; height: 100%; padding: 10px; box-sizing: border-box;
  border: 1px solid var(--border-soft); border-radius: var(--radius); background: var(--bg-base);
  color: inherit; text-decoration: none; --cover-width: 112px;
}
.pass-identity :deep(.game-identity__name) { font-size: 14px; }
a.pass-identity:is(:hover, :focus-visible) { border-color: var(--accent); background: var(--accent-a08); }
.pass-identity small { font-size: 11px; color: var(--text-muted); }
.pass-identity [data-jump] { margin-top: 4px; }
@container (max-width: 820px) {
  .pass-group { grid-template-columns: minmax(0, 1fr); gap: 8px; }
  .pass-date { display: flex; flex-wrap: wrap; align-items: baseline; gap: 4px 12px; }
}
@container (max-width: 440px) {
  .pass-identity { --cover-width: 30%; padding: 8px; }
  .pass-group { padding-left: 14px; }
  .pass-switch { gap: 6px; }
}
</style>
