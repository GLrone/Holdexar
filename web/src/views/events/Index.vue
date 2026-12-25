<script setup lang="ts">
import { computed } from 'vue'

import type { SteamEventItem } from '@/api/client'
import { HlButton, HlEmpty, HlIcon, HlSkeleton, message } from '@/components/ui'
import { beginTask, endTask } from '@/components/ui/island'
import { useNow } from '@/composables/useNow'
import { errorText } from '@/lib/errorText'
import { displayRangeIso, eventCalendar, eventDaysUntil } from '@/lib/steamEvents'
import { useI18n } from '@/locales'
import { useLocaleStore } from '@/stores/locale'
import { useSteamEventsStore } from '@/stores/steamEvents'

const { t } = useI18n()
const localeStore = useLocaleStore()
const store = useSteamEventsStore()
store.start()

const now = useNow(1000)

async function syncCalendar() {
  if (store.syncing) return
  const task = 'events-sync'
  const to = '/events'
  beginTask(task, t('steamEvents.syncing'), { to })
  try {
    const result = await store.sync()
    if (!result) return
    if (!result.loaded) {
      message.warning(t('steamEvents.reloadFailed'), { to })
      return
    }
    message.success(t('steamEvents.synced', { count: result.count }), {
      to, detail: result.backfilled ? t('steamEvents.backfilled', { count: result.backfilled }) : '',
    })
  } catch (e) {
    message.error(t('steamEvents.syncFailed'), { detail: errorText(e), retry: syncCalendar, to })
  } finally {
    endTask(task)
  }
}

/* 分类章词条 key 静态映射：模板动态拼接 key 会绕开 MessageKey 类型校验，
   check-i18n 也无法核对失效引用 */
const CATEGORY_KEYS = {
  seasonal_sale: 'steamEvents.category.seasonal_sale',
  next_fest: 'steamEvents.category.next_fest',
  themed_fest: 'steamEvents.category.themed_fest',
} as const

function categoryLabel(e: SteamEventItem): string {
  return t(CATEGORY_KEYS[e.category])
}

const calendar = computed(() => eventCalendar(store.payload?.events ?? [], now.value))
const countdown = computed(() => calendar.value.hero)

function displayName(e: SteamEventItem): string {
  return localeStore.locale === 'zh-CN' ? e.nameZh || e.nameEn : e.nameEn
}

function rangeText(e: SteamEventItem, withTime = false): string {
  return t('steamEvents.dateRange', displayRangeIso(e, localeStore.locale, withTime))
}

function startText(e: SteamEventItem): string {
  const n = eventDaysUntil(e.startTs, now.value, localeStore.locale)
  if (n === 0) return t('steamEvents.startsToday')
  if (n === 1) return t('steamEvents.startsTomorrow')
  return t('steamEvents.startsIn', { n })
}

function endText({ event, days, hours }: typeof calendar.value.live[number]): string {
  if (days > 0) return t('steamEvents.endsIn', { days, hours: Number(hours) })
  return eventDaysUntil(event.endTs, now.value, localeStore.locale) === 0
    ? t('steamEvents.endsToday')
    : t('steamEvents.endsTomorrow')
}
</script>

<template>
  <div class="events-page">
    <div class="events-controls">
      <span v-if="store.payload?.stale">{{ t('steamEvents.refreshing') }}</span>
      <span v-if="store.payload?.fetchedAt">{{
        t('steamEvents.updatedAt', { time: store.payload.fetchedAt.slice(0, 16).replace('T', ' ') })
      }}</span>
      <HlButton size="sm" :loading="store.syncing" @click="syncCalendar">
        <HlIcon v-if="!store.syncing" name="refresh" :size="14" />
        {{ t(store.syncing ? 'steamEvents.syncing' : 'steamEvents.sync') }}
      </HlButton>
    </div>
    <HlSkeleton v-if="store.state === 'loading'" variant="card" :count="4" class="events-skeleton" />
    <div v-else-if="store.state === 'failed'" class="events-failed">
      <HlEmpty size="md" :text="t('steamEvents.loadFailed')" />
      <HlButton variant="text" :disabled="store.syncing" @click="store.load()">{{ t('steamEvents.retry') }}</HlButton>
    </div>
    <template v-else>
      <div v-if="countdown" class="card events-hero" data-section="steamEvents.section.hero">
        <div class="events-hero__meta">
          <span class="events-chip events-chip--season">{{ categoryLabel(countdown.event) }}</span>
          <span class="events-hero__range">{{
            rangeText(countdown.event, true)
          }}{{ t('steamEvents.tzNote') }}</span>
        </div>
        <div class="events-hero__name">{{ displayName(countdown.event) }}</div>
        <div class="events-hero__label">
          {{ t(countdown.labelKey, { name: displayName(countdown.event) }) }}
        </div>
        <div class="events-countdown" role="timer">
          <span class="events-countdown__block">
            <span class="events-countdown__num">{{ countdown.days }}</span>
            <span class="events-countdown__unit">{{ t('steamEvents.countdown.days') }}</span>
          </span>
          <span class="events-countdown__block">
            <span class="events-countdown__num">{{ countdown.hours }}</span>
            <span class="events-countdown__unit">{{ t('steamEvents.countdown.hours') }}</span>
          </span>
          <span class="events-countdown__block">
            <span class="events-countdown__num">{{ countdown.minutes }}</span>
            <span class="events-countdown__unit">{{ t('steamEvents.countdown.minutes') }}</span>
          </span>
          <span class="events-countdown__block">
            <span class="events-countdown__num">{{ countdown.seconds }}</span>
            <span class="events-countdown__unit">{{ t('steamEvents.countdown.seconds') }}</span>
          </span>
        </div>
      </div>
      <HlEmpty
        v-else
        size="md"
        :text="t('steamEvents.noNext')"
      />

      <!-- 进行中 -->
      <section v-if="calendar.live.length > 0" class="events-section">
        <h2 class="events-section__title">{{ t('steamEvents.section.live') }}</h2>
        <div
          v-for="timer in calendar.live"
          :key="timer.event.key"
          class="card events-row events-row--live"
        >
          <span class="events-row__tag"><span class="events-chip events-chip--season">{{ categoryLabel(timer.event) }}</span></span>
          <span class="events-row__name">{{ displayName(timer.event) }}</span>
          <span class="events-row__dates">{{ rangeText(timer.event) }}</span>
          <span class="events-row__status events-row__status--live">{{ endText(timer) }}</span>
        </div>
      </section>

      <!-- 即将开始 -->
      <section v-if="calendar.upcoming.length > 0" class="events-section">
        <h2 class="events-section__title">{{ t('steamEvents.section.upcoming') }}</h2>
        <div v-for="e in calendar.upcoming" :key="e.key" class="card events-row">
          <span class="events-row__tag"><span class="events-chip">{{ categoryLabel(e) }}</span></span>
          <span class="events-row__name">{{ displayName(e) }}</span>
          <span class="events-row__dates">{{ rangeText(e) }}</span>
          <span class="events-row__status">{{ startText(e) }}</span>
        </div>
      </section>

      <!-- 最近已结束（截尾） -->
      <section v-if="calendar.recentEnded.length > 0" class="events-section">
        <h2 class="events-section__title events-section__title--muted">{{
          t('steamEvents.section.ended')
        }}</h2>
        <div v-for="e in calendar.recentEnded" :key="e.key" class="card events-row events-row--ended">
          <span class="events-row__tag"><span class="events-chip events-chip--muted">{{ categoryLabel(e) }}</span></span>
          <span class="events-row__name">{{ displayName(e) }}</span>
          <span class="events-row__dates">{{ rangeText(e) }}</span>
        </div>
      </section>

    </template>
  </div>
</template>

<style scoped>
.events-page {
  display: flex;
  flex-direction: column;
  gap: 16px;
  max-width: 860px;
  margin: 0 auto;
}

.events-skeleton {
  display: block;
}

/* ─── 倒计时 hero ─── */
.events-hero {
  padding: 22px 24px;
  text-align: center;
}

.events-hero__meta {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 10px;
  margin-bottom: 10px;
}

.events-hero__range {
  font-size: 13px;
  color: var(--text-muted);
}

.events-hero__name {
  font-size: 22px;
  font-weight: 700;
  color: var(--text-primary);
}

.events-hero__label {
  margin-top: 6px;
  font-size: 13px;
  color: var(--text-muted);
}

.events-countdown {
  display: flex;
  align-items: baseline;
  justify-content: space-evenly;
  width: 100%;
  margin-top: 16px;
  font-variant-numeric: tabular-nums;
}

.events-countdown__block {
  display: inline-flex;
  align-items: baseline;
  gap: 6px;
}

.events-countdown__num {
  font-size: 52px;
  font-weight: 700;
  line-height: 1.1;
  color: var(--accent);
  min-width: 2ch;
  text-align: center;
}

.events-countdown__unit {
  font-size: 14px;
  color: var(--text-muted);
}

/* ─── 分区与列表行 ─── */
.events-section {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.events-section__title {
  margin: 0 0 2px;
  font-size: 15px;
  font-weight: 600;
  color: var(--text-primary);
}

.events-section__title--muted {
  color: var(--text-muted);
}

.events-row {
  display: flex;
  align-items: center;
  gap: 12px;
  padding: 12px 16px;
}

.events-row--live {
  border-color: var(--accent);
}

.events-row--ended {
  opacity: 0.62;
}

.events-row__name {
  flex: 1;
  min-width: 0;
  font-size: 14px;
  font-weight: 600;
  color: var(--text-primary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.events-row__dates {
  flex-shrink: 0;
  font-size: 12px;
  color: var(--text-muted);
  font-variant-numeric: tabular-nums;
}

.events-row__status {
  flex-shrink: 0;
  min-width: 86px;
  text-align: right;
  font-size: 12px;
  font-weight: 600;
  color: var(--text-muted);
  font-variant-numeric: tabular-nums;
}

.events-row__status--live {
  color: var(--accent);
}

/* ─── 分类章 ─── */
/* 固定宽槽位:章宽随标签长短不一会让名称列起点参差,槽宽取各语言最宽
   标签(EN「Seasonal Sale」),章在槽内居中,名称列从同一起点开始 */
.events-row__tag {
  flex-shrink: 0;
  width: 96px;
  display: inline-flex;
  justify-content: center;
}

.events-chip {
  flex-shrink: 0;
  padding: 2px 8px;
  border-radius: var(--radius-sm);
  background: var(--accent-a15);
  color: var(--accent);
  font-size: 11px;
  font-weight: 600;
}

.events-chip--season {
  background: var(--success-a15);
  color: var(--success-on-dark);
}

.events-chip--muted {
  background: var(--bg-soft);
  color: var(--text-muted);
}

.events-failed {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 8px;
}

.events-controls {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  font-size: 12px;
  color: var(--text-muted);
}

.events-controls .hl-btn {
  margin-inline-start: auto;
}
</style>
