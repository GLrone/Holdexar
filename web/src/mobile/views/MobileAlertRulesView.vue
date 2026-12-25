<script setup lang="ts">
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import { alertsApi, notificationsApi, type GameSearchResult, type PriceAlertItem, type RuleEvaluation } from '@/api/client'
import { useAlertEditions } from '@/composables/useAlertEditions'
import GameNote from '@/components/business/GameNote.vue'
import GameIdentity from '@/components/business/GameIdentity.vue'
import { regionSelectOptions } from '@/api/selectOptions'
import { errorText } from '@/lib/errorText'
import { editionText, minorToInput, rulePayload, rulePriceText } from '@/lib/notificationForms'
import { useRegionsStore } from '@/stores/regions'
import { useI18n, type MessageKey } from '@/locales'
import { HlButton, HlEmpty, HlIcon, HlSelect, HlSkeleton, HlSwitch, message } from '@/components/ui'
import RegionFlag from '@/components/RegionFlag.vue'

defineOptions({ name: 'MobileAlertRulesView' })

const route = useRoute()
const { t } = useI18n()
const c = (key: string, params?: Record<string, string | number>) =>
  t(`alerts.center.${key}` as MessageKey, params)
const regionsStore = useRegionsStore()

const loading = ref(true)
const saving = ref(false)
const formError = ref('')
const saved = ref(false)
const notificationsOff = ref(false)
const rules = ref<PriceAlertItem[]>([])
const searchQuery = ref('')
const results = ref<GameSearchResult[]>([])
const editing = ref<PriceAlertItem | null>(null)
const preview = ref<RuleEvaluation | null>(null)

const draft = reactive({
  appid: 0,
  region: 'cn',
  subId: 0,
  editionLabel: '',
  legacy: false,
  targetType: 'price',
  amount: '',
})

const { editionOptions, selectEdition, selectRegion, prefill, unavailable } = useAlertEditions(draft)
const regionOptions = computed(() => regionSelectOptions(undefined, { withCurrency: true }))
const draftCurrency = computed(() => draft.legacy && !draft.subId ? 'CNY' : regionsStore.metaByCode(draft.region)?.currency || '')
const ruleTypeOptions = computed(() =>
  ['price', 'pct', 'historic_low', 'new_low'].map((v) => ({ value: v, label: c(`ruleType.${v}`) })),
)

watch([draft, searchQuery], () => {
  preview.value = null
  formError.value = ''
  saved.value = false
}, { flush: 'sync' })

async function load() {
  loading.value = true
  try {
    const [items, prefs] = await Promise.all([alertsApi.list(), notificationsApi.prefs(), regionsStore.load()])
    rules.value = items
    notificationsOff.value = !prefs.enabled
  } catch (err) {
    formError.value = errorText(err)
  } finally {
    loading.value = false
  }
}

async function doSearch() {
  const query = searchQuery.value.trim()
  if (!query) return
  formError.value = ''
  try {
    const res = await alertsApi.search(query, draft.region)
    if (query !== searchQuery.value.trim()) return
    results.value = res.items
    if (res.error) formError.value = res.error
  } catch (err) {
    formError.value = errorText(err)
  }
}

function clearSelection() {
  draft.appid = 0
  selectEdition(0)
  results.value = []
}

function pickGame(g: GameSearchResult) {
  selectEdition(0)
  draft.appid = g.appid
  searchQuery.value = g.name || String(g.appid)
  results.value = []
}

function edit(rule: PriceAlertItem | null) {
  editing.value = rule
  results.value = []
  draft.appid = rule?.appid || 0
  draft.region = rule?.region.toLowerCase() || draft.region
  draft.subId = rule?.config?.subId || 0
  draft.editionLabel = rule?.config?.editionLabel || ''
  draft.targetType = rule?.targetType || 'price'
  draft.legacy = rule?.targetType === 'price' && !rule.config?.currency
  draft.amount = rule?.targetType === 'price' ? minorToInput(rule.targetValue) : String(rule?.targetValue ?? '')
  searchQuery.value = rule ? rule.gameName || String(rule.appid) : ''
}

async function submit(previewOnly = false) {
  if (!draft.appid || saving.value) return
  saving.value = true
  formError.value = ''
  try {
    const rule = editing.value
    const payload = rulePayload({ ...draft, repeatMode: rule?.repeatMode, repeatHours: String(rule?.repeatHours ?? 24), windowDays: rule?.config?.windowDays ?? 0 }, draftCurrency.value, c)
    if (previewOnly) {
      preview.value = await alertsApi.preview(payload)
      return
    }
    if (rule) await alertsApi.update(rule.id, payload)
    else await alertsApi.add(payload.appid, payload.region, payload.targetType, payload.targetValue, payload)
    edit(null)
    saved.value = true
    rules.value = await alertsApi.list()
  } catch (err) {
    formError.value = errorText(err)
  } finally {
    saving.value = false
  }
}

async function toggleActive(rule: PriceAlertItem) {
  try {
    const updated = await alertsApi.update(rule.id, { active: !rule.active })
    rules.value = rules.value.map((r) => (r.id === updated.id ? updated : r))
  } catch (err) {
    message.error(errorText(err))
  }
}

async function removeRule(id: number) {
  try {
    await alertsApi.remove(id)
    if (editing.value?.id === id) edit(null)
    rules.value = rules.value.filter((r) => r.id !== id)
  } catch (err) {
    message.error(errorText(err))
  }
}

onMounted(async () => {
  await load()
  const qAppid = Number(route.query.appid)
  if (qAppid > 0) {
    draft.appid = qAppid
    prefill(route.query)
    searchQuery.value = String(route.query.name || qAppid)
  }
})
</script>

<template>
  <div class="m-page">
    <section class="m-card mar-form">
      <h2 class="m-section-title">{{ editing ? t('alerts.rules.editTitle', { id: editing.id }) : c('rules') }}</h2>
      <p v-if="notificationsOff" role="status">
        {{ c(saved ? 'ruleSavedOff' : 'notificationsOff') }}
        <router-link data-jump to="/m/settings">{{ c('notificationSettings') }}</router-link>
      </p>
      <div v-if="!editing" class="m-search-bar">
        <HlIcon name="search" :size="16" />
        <input
          v-model="searchQuery"
          type="search"
          class="m-search-input"
          :placeholder="t('mobile.discover.searchPlaceholder')"
          @input="clearSelection"
          @keydown.enter.prevent="doSearch"
        />
        <HlButton size="sm" @click="doSearch">{{ t('mobile.discover.searchAction') }}</HlButton>
      </div>
      <div v-if="results.length > 0" class="mar-results">
        <button
          v-for="g in results"
          :key="g.appid"
          type="button"
          class="m-list-row"
          @click="pickGame(g)"
        >
          <span class="m-list-row__title">{{ g.name }}</span>
          <span class="m-badge m-badge--muted">{{ g.appid }}</span>
        </button>
      </div>

      <span v-if="draft.appid">{{ c('selectedGame', { name: searchQuery, id: draft.appid }) }}</span>
      <HlSelect :model-value="draft.region" :options="regionOptions" searchable @update:model-value="value => selectRegion(String(value))" />
      <label v-if="draft.appid">{{ c('edition') }}
        <HlSelect :model-value="draft.subId" :options="editionOptions" @update:model-value="value => selectEdition(Number(value))" />
      </label>
      <span v-if="unavailable" role="status">{{ c('editionUnavailable') }}</span>
      <HlSelect v-model="draft.targetType" :options="ruleTypeOptions" />

      <div v-if="draft.targetType === 'price' || draft.targetType === 'pct'" class="m-search-bar">
        <input
          v-model="draft.amount"
          type="text"
          :inputmode="draft.targetType === 'price' ? 'decimal' : 'numeric'"
          class="m-search-input"
          :aria-label="c('target')"
          :placeholder="t('alerts.rules.targetValuePlaceholder')"
        />
        <span>{{ draft.targetType === 'pct' ? '%' : draftCurrency || c('unknownCurrency') }}</span>
      </div>

      <span v-if="saved && !notificationsOff" role="status">{{ c('saved') }}</span>
      <span v-if="formError" role="alert" class="mar-error">{{ formError }}</span>
      <GameNote v-if="preview" :appid="draft.appid" readonly />
      <p v-if="preview" role="status">
        {{ preview.observed.editionLabel || '' }} · {{ preview.matched ? c('matched') : c('excluded') }} ·
        {{ rulePriceText(preview.observed.price, preview.observed.currency) || c('unconfirmedPrice') }}
      </p>
      <HlButton block :disabled="!draft.appid || saving" @click="submit(true)">{{ c('previewDraft') }}</HlButton>
      <HlButton block variant="primary" :loading="saving" :disabled="!draft.appid" @click="submit()">
        {{ editing ? t('common.save') : t('alerts.rules.add') }}
      </HlButton>
      <HlButton v-if="editing" block @click="edit(null)">{{ t('common.cancel') }}</HlButton>
    </section>

    <HlSkeleton v-if="loading" variant="text" :count="4" :rows="2" />
    <HlEmpty v-else-if="rules.length === 0" :text="t('alerts.rules.empty')" />
    <div v-else class="mar-list">
      <div v-for="r in rules" :key="r.id" class="m-card mar-rule">
        <div class="mar-rule__head">
          <router-link data-jump="game" :to="`/game/${r.appid}`" class="mar-rule__title">
            <GameIdentity :game="{ appid: r.appid, name: r.gameName, headerImage: r.gameHeader }">
              <span v-if="r.config?.subId" class="mar-edition">{{ editionText(r.config) }}</span>
            </GameIdentity>
          </router-link>
          <HlSwitch :model-value="r.active" :aria-label="r.gameName || String(r.appid)" @update:model-value="toggleActive(r)" />
        </div>
        <div class="mar-rule__foot">
          <RegionFlag :code="r.region" :show-name="false" />
          <span class="m-badge m-badge--accent">
            {{ c(`ruleType.${r.targetType}`) }}
            <template v-if="r.targetType === 'price'"> {{ rulePriceText(r.targetValue, r.config?.currency) }}</template>
            <template v-else-if="r.targetType === 'pct'"> {{ r.targetValue }}%</template>
          </span>
          <HlButton size="sm" @click="edit(r)">{{ c('edit') }}</HlButton>
          <HlButton size="sm" variant="text" :aria-label="c('delete')" @click="removeRule(r.id)">
            <HlIcon name="delete" :size="14" />
          </HlButton>
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.mar-error {
  color: var(--danger);
}

.mar-form,
.mar-results,
.mar-list {
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.mar-rule {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.mar-rule__head,
.mar-rule__foot {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}

.mar-edition { font-size: 12px; color: var(--accent); }
.mar-rule__foot { flex-wrap: wrap; border-top: 1px solid var(--border-soft); padding-top: 10px; }
.mar-rule__foot .m-badge { margin-right: auto; }
</style>
