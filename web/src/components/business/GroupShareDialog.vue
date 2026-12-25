<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { watchPoolApi, type PoolShareResult } from '@/api/client'
import { HlButton, HlDialog, HlIcon, HlInput, HlTextarea, message } from '@/components/ui'
import { errorText } from '@/lib/errorText'
import { useI18n } from '@/locales'

const props = defineProps<{
  groupId?: string
  appids?: number[]
  defaultGroupName: string
  defaultSharerName?: string
  sharerId?: string
}>()

const open = defineModel<boolean>({ default: false })
const emit = defineEmits<{
  identityUpdated: [name: string, sharerId: string]
}>()

const { t } = useI18n()

const groupName = ref('')
const sharerName = ref('')
const currentSharerId = ref('')
const result = ref<PoolShareResult | null>(null)
const sharing = ref(false)
const signedSignatureKey = ref('')

const cleanGroupName = computed(() => groupName.value.trim())
const cleanSharerName = computed(() => sharerName.value.trim())
const groupNameTooLong = computed(() => [...cleanGroupName.value].length > 60)
const groupNameError = computed(() => {
  if (!cleanGroupName.value) return t('pool.groups.shareGroupNameEmpty')
  if (groupNameTooLong.value) return t('pool.groups.shareGroupNameTooLong')
  return ''
})

const currentKey = computed(() =>
  `${props.groupId || ''}\0${(props.appids || []).join(',')}\0${cleanGroupName.value}\0${cleanSharerName.value}`,
)
const needsRefresh = computed(() => Boolean(result.value) && signedSignatureKey.value !== currentKey.value)

const dialogTitle = computed(() =>
  t('pool.groups.shareTitle', { name: cleanGroupName.value || props.defaultGroupName || '' }),
)

async function generate(silent = false): Promise<PoolShareResult | null> {
  if (sharing.value) return null
  if (groupNameError.value) {
    if (!silent) message.warning(groupNameError.value)
    return null
  }
  const keyAtStart = currentKey.value
  sharing.value = true
  try {
    const res = props.groupId
      ? await watchPoolApi.shareGroup(props.groupId, cleanSharerName.value, cleanGroupName.value)
      : await watchPoolApi.shareAppids(cleanGroupName.value, props.appids || [], cleanSharerName.value)
    result.value = res
    sharerName.value = res.sharerName
    currentSharerId.value = res.sharerId
    signedSignatureKey.value = `${props.groupId || ''}\0${(props.appids || []).join(',')}\0${cleanGroupName.value}\0${res.sharerName.trim()}`
    if (keyAtStart !== currentKey.value && signedSignatureKey.value !== currentKey.value) {
      signedSignatureKey.value = ''
    }
    emit('identityUpdated', res.sharerName, res.sharerId)
    if (!silent) message.success(t('pool.groups.shareReady'))
    return res
  } catch (e) {
    message.error(errorText(e))
    return null
  } finally {
    sharing.value = false
  }
}

watch(open, (visible) => {
  if (!visible) return
  groupName.value = [...props.defaultGroupName.trim()].slice(0, 60).join('')
  sharerName.value = (props.defaultSharerName || '').trim()
  currentSharerId.value = props.sharerId || ''
  result.value = null
  signedSignatureKey.value = ''
  if (!groupNameError.value) {
    void generate(true)
  }
})

function fallbackCopy(text: string): boolean {
  const el = document.createElement('textarea')
  el.value = text
  el.style.position = 'fixed'
  el.style.opacity = '0'
  document.body.appendChild(el)
  el.select()
  try {
    return document.execCommand('copy')
  } catch {
    return false
  } finally {
    el.remove()
  }
}

async function ensureFreshResult(): Promise<PoolShareResult | null> {
  if (result.value && !needsRefresh.value) return result.value
  return generate(true)
}

async function copyShare() {
  const res = await ensureFreshResult()
  if (!res?.payload) return
  const ok = await navigator.clipboard
    .writeText(res.payload)
    .then(() => true)
    .catch(() => fallbackCopy(res.payload))
  if (ok) message.success(t('pool.groups.shareCopied'))
  else message.error(t('pool.groups.shareCopyFail'))
}

async function downloadShare() {
  const res = await ensureFreshResult()
  if (!res?.payload) return
  const url = URL.createObjectURL(new Blob([res.payload], { type: 'application/json;charset=utf-8' }))
  const a = document.createElement('a')
  a.href = url
  a.download = res.fileName
  document.body.appendChild(a)
  a.click()
  a.remove()
  window.setTimeout(() => URL.revokeObjectURL(url), 1000)
}
</script>

<template>
  <HlDialog v-model="open" :title="dialogTitle" :width="620">
    <div class="group-share">
      <p class="group-share__intro">{{ t('pool.groups.shareIntro') }}</p>
      <div class="group-share__row">
        <label class="group-share__label">{{ t('pool.groups.shareGroupName') }}</label>
        <HlInput
          v-model="groupName"
          :placeholder="t('pool.groups.shareGroupNamePlaceholder')"
          class="group-share__input"
          @keydown.enter="generate(false)"
        />
      </div>
      <div v-if="groupNameError" role="alert" class="group-share__warn">{{ groupNameError }}</div>
      <div v-else class="group-share__hint">{{ t('pool.groups.shareGroupNameHint') }}</div>

      <div class="group-share__row">
        <label class="group-share__label">{{ t('pool.groups.shareName') }}</label>
        <HlInput
          v-model="sharerName"
          :placeholder="t('pool.groups.shareNamePlaceholder')"
          class="group-share__input"
          @keydown.enter="generate(false)"
        />
        <HlButton size="sm" :loading="sharing" :disabled="!!groupNameError" @click="generate(false)">
          {{ t('pool.groups.shareGenerate') }}
        </HlButton>
      </div>
      <div v-if="needsRefresh" role="status" class="group-share__stale">
        {{ t('pool.groups.shareUpdateHint') }}
      </div>
      <div class="group-share__id">
        <span>{{ t('pool.groups.shareId') }}</span>
        <code>{{ currentSharerId || result?.sharerId || '—' }}</code>
      </div>
      <template v-if="result">
        <div class="group-share__file">{{ t('pool.groups.shareFileName', { name: result.fileName }) }}</div>
        <div v-if="result.lowCount" class="group-share__seed">
          {{ t('pool.groups.shareSeed', { n: result.lowCount, low: result.newLowCount ?? 0 }) }}
        </div>
        <HlTextarea
          :model-value="result.payload"
          :rows="8"
          readonly
          class="group-share__payload"
        />
      </template>
    </div>
    <template #footer>
      <div class="group-share__foot">
        <HlButton variant="text" size="sm" @click="open = false">
          {{ t('common.close') }}
        </HlButton>
        <HlButton size="sm" :disabled="sharing || !!groupNameError || (!result && !cleanGroupName)" @click="copyShare">
          <HlIcon name="copy" :size="14" />
          {{ t('pool.groups.shareCopy') }}
        </HlButton>
        <HlButton
          variant="primary"
          size="sm"
          :disabled="sharing || !!groupNameError || (!result && !cleanGroupName)"
          @click="downloadShare"
        >
          <HlIcon name="download" :size="14" />
          {{ t('pool.groups.shareDownload') }}
        </HlButton>
      </div>
    </template>
  </HlDialog>
</template>

<style scoped>
.group-share {
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.group-share__intro {
  margin: 0;
  font-size: 13px;
  color: var(--text-secondary);
  line-height: 1.6;
}

.group-share__row {
  display: flex;
  align-items: center;
  gap: 8px;
}

.group-share__label {
  font-size: 12.5px;
  color: var(--text-secondary);
  width: 72px;
  flex-shrink: 0;
}

.group-share__input {
  flex: 1;
}

.group-share__hint {
  font-size: 12px;
  color: var(--text-muted);
  margin-left: 80px;
  margin-top: -4px;
}

.group-share__warn {
  font-size: 12px;
  color: var(--danger);
  margin-left: 80px;
  margin-top: -4px;
}

.group-share__stale {
  font-size: 12px;
  color: var(--accent);
}

.group-share__id {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 12.5px;
  color: var(--text-muted);
}

.group-share__id code {
  padding: 2px 8px;
  border-radius: var(--radius-sm);
  background: var(--bg-soft);
  border: 1px solid var(--border-soft);
  color: var(--accent);
  font-family: var(--font-mono);
}

.group-share__file {
  font-size: 12px;
  color: var(--text-muted);
  font-family: var(--font-mono);
}

.group-share__seed {
  font-size: 12px;
  color: var(--accent);
}

.group-share__payload :deep(textarea) {
  font-family: var(--font-mono);
  font-size: 11.5px;
}

.group-share__foot {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
}
</style>
