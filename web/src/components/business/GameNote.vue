<script lang="ts">
import { ref as moduleRef } from 'vue'
import type { TrackedAccount } from '@/api/client'

const fallbackState = { loaded: false, loading: false }
const fallbackAccounts = moduleRef<TrackedAccount[]>([])
</script>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useAccountStore } from '@/stores/account'
import { watchPoolApi } from '@/api/client'
import { useTrackedAccountsStore } from '@/stores/trackedAccounts'
import { noteScope, saveGameNote, usePersonalGames } from '@/composables/usePersonalGames'
import { HlButton, HlDialog, HlSelect, HlTextarea, message } from '@/components/ui'
import { errorText } from '@/lib/errorText'
import { useI18n } from '@/locales'
import { beijingShort } from '@/locales/format'

const props = defineProps<{ appid: number; scope?: string; title?: string; initial?: string; readonly?: boolean }>()
const { t } = useI18n()
const accounts = useAccountStore()
const tracked = useTrackedAccountsStore()
if (!tracked.loading && !tracked.accounts.length && !fallbackState.loaded && !fallbackState.loading && props.initial === undefined) {
  fallbackState.loading = true
  void watchPoolApi.accounts().then(list => {
    fallbackState.loaded = true
    fallbackAccounts.value = list
  }).catch(error => {
    message.error(errorText(error))
  }).finally(() => {
    fallbackState.loading = false
  })
}
const open = ref(props.initial !== undefined)
const draft = ref(props.initial ?? '')
const saving = ref(false)
const { account, entries, failed, reload } = usePersonalGames(() => props.appid && props.initial === undefined ? [props.appid] : [], () => props.scope)
const entry = computed(() => entries.value[props.appid])
function beijingTime(value: string) {
  return beijingShort(value)
}
const owners = computed(() => {
  const names = new Map([['', t('library.notes.local')]])
  for (const a of accounts.accounts) names.set(a.steam_id, a.persona_name || a.friend_code)
  const list = tracked.accounts.length ? tracked.accounts : fallbackAccounts.value
  for (const a of list) names.set(a.steamid, a.personaName || a.label || a.steamid)
  return Array.from(names, ([value, label]) => ({ value, label }))
})
const owner = computed(() => owners.value.find(o => o.value === account.value)?.label || account.value)
function edit() {
  draft.value = entry.value?.note ?? ''
  open.value = true
}
watch([() => props.appid, account], () => { open.value = false })
const emit = defineEmits<{ close: [] }>()
watch(open, value => { if (!value) emit('close') })
async function save() {
  if (saving.value || (props.initial === undefined && !entry.value)) return
  saving.value = true
  try {
    await saveGameNote(props.appid, account.value, draft.value)
    open.value = false
    message.success(t('library.notes.saved'))
  } catch (error) {
    message.error(errorText(error))
  } finally {
    saving.value = false
  }
}
</script>

<template>
  <div v-if="failed" class="private-note">
    {{ t('library.notes.failed') }} <HlButton size="sm" @click="reload">{{ t('common.retry') }}</HlButton>
  </div>
  <div v-else-if="initial === undefined && (entry?.note || !readonly)" class="private-note">
    <HlButton v-if="!readonly" variant="ghost" size="sm" :disabled="!entry || saving" @click="edit">
      {{ t('library.notes.title') }}
    </HlButton>
    <span v-else>{{ t('library.notes.title') }} · {{ owner }}</span>
    <HlSelect v-if="!readonly && owners.length > 1" :options="owners" :model-value="account"
      :aria-label="t('library.notes.title')" @update:model-value="noteScope = String($event)" />
    <span v-if="entry?.note" class="private-note__text">{{ entry.note }}</span>
  </div>
  <a data-jump v-if="entry?.arrival && !readonly" class="private-note pass-arrival" :href="entry.arrival.url" target="_blank" rel="noopener noreferrer">
    {{ t(entry.arrival.kind === 'recent' ? 'library.notes.recent' : 'library.notes.upcoming', {
      time: entry.arrival.startsAt ? t('library.notes.arrivalTime', { time: beijingTime(entry.arrival.startsAt) }) : t('library.notes.noArrivalTime'),
    }) }}
  </a>
  <a data-jump v-if="entry?.departure && !readonly" class="private-note" :href="entry.departure.url" target="_blank" rel="noopener noreferrer">
    {{ entry.departure.expiresAt
      ? t('library.notes.catalog', { time: beijingTime(entry.departure.expiresAt) })
      : t('library.notes.departure', { date: entry.departure.date }) }}
    <span v-if="entry.departure.mode === 'local'">{{ t('library.notes.fromFile') }}</span>
  </a>
  <HlDialog v-if="!readonly" v-model="open" :title="title || t('library.notes.title')" :mask-closable="false">
    <p>{{ t('library.notes.hint', { owner }) }}</p>
    <HlTextarea v-model="draft" :rows="4" :disabled="saving" :aria-label="t('library.notes.title')" :placeholder="t('library.notes.example')" maxlength="1000" />
    <template #footer>
      <HlButton :disabled="saving" @click="open = false">{{ t('common.cancel') }}</HlButton>
      <HlButton variant="primary" :loading="saving" @click="save">{{ t('common.save') }}</HlButton>
    </template>
  </HlDialog>
</template>

<style scoped>
div.private-note { display: flex; align-items: baseline; flex-wrap: wrap; gap: 8px; font-size: 13px; color: var(--text-secondary); }
.private-note__text { white-space: pre-wrap; overflow-wrap: anywhere; border-inline-start: 2px solid var(--accent); padding-inline-start: 10px; }
a.private-note:not(.pass-arrival) { color: var(--warning); }
</style>
