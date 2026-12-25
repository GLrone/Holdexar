<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useRouter } from 'vue-router'

import {
  discoveryApi,
  type DiscoveryCandidate,
  type DiscoveryConfig,
  type DiscoveryStats,
  type DiscoveryTagOption,
} from '@/api/client'
import { useI18n, type MessageKey } from '@/locales'
import { errorText } from '@/lib/errorText'
import {
  HlButton,
  HlCheckbox,
  HlChip,
  HlDrawer,
  HlEmpty,
  HlSkeleton,
  HlIcon,
  HlInput,
  HlPaneSwitch,
  HlSwitch,
  HlTabs,
  HlTag,
  message,
  type HlTabItem,
} from '@/components/ui'

const open = defineModel<boolean>({ default: false })
const emit = defineEmits<{ changed: [] }>()

const router = useRouter()
const { t } = useI18n()

const activeTab = ref('quality')
const tabs = computed<HlTabItem[]>(() => [
  { key: 'quality', label: t('pool.discovery.quality') },
  { key: 'catalog', label: t('pool.discovery.catalog') },
  { key: 'bundle', label: t('pool.discovery.bundle') },
  { key: 'ratings', label: t('pool.discovery.ratings') },
  { key: 'rules', label: t('pool.discovery.tabRules') },
  { key: 'candidates', label: t('pool.discovery.tabCandidates') },
])

const cfg = ref<DiscoveryConfig | null>(null)
const groups = [
  {
    tab: 'quality', title: 'pool.discovery.limits',
    hint: 'pool.discovery.limitsHint',
    switches: ['enabled', 'shadowMode'],
    numbers: [['maxAutoPool', 50, 20000], ['exploreRatioPct', 0, 50], ['admitScoreThreshold', 1, 100], ['keepScoreThreshold', 1, 100], ['retireStreak', 1, 10], ['retireCooldownDays', 1, 90]],
  },
  {
    tab: 'quality', title: 'pool.discovery.qualityTitle',
    hint: null,
    switches: ['allowNewReleases', 'excludeDlc', 'excludeAdult'],
    numbers: [['minReviews', 0, 100000], ['minPositiveRate', 0, 100], ['newReleaseMaxDays', 7, 180]],
  },
  {
    tab: 'quality', title: 'pool.discovery.weights',
    hint: null,
    switches: [],
    numbers: [['qualityWeight', 0, 100], ['signalWeight', 0, 100], ['freshWeight', 0, 100], ['tagWeight', 0, 100]],
  },
  {
    tab: 'quality', title: 'pool.discovery.ownedTitle',
    hint: null,
    switches: ['retireOwned', 'notifyOwned'],
    numbers: [],
  },
  {
    tab: 'catalog', title: 'pool.discovery.rotation',
    hint: 'pool.discovery.rotationHint',
    switches: ['missingFirst'],
    numbers: [['catalogDays', 1, 90]],
  },
  {
    tab: 'catalog', title: 'pool.discovery.upcoming',
    hint: 'pool.discovery.upcomingHint',
    switches: ['upcomingFilter', 'keepTrending'],
    numbers: [['minMembers', 0, 10000000], ['upcomingDays', 1, 90]],
  },
  {
    tab: 'bundle', title: 'pool.discovery.members',
    hint: 'pool.discovery.membersHint',
    switches: ['bundleAuto', 'bundleFollowed', 'bundleQuality', 'bundleUnknown', 'bundleDlc'],
    numbers: [['bundlePercent', 1, 100], ['bundleDays', 1, 90]],
  },
  {
    tab: 'ratings', title: 'pool.discovery.sync',
    hint: null,
    switches: ['ratingAuto'],
    numbers: [['ratingWorkers', 1, 60], ['ratingDays', 1, 365], ['ratingOldYears', 1, 50], ['ratingOldDays', 1, 365], ['ratingEmptyDays', 1, 365]],
  },
  {
    tab: 'ratings', title: 'pool.discovery.bonus',
    hint: 'pool.discovery.bonusHint',
    switches: [],
    numbers: [['criticFloor', 0, 99], ['metaBonus', 0, 100], ['openBonus', 0, 100]],
  },
] as const

const sections = computed(() => groups.filter(group => group.tab === activeTab.value))
const stats = ref<DiscoveryStats>()
const weightSum = computed(() => {
  const c = cfg.value
  return c ? c.qualityWeight + c.signalWeight + c.freshWeight + c.tagWeight : 0
})

function fieldLabel(key: string) {
  const scope = key === 'enabled' || key === 'shadowMode' ? 'crawl' : 'pool'
  return t(`${scope}.discovery.${key}` as MessageKey)
}

let initial: DiscoveryConfig
function toForm(c: DiscoveryConfig) {
  return { ...c, admitScoreThreshold: Math.round(c.admitScoreThreshold * 100), keepScoreThreshold: Math.round(c.keepScoreThreshold * 100) }
}

const warning = computed(() => {
  const c = cfg.value
  if (!c) return ''
  for (const group of groups) {
    for (const [key, min, max] of group.numbers) {
      if (!Number.isInteger(c[key]) || c[key] < min || c[key] > max) {
        return t('pool.discovery.badRange', { field: fieldLabel(key), min, max })
      }
    }
  }
  if (weightSum.value !== 100) return t('pool.discovery.badWeight')
  if (c.keepScoreThreshold > c.admitScoreThreshold) return t('pool.discovery.badScore')
  if (c.bundleAuto && !c.bundleFollowed && !c.bundleQuality) return t('pool.discovery.badSource')
  return ''
})

async function resetTab() {
  resetting.value = true
  const current = sections.value
  try {
    const defaults = toForm(await discoveryApi.defaults())
    if (!cfg.value) return
    for (const group of current) {
      for (const [key] of group.numbers) cfg.value[key] = defaults[key]
      for (const key of group.switches) {
        if (key !== 'enabled' && key !== 'shadowMode') cfg.value[key] = defaults[key]
      }
    }
  } catch (e) {
    message.error(errorText(e))
  } finally {
    resetting.value = false
  }
}

const resetting = ref(false)
const loading = ref(false)
const saving = ref(false)
const tagQuery = ref('')
const tagOptions = ref<DiscoveryTagOption[]>([])
const tagLabels = ref<Record<number, string>>({})
const keywordDraft = ref('')

const stageFilter = ref('all')
const candidateQuery = ref('')
const candidates = ref<DiscoveryCandidate[]>([])
const candidateTotal = ref(0)
const loadingCandidates = ref(false)
const busyAppid = ref<number | null>(null)

const STAGE_KEYS: Record<string, MessageKey> = {
  all: 'pool.discovery.stageAll',
  discovered: 'pool.discovery.stageDiscovered',
  observing: 'pool.discovery.stageObserving',
  admitted: 'pool.discovery.stageAdmitted',
  retired: 'pool.discovery.stageRetired',
  pinned: 'pool.discovery.stagePinned',
  blocked: 'pool.discovery.stageBlocked',
}

const stageTabs = computed(() =>
  Object.entries(STAGE_KEYS).map(([key, msgKey]) => ({ key, label: t(msgKey) })),
)

const filteredTagChoices = computed(() => {
  const chosen = new Set(cfg.value?.tagIds ?? [])
  return tagOptions.value.filter((item) => !chosen.has(item.tagId)).slice(0, 18)
})

async function loadRules() {
  loading.value = true
  try {
    initial = toForm(await discoveryApi.getConfig())
    cfg.value = structuredClone(initial)
    void discoveryApi.stats().then(data => { stats.value = data }).catch(e => message.error(errorText(e)))
    const tagData = await discoveryApi.tags(tagQuery.value, 60)
    tagOptions.value = tagData.items
    for (const item of tagData.items) {
      tagLabels.value[item.tagId] = item.name || item.nameEn || String(item.tagId)
    }
  } catch (e) {
    message.error(errorText(e))
  } finally {
    loading.value = false
  }
}

let tagTimer: number | undefined
function onTagQueryInput() {
  window.clearTimeout(tagTimer)
  tagTimer = window.setTimeout(async () => {
    try {
      const res = await discoveryApi.tags(tagQuery.value.trim(), 60)
      tagOptions.value = res.items
      for (const item of res.items) {
        tagLabels.value[item.tagId] = item.name || item.nameEn || String(item.tagId)
      }
    } catch {
      /* ignore transient tag search error */
    }
  }, 220)
}

function addTag(item: DiscoveryTagOption) {
  if (!cfg.value) return
  if (!cfg.value.tagIds.includes(item.tagId)) {
    cfg.value.tagIds = [...cfg.value.tagIds, item.tagId]
    tagLabels.value[item.tagId] = item.name || item.nameEn || String(item.tagId)
  }
}

function removeTag(tagId: number) {
  if (!cfg.value) return
  cfg.value.tagIds = cfg.value.tagIds.filter((id) => id !== tagId)
}

function addKeyword() {
  if (!cfg.value) return
  const kw = keywordDraft.value.trim()
  if (!kw) return
  if (!cfg.value.keywords.some((k) => k.toLowerCase() === kw.toLowerCase())) {
    cfg.value.keywords = [...cfg.value.keywords, kw]
  }
  keywordDraft.value = ''
}

function removeKeyword(kw: string) {
  if (!cfg.value) return
  cfg.value.keywords = cfg.value.keywords.filter((item) => item !== kw)
}

async function saveRules() {
  if (!cfg.value || saving.value || warning.value) return
  saving.value = true
  try {
    const draft = cfg.value
    const keys = Object.keys(draft) as (keyof DiscoveryConfig)[]
    const changes = keys.filter(key => JSON.stringify(draft[key]) !== JSON.stringify(initial[key]))
    const patch = Object.fromEntries(changes.map(key => [
      key, key === 'admitScoreThreshold' || key === 'keepScoreThreshold' ? draft[key] / 100 : draft[key],
    ]))
    initial = toForm(await discoveryApi.saveConfig(patch))
    cfg.value = structuredClone(initial)
    message.success(t('pool.discovery.saved'))
    emit('changed')
  } catch (e) {
    message.error(errorText(e))
  } finally {
    saving.value = false
  }
}

async function loadCandidates() {
  loadingCandidates.value = true
  try {
    const res = await discoveryApi.candidates({
      stage: stageFilter.value,
      q: candidateQuery.value.trim() || undefined,
      limit: 80,
      offset: 0,
    })
    candidates.value = res.items
    candidateTotal.value = res.total
  } catch (e) {
    message.error(errorText(e))
  } finally {
    loadingCandidates.value = false
  }
}

function stageTone(stage: string): 'default' | 'accent' | 'success' | 'danger' | 'warning' | 'info' {
  switch (stage) {
    case 'admitted':
    case 'pinned':
      return 'success'
    case 'observing':
      return 'accent'
    case 'retired':
      return 'warning'
    case 'blocked':
      return 'danger'
    default:
      return 'default'
  }
}

async function pinItem(appid: number) {
  busyAppid.value = appid
  try {
    await discoveryApi.pin(appid)
    message.success(t('pool.discovery.pinnedMsg'))
    await loadCandidates()
    emit('changed')
  } catch (e) {
    message.error(errorText(e))
  } finally {
    busyAppid.value = null
  }
}

async function blockItem(appid: number) {
  busyAppid.value = appid
  try {
    await discoveryApi.block(appid)
    message.success(t('pool.discovery.blockedMsg'))
    await loadCandidates()
    emit('changed')
  } catch (e) {
    message.error(errorText(e))
  } finally {
    busyAppid.value = null
  }
}

async function restoreItem(appid: number) {
  busyAppid.value = appid
  try {
    await discoveryApi.restore(appid)
    message.success(t('pool.discovery.restoredMsg'))
    await loadCandidates()
    emit('changed')
  } catch (e) {
    message.error(errorText(e))
  } finally {
    busyAppid.value = null
  }
}

watch(open, (visible) => {
  if (!visible) return
  cfg.value = null
  stats.value = undefined
  void loadRules()
  if (activeTab.value === 'candidates') {
    void loadCandidates()
  }
})

watch(activeTab, (tab) => {
  if (open.value && tab === 'candidates') {
    void loadCandidates()
  }
})

watch(stageFilter, () => {
  if (open.value && activeTab.value === 'candidates') {
    void loadCandidates()
  }
})
</script>

<template>
  <HlDrawer v-model="open" :title="t('pool.discovery.title')" width="min(680px, 100vw)">
    <HlSkeleton v-if="!cfg && loading" variant="text" :rows="6" />
    <HlButton v-else-if="!cfg" @click="loadRules">{{ t('common.retry') }}</HlButton>
    <HlTabs v-else v-model="activeTab" :tabs="tabs">
      <HlPaneSwitch :pane-key="activeTab">
        <div v-if="activeTab === 'rules' && cfg" class="disc-pane">
          <section class="disc-block">
            <div class="disc-block__title">{{ t('pool.discovery.sourcesTitle') }}</div>
            <div class="disc-checks">
              <HlCheckbox v-model="cfg.sources.topsellers">{{ t('pool.discovery.srcTopsellers') }}</HlCheckbox>
              <HlCheckbox v-model="cfg.sources.popularnew">{{ t('pool.discovery.srcPopularnew') }}</HlCheckbox>
              <HlCheckbox v-model="cfg.sources.comingsoon">{{ t('pool.discovery.srcComingsoon') }}</HlCheckbox>
              <HlCheckbox v-model="cfg.sources.specials">{{ t('pool.discovery.srcSpecials') }}</HlCheckbox>
              <HlCheckbox v-model="cfg.sources.featured">{{ t('pool.discovery.srcFeatured') }}</HlCheckbox>
            </div>
          </section>

          <section class="disc-block">
            <div class="disc-block__title">{{ t('pool.discovery.tagsTitle') }}</div>
            <div v-if="cfg.tagIds.length" class="disc-tags">
              <HlTag
                v-for="tid in cfg.tagIds"
                :key="tid"
                type="accent"
                closable
                @close="removeTag(tid)"
              >
                {{ tagLabels[tid] || tid }}
              </HlTag>
            </div>
            <HlInput
              v-model="tagQuery"
              size="sm"
              :placeholder="t('pool.discovery.tagSearchPlaceholder')"
              @input="onTagQueryInput"
            />
            <div v-if="filteredTagChoices.length" class="disc-tag-picker">
              <HlChip
                v-for="item in filteredTagChoices"
                :key="item.tagId"
                shape="soft"
                @click="addTag(item)"
              >
                + {{ item.name }}
              </HlChip>
            </div>
          </section>

          <section class="disc-block">
            <div class="disc-block__title">{{ t('pool.discovery.keywordsTitle') }}</div>
            <div v-if="cfg.keywords.length" class="disc-tags">
              <HlTag
                v-for="kw in cfg.keywords"
                :key="kw"
                closable
                @close="removeKeyword(kw)"
              >
                {{ kw }}
              </HlTag>
            </div>
            <div class="disc-kw-row">
              <HlInput
                v-model="keywordDraft"
                size="sm"
                :placeholder="t('pool.discovery.keywordPlaceholder')"
                @keydown.enter.prevent="addKeyword"
              />
              <HlButton size="sm" @click="addKeyword">
                <HlIcon name="plus" :size="13" />
                {{ t('pool.discovery.addKeyword') }}
              </HlButton>
            </div>
          </section>

        </div>
        <div v-else-if="cfg && sections.length" class="disc-pane">
          <section v-for="group in sections" :key="group.title" class="disc-block">
            <div class="disc-block__title">{{ t(group.title, { sum: weightSum }) }}</div>
            <span v-if="group.hint" class="disc-field">{{ t(group.hint) }}</span>
            <span v-if="stats && group.title === 'pool.discovery.sync'" class="disc-field">
              {{ t('pool.discovery.coverage', { checked: stats.ratingChecked, total: stats.ratingTotal, available: stats.ratingAvailable }) }}
            </span>
            <span v-if="stats && group.title === 'pool.discovery.upcoming'" class="disc-field">
              {{ t('pool.discovery.removed', { count: stats.upcomingRemoved }) }}
            </span>
            <div v-if="group.switches.length" class="disc-switches">
              <HlSwitch v-for="key in group.switches" :key="key" v-model="cfg[key]" :label="fieldLabel(key)" />
            </div>
            <div v-if="group.numbers.length" class="disc-num-grid">
              <label v-for="[key, min, max] in group.numbers" :key="key" class="disc-field">
                <span>{{ fieldLabel(key) }}</span>
                <input v-model.number="cfg[key]" :name="key" type="number" :min="min" :max="max" class="hl-input disc-num" />
              </label>
            </div>
          </section>
        </div>

        <div v-else-if="activeTab === 'candidates'" class="disc-pane">
          <div class="disc-cand-toolbar">
            <HlInput
              v-model="candidateQuery"
              size="sm"
              :placeholder="t('pool.discovery.searchCandidates')"
              @keydown.enter="loadCandidates"
            />
            <HlButton size="sm" :loading="loadingCandidates" @click="loadCandidates">
              <HlIcon name="refresh" :size="13" />
            </HlButton>
          </div>

          <div class="disc-stage-chips">
            <HlChip
              v-for="st in stageTabs"
              :key="st.key"
              shape="soft"
              :on="stageFilter === st.key"
              @click="stageFilter = st.key"
            >
              {{ st.label }}
            </HlChip>
          </div>

          <div v-if="candidates.length" class="disc-cand-list">
            <div v-for="item in candidates" :key="item.appid" class="disc-cand-row">
              <div class="disc-cand-row__main">
                <div class="disc-cand-row__head">
                  <button data-jump
                    type="button"
                    class="disc-cand-row__name"
                    @click="router.push(`/game/${item.appid}`)"
                  >
                    {{ item.name || item.appid }}
                  </button>
                  <HlTag :type="stageTone(item.stage)">
                    {{ STAGE_KEYS[item.stage] ? t(STAGE_KEYS[item.stage]) : item.stage }}
                  </HlTag>
                  <HlTag v-if="item.owned" type="info">{{ t('pool.discovery.ownedBadge') }}</HlTag>
                </div>
                <div class="disc-cand-row__meta">
                  <span>{{ t('pool.discovery.scoreText', { score: Math.round(item.score * 100) }) }}</span>
                  <span v-if="item.reviewCount > 0">
                    · {{ t('pool.discovery.reviewsText', { count: item.reviewCount, rate: Math.round((item.positiveRate ?? 0) / 100) }) }}
                  </span>
                  <span v-if="item.reason"> · {{ item.reason }}</span>
                </div>
              </div>
              <div class="disc-cand-row__actions">
                <HlButton
                  v-if="item.stage !== 'pinned'"
                  size="sm"
                  :disabled="busyAppid === item.appid"
                  @click="pinItem(item.appid)"
                >
                  {{ t('pool.discovery.actionPin') }}
                </HlButton>
                <HlButton
                  v-if="item.stage !== 'blocked'"
                  size="sm"
                  variant="text"
                  :disabled="busyAppid === item.appid"
                  @click="blockItem(item.appid)"
                >
                  {{ t('pool.discovery.actionBlock') }}
                </HlButton>
                <HlButton
                  v-if="item.stage === 'blocked' || item.stage === 'retired'"
                  size="sm"
                  variant="text"
                  :disabled="busyAppid === item.appid"
                  @click="restoreItem(item.appid)"
                >
                  {{ t('pool.discovery.actionRestore') }}
                </HlButton>
              </div>
            </div>
          </div>
          <HlEmpty v-else icon="" :text="t('pool.discovery.emptyCandidates')" />
        </div>
      </HlPaneSwitch>
    </HlTabs>
    <div v-if="cfg && activeTab !== 'candidates'" class="disc-foot">
      <span class="disc-field" aria-live="polite">{{ warning || t('pool.discovery.nextRun') }}</span>
      <HlButton v-if="sections.length" size="sm" :loading="resetting" :disabled="saving" @click="resetTab">
        {{ t('pool.discovery.resetTab') }}
      </HlButton>
      <HlButton variant="primary" size="sm" :disabled="!!warning || resetting" :loading="saving" @click="saveRules">
        {{ t('pool.discovery.save') }}
      </HlButton>
    </div>
  </HlDrawer>
</template>

<style scoped>
.disc-pane {
  display: flex;
  flex-direction: column;
  gap: 16px;
  padding-top: 12px;
}

.disc-block {
  display: flex;
  flex-direction: column;
  gap: 10px;
  padding: 12px;
  border-radius: var(--radius);
  background: var(--surface-inset);
  border: 1px solid var(--line-1);
}

.disc-block__title {
  font-size: 13px;
  font-weight: 600;
  color: var(--text-primary);
}

.disc-checks {
  display: flex;
  flex-wrap: wrap;
  gap: 10px 16px;
}

.disc-tags {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}

.disc-tag-picker {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  max-height: 112px;
  overflow-y: auto;
}

.disc-kw-row {
  display: flex;
  gap: 8px;
  align-items: center;
}

.disc-num-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 10px;
}

.disc-field {
  display: flex;
  flex-direction: column;
  gap: 4px;
  font-size: 12px;
  color: var(--text-muted);
}

.disc-num {
  min-height: 32px;
  width: 100%;
  height: 32px;
  padding: 0 10px;
  font-family: var(--font-mono);
}

.disc-switches {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.disc-foot {
  display: flex;
  justify-content: flex-end;
  position: sticky;
  bottom: 0;
  gap: 8px;
  align-items: center;
  flex-wrap: wrap;
  border-top: 1px solid var(--line-1);
  background: var(--bg-card);
  padding: 12px;
  border-radius: var(--radius);
  margin-top: 12px;
}

.disc-foot .disc-field {
  margin-right: auto;
}

.disc-cand-toolbar {
  display: flex;
  gap: 8px;
  align-items: center;
}

.disc-stage-chips {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}

.disc-cand-list {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.disc-cand-row {
  display: flex;
  justify-content: space-between;
  align-items: flex-start;
  gap: 10px;
  padding: 10px 12px;
  border-radius: var(--radius);
  background: var(--surface-inset);
  border: 1px solid var(--line-1);
}

.disc-cand-row__main {
  min-width: 0;
  flex: 1;
}

.disc-cand-row__head {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
}

.disc-cand-row__name { text-align: start; }

.disc-cand-row__meta {
  margin-top: 4px;
  font-size: 12px;
  color: var(--text-muted);
  line-height: 1.4;
}

.disc-cand-row__actions {
  display: flex;
  flex-shrink: 0;
  gap: 4px;
}
</style>
