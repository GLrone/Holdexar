<script setup lang="ts">
import { ref } from 'vue'
import { crawlApi, trackingApi, type PriceData, type TrackingAction } from '@/api/client'
import { HlButton, HlDialog, HlSpinner, message } from '@/components/ui'
import { useI18n } from '@/locales'
import { useRegionsStore } from '@/stores/regions'

const props = defineProps<{ appid?: number; cover?: string | null; cycleId?: number }>()
const { t } = useI18n()
const regions = useRegionsStore()
const open = ref(false)
const busy = ref(false)
const failure = ref('')
const tracking = ref<Awaited<ReturnType<typeof trackingApi.snapshot>>>()
const coverage = ref<Awaited<ReturnType<typeof crawlApi.coverage>>>()
const totals = ref<Awaited<ReturnType<typeof trackingApi.stats>>['monitoring']>()
const prices = ref<PriceData['regions']>()

async function load(action?: TrackingAction) {
  if (busy.value) return
  open.value = true
  busy.value = true
  failure.value = ''
  const close = message.loading(t(action ? 'tracking.saving' : 'tracking.loading'))
  const opts = {
    iconImageUrl: props.cover || undefined,
    to: props.appid ? `/game/${props.appid}` : '/dashboard',
    replaceKey: `tracking:${props.appid ?? 'overview'}`,
  }
  let saved = false
  try {
    if (props.appid) {
      if (action) {
        const change = await trackingApi.change(props.appid, action)
        if (!change.ok) throw new Error()
        saved = true
      }
      const [state, data] = await Promise.all([trackingApi.snapshot(props.appid), crawlApi.freshness(props.appid)])
      tracking.value = state
      prices.value = data.items[0]?.regions
      if (action) {
        const key = state.excluded ? 'tracking.paused' : state.state === 'active' ? 'tracking.active' : 'tracking.inactive'
        message.success(t(action === 'stop' && key === 'tracking.active' ? 'tracking.manualRemoved' : key), opts)
      }
    } else {
      const [stats, cycle] = await Promise.all([trackingApi.stats(), props.cycleId ? crawlApi.coverage(props.cycleId) : undefined])
      totals.value = stats.monitoring
      coverage.value = cycle
    }
    if (!action) message.success(t('tracking.loaded'), opts)
  } catch {
    failure.value = t(saved ? 'tracking.readAfterSave' : 'tracking.failed')
    message.error(failure.value, opts)
  } finally {
    close()
    busy.value = false
  }
}
</script>

<template>
  <HlButton size="sm" :loading="busy" @click="load()">{{ t(appid ? 'tracking.title' : 'tracking.overview') }}</HlButton>
  <HlDialog v-model="open" :width="490" :title="t(appid ? 'tracking.title' : 'tracking.overview')">
    <div class="tracking" :aria-busy="busy">
      <HlSpinner v-if="busy" />
      <div v-else-if="failure" role="alert">
        {{ failure }}
        <HlButton size="sm" @click="load()">{{ t('common.retry') }}</HlButton>
      </div>
      <template v-else-if="tracking">
        <strong>{{ t(tracking.excluded ? 'tracking.paused' : tracking.state === 'active' ? 'tracking.active' : 'tracking.inactive') }}</strong>
        <span>{{ t('tracking.help') }}</span>
        <div class="tracking-actions">
          <HlButton v-if="tracking.excluded" size="sm" @click="load(tracking.sources.length ? 'include' : 'track')">{{ t('tracking.resume') }}</HlButton>
          <HlButton v-else-if="tracking.state === 'active'" size="sm" @click="load('exclude')">{{ t('tracking.pause') }}</HlButton>
          <HlButton v-if="!tracking.excluded && !tracking.sources.includes('manual')" size="sm" variant="primary" @click="load('track')">{{ t('tracking.add') }}</HlButton>
          <HlButton v-if="tracking.sources.includes('manual')" size="sm" @click="load('stop')">{{ t('tracking.remove') }}</HlButton>
        </div>
        <strong>{{ t('tracking.last') }}</strong>
        <span v-if="!Object.keys(prices ?? {}).length">{{ t('tracking.empty') }}</span>
        <div v-for="(row, region) in prices" :key="region" class="tracking-row">
          <span>{{ regions.regionName(region) || region }}</span>
          <span>{{ row.lastSuccessAt?.slice(0, 16).replace('T', ' ') || t('tracking.empty') }}</span>
          <span>{{ t(row.pending ? 'tracking.wait' : row.needsUpdate ? 'tracking.stale' : row.answer === 'locked' ? 'tracking.locked' : 'tracking.fresh') }}</span>
        </div>
      </template>
      <template v-else-if="totals">
        <strong>{{ t('tracking.scope') }}</strong>
        <span>{{ t('tracking.totals', totals) }}</span>
        <template v-if="coverage">
          <strong>{{ t('tracking.round', { id: cycleId ?? '' }) }}</strong>
          <span>{{ t('tracking.games', coverage) }}</span>
          <span>{{ t('tracking.regions', coverage) }}</span>
        </template>
        <span v-else>{{ t('priceEvent.cycle.notStarted') }}</span>
      </template>
    </div>
    <template #footer>
      <HlButton size="sm" :loading="busy" @click="load()">{{ t('tracking.reload') }}</HlButton>
    </template>
  </HlDialog>
</template>

<style scoped>
.tracking { display: grid; gap: 12px; font-size: 13px; line-height: 1.6; color: var(--text-secondary); }
.tracking strong { color: var(--text-primary); }
.tracking-actions { display: flex; flex-wrap: wrap; gap: 8px; }
.tracking-row { display: grid; grid-template-columns: 1fr auto 1fr; gap: 10px; font-variant-numeric: tabular-nums; }
.tracking-row > :last-child { text-align: right; }
</style>
