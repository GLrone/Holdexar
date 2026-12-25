<script setup lang="ts">
import { computed, ref } from 'vue'
import {
  ApiError,
  posterListsApi,
  watchPoolApi,
  type GameListItem,
  type PoolGroupKind,
  type PoolGroupSummary,
  type PosterList,
  type PosterListSummary,
} from '@/api/client'
import { HlButton, HlDialog, HlIcon, HlInput, HlSegmented, message } from '@/components/ui'
import { errorText } from '@/lib/errorText'
import { useI18n, type MessageKey } from '@/locales'

export interface LinkedFollowGroup {
  id: string
  name: string
  kind: PoolGroupKind
}

const props = defineProps<{
  draft: PosterList
  savedName: string
  linkedGroup: LinkedFollowGroup | null
  dirty: boolean
  disabled: boolean
  exporting: boolean
}>()
const emit = defineEmits<{
  saved: [name: string]
  savedGroup: [group: LinkedFollowGroup]
  load: [name: string, list: PosterList & { items: GameListItem[]; version?: string }]
  loadGroup: [group: LinkedFollowGroup, appids: number[], items: GameListItem[]]
  removed: [name: string]
}>()

const { t } = useI18n()
const open = ref(false)
const saving = ref(false)
const target = ref<'list' | 'group'>('list')
const busy = ref(false)
const error = ref('')
const lists = ref<PosterListSummary[]>([])
const groups = ref<PoolGroupSummary[]>([])
const pending = ref<
  | { kind: 'list'; item: PosterListSummary; remove: boolean }
  | { kind: 'group'; item: PoolGroupSummary }
>()
const input = ref('')
const name = computed(() => input.value.trim())

const existingList = computed(() => lists.value.find(list => list.name === name.value))
const existingGroup = computed(() => groups.value.find(group => group.name === name.value))
const existingCustomGroup = computed(() =>
  existingGroup.value?.kind === 'custom' ? existingGroup.value : undefined,
)
const blockedGroupName = computed(() =>
  Boolean(existingGroup.value && existingGroup.value.kind !== 'custom'),
)
const maxLen = computed(() => (target.value === 'group' ? 60 : 48))
const tooLong = computed(() => [...name.value].length > maxLen.value)

const GROUP_KIND_KEYS: Record<PoolGroupKind, MessageKey> = {
  sniff: 'pool.groups.kind.sniff',
  bundle: 'pool.groups.kind.bundle',
  shared: 'pool.groups.kind.shared',
  custom: 'pool.groups.kind.custom',
}

async function run(action: () => Promise<void>) {
  if (busy.value) return
  busy.value = true
  error.value = ''
  try {
    await action()
  } catch (e) {
    error.value = e instanceof ApiError && [404, 409].includes(e.status)
      ? t('share.poster.listChanged')
      : errorText(e)
  } finally {
    busy.value = false
  }
}

function refresh() {
  pending.value = undefined
  return run(async () => {
    const [listRes, groupRes] = await Promise.all([posterListsApi.list(), watchPoolApi.groups()])
    lists.value = listRes.lists
    groups.value = groupRes.groups
  })
}

function show(saveMode: boolean) {
  saving.value = saveMode
  target.value = props.linkedGroup ? 'group' : 'list'
  input.value = props.linkedGroup?.kind === 'custom'
    ? props.linkedGroup.name
    : (props.savedName || props.draft.title)
  lists.value = []
  groups.value = []
  open.value = true
  void refresh()
}

function save() {
  if (!name.value || tooLong.value || props.disabled || error.value) return
  if (target.value === 'group') {
    if (blockedGroupName.value) return
    void run(async () => {
      let groupId: string
      if (existingCustomGroup.value) {
        await watchPoolApi.replaceGroupItems(existingCustomGroup.value.id, props.draft.appids)
        groupId = existingCustomGroup.value.id
      } else {
        const created = await watchPoolApi.createGroup(name.value, props.draft.appids)
        groupId = created.id
      }
      emit('savedGroup', { id: groupId, name: name.value, kind: 'custom' })
      message.success(t('share.poster.groupSaved', { name: name.value }))
      open.value = false
    })
    return
  }
  void run(async () => {
    await posterListsApi.save(name.value, props.draft, existingList.value?.version)
    emit('saved', name.value)
    message.success(t('share.poster.listSaved', { name: name.value }))
    open.value = false
  })
}

function chooseList(item: PosterListSummary, remove = false) {
  if ((remove || props.dirty) && !pending.value) {
    pending.value = { kind: 'list', item, remove }
    return
  }
  void run(async () => {
    if (remove) {
      await posterListsApi.remove(item)
      lists.value = lists.value.filter(list => list.name !== item.name)
      pending.value = undefined
      emit('removed', item.name)
      message.success(t('share.poster.listRemoved', { name: item.name }))
    } else {
      const data = await posterListsApi.load(item.name)
      emit('load', item.name, data)
      open.value = false
    }
  })
}

function chooseGroup(item: PoolGroupSummary) {
  if (!item.count) {
    message.warning(t('share.poster.groupEmpty', { name: item.name }))
    return
  }
  if (props.dirty && !pending.value) {
    pending.value = { kind: 'group', item }
    return
  }
  void run(async () => {
    const detail = await watchPoolApi.group(item.id)
    const appids = detail.games.map(g => g.appid)
    if (!appids.length) {
      pending.value = undefined
      message.warning(t('share.poster.groupEmpty', { name: detail.name }))
      return
    }
    const { items } = await posterListsApi.items(appids)
    emit('loadGroup', { id: detail.id, name: detail.name, kind: detail.kind }, appids, items)
    open.value = false
  })
}

function confirmPending() {
  if (!pending.value) return
  if (pending.value.kind === 'list') chooseList(pending.value.item, pending.value.remove)
  else chooseGroup(pending.value.item)
}
</script>

<template>
  <div class="list-actions">
    <HlButton size="sm" :disabled="exporting || disabled || !draft.appids.length" @click="show(true)">
      {{ t('share.poster.saveList') }}
    </HlButton>
    <HlButton size="sm" :disabled="exporting" @click="show(false)">
      <HlIcon name="list" /> {{ t('share.poster.myLists') }}
    </HlButton>
  </div>
  <HlDialog
    :model-value="open"
    :title="saving ? t('share.poster.saveList') : t('share.poster.myLists')"
    :width="500"
    @update:model-value="v => { if (!busy) open = v }"
  >
    <div v-if="!pending" class="list-tabs">
      <HlSegmented
        v-model="target"
        :options="saving
          ? [
              { value: 'list', label: t('share.poster.saveToList') },
              { value: 'group', label: t('share.poster.saveToGroup') },
            ]
          : [
              { value: 'list', label: t('share.poster.tabSavedLists') },
              { value: 'group', label: t('share.poster.tabFollowGroups') },
            ]"
      />
    </div>
    <div v-if="error" role="alert" class="list-warning">
      {{ error }} <HlButton variant="text" size="sm" @click="refresh">{{ t('common.retry') }}</HlButton>
    </div>
    <div v-else-if="saving" class="list-form">
      <label>
        {{ target === 'group' ? t('share.poster.groupName') : t('share.poster.listName') }}
        <HlInput
          v-model="input"
          :disabled="busy"
          :placeholder="target === 'group' ? t('share.poster.groupExample') : t('share.poster.listExample')"
          autocomplete="off"
          @keydown.enter="save"
        />
      </label>
      <span v-if="tooLong" role="alert" class="list-warning">
        {{ target === 'group' ? t('share.poster.groupNameLength') : t('share.poster.nameLength') }}
      </span>
      <span v-else-if="target === 'group' && blockedGroupName" role="alert" class="list-warning">
        {{ t('share.poster.groupNameSystem') }}
      </span>
      <span v-else-if="target === 'group' && existingCustomGroup" role="status" class="list-warning">
        {{ t('share.poster.groupUpdateHint') }}
      </span>
      <span v-else-if="target === 'list' && existingList" role="status" class="list-warning">
        {{ t('share.poster.updateHint') }}
      </span>
      <span>
        {{ target === 'group'
          ? t('share.poster.groupSaveHint', { n: draft.appids.length })
          : t('share.poster.saveHint', { n: draft.appids.length }) }}
      </span>
    </div>
    <div v-else-if="pending" class="list-warning" role="alert">
      {{ pending.kind === 'list' && pending.remove
        ? t('share.poster.confirmRemove', { name: pending.item.name })
        : t('share.poster.confirmReplace', { name: pending.item.name }) }}
    </div>
    <div v-else-if="busy" role="status">{{ t('common.loading') }}</div>
    <template v-else-if="target === 'list'">
      <div v-if="!lists.length">{{ t('share.poster.noLists') }}</div>
      <template v-else>
        {{ t('share.poster.loadHint') }}
        <div class="list-rows">
          <div v-for="item in lists" :key="item.name" class="list-row">
            <div><strong>{{ item.name }}</strong>{{ t('share.poster.listCount', { n: item.count }) }}</div>
            <HlButton size="sm" variant="primary" @click="chooseList(item)">{{ t('share.poster.loadList') }}</HlButton>
            <HlButton size="sm" variant="text" @click="chooseList(item, true)">{{ t('share.poster.deleteList') }}</HlButton>
          </div>
        </div>
      </template>
    </template>
    <template v-else>
      <div v-if="!groups.length">{{ t('share.poster.noGroups') }}</div>
      <template v-else>
        {{ t('share.poster.loadGroupHint') }}
        <div class="list-rows">
          <div v-for="item in groups" :key="item.id" class="list-row list-row--group">
            <div>
              <strong>{{ item.name }}</strong>
              <span class="list-meta">{{ t(GROUP_KIND_KEYS[item.kind]) }} · {{ t('share.poster.listCount', { n: item.count }) }}</span>
            </div>
            <HlButton size="sm" variant="primary" :disabled="!item.count" @click="chooseGroup(item)">
              {{ t('share.poster.loadList') }}
            </HlButton>
          </div>
        </div>
      </template>
    </template>
    <template #footer>
      <HlButton :disabled="busy" @click="pending && !error ? pending = undefined : open = false">
        {{ saving || pending ? t('common.cancel') : t('common.close') }}
      </HlButton>
      <HlButton
        v-if="saving && !error"
        variant="primary"
        :loading="busy"
        :disabled="!name || tooLong || disabled || (target === 'group' && blockedGroupName)"
        @click="save"
      >
        {{ (target === 'group' ? existingCustomGroup : existingList) ? t('share.poster.updateList') : t('common.save') }}
      </HlButton>
      <HlButton
        v-else-if="pending && !error"
        :variant="pending.kind === 'list' && pending.remove ? 'danger' : 'primary'"
        :loading="busy"
        @click="confirmPending"
      >
        {{ pending.kind === 'list' && pending.remove ? t('share.poster.deleteList') : t('share.poster.loadList') }}
      </HlButton>
    </template>
  </HlDialog>
</template>

<style scoped>
.list-actions { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 8px; }
.list-tabs { margin-bottom: 12px; }
.list-tabs :deep(.hl-segmented__item) { flex: 1; }
.list-form { display: grid; gap: 10px; }
.list-rows { max-height: 48vh; overflow-y: auto; margin-top: 10px; }
.list-row {
  display: grid;
  grid-template-columns: minmax(0, 1fr) auto auto;
  align-items: center;
  gap: 10px;
  padding: 10px 0;
  border-top: 1px solid var(--row-border);
}
.list-row--group { grid-template-columns: minmax(0, 1fr) auto; }
.list-row strong { display: block; overflow-wrap: anywhere; color: var(--text-primary); }
.list-meta { font-size: 12px; color: var(--text-muted); }
.list-warning { overflow-wrap: anywhere; color: var(--danger); }
</style>
