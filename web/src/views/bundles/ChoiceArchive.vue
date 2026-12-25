<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { metadataApi, type HbMonth } from '@/api/client'
import HbChoiceCards from '@/components/business/HbChoiceCards.vue'
import { HlButton, HlChip, HlEmpty, HlSelect, HlSkeleton, message } from '@/components/ui'
import { beginTask, endTask } from '@/components/ui/island'
import { useI18n, useLocaleFormat } from '@/locales'

const { t } = useI18n()
const fmt = useLocaleFormat()
const windowMonths = ref(6)
const editions = ref<HbMonth[]>([])
const selected = ref('')
const current = computed(() => editions.value.find(m => m.period === selected.value))
const choices = computed(() => editions.value.map(m => ({
  value: m.period,
  label: fmt.yearMonth(new Date(m.period + '-01T00:00:00')),
})))
const loading = ref(true)
const refreshing = ref(false)
const error = ref(false)
let generation = 0
let timer: number | undefined

async function load(manual = false) {
  const id = ++generation
  window.clearTimeout(timer)
  const task = 'hb-history'
  const to = '/bundles?s=choice'
  if (manual) {
    refreshing.value = true
    beginTask(task, t('hbChoice.updatingMonths'), { to })
  }
  try {
    let failed = false
    const result = await metadataApi.hbHistory(windowMonths.value, manual).catch(reason => {
      if (!manual || id !== generation) throw reason
      failed = true
      return metadataApi.hbHistory(windowMonths.value)
    })
    if (manual) {
      if (failed) message.warning(t('hbChoice.historyFailed'), { to })
      else message.success(t('hbChoice.historyDone', { n: result.months.length }), { to })
    }
    if (id !== generation) return
    editions.value = result.months
    if (!current.value) selected.value = result.months[0]?.period ?? ''
    refreshing.value = result.running
    error.value = failed
    if (result.running) timer = window.setTimeout(() => void load(), 3000)
  } catch {
    if (manual) message.error(t('hbChoice.historyFailed'), { to })
    if (id === generation) {
      error.value = true
      refreshing.value = false
    }
  } finally {
    if (manual) endTask(task)
    if (id === generation) loading.value = false
  }
}

watch(windowMonths, () => {
  loading.value = true
  error.value = false
  editions.value = []
  void load()
}, { immediate: true })
onBeforeUnmount(() => {
  generation++
  window.clearTimeout(timer)
})
</script>

<template>
  <div class="choice-controls bundle-toolbar">
    <HlChip
      v-for="n in [6, 12, 24, 0]" :key="n" :on="windowMonths === n"
      :aria-pressed="windowMonths === n" @click="windowMonths = n"
    >{{ n ? t('hbChoice.window', { n }) : t('hbChoice.all') }}</HlChip>
    <HlSelect v-if="current" v-model="selected" :options="choices" :aria-label="t('hbChoice.period')" searchable />
    <span v-if="current" class="summary">{{ t('hbChoice.items', { n: current.games.length }) }}</span>
    <HlButton size="sm" :loading="refreshing" :disabled="loading" @click="load(true)">
      {{ refreshing ? t('hbChoice.updatingMonths') : t('hbChoice.updateMonths') }}
    </HlButton>
  </div>
  <p v-if="error" role="alert">{{ t('hbChoice.historyFailed') }}</p>
  <HlSkeleton v-if="loading || (!current && refreshing)" variant="card" :count="4" />
  <HbChoiceCards v-else-if="current" :edition="current" />
  <HlEmpty v-else icon="" :text="t('hbChoice.noMonths')" />
</template>

<style scoped>
.choice-controls :deep(.hl-select-wrap) { flex: 1 1 164px; max-width: 270px; }
@media (max-width: 540px) {
  .choice-controls { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); }
  .choice-controls :deep(.hl-chip) { justify-content: center; min-height: 34px; white-space: normal; padding: 6px; }
  .choice-controls :deep(.hl-select-wrap) { min-width: 0; width: 100%; }
  .choice-controls > :last-child { grid-column: 1 / -1; }
}
.summary { margin-right: auto; color: var(--text-secondary); font-size: 13px; }
[role="alert"] { color: var(--warning); }
</style>
