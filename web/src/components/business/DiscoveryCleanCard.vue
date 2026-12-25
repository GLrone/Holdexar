<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'

import {
  discoveryApi,
  type DiscoveryConfig,
  type DiscoveryPreviewItem,
  type DiscoveryStats,
} from '@/api/client'
import { useI18n } from '@/locales'
import { errorText } from '@/lib/errorText'
import {
  HlButton,
  HlChip,
  HlEmpty,
  HlIcon,
  HlStat,
  HlSwitch,
  HlTag,
  message,
} from '@/components/ui'

const emit = defineEmits<{ cleaned: [] }>()

import DiscoveryRulesDrawer from './DiscoveryRulesDrawer.vue'

const rulesOpen = ref(false)
const router = useRouter()
const { t } = useI18n()

const cfg = ref<DiscoveryConfig | null>(null)
const stats = ref<DiscoveryStats | null>(null)
const saving = ref(false)
const running = ref(false)
const busyAppid = ref<number | null>(null)
const previewTab = ref<'admit' | 'retire'>('admit')

const lastReport = computed(() => stats.value?.lastClean ?? null)
const candidatePendingCount = computed(() => {
  const st = stats.value?.stages
  if (!st) return 0
  return (st.discovered ?? 0) + (st.observing ?? 0)
})
const admitPreview = computed<DiscoveryPreviewItem[]>(() => lastReport.value?.admitPreview ?? [])
const retirePreview = computed<DiscoveryPreviewItem[]>(() => lastReport.value?.retirePreview ?? [])
const visiblePreview = computed<DiscoveryPreviewItem[]>(() =>
  previewTab.value === 'admit' ? admitPreview.value : retirePreview.value,
)

async function load() {
  try {
    const [c, s] = await Promise.all([discoveryApi.getConfig(), discoveryApi.stats()])
    cfg.value = c
    stats.value = s
  } catch (e) {
    message.error(errorText(e))
  }
}

async function saveConfig(partial?: Partial<DiscoveryConfig>, notify = false) {
  if (!cfg.value || saving.value) return
  saving.value = true
  try {
    const next = partial ?? {
      maxAutoPool: Math.max(50, Math.min(20000, Number(cfg.value.maxAutoPool) || 1000)),
      exploreRatioPct: Math.max(0, Math.min(50, Number(cfg.value.exploreRatioPct) || 0)),
    }
    cfg.value = await discoveryApi.saveConfig(next)
    stats.value = await discoveryApi.stats()
    if (notify) {
      message.success(t('crawl.discovery.budgetSaved'))
    }
  } catch (e) {
    message.error(errorText(e))
  } finally {
    saving.value = false
  }
}

async function runClean() {
  if (!cfg.value || running.value) return
  running.value = true
  const finish = message.loading(t('crawl.discovery.cleaningNow'))
  try {
    const report = await discoveryApi.clean({ sample: true, probe: true })
    stats.value = await discoveryApi.stats()
    const admitCount = report.admitted + report.observing
    message.success(
      report.shadowMode
        ? t('crawl.discovery.cleanDoneShadow', { admit: admitCount, retire: report.retired })
        : t('crawl.discovery.cleanDoneLive', { admit: admitCount, retire: report.retired }),
    )
    emit('cleaned')
  } catch (e) {
    message.error(errorText(e))
  } finally {
    finish()
    running.value = false
  }
}

async function actCandidate(appid: number, action: 'pin' | 'block' | 'restore') {
  busyAppid.value = appid
  try {
    if (action === 'pin') {
      await discoveryApi.pin(appid)
      message.success(t('pool.discovery.pinnedMsg'))
    } else if (action === 'block') {
      await discoveryApi.block(appid)
      message.success(t('pool.discovery.blockedMsg'))
    } else {
      await discoveryApi.restore(appid)
      message.success(t('pool.discovery.restoredMsg'))
    }
    await load()
  } catch (e) {
    message.error(errorText(e))
  } finally {
    busyAppid.value = null
  }
}

onMounted(() => {
  void load()
})
</script>

<template>
  <div class="card section-card" data-section="crawl.section.discovery">
    <div class="section-card__header">
      <div>
        <div class="section-title">{{ t('crawl.section.discovery') }}</div>
        <div class="section-desc">{{ t('crawl.discovery.desc') }}</div>
      </div>
      <div v-if="cfg" class="disc-head-controls">
        <HlTag :type="cfg.shadowMode ? 'warning' : 'success'">
          {{ cfg.shadowMode ? t('crawl.discovery.badgeShadow') : t('crawl.discovery.badgeLive') }}
        </HlTag>
        <HlSwitch
          :model-value="cfg.enabled"
          :label="t('crawl.discovery.enabled')"
          accent
          :disabled="saving"
          @update:model-value="(v) => saveConfig({ enabled: v })"
        />
        <HlSwitch
          :model-value="cfg.shadowMode"
          :label="t('crawl.discovery.shadowMode')"
          :disabled="saving"
          @update:model-value="(v) => saveConfig({ shadowMode: v })"
        />
      </div>
    </div>

    <div v-if="cfg" class="disc-controls-row">
      <HlButton
        art="outline"
        size="sm"
        :loading="running"
        :disabled="running"
        @click="runClean"
      >
        <HlIcon v-if="!running" name="zap" :size="14" />
        {{
          running
            ? t('crawl.discovery.running')
            : cfg.shadowMode
              ? t('crawl.discovery.runDry')
              : t('crawl.discovery.runLive')
        }}
      </HlButton>
      <HlButton size="sm" @click="rulesOpen = true">
        <HlIcon name="filter" :size="14" />
        {{ t('crawl.discovery.openRules') }}
      </HlButton>

      <div class="disc-budget">
        <label class="disc-budget__item">
          <span>{{ t('crawl.discovery.maxAutoPool') }}</span>
          <input v-model.number="cfg.maxAutoPool" type="number" min="50" max="20000" class="hl-input disc-budget__input" />
        </label>
        <label class="disc-budget__item">
          <span>{{ t('crawl.discovery.exploreRatio') }}</span>
          <input v-model.number="cfg.exploreRatioPct" type="number" min="0" max="50" class="hl-input disc-budget__input" />
        </label>
        <HlButton size="sm" :loading="saving" @click="saveConfig(undefined, true)">
          {{ t('crawl.discovery.saveBudget') }}
        </HlButton>
      </div>
    </div>

    <div v-if="stats" class="disc-stats">
      <HlStat
        size="sm"
        :label="t('crawl.discovery.statPool')"
        :value="stats.autoPoolSize"
        :sub="t('crawl.discovery.statPoolSub', { max: stats.maxAutoPool })"
      />
      <HlStat
        size="sm"
        :label="t('crawl.discovery.statCandidates')"
        :value="candidatePendingCount"
        :sub="t('crawl.discovery.statCandidatesSub', { total: stats.total })"
      />
      <HlStat
        size="sm"
        tone="good"
        :label="lastReport?.shadowMode ? t('crawl.discovery.statAdmitShadow') : t('crawl.discovery.statAdmit')"
        :value="(lastReport?.admitted ?? 0) + (lastReport?.observing ?? 0)"
        :sub="t('crawl.discovery.statAdmitSub', { n: lastReport?.observing ?? 0 })"
      />
      <HlStat
        size="sm"
        tone="warn"
        :label="lastReport?.shadowMode ? t('crawl.discovery.statRetireShadow') : t('crawl.discovery.statRetire')"
        :value="lastReport?.retired ?? 0"
        :sub="t('crawl.discovery.statRetireSub', { n: lastReport?.ownedRetired ?? 0 })"
      />
    </div>

    <div v-if="lastReport" class="disc-preview">
      <div class="disc-preview__bar">
        <span class="disc-preview__summary">
          {{
            t('crawl.discovery.lastRunSummary', {
              time: lastReport.ranAt,
              sampled: lastReport.sampled,
              probed: lastReport.probed,
              evaluated: lastReport.evaluated,
            })
          }}
        </span>
        <div class="disc-preview__tabs">
          <HlChip shape="soft" :on="previewTab === 'admit'" @click="previewTab = 'admit'">
            {{ t('crawl.discovery.previewAdmitTab', { n: admitPreview.length }) }}
          </HlChip>
          <HlChip shape="soft" :on="previewTab === 'retire'" @click="previewTab = 'retire'">
            {{ t('crawl.discovery.previewRetireTab', { n: retirePreview.length }) }}
          </HlChip>
        </div>
      </div>

      <div v-if="visiblePreview.length" class="disc-preview__list">
        <div v-for="item in visiblePreview" :key="item.appid" class="disc-preview__row">
          <div class="disc-preview__info">
            <button data-jump
              type="button"
              class="disc-preview__name"
              @click="router.push(`/game/${item.appid}`)"
            >
              {{ item.name || item.appid }}
            </button>
            <span class="disc-preview__meta">
              {{ t('pool.discovery.scoreText', { score: Math.round(item.score * 100) }) }}
              <template v-if="item.reason"> · {{ item.reason }}</template>
            </span>
          </div>
          <div class="disc-preview__actions">
            <HlButton size="sm" :disabled="busyAppid === item.appid" @click="actCandidate(item.appid, 'pin')">
              {{ t('pool.discovery.actionPin') }}
            </HlButton>
            <HlButton size="sm" variant="text" :disabled="busyAppid === item.appid" @click="actCandidate(item.appid, 'block')">
              {{ t('pool.discovery.actionBlock') }}
            </HlButton>
          </div>
        </div>
      </div>
      <HlEmpty v-else icon="" :text="t('crawl.discovery.previewEmpty')" />
    </div>
  </div>
  <DiscoveryRulesDrawer v-model="rulesOpen" @changed="load" />
</template>

<style scoped>
.disc-head-controls {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 10px;
}

.disc-controls-row {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 10px 14px;
  margin-top: 12px;
}

.disc-budget {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 10px;
  margin-left: auto;
}

.disc-budget__item {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: 12px;
  color: var(--text-muted);
}

.disc-budget__input {
  width: 78px;
  height: 30px;
  padding: 0 8px;
  font-family: var(--font-mono);
}

.disc-stats {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 10px;
  margin-top: 14px;
}

.disc-preview {
  margin-top: 14px;
  padding-top: 12px;
  border-top: 1px solid var(--line-1);
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.disc-preview__bar {
  display: flex;
  flex-wrap: wrap;
  justify-content: space-between;
  align-items: center;
  gap: 8px;
}

.disc-preview__summary {
  font-size: 12px;
  color: var(--text-muted);
}

.disc-preview__tabs {
  display: flex;
  gap: 6px;
}

.disc-preview__list {
  display: flex;
  flex-direction: column;
  gap: 6px;
  max-height: 240px;
  overflow-y: auto;
}

.disc-preview__row {
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: 10px;
  padding: 8px 10px;
  border-radius: var(--radius-sm);
  background: var(--surface-inset);
  border: 1px solid var(--line-1);
}

.disc-preview__info {
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.disc-preview__name { text-align: start; }

.disc-preview__meta {
  font-size: 12px;
  color: var(--text-muted);
}

.disc-preview__actions {
  display: flex;
  flex-shrink: 0;
  gap: 4px;
}

@media (max-width: 720px) {
  .disc-stats {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }

  .disc-budget {
    margin-left: 0;
  }
}
</style>
