<script setup lang="ts">
import { ref, watch } from 'vue'
import { gamesApi, type GameImportResult, type GameImportStatus } from '@/api/client'
import { HlButton, HlDialog, HlIcon, HlNewBadge, HlPopconfirm, message } from '@/components/ui'
import { errorText } from '@/lib/errorText'
import { newFeatureHintKey, useNewFeatureSeen } from '@/lib/newFeatures'
import { useI18n, useLocaleFormat } from '@/locales'
import { useSettingsStore } from '@/stores/settings'

const open = defineModel<boolean>({ default: false })
const emit = defineEmits<{ imported: [status: GameImportStatus] }>()

const { t } = useI18n()
const fmt = useLocaleFormat()
const settings = useSettingsStore()
const { show: showImportNew, dismiss: dismissImportNew } = useNewFeatureSeen(
  'library.import',
  settings,
  () => open.value,
)

const fileInput = ref<HTMLInputElement | null>(null)
const selectedFile = ref<File | null>(null)
const uploading = ref(false)
const clearing = ref(false)
const loadingStatus = ref(false)
const status = ref<GameImportStatus>({ count: 0, sources: [] })
const result = ref<GameImportResult | null>(null)
const errorMsg = ref('')

async function loadStatus() {
  loadingStatus.value = true
  try {
    status.value = await gamesApi.importStatus()
  } catch {
    /* 保留原状态 */
  } finally {
    loadingStatus.value = false
  }
}

watch(open, (visible) => {
  if (visible) {
    errorMsg.value = ''
    result.value = null
    selectedFile.value = null
    if (fileInput.value) fileInput.value.value = ''
    void loadStatus()
  } else {
    dismissImportNew()
  }
})

function onPickFile(ev: Event) {
  const input = ev.target as HTMLInputElement
  const file = input.files?.[0] ?? null
  selectedFile.value = file
  result.value = null
  errorMsg.value = ''
}

function triggerPick() {
  fileInput.value?.click()
}

async function onUpload() {
  dismissImportNew()
  const file = selectedFile.value
  if (!file || uploading.value) return
  uploading.value = true
  errorMsg.value = ''
  result.value = null
  try {
    const res = await gamesApi.importReport(file)
    result.value = res
    selectedFile.value = null
    if (fileInput.value) fileInput.value.value = ''
    const next = await gamesApi.importStatus()
    status.value = next
    emit('imported', next)
    message.success(t('library.import.done', { n: fmt.group(res.inserted + res.updated) }))
  } catch (e) {
    errorMsg.value = errorText(e)
  } finally {
    uploading.value = false
  }
}

async function onClear() {
  dismissImportNew()
  if (clearing.value) return
  clearing.value = true
  errorMsg.value = ''
  try {
    const res = await gamesApi.clearImported()
    const next = await gamesApi.importStatus()
    status.value = next
    result.value = null
    emit('imported', next)
    message.success(t('library.import.cleared', { n: fmt.group(res.deleted) }))
  } catch (e) {
    errorMsg.value = errorText(e)
  } finally {
    clearing.value = false
  }
}

function formatDate(iso: string) {
  return iso ? iso.slice(0, 16).replace('T', ' ') : ''
}
</script>

<template>
  <HlDialog
    v-model="open"
    :width="560"
    :title="t('library.import.title')"
  >
    <div class="imp-body">
      <div class="imp-notice" role="note">
        <HlIcon name="warning" :size="16" class="imp-notice__icon" />
        <div class="imp-notice__text">
          <div class="imp-head">
            <strong>{{ t('library.import.noticeTitle') }}</strong>
            <HlNewBadge
              v-if="showImportNew"
              size="sm"
              :hint="t(newFeatureHintKey('library.import'))"
            />
          </div>
          <p>{{ t('library.import.noticeBody') }}</p>
        </div>
      </div>

      <div class="imp-picker">
        <input
          ref="fileInput"
          type="file"
          accept=".html,.htm,.xlsx"
          class="imp-picker__input"
          @change="onPickFile"
        />
        <HlButton :disabled="uploading" @click="triggerPick">
          <HlIcon name="upload" :size="14" />
          {{ t('library.import.chooseFile') }}
        </HlButton>
        <span class="imp-picker__name" :class="{ 'is-empty': !selectedFile }">
          {{ selectedFile ? selectedFile.name : t('library.import.fileHint') }}
        </span>
        <HlButton
          variant="primary"
          :disabled="!selectedFile || clearing"
          :loading="uploading"
          @click="onUpload"
        >
          {{ uploading ? t('library.import.uploading') : t('library.import.submit') }}
        </HlButton>
      </div>

      <div v-if="errorMsg" class="imp-error" role="alert">
        {{ errorMsg }}
      </div>

      <div v-if="result" class="imp-result" role="status">
        <div class="imp-result__title">
          <HlIcon name="check-circle" :size="15" />
          <span>{{ t('library.import.resultTitle', { name: result.source, format: result.format.toUpperCase() }) }}</span>
        </div>
        <div class="imp-result__grid">
          <div><small>{{ t('library.import.statParsed') }}</small><b>{{ fmt.group(result.totalParsed) }}</b></div>
          <div><small>{{ t('library.import.statInserted') }}</small><b>{{ fmt.group(result.inserted) }}</b></div>
          <div><small>{{ t('library.import.statUpdated') }}</small><b>{{ fmt.group(result.updated) }}</b></div>
          <div><small>{{ t('library.import.statSkipped') }}</small><b>{{ fmt.group(result.skippedExisting) }}</b></div>
          <div><small>{{ t('library.import.statPrices') }}</small><b>{{ fmt.group(result.priceRows) }}</b></div>
          <div><small>{{ t('library.import.statRegions') }}</small><b>{{ fmt.group(result.regionsMatched) }}</b></div>
        </div>
        <p v-if="result.warning" class="imp-result__warn">{{ result.warning }}</p>
      </div>

      <div class="imp-status">
        <div class="imp-status__head">
          <span>{{ t('library.import.currentCount', { n: fmt.group(status.count) }) }}</span>
          <HlPopconfirm
            v-if="status.count > 0"
            :text="t('library.import.clearConfirm', { n: fmt.group(status.count) })"
            :confirm-label="t('common.confirm')"
            :cancel-label="t('common.cancel')"
            @confirm="onClear"
          >
            <HlButton size="sm" variant="danger" :loading="clearing" :disabled="uploading || loadingStatus">
              <HlIcon name="delete" :size="13" />
              {{ t('library.import.clear') }}
            </HlButton>
          </HlPopconfirm>
        </div>
        <ul v-if="status.sources.length" class="imp-sources">
          <li v-for="s in status.sources" :key="s.name">
            <span class="imp-sources__name" :title="s.name">{{ s.name }}</span>
            <span class="imp-sources__meta">
              {{ t('library.import.sourceMeta', { n: fmt.group(s.count), time: formatDate(s.importedAt) }) }}
            </span>
          </li>
        </ul>
      </div>
    </div>

    <template #footer>
      <HlButton variant="text" @click="open = false">{{ t('common.cancel') }}</HlButton>
    </template>
  </HlDialog>
</template>

<style scoped>
.imp-head {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  font-weight: 700;
}

.imp-body {
  display: flex;
  flex-direction: column;
  gap: 14px;
}

.imp-notice {
  display: flex;
  gap: 10px;
  padding: 11px 13px;
  border-radius: 10px;
  background: color-mix(in srgb, var(--warning) 12%, transparent);
  border: 1px solid color-mix(in srgb, var(--warning) 35%, transparent);
  color: var(--text-primary);
  font-size: 12.5px;
  line-height: 1.6;
}

.imp-notice__icon {
  flex-shrink: 0;
  margin-top: 2px;
  color: var(--warning);
}

.imp-notice__text strong {
  display: block;
  margin-bottom: 2px;
  color: var(--warning);
}

.imp-notice__text p {
  margin: 0;
  color: var(--text-secondary);
}

.imp-picker {
  display: flex;
  align-items: center;
  gap: 10px;
  flex-wrap: wrap;
}

.imp-picker__input {
  display: none;
}

.imp-picker__name {
  flex: 1;
  min-width: 140px;
  font-size: 12.5px;
  color: var(--text-primary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.imp-picker__name.is-empty {
  color: var(--text-muted);
}

.imp-error {
  padding: 9px 12px;
  border-radius: 8px;
  font-size: 12.5px;
  color: var(--danger);
  background: var(--danger-a15);
}

.imp-result {
  padding: 11px 13px;
  border-radius: 10px;
  background: var(--success-a15);
  color: var(--text-primary);
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.imp-result__title {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: 12.5px;
  font-weight: 600;
  color: var(--success);
}

.imp-result__grid {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 8px;
}

.imp-result__grid > div {
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.imp-result__grid small {
  font-size: 11px;
  color: var(--text-muted);
}

.imp-result__grid b {
  font-size: 14px;
  font-variant-numeric: tabular-nums;
}

.imp-result__warn {
  margin: 0;
  font-size: 12px;
  color: var(--warning);
}

.imp-status {
  border-top: 1px solid var(--border-soft);
  padding-top: 12px;
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.imp-status__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  font-size: 12.5px;
  color: var(--text-secondary);
}

.imp-sources {
  margin: 0;
  padding: 0;
  list-style: none;
  display: flex;
  flex-direction: column;
  gap: 5px;
  max-height: 150px;
  overflow-y: auto;
}

.imp-sources li {
  display: flex;
  justify-content: space-between;
  gap: 10px;
  font-size: 12px;
  color: var(--text-secondary);
}

.imp-sources__name {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.imp-sources__meta {
  flex-shrink: 0;
  color: var(--text-muted);
  font-variant-numeric: tabular-nums;
}

/* 确认气泡靠右对齐触发钮，避免向右溢出被对话框 overflow:hidden 裁掉确认按钮 */
:deep(.hl-popconfirm) {
  left: auto;
  right: 0;
}
</style>
