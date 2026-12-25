<script setup lang="ts">
import { ref, watch } from 'vue'
import { systemApi } from '@/api/client'
import { useI18n } from '@/locales'
import { fmtSize, useReportFiles } from '@/composables/useReportFiles'
import { HlButton, HlIcon, HlInput, HlSwitch, HlSpinner } from '@/components/ui'

const AUTHOR_LABEL_KEY = 'holdexar.share.html.authorLabel'
const AUTHOR_URL_KEY = 'holdexar.share.html.authorUrl'

const props = defineProps<{ dirVersion?: number }>()

const { t } = useI18n()

const { items, creating, removingName, listState, loadList, generate, removeReport } = useReportFiles('html', () => props.dirVersion)
const fileName = ref('')
const title = ref('')
const authorLabel = ref(localStorage.getItem(AUTHOR_LABEL_KEY) || '')
const authorUrl = ref(localStorage.getItem(AUTHOR_URL_KEY) || '')
const includeBundles = ref(true)
const onlyDiscounted = ref(false)

watch(authorLabel, (v) => {
  try {
    localStorage.setItem(AUTHOR_LABEL_KEY, v)
  } catch {
    /* 忽略本地存储受限 */
  }
})

watch(authorUrl, (v) => {
  try {
    localStorage.setItem(AUTHOR_URL_KEY, v)
  } catch {
    /* 忽略本地存储受限 */
  }
})

function createReport() {
  return generate(async () => {
    const res = await systemApi.htmlReportCreate({
      fileName: fileName.value.trim() || undefined,
      title: title.value.trim() || undefined,
      authorLabel: authorLabel.value.trim() || undefined,
      authorUrl: authorUrl.value.trim() || undefined,
      includeBundles: includeBundles.value,
      onlyDiscounted: onlyDiscounted.value,
      excludeDlc: true,
    })
    return t('share.html.done', {
      name: res.name,
      games: res.gameCount,
      size: fmtSize(res.sizeBytes),
    })
  })
}
</script>

<template>
  <div class="card section-card">
    <div class="section-card__header">
      <div>
        <div class="section-title">{{ t('share.html.title') }}</div>
        <div class="section-desc">{{ t('share.html.desc') }}</div>
      </div>
    </div>

    <p class="hr-note">{{ t('share.html.privacyNote') }}</p>

    <div class="hr-form-card">
      <div class="hr-form-grid">
        <div class="hr-field">
          <label class="hr-label">{{ t('share.html.fieldFileName') }}</label>
          <HlInput
            v-model="fileName"
            type="text"
            :placeholder="t('share.html.fileNamePlaceholder')"
            :disabled="creating"
          />
        </div>
        <div class="hr-field">
          <label class="hr-label">{{ t('share.html.fieldTitle') }}</label>
          <HlInput
            v-model="title"
            type="text"
            :placeholder="t('share.html.titlePlaceholder')"
            :disabled="creating"
          />
        </div>
        <div class="hr-field">
          <label class="hr-label">{{ t('share.html.fieldAuthorLabel') }}</label>
          <HlInput
            v-model="authorLabel"
            type="text"
            :placeholder="t('share.html.authorLabelPlaceholder')"
            :disabled="creating"
          />
        </div>
        <div class="hr-field">
          <label class="hr-label">{{ t('share.html.fieldAuthorUrl') }}</label>
          <HlInput
            v-model="authorUrl"
            type="text"
            :placeholder="t('share.html.authorUrlPlaceholder')"
            :disabled="creating"
          />
        </div>
      </div>

      <div class="hr-actions-row">
        <HlSwitch
          v-model="includeBundles"
          :label="t('share.html.includeBundles')"
          :disabled="creating"
        />
        <HlSwitch
          v-model="onlyDiscounted"
          :label="t('share.html.onlyDiscounted')"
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
          {{ creating ? t('share.html.creating') : t('share.html.create') }}
        </HlButton>
        <span v-if="listState === 'ready'" class="hr-count">{{ t('share.html.count', { n: items.length }) }}</span>
      </div>
    </div>

    <HlSpinner v-if="listState === 'loading'" />
    <div v-else-if="listState === 'failed'" role="alert" class="hr-empty">
      {{ t('share.listFailed') }}
      <HlButton variant="text" size="sm" @click="loadList">{{ t('common.retry') }}</HlButton>
    </div>
    <div v-else-if="items.length" class="hr-list">
      <div v-for="r in items" :key="r.name" class="hr-item">
        <span class="hr-name">{{ r.name }}</span>
        <span class="hr-meta">{{ fmtSize(r.sizeBytes) }}</span>
        <span class="hr-meta">{{ r.createdAt.replace('T', ' ').slice(0, 19) }}</span>
        <span class="hr-actions">
          <a data-jump
            class="hr-link"
            :href="systemApi.htmlReportPreviewUrl(r.name)"
            target="_blank"
            rel="noreferrer"
          >
            {{ t('share.html.preview') }}
          </a>
          <a data-jump class="hr-link" :href="systemApi.htmlReportDownloadUrl(r.name)" :download="r.name">
            {{ t('share.html.download') }}
          </a>
          <HlButton
            variant="text"
            size="sm"
            :disabled="!!removingName"
            :loading="removingName === r.name"
            @click="removeReport(r.name)"
          >
            {{ removingName === r.name ? t('share.html.removing') : t('share.html.remove') }}
          </HlButton>
        </span>
      </div>
    </div>
    <div v-else class="hr-empty">{{ t('share.html.empty') }}</div>
  </div>
</template>

<style scoped>
.hr-note {
  margin: 0 0 10px;
  font-size: 12px;
  color: var(--text-muted);
}
.hr-form-card {
  display: flex;
  flex-direction: column;
  gap: 12px;
  padding: 14px;
  border-radius: var(--radius);
  background: var(--surface-panel);
  border: 1px solid var(--row-border);
  margin-bottom: 12px;
}
.hr-form-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 12px;
}
.hr-field {
  display: flex;
  flex-direction: column;
  gap: 5px;
  min-width: 0;
}
.hr-field :deep(.hl-input) {
  width: 100%;
  min-width: 0;
}
.hr-label {
  font-size: 12px;
  font-weight: 600;
  color: var(--text-secondary);
}
.hr-actions-row {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 12px;
  padding-top: 8px;
  border-top: 1px solid var(--row-border);
}
@media (max-width: 960px) {
  .hr-form-grid {
    grid-template-columns: 1fr;
  }
}
.hr-count {
  font-size: 12px;
  color: var(--text-muted);
}
.hr-list {
  display: flex;
  flex-direction: column;
  gap: 6px;
}
.hr-item {
  display: flex;
  align-items: center;
  gap: 12px;
  padding: 8px 10px;
  border-radius: var(--radius);
  background: var(--surface-panel);
  border: 1px solid var(--row-border);
  font-size: 12px;
}
.hr-name {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-family: var(--font-mono, monospace);
}
.hr-meta {
  color: var(--text-muted);
  flex-shrink: 0;
}
.hr-actions {
  display: inline-flex;
  align-items: center;
  gap: 10px;
  flex-shrink: 0;
}
.hr-empty {
  font-size: 12px;
  color: var(--text-muted);
}
</style>
