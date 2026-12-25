<script setup lang="ts">
import { ref, watch } from 'vue'
import { systemApi } from '@/api/client'
import { useI18n } from '@/locales'
import { fmtSize, useReportFiles } from '@/composables/useReportFiles'
import { HlButton, HlIcon, HlInput, HlSwitch, HlSpinner } from '@/components/ui'

const AUTHOR_KEY = 'holdexar.share.xlsx.author'

const props = defineProps<{ dirVersion?: number }>()

const { t } = useI18n()

const { items, creating, removingName, listState, loadList, generate, removeReport } = useReportFiles('xlsx', () => props.dirVersion)
const fileName = ref('')
const author = ref(localStorage.getItem(AUTHOR_KEY) || '')
const onlyGames = ref(true)
const onlyDiscounted = ref(false)
const includeRegionalSplit = ref(false)

watch(author, (v) => {
  try {
    localStorage.setItem(AUTHOR_KEY, v)
  } catch {
    /* 忽略本地存储受限 */
  }
})

function createReport() {
  return generate(async () => {
    const res = await systemApi.xlsxReportCreate({
      fileName: fileName.value.trim() || undefined,
      author: author.value.trim() || undefined,
      onlyGames: onlyGames.value,
      onlyDiscounted: onlyDiscounted.value,
      includeRegionalSplit: includeRegionalSplit.value,
    })
    return t('share.xlsx.done', {
      name: res.name,
      games: res.gameCount,
      sheets: res.sheetCount,
      size: fmtSize(res.sizeBytes),
    })
  })
}
</script>

<template>
  <div class="card section-card">
    <div class="section-card__header">
      <div>
        <div class="section-title">{{ t('share.xlsx.title') }}</div>
        <div class="section-desc">{{ t('share.xlsx.desc') }}</div>
      </div>
    </div>

    <p class="xr-note">{{ t('share.xlsx.privacyNote') }}</p>

    <div class="xr-form-card">
      <div class="xr-form-grid">
        <div class="xr-field">
          <label class="xr-label">{{ t('share.xlsx.fieldFileName') }}</label>
          <HlInput
            v-model="fileName"
            type="text"
            :placeholder="t('share.xlsx.fileNamePlaceholder')"
            :disabled="creating"
          />
        </div>
        <div class="xr-field">
          <label class="xr-label">{{ t('share.xlsx.fieldAuthor') }}</label>
          <HlInput
            v-model="author"
            type="text"
            :placeholder="t('share.xlsx.authorPlaceholder')"
            :disabled="creating"
          />
        </div>
      </div>

      <div class="xr-actions-row">
        <HlSwitch
          v-model="onlyGames"
          :label="t('share.xlsx.onlyGames')"
          :disabled="creating"
        />
        <HlSwitch
          v-model="onlyDiscounted"
          :label="t('share.xlsx.onlyDiscounted')"
          :disabled="creating"
        />
        <HlSwitch
          v-model="includeRegionalSplit"
          :label="t('share.xlsx.includeRegionalSplit')"
          :disabled="creating"
        />
        <HlButton
          art="outline"
          tone="blue"
          size="sm"
          :disabled="creating"
          :loading="creating"
          @click="createReport"
        >
          <HlIcon v-if="!creating" name="download" :size="14" />
          {{ creating ? t('share.xlsx.creating') : t('share.xlsx.create') }}
        </HlButton>
        <span v-if="listState === 'ready'" class="xr-count">{{ t('share.xlsx.count', { n: items.length }) }}</span>
      </div>
    </div>

    <HlSpinner v-if="listState === 'loading'" />
    <div v-else-if="listState === 'failed'" role="alert" class="xr-empty">
      {{ t('share.listFailed') }}
      <HlButton variant="text" size="sm" @click="loadList">{{ t('common.retry') }}</HlButton>
    </div>
    <div v-else-if="items.length" class="xr-list">
      <div v-for="r in items" :key="r.name" class="xr-item">
        <span class="xr-name">{{ r.name }}</span>
        <span class="xr-meta">{{ fmtSize(r.sizeBytes) }}</span>
        <span class="xr-meta">{{ r.createdAt.replace('T', ' ').slice(0, 19) }}</span>
        <span class="xr-actions">
          <a data-jump class="xr-link" :href="systemApi.xlsxReportDownloadUrl(r.name)" :download="r.name">
            {{ t('share.xlsx.download') }}
          </a>
          <HlButton
            variant="text"
            size="sm"
            :disabled="!!removingName"
            :loading="removingName === r.name"
            @click="removeReport(r.name)"
          >
            {{ removingName === r.name ? t('share.xlsx.removing') : t('share.xlsx.remove') }}
          </HlButton>
        </span>
      </div>
    </div>
    <div v-else class="xr-empty">{{ t('share.xlsx.empty') }}</div>
  </div>
</template>

<style scoped>
.xr-note {
  margin: 0 0 10px;
  font-size: 12px;
  color: var(--text-muted);
}
.xr-form-card {
  display: flex;
  flex-direction: column;
  gap: 12px;
  padding: 14px;
  border-radius: var(--radius);
  background: var(--surface-panel);
  border: 1px solid var(--row-border);
  margin-bottom: 12px;
}
.xr-form-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 12px;
}
.xr-field {
  display: flex;
  flex-direction: column;
  gap: 5px;
  min-width: 0;
}
.xr-field :deep(.hl-input) {
  width: 100%;
  min-width: 0;
}
.xr-label {
  font-size: 12px;
  font-weight: 600;
  color: var(--text-secondary);
}
.xr-actions-row {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 12px;
  padding-top: 8px;
  border-top: 1px solid var(--row-border);
}
@media (max-width: 960px) {
  .xr-form-grid {
    grid-template-columns: 1fr;
  }
}
.xr-count {
  font-size: 12px;
  color: var(--text-muted);
}
.xr-list {
  display: flex;
  flex-direction: column;
  gap: 6px;
}
.xr-item {
  display: flex;
  align-items: center;
  gap: 12px;
  padding: 8px 10px;
  border-radius: var(--radius);
  background: var(--surface-panel);
  border: 1px solid var(--row-border);
  font-size: 12px;
}
.xr-name {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-family: var(--font-mono, monospace);
}
.xr-meta {
  color: var(--text-muted);
  flex-shrink: 0;
}
.xr-actions {
  display: inline-flex;
  align-items: center;
  gap: 10px;
  flex-shrink: 0;
}
.xr-empty {
  font-size: 12px;
  color: var(--text-muted);
}
</style>
