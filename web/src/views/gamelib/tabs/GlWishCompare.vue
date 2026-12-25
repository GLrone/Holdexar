<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, shallowRef, watch } from 'vue'
import type { TrackedAccount } from '@/api/client'
import { wishesApi, type WishImport } from '@/api/wishes'
import { HlButton, HlDialog, HlEmpty, HlPagination, HlProgress, HlSelect, message } from '@/components/ui'
import { beginTask, endTask } from '@/components/ui/island'
import { errorText } from '@/lib/errorText'
import { compareWishes, type WishRow } from '@/lib/wishes'
import GameIdentity from '@/components/business/GameIdentity.vue'
import { useI18n, useLocaleFormat } from '@/locales'
import { useAccountStore } from '@/stores/account'

const props = defineProps<{ target: TrackedAccount; targetLabel: string; selected: boolean; comparing: boolean; loading: boolean; busy: boolean; sources: TrackedAccount[]; rows: WishRow[]; ownedAppids: number[] }>()
const emit = defineEmits<{ busy: [boolean]; active: [boolean]; reload: [refreshAccounts: boolean]; select: [] }>()
const { t } = useI18n()
const fmt = useLocaleFormat()
const accounts = useAccountStore()
const source = ref('')
const follows = shallowRef<WishRow[]>([])
const reading = ref(false)
const writing = ref(false)
const error = ref('')
const id = props.target.steamid
const task = 'wishes-add-' + id
const receipt = shallowRef<WishImport | null>()
const statusError = ref('')
const running = computed(() => receipt.value?.status === 'running' || receipt.value?.status === 'waiting')
const unfinished = computed(() => running.value || receipt.value?.status === 'paused')
const resumable = computed(() => receipt.value?.status === 'waiting' || receipt.value?.status === 'paused' || receipt.value?.status === 'cancelled')
const locked = computed(() => receipt.value === undefined || unfinished.value || props.busy || writing.value || !!statusError.value)
const progress = computed(() => {
  const job = receipt.value
  return job?.total ? Math.floor(100 * (job.added.length + job.skipped.length) / job.total) : 0
})
const retryTime = computed(() => {
  const at = receipt.value?.nextRetryAt
  if (!at) return ''
  return fmt.dateTime(at, { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit', second: '2-digit' })
})
const groups = ['missing', 'shared', 'steamOnly', 'purchased'] as const
const group = ref<typeof groups[number]>('missing')
const page = ref(1)
const size = 40
const confirmation = shallowRef<WishRow[]>([])
const open = ref(false)
const authorized = computed(() => accounts.accounts.some(a => a.steam_id === props.target.steamid && !a.session_expired))
const purchased = computed(() => new Set(props.ownedAppids))
const comparison = computed(() => compareWishes(props.rows, follows.value, purchased.value))
const shown = computed(() => comparison.value[group.value].slice((page.value - 1) * size, page.value * size))
const options = computed(() => props.sources.map(a => ({
  label: [a.label || a.personaName, '…' + (a.externalId || a.steamid).slice(-4)].filter(Boolean).join(' · '), value: a.steamid,
})))
const name = (item: WishRow) => item.game?.name || item.game?.nameEn || 'AppID ' + item.appid
let version = 0
async function load() {
  if (locked.value || !source.value) return
  const current = ++version
  emit('reload', false)
  reading.value = true
  follows.value = []
  error.value = ''
  group.value = 'missing'
  page.value = 1
  try {
    const [from, catalog] = await Promise.all([wishesApi.following(source.value), wishesApi.ranking(source.value, 'default')])
    if (current !== version) return
    const games = new Map(catalog.items.map(g => [g.appid, g]))
    follows.value = [...new Set(from.appids)].map(appid => ({
      appid, game: games.get(appid), addedAt: null, priority: null, newAt: null, owned: false, active: false,
    }))
  } catch (e) {
    if (current === version) error.value = errorText(e)
  } finally {
    if (current === version) reading.value = false
  }
}
watch(source, load)
watch(() => props.selected && props.comparing, visible => { if (!visible) open.value = false })
watch(group, () => { page.value = 1 })
watch(comparison, () => { page.value = Math.min(page.value, Math.max(1, Math.ceil(comparison.value[group.value].length / size))) })
function preview() {
  confirmation.value = comparison.value.missing
  open.value = true
}
let revision = 0
let timer: number | undefined
function schedule(delay: number) {
  timer = window.setTimeout(() => void readStatus(), delay)
}
function showStatus(job: WishImport | null) {
  const previous = receipt.value
  receipt.value = job
  statusError.value = ''
  if (running.value && job) {
    const title = t(`wishes.batch.${job.status}`) + ' · ' + props.targetLabel
    beginTask(task, title, { to: '/gamelib?s=wishlist', background: true, percent: progress.value })
    schedule(job.status === 'waiting' ? 5000 : 2000)
  } else {
    endTask(task)
  }
  if (!job || previous === undefined) return
  const replaced = previous && previous.jobId !== job.jobId
  const completed = job.status === 'completed' && (replaced || previous?.status !== 'completed')
  if (props.selected && (replaced || completed || job.added.length !== (previous?.added.length ?? 0) || job.skipped.length !== (previous?.skipped.length ?? 0))) {
    emit('reload', completed)
  }
  if (completed) {
    const result = props.targetLabel + ' · ' + t('wishes.result', { added: job.added.length, skipped: job.skipped.length, pending: job.pending.length })
    if (job.saved && job.verified && !job.pending.length) message.success(result)
    else message.warning(result)
  }
}
async function readStatus() {
  if (writing.value) return
  const turn = ++revision
  window.clearTimeout(timer)
  try {
    const job = await wishesApi.importStatus(id)
    if (turn === revision) showStatus(job)
  } catch {
    if (turn !== revision) return
    statusError.value = t('wishes.statusError')
    schedule(5000)
  }
}
async function changeImport(action: 'start' | 'resume' | 'cancel') {
  if (!props.selected || props.busy || writing.value || (action !== 'cancel' && !authorized.value)) return
  if (action === 'start' && (!props.comparing || !open.value || locked.value || props.loading || !confirmation.value.length)) return
  if (action === 'resume' && !resumable.value) return
  if (action === 'cancel' && !unfinished.value) return
  const jobId = receipt.value?.jobId ?? ''
  if (action !== 'start' && !jobId) return readStatus()
  const turn = ++revision
  window.clearTimeout(timer)
  open.value = false
  writing.value = true
  emit('busy', true)
  try {
    const job = action === 'start'
      ? await wishesApi.addMissing(id, source.value, confirmation.value.map(row => row.appid))
      : action === 'resume' ? await wishesApi.resumeImport(id, jobId) : await wishesApi.cancelImport(id, jobId)
    if (turn === revision) showStatus(job)
  } catch (e) {
    if (turn !== revision) return
    statusError.value = t('wishes.writeError')
    message.error(errorText(e))
    schedule(1000)
  } finally {
    if (turn === revision) {
      writing.value = false
      emit('busy', false)
    }
  }
}
watch(running, active => emit('active', active))
onMounted(readStatus)
onBeforeUnmount(() => {
  ++revision
  ++version
  window.clearTimeout(timer)
  endTask(task)
  emit('active', false)
  if (writing.value) emit('busy', false)
})
</script>

<template>
  <section v-if="receipt && (selected || unfinished)" class="wish-progress">
    <div class="progress-header">
      <strong>{{ t(`wishes.batch.${receipt.status}`) }}</strong>
      <span>{{ options.find(o => o.value === receipt?.source)?.label || t('wishes.source') }} → {{ targetLabel }}</span>
    </div>
    <HlProgress :value="progress" role="progressbar" :aria-valuenow="progress" :aria-label="t(`wishes.batch.${receipt.status}`)" />
    <div role="status">
      <p>{{ t('wishes.result', { added: receipt.added.length, skipped: receipt.skipped.length, pending: receipt.pending.length }) }}</p>
      <p v-if="running">{{ t('wishes.background', { size: receipt.batchSize, total: receipt.total }) }}</p>
      <p v-if="receipt.status === 'waiting' || receipt.status === 'paused'">{{ receipt.message }}</p>
      <p v-if="receipt.status === 'waiting' && retryTime">{{ t('wishes.retryTime', { time: retryTime }) }}</p>
      <p v-if="receipt.status === 'completed' && !receipt.verified">{{ t('wishes.verifyFailed') }}</p>
      <p v-else-if="receipt.status === 'completed' && !receipt.saved">{{ t('wishes.saveFailed') }}</p>
    </div>
    <details v-if="receipt.pending.length">
      <summary>{{ t('wishes.pending') }}</summary>
      <p class="pending">{{ receipt.pending.join(' · ') }}</p>
    </details>
    <div v-if="unfinished || receipt.status === 'cancelled'" class="compare-tools">
      <HlButton v-if="!selected" size="sm" :disabled="busy" @click="emit('select')">{{ t('wishes.viewTarget') }}</HlButton>
      <template v-else>
        <template v-if="resumable">
          <HlButton v-if="authorized" size="sm" variant="primary" :disabled="busy || writing" @click="changeImport('resume')">
            {{ t(receipt.status === 'waiting' ? 'wishes.retryNow' : 'wishes.resume') }}
          </HlButton>
          <p v-else>{{ t('wishes.bind') }} <router-link data-jump to="/account">{{ t('wishes.login') }}</router-link></p>
        </template>
        <HlButton v-if="unfinished" size="sm" :disabled="busy || writing" @click="changeImport('cancel')">{{ t('wishes.stop') }}</HlButton>
      </template>
    </div>
  </section>
  <p v-if="selected && statusError" role="alert">{{ statusError }} <HlButton size="sm" @click="readStatus">{{ t('wishes.retry') }}</HlButton></p>
  <section v-if="selected && comparing" class="compare">
    <p>{{ t('wishes.scope') }}</p>
    <p v-if="!sources.length">{{ t('wishes.noSource') }} <router-link data-jump to="/pool">{{ t('wishes.manage') }}</router-link></p>
    <div v-else class="compare-tools">
      <label>{{ t('wishes.source') }}
        <HlSelect v-model="source" :options="options" :placeholder="t('wishes.choose')" :disabled="locked || reading" searchable />
      </label>
      <HlButton v-if="source" size="sm" :disabled="locked" :loading="reading" @click="load">{{ t('wishes.refresh') }}</HlButton>
    </div>
    <p v-if="error" role="alert">{{ error }}</p>
    <p v-else-if="reading" role="status">{{ t('wishes.loading') }}</p>
    <template v-else-if="source">
      <div class="compare-tools">
        <HlButton v-for="key in groups" :key="key" size="sm" :variant="group === key ? 'primary' : 'default'" :aria-pressed="group === key" @click="group = key">
          {{ t(`wishes.${key}`) }} · {{ comparison[key].length }}
        </HlButton>
      </div>
      <template v-if="!unfinished && group === 'missing' && comparison.missing.length">
        <p v-if="!authorized">{{ t('wishes.bind') }} <router-link data-jump to="/account">{{ t('wishes.login') }}</router-link></p>
        <HlButton v-else class="add-wishes" variant="primary" :loading="writing" :disabled="locked || loading" @click="preview">
          {{ t('wishes.add', { n: comparison.missing.length }) }}
        </HlButton>
      </template>
      <ul v-if="shown.length" class="wish-grid">
        <li v-for="item in shown" :key="item.appid">
          <router-link data-jump="game" v-if="item.game?.name || item.game?.nameEn" :to="`/game/${item.appid}`">
            <GameIdentity :game="item.game" />
          </router-link>
          <a data-jump="game" v-else :href="`https://store.steampowered.com/app/${item.appid}/`" target="_blank" rel="noopener noreferrer">
            <GameIdentity :game="{ appid: item.appid, name: '' }" />
          </a>
        </li>
      </ul>
      <HlEmpty v-else icon="" :text="t('wishes.empty')" />
      <HlPagination v-if="comparison[group].length > size" v-model="page" :total="comparison[group].length" :page-size="size" />
    </template>
    <HlDialog v-model="open" :title="t('wishes.confirm')">
      <p>{{ t('wishes.from') }} · {{ options.find(o => o.value === source)?.label }}</p>
      <p>{{ t('wishes.to') }} · {{ targetLabel }}</p>
      <p>{{ t('wishes.confirmText', { n: confirmation.length }) }}</p>
      <ol class="preview"><li v-for="item in confirmation" :key="item.appid">{{ name(item) }} · {{ item.appid }}</li></ol>
      <template #footer>
        <HlButton @click="open = false">{{ t('common.cancel') }}</HlButton>
        <HlButton variant="primary" :disabled="!authorized || locked || loading" @click="changeImport('start')">{{ t('wishes.add', { n: confirmation.length }) }}</HlButton>
      </template>
    </HlDialog>
  </section>
</template>

<style scoped>
.compare { display: grid; gap: 16px; grid-template-columns: minmax(0, 1fr); }
.wish-progress { display: grid; gap: 10px; padding: 14px; border: 1px solid var(--border-soft); border-radius: var(--radius-lg); background: var(--bg-card); }
.progress-header { display: flex; gap: 8px 16px; align-items: baseline; flex-wrap: wrap; overflow-wrap: anywhere; }
.progress-header span, .wish-progress details { font-size: 13px; color: var(--text-secondary); }
.wish-progress summary { cursor: pointer; }
.wish-progress .pending { max-height: 100px; overflow: auto; overflow-wrap: anywhere; }
.compare p, .wish-progress p { margin: 0; font-size: 13px; color: var(--text-secondary); }
.compare-tools { display: flex; align-items: flex-end; flex-wrap: wrap; gap: 10px; }
.compare-tools label { display: grid; gap: 6px; min-width: 0; width: min(430px, 100%); font-size: 13px; }
.compare-tools label :deep(.hl-select-wrap) { width: 100%; }
.add-wishes { justify-self: start; }
.wish-grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(294px, 100%), 1fr)); gap: 10px; padding: 0; margin: 0; list-style: none; }
.wish-grid li { display: grid; min-width: 0; }
.wish-grid a { padding: 12px; }
.preview { max-height: 35vh; overflow: auto; line-height: 1.8; }
</style>
