<script setup lang="ts">
import { computed } from 'vue'

import type { SteamEventItem } from '@/api/client'
import { HlEmpty, HlSkeleton } from '@/components/ui'
import { useNow } from '@/composables/useNow'
import { displayRangeIso, eventCalendar } from '@/lib/steamEvents'
import { useI18n } from '@/locales'
import { useLocaleStore } from '@/stores/locale'
import { useSteamEventsStore } from '@/stores/steamEvents'

const { t } = useI18n()
const localeStore = useLocaleStore()
const store = useSteamEventsStore()
store.start()

const now = useNow(1000)

const CATEGORY_KEYS = {
  seasonal_sale: 'steamEvents.category.seasonal_sale',
  next_fest: 'steamEvents.category.next_fest',
  themed_fest: 'steamEvents.category.themed_fest',
} as const

function rangeText(e: SteamEventItem): string {
  const r = displayRangeIso(e, localeStore.locale, true)
  return t('steamEvents.dateRange', { start: r.start, end: r.end })
}

function displayName(e: SteamEventItem): string {
  return localeStore.locale === 'zh-CN' ? e.nameZh || e.nameEn : e.nameEn
}

const countdown = computed(() => eventCalendar(store.payload?.events ?? [], now.value).hero)
</script>

<template>
  <div v-if="store.state !== 'failed'" class="card steam-event" data-section="dashboard.section.steamEvent">
    <div class="steam-event__header">
      <div class="steam-event__title">{{ t('nav.events') }}</div>
      <span v-if="store.payload?.stale" class="steam-event__refreshing">{{
        t('steamEvents.refreshing')
      }}</span>
      <router-link data-jump class="steam-event__more" to="/events">{{
        t('steamEvents.goCalendar')
      }}</router-link>
    </div>

    <HlSkeleton v-if="store.state === 'loading'" variant="card" :count="2" class="steam-event__skeleton" />
    <HlEmpty v-else-if="!countdown" size="sm" :text="t('steamEvents.noNext')" />
    <div v-else class="steam-event__body" :class="{ 'steam-event__body--live': countdown.ending }">
      <span class="steam-event__chip" :class="{ 'steam-event__chip--next': !countdown.ending }">
        {{ t(CATEGORY_KEYS[countdown.event.category]) }}
      </span>
      <div class="steam-event__main">
        <span class="steam-event__name">
          {{ t(countdown.labelKey, { name: displayName(countdown.event) }) }}
          <span v-if="countdown.ending" class="steam-event__live">{{ t('steamEvents.section.live') }}</span>
        </span>
        <span class="steam-event__range">{{ rangeText(countdown.event) }}{{ t('steamEvents.tzNote') }}</span>
      </div>
      <span class="steam-event__timer" role="timer">
        <span class="steam-event__seg">
          <span class="steam-event__num">{{ countdown.days }}</span>
          <span class="steam-event__unit">{{ t('steamEvents.countdown.days') }}</span>
        </span>
        <span class="steam-event__seg">
          <span class="steam-event__num">{{ countdown.hours }}</span>
          <span class="steam-event__unit">{{ t('steamEvents.countdown.hours') }}</span>
        </span>
        <span class="steam-event__seg">
          <span class="steam-event__num">{{ countdown.minutes }}</span>
          <span class="steam-event__unit">{{ t('steamEvents.countdown.minutes') }}</span>
        </span>
        <span class="steam-event__seg">
          <span class="steam-event__num">{{ countdown.seconds }}</span>
          <span class="steam-event__unit">{{ t('steamEvents.countdown.seconds') }}</span>
        </span>
      </span>
    </div>
  </div>
</template>

<style scoped>
.steam-event {
  padding: 18px 20px;
}

.steam-event__header {
  display: flex;
  align-items: center;
  gap: 12px;
  margin-bottom: 12px;
}

.steam-event__title {
  flex: 1;
  font-size: 15px;
  font-weight: 600;
  color: var(--text-primary);
}

.steam-event__refreshing {
  font-size: 12px;
  color: var(--accent);
}

.steam-event__skeleton {
  display: block;
}

.steam-event__body {
  display: flex;
  align-items: center;
  gap: 12px;
  padding: 10px 0;
}

.steam-event__body--live {
  border-left: 3px solid var(--accent);
  padding-left: 12px;
}

.steam-event__chip {
  flex-shrink: 0;
  padding: 2px 8px;
  border-radius: var(--radius-sm);
  background: var(--success-a15);
  color: var(--success-on-dark);
  font-size: 11px;
  font-weight: 600;
}

.steam-event__chip--next {
  background: var(--accent-a15);
  color: var(--accent);
}

.steam-event__main {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.steam-event__name {
  font-size: 14px;
  font-weight: 600;
  color: var(--text-primary);
  overflow-wrap: anywhere;
}

.steam-event__range {
  font-size: 12px;
  color: var(--text-muted);
}

.steam-event__live {
  margin-left: 6px;
  white-space: nowrap;
  font-size: 12px;
  font-weight: 600;
  color: var(--accent);
}

.steam-event__timer {
  flex-shrink: 0;
  display: inline-flex;
  align-items: baseline;
  gap: 10px;
  font-variant-numeric: tabular-nums;
}

/* 天与时分秒同一字号（用户可读性优先），单位缩小缀在各段后 */
.steam-event__seg {
  display: inline-flex;
  align-items: baseline;
  gap: 2px;
}

.steam-event__num {
  font-size: 26px;
  font-weight: 700;
  line-height: 1.1;
  color: var(--accent);
  min-width: 2ch;
  text-align: center;
}

.steam-event__unit {
  font-size: 11px;
  color: var(--text-muted);
}
</style>
