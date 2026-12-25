<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { crawlApi, LOGS_STREAM_URL, systemApi, type NasSummary } from '@/api/client'
import { errorText } from '@/lib/errorText'
import { useI18n } from '@/locales'
import { HlButton, HlIcon, HlSkeleton, message } from '@/components/ui'
import HistoryAutomatic from '@/components/business/HistoryAutomatic.vue'
import { useCrawlLabels } from '@/composables/useCrawlLabels'
import { useHistoryTasksStore } from '@/stores/historyTasks'

defineOptions({ name: 'MobileServiceStatusView' })

const { t } = useI18n()
const { kindLabel, statusLabel } = useCrawlLabels()
const history = useHistoryTasksStore()
const showAllHistory = ref(false)

const loading = ref(true)
const summary = ref<NasSummary | null>(null)
const actionBusy = ref<string | null>(null)
const logsOpen = ref(false)
const logLines = ref<string[]>([])
let logSource: EventSource | null = null

function formatBytes(bytes?: number): string {
  if (!bytes || bytes <= 0) return '0 MB'
  if (bytes >= 1024 * 1024 * 1024) return `${(bytes / (1024 * 1024 * 1024)).toFixed(1)} GB`
  return `${Math.max(1, Math.round(bytes / (1024 * 1024)))} MB`
}

const overallBadge = computed(() => {
  const st = summary.value?.status ?? 'healthy'
  if (st === 'error') return { cls: 'm-badge--danger', text: t('mobile.status.error') }
  if (st === 'warning') return { cls: 'm-badge--warning', text: t('mobile.status.warning') }
  return { cls: 'm-badge--success', text: t('mobile.status.healthy') }
})

async function loadSummary() {
  loading.value = true
  try {
    summary.value = await systemApi.nasSummary()
  } catch (err) {
    message.error(errorText(err))
  } finally {
    loading.value = false
  }
}

async function runAction(kind: 'refresh' | 'stop' | 'backup' | 'compact') {
  if (actionBusy.value) return
  actionBusy.value = kind
  try {
    if (kind === 'refresh') {
      await crawlApi.runAll()
      message.success(t('mobile.status.refreshStarted'))
    } else if (kind === 'stop') {
      await crawlApi.stop()
      message.success(t('mobile.status.stopSent'))
    } else if (kind === 'backup') {
      await systemApi.backupCreate('mobile')
      message.success(t('mobile.status.backupDone'))
    } else {
      await systemApi.compactDb()
      message.success(t('mobile.status.compactDone'))
    }
    await loadSummary()
  } catch (err) {
    message.error(errorText(err))
  } finally {
    actionBusy.value = null
  }
}

async function retryFailed() {
  await runAction('refresh')
}

async function toggleLogs() {
  logsOpen.value = !logsOpen.value
  if (logsOpen.value) {
    try {
      const snap = await systemApi.logs(80)
      logLines.value = snap.lines.slice(-80)
    } catch {
      /* ignore */
    }
    if (!logSource) {
      logSource = new EventSource(LOGS_STREAM_URL)
      logSource.onmessage = (e) => {
        logLines.value = [...logLines.value.slice(-99), String(e.data)]
      }
    }
  } else if (logSource) {
    logSource.close()
    logSource = null
  }
}

onMounted(() => void loadSummary())
onBeforeUnmount(() => {
  if (logSource) {
    logSource.close()
    logSource = null
  }
})
</script>

<template>
  <div class="m-page">
    <HlSkeleton v-if="loading && !summary" variant="card" :count="2" />

    <HlButton v-else-if="!summary" @click="loadSummary">{{ t('common.retry') }}</HlButton>
    <section class="m-card ms-sec">
      <h3 class="m-section-title">{{ t('crawl.section.historyTasks') }}</h3>
      <HistoryAutomatic />
      <span class="ms-act-row__time">{{ t('crawl.section.historyTasksDesc') }}</span>
      <span v-if="history.providerAvailable === false">{{ t('historyTasks.unavailableHelp') }}</span>
      <span v-else-if="!history.tasks.length && history.automatic !== null && !history.loadFailed">{{ t('crawl.section.historyTasksEmpty') }}</span>
      <div v-for="task in history.tasks.slice(0, showAllHistory ? 50 : 3)" :key="task.id" class="ms-act-row">
        <div class="ms-act-row__main">
          <span class="ms-act-row__kind">
            {{ t(task.automatic ? 'historyTasks.auto' : 'historyTasks.manual') }}
            <router-link data-jump v-if="task.appid" :to="{ path: `/game/${task.appid}`, query: { region: task.region } }">{{ task.appid }} {{ task.region }}</router-link>
            · {{ history.stateText(task) }}
          </span>
          <span v-if="history.reason(task)">{{ history.reason(task) }}</span>
          <span class="ms-act-row__time">{{ task.updatedAt }}</span>
        </div>
        <span class="m-badge m-badge--muted">{{ history.recordText(task) }}</span>
      </div>
      <HlButton v-if="history.tasks.length > 3" size="sm" variant="text" :aria-expanded="showAllHistory" @click="showAllHistory = !showAllHistory">
        {{ t(showAllHistory ? 'island.collapse' : 'historyTasks.recent') }}
      </HlButton>
    </section>
    <template v-if="summary">
      <section class="m-card ms-head">
        <div class="m-section-head">
          <h2 class="m-section-title">{{ t('mobile.status.title') }}</h2>
          <span class="m-badge" :class="overallBadge.cls">{{ overallBadge.text }}</span>
        </div>
        <div v-if="summary.signals.length > 0" class="ms-signals">
          <div v-for="sig in summary.signals" :key="sig.code" class="ms-signal">
            <span class="m-badge" :class="sig.severity === 'error' ? 'm-badge--danger' : 'm-badge--warning'">
              {{ sig.text }}
            </span>
          </div>
        </div>
      </section>

      <section class="ms-grid">
        <div class="m-card ms-tile">
          <span class="ms-tile__lbl">{{ t('mobile.status.db') }}</span>
          <strong class="ms-tile__val">
            {{ summary.database.ok ? t('mobile.status.dbOk', { size: formatBytes(summary.database.sizeBytes) }) : t('mobile.status.dbErr') }}
          </strong>
        </div>
        <div class="m-card ms-tile">
          <span class="ms-tile__lbl">{{ t('mobile.status.crawler') }}</span>
          <strong class="ms-tile__val">
            {{ summary.crawler.running ? t('mobile.status.crawlerRunning') : t('mobile.status.crawlerIdle') }}
          </strong>
        </div>
        <div class="m-card ms-tile">
          <span class="ms-tile__lbl">{{ t('mobile.status.notif') }}</span>
          <strong class="ms-tile__val">
            {{ summary.notifications.enabled ? t('mobile.status.notifOn') : t('mobile.status.notifOff') }}
          </strong>
        </div>
        <div class="m-card ms-tile">
          <span class="ms-tile__lbl">{{ t('mobile.status.storage') }}</span>
          <strong class="ms-tile__val">
            {{ summary.storage.freeBytes !== undefined ? t('mobile.status.storageFree', { free: formatBytes(summary.storage.freeBytes) }) : '—' }}
          </strong>
          <span class="ms-tile__sub">
            {{ t('mobile.status.storageDetail', { db: formatBytes(summary.database.sizeBytes), backups: formatBytes(summary.storage.backupBytes), count: summary.storage.backupCount }) }}
          </span>
        </div>
      </section>

      <section class="m-card ms-sec">
        <h3 class="m-section-title">{{ t('mobile.status.actions') }}</h3>
        <div class="ms-actions">
          <HlButton size="sm" variant="primary" :loading="actionBusy === 'refresh'" @click="runAction('refresh')">
            <HlIcon name="refresh" :size="14" />
            {{ t('mobile.status.refreshPrices') }}
          </HlButton>
          <HlButton v-if="summary.crawler.running" size="sm" variant="danger" :loading="actionBusy === 'stop'" @click="runAction('stop')">
            <HlIcon name="pause" :size="14" />
            {{ t('mobile.status.stopTask') }}
          </HlButton>
          <HlButton size="sm" :loading="actionBusy === 'backup'" @click="runAction('backup')">
            <HlIcon name="database" :size="14" />
            {{ t('mobile.status.createBackup') }}
          </HlButton>
          <HlButton size="sm" :loading="actionBusy === 'compact'" @click="runAction('compact')">
            {{ t('mobile.status.compactDb') }}
          </HlButton>
        </div>
      </section>

      <section v-if="summary.recentActivities.length > 0" class="m-card ms-sec">
        <h3 class="m-section-title">{{ t('mobile.status.activities') }}</h3>
        <div class="ms-acts">
          <div v-for="act in summary.recentActivities" :key="act.id" class="ms-act-row">
            <div class="ms-act-row__main">
              <span class="ms-act-row__kind">{{ kindLabel(act.kind) }}</span>
              <span class="ms-act-row__time">{{ act.at ? act.at.slice(0, 16).replace('T', ' ') : '—' }}</span>
            </div>
            <div class="ms-act-row__right">
              <span class="m-badge" :class="act.retryable ? 'm-badge--danger' : 'm-badge--muted'">{{ statusLabel(act.status) }}</span>
              <HlButton v-if="act.retryable" size="sm" variant="text" @click="retryFailed">
                {{ t('mobile.inbox.retryJob') }}
              </HlButton>
            </div>
          </div>
        </div>
      </section>

      <section class="m-card ms-sec">
        <div class="m-section-head">
          <h3 class="m-section-title">{{ t('mobile.status.logs') }}</h3>
          <HlButton size="sm" :aria-expanded="logsOpen" @click="toggleLogs">
            {{ logsOpen ? t('mobile.status.hideLogs') : t('mobile.status.showLogs') }}
          </HlButton>
        </div>
        <pre v-if="logsOpen" class="ms-logbox">{{ logLines.join('\n') }}</pre>
      </section>
    </template>
  </div>
</template>

<style scoped>
.ms-head,
.ms-sec {
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.ms-signals {
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.ms-signals .m-badge {
  white-space: normal;
  overflow-wrap: break-word;
  line-height: 1.4;
}

.ms-grid {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 8px;
}

.ms-tile {
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.ms-tile__lbl {
  font-size: 12px;
  color: var(--text-muted);
}

.ms-tile__val {
  font-size: 14px;
  font-weight: 700;
  color: var(--text-primary);
}

.ms-tile__sub {
  font-size: 11px;
  color: var(--text-muted);
}

.ms-actions {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
}

.ms-acts {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.ms-act-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 6px 0;
  border-bottom: 1px solid var(--line-1);
}

.ms-act-row__main {
  display: flex;
  flex-direction: column;
}

.ms-act-row__kind {
  font-size: 13px;
  font-weight: 600;
}

.ms-act-row__time {
  font-size: 11px;
  color: var(--text-muted);
}

.ms-act-row__right {
  display: flex;
  align-items: center;
  gap: 6px;
}

.ms-logbox {
  margin: 0;
  padding: 10px;
  max-height: 260px;
  overflow: auto;
  border-radius: var(--radius);
  background: var(--surface-card-2);
  color: var(--text-secondary);
  font-family: var(--font-mono);
  font-size: 11px;
  line-height: 1.5;
  white-space: pre-wrap;
  word-break: break-all;
}
</style>
