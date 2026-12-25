<script setup lang="ts">
import { computed, onMounted, ref, shallowRef } from 'vue'
import { systemApi } from '@/api/client'
import { HlButton, HlIcon, HlNewBadge, message } from '@/components/ui'
import { newFeatureHintKey, useNewFeatureSeen } from '@/lib/newFeatures'
import { useI18n } from '@/locales'
import { useSettingsStore } from '@/stores/settings'
import { useTourStore } from '@/stores/tour'
import { diagnosticSummary, readDiagnostics } from './diagnostics'

const { t } = useI18n()
const settings = useSettingsStore()
const { show: showDiagnosticsNew, dismiss: dismissDiagnosticsNew } = useNewFeatureSeen(
  'settings.diagnostics',
  settings,
)
const tour = useTourStore()
const links = [
  ['user', 'settings.help.account', '/account'],
  ['refresh', 'settings.help.prices', '/crawl#crawl.section.start'],
  ['bell', 'settings.help.alerts', '/settings?s=notification'],
  ['download', 'settings.help.backups', '/settings?s=backup'],
] as const

const loading = ref(true)
const directory = ref('')
const showDirectory = ref(false)
const result = shallowRef<ReturnType<typeof readDiagnostics>>()
const summary = computed(() => result.value && diagnosticSummary(result.value, t))

async function refresh(reuseRecent = false) {
  loading.value = true
  showDirectory.value = false
  directory.value = ''
  try {
    const data = await systemApi.diagnostics({ reuseRecent })
    result.value = readDiagnostics(data)
    if (typeof data.identity?.data_dir === 'string') directory.value = data.identity.data_dir
  } catch {
    result.value = undefined
  } finally {
    loading.value = false
  }
}

function onRefreshClick() {
  dismissDiagnosticsNew()
  void refresh()
}

async function copySummary() {
  dismissDiagnosticsNew()
  if (!summary.value || loading.value) return
  try {
    await navigator.clipboard.writeText(summary.value.text)
    message.success(t('common.copied'))
  } catch {
    message.error(t('settings.help.copyFailed'))
  }
}

onMounted(() => refresh(true))
</script>

<template>
  <div class="help">
    <section class="card" data-section="settings.section.diagnostics" :aria-busy="loading">
      <div class="help-head">
        <div>
          <h2 class="section-title">
            {{ t('settings.section.diagnostics') }}
            <HlNewBadge
              v-if="showDiagnosticsNew"
              size="sm"
              :hint="t(newFeatureHintKey('settings.diagnostics'))"
              style="margin-left: 6px"
            />
          </h2>
          <div v-if="result?.time" class="section-desc" role="status">
            {{ t('settings.help.checked', { time: result.time }) }}
          </div>
        </div>
        <HlButton size="sm" :loading="loading" @click="onRefreshClick">
          <HlIcon v-if="!loading" name="refresh" />
          {{ t(loading ? 'common.loading' : result ? 'common.refresh' : 'common.retry') }}
        </HlButton>
      </div>
      <template v-if="result && summary">
        <dl class="help-fields">
          <div v-for="[name, value] in summary.fields" :key="name">
            <dt>{{ name }}</dt>
            <dd>{{ value }}</dd>
          </div>
        </dl>
        <RouterLink v-for="item in result.notices" :key="item.key" class="help-link" data-jump :to="item.to">
          <HlIcon name="info" />
          <span>{{ t(item.key) }}</span>
        </RouterLink>
        <div v-if="!result.notices.length" class="help-clear">
          <HlIcon name="check" /> {{ t('settings.help.clear') }}
        </div>
        <p class="section-desc">{{ t('settings.help.privacy') }}</p>
        <div class="help-actions">
          <HlButton size="sm" :disabled="loading" @click="copySummary">
            <HlIcon name="copy" /> {{ t('settings.help.copy') }}
          </HlButton>
          <HlButton v-if="directory" size="sm" :aria-expanded="showDirectory" @click="showDirectory = !showDirectory">
            {{ t(showDirectory ? 'settings.help.hideDirectory' : 'settings.help.showDirectory') }}
          </HlButton>
        </div>
        <code v-if="showDirectory" class="help-directory" dir="ltr">{{ directory }}</code>
      </template>
      <p v-else-if="!loading" class="help-error" role="alert">{{ t('settings.help.failed') }}</p>
    </section>

    <section class="card" data-section="settings.section.faq">
      <div class="help-head">
        <h2 class="section-title">{{ t('settings.section.faq') }}</h2>
        <HlButton size="sm" @click="tour.show()">
          <HlIcon name="play" /> {{ t('settings.tour.replay') }}
        </HlButton>
      </div>
      <div class="help-topics">
        <RouterLink v-for="[icon, key, to] in links" :key="key" :to="to" class="help-link" data-jump>
          <HlIcon :name="icon" />
          <span>{{ t(key) }}</span>
        </RouterLink>
      </div>
    </section>
  </div>
</template>

<style scoped>
.help { grid-template-columns: minmax(0, 1fr); overflow-wrap: anywhere; }
.help .card { padding: clamp(14px, 3vw, 22px); line-height: 1.55; }
.help-head { display: flex; align-items: center; flex-wrap: wrap; justify-content: space-between; gap: 8px; }
.help-head > div { min-width: 0; }
.help-head .section-title, .help-head .section-desc { margin: 0; }
.help-head .section-title { font-size: 17px; font-weight: 650; color: var(--text-primary); }
.help-fields {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(min(100%, 128px), 1fr));
  gap: 12px;
  margin: 16px 0;
  padding: 14px;
  background: linear-gradient(110deg, var(--accent-a15), var(--accent-a08));
  border: 1px solid var(--accent-a20);
  border-radius: var(--radius);
}
.help-fields dt { color: var(--text-muted); font-size: 12px; }
.help-fields dd { margin: 4px 0 0; font-size: 16px; font-weight: 650; color: var(--text-primary); }
.help-topics { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 304px), 1fr)); gap: 10px; margin-top: 16px; }
.help-topics .help-link { border-radius: var(--radius); padding: 14px; margin: 0; }
.help-topics .help-link :deep(svg) { box-sizing: content-box; padding: 9px; background: var(--accent-a10); border-radius: var(--radius); }
.help-link, .help-clear { display: flex; align-items: center; gap: 10px; }
.help-link { width: 100%; padding: 11px; margin-top: 6px; text-align: start; font-size: 14px; color: var(--text-primary); }
.help-link span { flex: 1; }
.help-link:hover, .help-link:focus-visible, .help-link :deep(svg) { color: var(--accent); }
.help-clear :deep(svg) { color: var(--success); }
.help-actions { display: flex; flex-wrap: wrap; gap: 8px; }
.help-directory { display: block; padding: 10px; background: var(--bg-base); border-radius: var(--radius-sm); margin-top: 8px; user-select: all; white-space: pre-wrap; }
.help p { margin-top: 14px; }
.help-error { color: var(--danger); }
</style>
