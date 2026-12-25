<script setup lang="ts">
import { ref, computed, watch, onMounted } from 'vue'
import { useRouter } from 'vue-router'
import { storeToRefs } from 'pinia'
import { HlButton, HlChip, HlEmpty, HlIcon, HlInput, HlSelect, HlTabs, message } from '@/components/ui'
import PosterWorkbench from '@/components/business/PosterWorkbench.vue'
import HtmlReportPanel from '@/components/business/HtmlReportPanel.vue'
import XlsxReportPanel from '@/components/business/XlsxReportPanel.vue'
import { systemApi, type ExportDirState } from '@/api/client'
import { usePageTabs } from '@/composables/usePageTabs'
import { useAccountStore } from '@/stores/account'
import { CDK_ACT_LIMIT, useCdkRedeemStore, type KeyStatus } from '@/stores/cdkRedeem'
import { useI18n, type MessageKey } from '@/locales'
import { errorText } from '@/lib/errorText'

const router = useRouter()
const { t } = useI18n()
const { activeTab: tab, tabItems: tabs } = usePageTabs('/toolbox')

/* ── 多账号切换（激活跟随当前账号；切号即换 Cookie + 配额重计）── */
const accountStore = useAccountStore()
const accountOptions = computed(() =>
  accountStore.accounts.map((a) => ({
    // computed 在渲染期求值，t() 这里取词条是响应式的（切语言即重算）
    label: t('toolbox.account.optionLabel', {
      name: a.persona_name || t('toolbox.account.noNickname'),
      code: a.friend_code,
    }),
    value: a.steam_id,
    icon: 'user',
  })),
)
const activeSteamId = computed(() => accountStore.active?.steam_id ?? '')

async function switchAccount(steamId: string) {
  if (steamId === activeSteamId.value) return
  try {
    await accountStore.setActive(steamId)
    // 切号即重计：会话增量作废，以后端该账号计数为新基数
    await cdk.resetSession()
    message.success(t('toolbox.account.switched'))
  } catch (e) {
    message.error(errorText(e))
  }
}
onMounted(() => {
  void accountStore.load()
})

/* ───────── CDK 批量激活（真实 Steam 激活端点，登录态 Cookie 通道）─────────
   状态与激活循环整体在 cdkRedeem store：批次可达数分钟，切页不中断，
   顶部状态胶囊任务位展示进度与完成汇总；本组件只承载面板渲染与瞬时 UI 态。 */
const cdk = useCdkRedeemStore()
const {
  keyArea,
  keyQueue,
  resultRows,
  batchNo,
  batchTotal,
  progressKey,
  progressCount,
  progressPct,
  ksOk,
  ksFail,
  ksOwn,
  running,
  quotaReady,
  quotaMsg,
  usedCount,
  nearLimit,
  history,
  historyTotal,
  historyLoading,
  historyLoadingMore,
  historyFilter,
  historySearch,
  okHistoryByCode,
} = storeToRefs(cdk)
const ACT_LIMIT = CDK_ACT_LIMIT

/** 结果行展开原文的索引（-1 = 全收起）。行数变化即收起：行按位置一一对应，
 *  删行/加行后索引会错位，指向别的码的原文会误导。 */
const rawOpenIdx = ref(-1)
const copied = ref(false)
/** 展开历史成功记录的失败行（绿角标点击切换） */
const okOpenIdx = ref(-1)
watch(
  () => resultRows.value.length,
  () => {
    rawOpenIdx.value = -1
    okOpenIdx.value = -1
  },
)

/* 历史筛选/搜索在 store（后端检索覆盖检索窗内全部库内记录）；搜索词防抖 */
watch(historyFilter, () => void cdk.loadHistory())
let historySearchTimer: number | undefined
watch(historySearch, () => {
  window.clearTimeout(historySearchTimer)
  historySearchTimer = window.setTimeout(() => void cdk.loadHistory(), 300)
})

watch(keyArea, () => cdk.renderKeyQueue())

onMounted(() => {
  cdk.renderKeyQueue()
  void cdk.loadQuota()
  void cdk.loadHistory()
})

/** 队列状态 → 词条 key（常量表存 key 不存译文：模块级常量只求值一次，会把语言冻住） */
const QUEUE_LABEL_KEY: Record<string, MessageKey> = {
  wait: 'toolbox.cdk.status.wait',
  doing: 'toolbox.cdk.status.doing',
  ok: 'toolbox.cdk.status.queueOk',
  own: 'toolbox.cdk.status.own',
  fail: 'toolbox.cdk.status.fail',
}

function queueLabel(s: KeyStatus): string {
  return t(QUEUE_LABEL_KEY[s])
}

/** 历史行状态 → 词条 key（复用结果徽章词；行数据只存值，句子在模板 t() 现取） */
const HISTORY_STATUS_KEY: Record<string, MessageKey> = {
  ok: 'toolbox.cdk.status.ok',
  own: 'toolbox.cdk.status.own',
  fail: 'toolbox.cdk.status.fail',
}

const startRedeem = () => cdk.startRedeem()
function resetRedeem() {
  cdk.resetRedeem()
  message.info(t('toolbox.cdk.resetDone'))
}

/** 历史行的账号显示：优先昵称，其次好友码；账号已解绑时回落 SteamID 保证可对账 */
function accountLabel(steamId: string): string {
  const acc = accountStore.accounts.find((a) => a.steam_id === steamId)
  return acc?.persona_name || acc?.friend_code || steamId
}

/* ── 激活历史筛选/搜索在 store，后端检索覆盖检索窗内全部库内记录 ── */

/** 点击复制激活码（历史表里的码一键复制，便于去 Steam/售后核销）。
   成功后按钮本体闪成功色：岛胶囊被常驻通知占位时不依赖它也有即时反馈 */
const copiedKeyId = ref<number | null>(null)
let copiedTimer: number | undefined
async function copyHistoryKey(row: { id: number; key: string }) {
  try {
    await navigator.clipboard.writeText(row.key)
    copiedKeyId.value = row.id
    window.clearTimeout(copiedTimer)
    copiedTimer = window.setTimeout(() => (copiedKeyId.value = null), 1200)
    message.success(t('toolbox.cdk.history.copied'))
  } catch {
    message.error(t('toolbox.copy.failedHint'))
  }
}

/** 本次激活有成功的码时显示「移除已成功」：一键从输入框清掉成功的，剩失败的切号重试 */
const hasSucceededRows = computed(() => resultRows.value.some((r) => r.status === 'ok'))

/** 复制所有 SubID + 版本名（一行一个） */
async function copyResults() {
  const lines = resultRows.value
    .filter((r) => r.subId && r.subId !== '0')
    .map((r) => `${r.subId} ${r.subName}`)
  if (!lines.length) {
    message.info(t('toolbox.cdk.noResults'))
    return
  }
  try {
    await navigator.clipboard.writeText(lines.join('\n'))
  } catch {
    message.error(t('toolbox.copy.failedHint'))
    return
  }
  copied.value = true
  message.success(t('toolbox.cdk.copiedCount', { n: lines.length }))
  window.setTimeout(() => (copied.value = false), 1500)
}

/* ───────── 分享导出存储目录（poster / html / xlsx 共用）───────── */
const dirState = ref<ExportDirState | null>(null)
const dirFailed = ref(false)
const editingDir = ref(false)
const dirInput = ref('')
const savingDir = ref(false)
const pickingDir = ref(false)
const dirVersion = ref(0)

async function loadExportDir() {
  try {
    dirState.value = await systemApi.exportDirGet()
    dirFailed.value = false
  } catch {
    dirFailed.value = true
  }
}

function startEditDir() {
  dirInput.value = dirState.value?.dir || ''
  editingDir.value = true
}

function cancelEditDir() {
  editingDir.value = false
}

async function openExportDir() {
  try {
    await systemApi.exportDirOpen()
    message.info(t('share.folderOpened'))
  } catch (e) {
    message.error(errorText(e))
  }
}

async function saveExportDir(target?: string) {
  const next = (target ?? dirInput.value).trim()
  if (!next) return
  savingDir.value = true
  try {
    const res = await systemApi.exportDirSet(next)
    dirState.value = res
    dirInput.value = res.dir
    editingDir.value = false
    dirVersion.value++
    message.success(t('share.exportDir.saved', { dir: res.dir }))
  } catch (e) {
    message.error(errorText(e))
  } finally {
    savingDir.value = false
  }
}

async function resetExportDir() {
  savingDir.value = true
  try {
    const res = await systemApi.exportDirSet('')
    dirState.value = res
    dirInput.value = res.dir
    editingDir.value = false
    dirVersion.value++
    message.success(t('share.exportDir.resetDone', { dir: res.dir }))
  } catch (e) {
    message.error(errorText(e))
  } finally {
    savingDir.value = false
  }
}

async function pickExportDir() {
  pickingDir.value = true
  try {
    const res = await systemApi.exportDirPick()
    if (!res.cancelled && res.dir) {
      dirInput.value = res.dir
      await saveExportDir(res.dir)
    }
  } catch (e) {
    message.error(errorText(e))
  } finally {
    pickingDir.value = false
  }
}

function goSettingsPage() {
  void router.push('/account')
}

onMounted(() => void loadExportDir())
</script>

<template>
  <section class="toolbox-page">
    <div v-if="tab !== 'cdk' && dirFailed" class="card export-dir-bar__main" role="alert">
      {{ t('share.dirFailed') }}
      <HlButton variant="text" size="sm" @click="loadExportDir">{{ t('common.retry') }}</HlButton>
    </div>
    <div v-if="tab !== 'cdk' && dirState?.dir" class="card export-dir-bar">
      <div class="export-dir-bar__main">
        <div class="export-dir-bar__meta">
          <span class="export-dir-bar__title">{{ t('share.exportDir.title') }}</span>
          <span class="tag" :class="dirState.isCustom ? 'tag--accent' : ''">
            {{ t(dirState.isCustom ? 'share.exportDir.badgeCustom' : 'share.exportDir.badgeDefault') }}
          </span>
          <code class="export-dir-bar__path" :title="dirState.dir">{{ dirState.dir }}</code>
        </div>
        <div class="export-dir-bar__actions">
          <HlButton v-if="dirState.canOpen" art="outline" size="sm" @click="openExportDir">
            {{ t('share.exportDir.open') }}
          </HlButton>
          <HlButton v-if="!editingDir" variant="text" size="sm" @click="startEditDir">
            {{ t('share.exportDir.change') }}
          </HlButton>
        </div>
      </div>

      <p class="export-dir-bar__hint">{{ t('share.exportDir.hint') }}</p>

      <div v-if="editingDir" class="export-dir-bar__editor">
        <HlInput
          v-model="dirInput"
          type="text"
          class="export-dir-bar__input"
          :placeholder="t('share.exportDir.placeholder')"
          :disabled="savingDir || pickingDir"
          @keydown.enter="saveExportDir()"
        />
        <HlButton v-if="dirState.canPick" art="outline" size="sm" :disabled="savingDir || pickingDir" :loading="pickingDir" @click="pickExportDir">
          {{ pickingDir ? t('share.exportDir.picking') : t('share.exportDir.pick') }}
        </HlButton>
        <HlButton art="outline" tone="blue" size="sm" :disabled="savingDir || pickingDir || !dirInput.trim()" :loading="savingDir" @click="saveExportDir()">
          {{ savingDir ? t('share.exportDir.saving') : t('share.exportDir.save') }}
        </HlButton>
        <HlButton v-if="dirState.isCustom" variant="text" size="sm" :disabled="savingDir || pickingDir" @click="resetExportDir">
          {{ t('share.exportDir.reset') }}
        </HlButton>
        <HlButton variant="text" size="sm" :disabled="savingDir || pickingDir" @click="cancelEditDir">
          {{ t('share.exportDir.cancel') }}
        </HlButton>
      </div>
    </div>

    <HlTabs v-model="tab" :tabs="tabs">
      <div v-if="tab === 'cdk'" class="fx-module" style="margin-bottom: 0" data-section="toolbox.section.cdk">
      <div class="fx-module__head">
        <div class="fx-module__icon">
          <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><path d="M21 2l-2 2m-7.6 7.6a5 5 0 0 1-7.07 7.07 5 5 0 0 1 7.07-7.07zm0 0L15.5 7.5m0 0l3 3L22 7l-3-3m-3.5 3.5L19 4"/></svg>
        </div>
        <div>
          <div class="fx-module__title">{{ t('toolbox.section.cdk') }}</div>
          <div class="fx-module__sub">{{ t('toolbox.cdk.subtitle') }}</div>
        </div>
        <!-- 账号切换：激活/免费领取跟随当前账号，切号即换 Cookie + 配额重计；
             激活进行中锁死（中途换 Cookie 会把同一批请求打到另一个账号上） -->
        <HlSelect
          v-if="accountOptions.length"
          :model-value="activeSteamId"
          :options="accountOptions"
          :disabled="running"
          style="margin-left: auto; min-width: 210px"
          @update:model-value="typeof $event === 'string' && switchAccount($event)"
        />
        <span v-else-if="quotaMsg" class="cdk-batch-indicator is-waiting" style="margin-left: auto">{{ quotaMsg }}</span>
      </div>
      <!-- 未绑 Cookie 引导 -->
      <div v-if="!quotaReady" class="bill-empty" style="margin-bottom: 10px">
        <div style="font-size: 12.5px; color: var(--text-secondary)">{{ t('toolbox.cdk.needCookie.title') }}</div>
        <div style="font-size: 11px; color: var(--text-dim); margin-top: 3px">
          {{ t('toolbox.cdk.needCookie.hint') }}
        </div>
        <HlButton size="sm" variant="primary" style="margin-top: 8px" @click="goSettingsPage">{{ t('toolbox.cdk.needCookie.action') }}</HlButton>
      </div>
      <div class="cdk-split">
        <!-- 左栏：激活码 -->
        <div class="cdk-left">
          <div class="cdk-section-title">{{ t('toolbox.cdk.input.title') }}</div>
          <textarea v-model="keyArea" class="key-area" spellcheck="false" style="min-height: 120px" :placeholder="t('toolbox.cdk.input.placeholder')"></textarea>
          <div class="key-toolbar">
            <HlButton art="outline" tone="green" size="sm" :disabled="running" :loading="running" @click="startRedeem">
              <HlIcon v-if="!running" name="play" />
              {{ t('toolbox.cdk.start') }}
            </HlButton>
            <HlButton art="outline" tone="dark" size="sm" :disabled="running" @click="resetRedeem">{{ t('toolbox.cdk.reset') }}</HlButton>
            <HlButton
              v-if="hasSucceededRows"
              variant="text"
              size="sm"
              :disabled="running"
              :title="t('toolbox.cdk.removeOk.title')"
              @click="cdk.removeSucceededKeys()"
            >{{ t('toolbox.cdk.removeOk') }}</HlButton>
            <span class="cdk-batch-indicator" style="margin-left: auto">{{ t('toolbox.cdk.batch.label', { current: batchNo, total: batchTotal }) }}</span>
          </div>
          <div class="key-progress"><i :style="{ width: progressPct + '%' }"></i></div>
          <div style="font-size: 11px; color: var(--text-muted); display: flex; justify-content: space-between">
            <span>{{ t(progressKey) }}</span><span class="mono">{{ progressCount }}</span>
          </div>
          <div class="cdk-limit-bar">
            <svg class="cdk-limit-icon" viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="2"><circle cx="12" cy="12" r="10"/><line x1="12" y1="8" x2="12" y2="12"/><line x1="12" y1="16" x2="12.01" y2="16"/></svg>
            <span class="cdk-limit-text">{{ t('toolbox.cdk.limit.hint') }}</span>
            <span class="cdk-limit-count" :class="{ 'near-limit': nearLimit }">{{ t('toolbox.cdk.limit.used', { used: usedCount, total: ACT_LIMIT }) }}</span>
          </div>
          <div class="cdk-section-title" style="margin-top: 4px">{{ t('toolbox.cdk.queue.title') }}</div>
          <div class="key-queue">
            <div v-for="(row, i) in keyQueue" :key="i" class="key-row">
              <span class="key-row__idx">{{ i + 1 }}</span>
              <span class="key-row__code">{{ row.code }}</span>
              <span class="key-st" :class="'key-st--' + row.status">{{ queueLabel(row.status) }}</span>
            </div>
            <div v-if="keyQueue.length === 0" class="cdk-sub-empty" style="padding: 14px; text-align: center">
              {{ t('toolbox.cdk.queue.empty') }}
            </div>
          </div>
        </div>
        <!-- 右栏：激活结果 -->
        <div class="cdk-right">
          <div class="cdk-result-head">
            <div class="cdk-section-title" style="margin-bottom: 0">{{ t('toolbox.cdk.result.title') }}</div>
            <button
              type="button"
              class="cdk-copy-btn"
              :class="{ copied }"
              :aria-label="t('toolbox.cdk.result.copyTitle')"
              :title="t('toolbox.cdk.result.copyTitle')"
              @click="copyResults"
            >
              <svg viewBox="0 0 24 24" width="15" height="15" fill="none" stroke="currentColor" stroke-width="2"><rect x="9" y="9" width="13" height="13" rx="2" ry="2"/><path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1"/></svg>
            </button>
          </div>
          <div class="key-summary" style="margin-bottom: 0">
            <div class="key-cell"><div class="key-cell__n" style="color: var(--success)">{{ ksOk }}</div><div class="key-cell__t">{{ t('toolbox.cdk.status.ok') }}</div></div>
            <div class="key-cell"><div class="key-cell__n" style="color: var(--danger)">{{ ksFail }}</div><div class="key-cell__t">{{ t('toolbox.cdk.summary.fail') }}</div></div>
            <div class="key-cell"><div class="key-cell__n" style="color: var(--warning)">{{ ksOwn }}</div><div class="key-cell__t">{{ t('toolbox.cdk.summary.own') }}</div></div>
          </div>
          <div class="cdk-result-scroll">
            <table class="cdk-result-table">
              <thead>
                <tr><th class="cdk-col-idx">{{ t('toolbox.cdk.result.col.index') }}</th><th>CDK</th><th class="cdk-col-result">{{ t('toolbox.cdk.result.col.result') }}</th><th>{{ t('toolbox.cdk.result.col.detail') }}</th><th class="cdk-col-sub">SubID</th><th>{{ t('toolbox.cdk.result.col.game') }}</th></tr>
              </thead>
              <tbody>
                <template v-for="(r, i) in resultRows" :key="i">
                  <tr
                    :class="r.status === 'wait' ? 'is-wait' : r.status === 'doing' ? 'is-doing' : 'is-done ' + 'is-' + r.status"
                  >
                    <td class="cdk-col-idx"><span class="cdk-idx">{{ i + 1 }}</span></td>
                    <td class="cdk-col-code">
                      <span class="cdk-code-line">
                        <span>{{ r.code }}</span>
                        <!-- 绿色感叹号角标：此码本次失败但库内有成功历史（如已在别的账号入库），点开看记录 -->
                        <button
                          v-if="r.status === 'fail' && okHistoryByCode[r.code]?.length"
                          type="button"
                          class="cdk-ok-badge"
                          :class="{ 'is-open': okOpenIdx === i }"
                          :title="t('toolbox.cdk.okBadge.title')"
                          @click="okOpenIdx = okOpenIdx === i ? -1 : i"
                        ><HlIcon name="warning" :size="12" /></button>
                      </span>
                    </td>
                    <td class="cdk-col-result">
                      <span class="cdk-result-cell">
                        <!-- 三态徽章：图标 + 语义色，区别于原脚本的纯文本红绿字 -->
                        <span v-if="r.status === 'ok'" class="cdk-badge cdk-badge--ok">
                          <HlIcon name="check-circle" :size="13" />{{ t('toolbox.cdk.status.ok') }}
                        </span>
                        <span v-else-if="r.status === 'own'" class="cdk-badge cdk-badge--own">
                          <HlIcon name="info" :size="13" />{{ t('toolbox.cdk.status.own') }}
                        </span>
                        <span v-else-if="r.status === 'fail'" class="cdk-badge cdk-badge--fail">
                          <HlIcon name="x-circle" :size="13" />{{ t('toolbox.cdk.status.fail') }}
                        </span>
                        <span v-else-if="r.status === 'doing'" class="cdk-badge cdk-badge--doing">
                          <span class="cdk-badge__pulse" />{{ t('toolbox.cdk.status.doing') }}
                        </span>
                        <span v-else class="cdk-badge cdk-badge--wait">{{ t('toolbox.cdk.status.wait') }}</span>
                        <!-- 原文按钮：仅已完成 + 有回执时出现（图标按钮，title 提示） -->
                        <button
                          v-if="r.raw && (r.status === 'ok' || r.status === 'own' || r.status === 'fail')"
                          type="button"
                          class="cdk-raw-toggle"
                          :class="{ 'is-open': rawOpenIdx === i }"
                          :title="t(rawOpenIdx === i ? 'toolbox.cdk.raw.collapse' : 'toolbox.cdk.raw.expand')"
                          @click="rawOpenIdx = rawOpenIdx === i ? -1 : i"
                        ><HlIcon name="code" :size="12" /></button>
                      </span>
                    </td>
                    <td class="cdk-detail-cell">
                      <!-- 徽章已表达结果语义，详情列只放增量信息：失败原因 / 原文展开 -->
                      <template v-if="r.status === 'doing'">—</template>
                      <span v-else-if="r.status === 'fail' && r.detail" :class="'cdk-detail cdk-detail--fail'">{{ r.detail }}</span>
                      <span v-else class="cdk-sub-empty">—</span>
                      <pre v-if="rawOpenIdx === i && r.raw" class="cdk-raw">{{ r.raw }}</pre>
                      <!-- 历史成功记录：激活账号 / 激活时间 / 激活内容 -->
                      <div v-if="okOpenIdx === i && okHistoryByCode[r.code]?.length" class="cdk-ok-records">
                        <div class="cdk-ok-records__head">{{ t('toolbox.cdk.okBadge.records') }}</div>
                        <div v-for="rec in okHistoryByCode[r.code]" :key="rec.id" class="cdk-ok-records__row">
                          <span class="cdk-ok-records__acct">{{ accountLabel(rec.steamId) }}</span>
                          <span class="cdk-ok-records__time">{{ rec.createdAt }}</span>
                          <span class="cdk-ok-records__item">{{ rec.subName || '—' }}</span>
                        </div>
                      </div>
                    </td>
                    <td class="cdk-col-sub">
                      <a data-jump v-if="r.subId && r.subId !== '0'" class="cdk-sub-id" :href="`https://steamdb.info/sub/${r.subId}/`" target="_blank" rel="noopener noreferrer">{{ r.subId }}</a>
                      <span v-else class="cdk-sub-empty">—</span>
                    </td>
                    <td>
                      <span v-if="r.subName">{{ r.subName }}</span>
                      <span v-else class="cdk-sub-empty">—</span>
                    </td>
                  </tr>
                </template>
              </tbody>
            </table>
          </div>
        </div>
      </div>

      <!-- 激活历史（后端账本检索投影，跨会话留存；筛选/搜索覆盖检索窗内全部库内记录） -->
      <div class="cdk-history">
        <div class="cdk-result-head" style="margin-top: 16px">
          <div class="cdk-section-title" style="margin-bottom: 0">{{ t('toolbox.cdk.history.title') }}</div>
          <span v-if="historyTotal > 0" class="cdk-batch-indicator">{{ t('toolbox.cdk.history.count', { n: historyTotal }) }}</span>
        </div>
        <!-- 结果筛选 + 搜索：后端检索，覆盖检索窗内全部库内记录 -->
        <div class="cdk-history-tools">
          <div class="bill-chips" style="margin-bottom: 0">
            <HlChip :on="historyFilter === ''" @click="historyFilter = ''">{{ t('common.all') }}</HlChip>
            <HlChip :on="historyFilter === 'ok'" @click="historyFilter = 'ok'">{{ t('toolbox.cdk.status.ok') }}</HlChip>
            <HlChip :on="historyFilter === 'own'" @click="historyFilter = 'own'">{{ t('toolbox.cdk.summary.own') }}</HlChip>
            <HlChip :on="historyFilter === 'fail'" @click="historyFilter = 'fail'">{{ t('toolbox.cdk.summary.fail') }}</HlChip>
          </div>
          <input
            v-model="historySearch"
            :placeholder="t('toolbox.cdk.history.search')"
            class="cdk-history-search"
          />
        </div>
        <div v-if="historyLoading" class="fx-empty-mini" style="margin-top: 8px">{{ t('toolbox.cdk.history.loading') }}</div>
        <HlEmpty v-else-if="history.length === 0 && (historyFilter || historySearch.trim())" size="sm" icon="🔍" :text="t('toolbox.cdk.history.emptyFiltered')" />
        <HlEmpty v-else-if="history.length === 0" size="sm" icon="" :text="t('toolbox.cdk.history.empty')" />
        <template v-else>
          <div class="cdk-history-scroll">
            <table class="bill-tbl">
              <thead>
                <tr>
                  <th style="width: 150px">{{ t('toolbox.cdk.history.col.time') }}</th>
                  <th style="width: 92px">{{ t('toolbox.cdk.history.col.result') }}</th>
                  <th style="width: 200px">{{ t('toolbox.cdk.history.col.key') }}</th>
                  <th>{{ t('toolbox.cdk.history.col.item') }}</th>
                  <th style="width: 110px">{{ t('toolbox.cdk.history.col.account') }}</th>
                  <th>{{ t('toolbox.cdk.history.col.detail') }}</th>
                </tr>
              </thead>
              <tbody>
                <tr v-for="row in history" :key="row.id">
                  <td class="mono" style="color: var(--text-dim); white-space: nowrap">{{ row.createdAt }}</td>
                  <td>
                    <span class="cdk-badge" :class="'cdk-badge--' + row.status">{{ t(HISTORY_STATUS_KEY[row.status] ?? 'toolbox.cdk.status.fail') }}</span>
                  </td>
                  <!-- 激活码独立成列且点击即复制：失败记录（锁区/无效码等没有版本名）靠它认领是哪个码 -->
                  <td class="cdk-history__keycell">
                    <button
                      v-if="row.key"
                      type="button"
                      class="cdk-history__key"
                      :class="{ 'is-copied': copiedKeyId === row.id }"
                      :title="t('toolbox.cdk.history.copy.title')"
                      @click="copyHistoryKey(row)"
                    >{{ row.key }}</button>
                    <span v-else class="cdk-sub-empty">—</span>
                  </td>
                  <td class="cdk-history__item">
                    <span v-if="row.subName">{{ row.subName }}</span>
                    <span v-else-if="row.kind === 'free'" class="cdk-sub-empty">{{ t('toolbox.cdk.history.freeItem', { subid: row.subId }) }}</span>
                    <span v-else class="cdk-sub-empty">—</span>
                  </td>
                  <!-- 哪个账号激活的：昵称优先，账号已解绑回落 SteamID（悬停看全号） -->
                  <td class="cdk-history__acct" :title="row.steamId">
                    <span v-if="row.steamId">{{ accountLabel(row.steamId) }}</span>
                    <span v-else class="cdk-sub-empty">—</span>
                  </td>
                  <td class="cdk-history__detail" :class="{ 'cdk-detail--fail': row.status === 'fail' }">{{ row.detail || '—' }}</td>
                </tr>
              </tbody>
            </table>
          </div>
          <div v-if="historyTotal > history.length" style="text-align: center; padding: 7px 0 0">
            <HlButton variant="text" size="sm" :loading="historyLoadingMore" @click="cdk.loadMoreHistory()">{{ t('toolbox.cdk.history.loadMore') }}</HlButton>
          </div>
        </template>
      </div>
    </div>

      <PosterWorkbench v-if="tab === 'poster'" />
      <HtmlReportPanel v-if="tab === 'html'" :dir-version="dirVersion" />
      <XlsxReportPanel v-if="tab === 'xlsx'" :dir-version="dirVersion" />
    </HlTabs>
  </section>
</template>

<style scoped>
.export-dir-bar {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 12px 14px;
}
.export-dir-bar__main {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
}
.export-dir-bar__meta {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  min-width: 0;
  flex: 1;
}
.export-dir-bar__title {
  font-size: 13px;
  font-weight: 600;
  color: var(--text-primary);
  flex-shrink: 0;
}
.export-dir-bar__path {
  font-size: 12px;
  color: var(--text-secondary);
  background: var(--surface-panel);
  border: 1px solid var(--row-border);
  border-radius: var(--radius-sm);
  padding: 2px 8px;
  max-width: 100%;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.export-dir-bar__actions {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  flex-shrink: 0;
}
.export-dir-bar__hint {
  margin: 0;
  font-size: 12px;
  color: var(--text-muted);
}
.export-dir-bar__editor {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  padding-top: 8px;
  border-top: 1px solid var(--row-border);
}
.export-dir-bar__input {
  flex: 1;
  min-width: 240px;
}

.toolbox-page {
  max-width: 1100px;
  margin: 0 auto;
  display: flex;
  flex-direction: column;
  gap: 16px;
}

/* 账单/激活的诚实空态引导 */
.bill-empty {
  text-align: center;
  padding: 22px 16px;
  border: 1px dashed var(--border-soft);
  border-radius: var(--radius);
  background: var(--surface-inset);
}

.unit {
  font-size: 12px;
  color: var(--text-dim);
}
</style>

<style scoped>
/* 未来模块容器 */
.fx-module {
  background: var(--bg-card);
  border: 1px solid var(--line-1);
  border-radius: var(--radius-lg);
  padding: 18px;
  margin-bottom: 18px;
  box-shadow: var(--shadow-sm);
}
.fx-module__head {
  display: flex;
  align-items: center;
  gap: 10px;
  margin-bottom: 4px;
  flex-wrap: wrap;
}
.fx-module__icon {
  width: 34px;
  height: 34px;
  border-radius: var(--radius);
  display: grid;
  place-items: center;
  background: var(--accent-a15);
  color: var(--accent);
  flex-shrink: 0;
}
.fx-module__icon svg { width: 19px; height: 19px; }
.fx-module__title { font-size: 15px; font-weight: 700; color: var(--text-primary); }
.fx-module__sub { font-size: 12px; color: var(--text-muted); margin: 2px 0 14px 44px; }
.fx-grid { display: grid; grid-template-columns: repeat(2, 1fr); gap: 14px; }
.fx-grid--4 { display: grid; grid-template-columns: repeat(4, 1fr); gap: 10px; }
@media (max-width: 1100px) { .fx-grid, .fx-grid--4 { grid-template-columns: 1fr; } }
.fx-sub { font-size: 12px; font-weight: 600; color: var(--text-secondary); margin: 14px 0 8px; display: flex; align-items: center; gap: 7px; }
.fx-sub::before { content: ''; width: 3px; height: 12px; border-radius: 2px; background: var(--accent-fill); }

/* KPI 卡本体走 components/ui/HlStat.vue（原 .fx-mini-stat 六行定义删除——它是
   同一个类名在全仓库的第三份副本，三份里两份左对齐一份居中）。 */

/* 消费账单 */
/* `.bill-chip` 三行曾在这里（本仓库该类的**第三份**副本；另两份在 tabs-shared.css 与
   FamLicense 侧。三份里这一份还漏了 `font-family: inherit`，于是同一个 chip 在
   toolbox 与 family 下字体不同）。chip 本体已统一到 components/ui/HlChip.vue，
   此处只留布局。 */
.bill-chips { display: flex; gap: 7px; flex-wrap: wrap; margin-bottom: 12px; }
.bill-tbl { width: 100%; border-collapse: collapse; font-size: 12.5px; }
.bill-tbl th { text-align: left; font-weight: 600; color: var(--text-muted); font-size: 11px; padding: 7px 9px; border-bottom: 1px solid var(--line-2); }
.bill-tbl td { padding: 9px; border-bottom: 1px solid var(--row-border); color: var(--text-secondary); }
.bill-tbl tbody tr:hover { background: var(--hover-soft); }
.bill-amt { font-family: var(--font-mono); font-weight: 600; text-align: right; white-space: nowrap; }
.bill-amt--out { color: var(--danger); }
.bill-amt--in { color: var(--rate-good); }
.bill-type { font-size: 11px; padding: 2px 8px; border-radius: 999px; background: var(--accent-a15); color: var(--accent); white-space: nowrap; }
.bill-type--refund { background: var(--success-a15); color: var(--success); }
.bill-type--wallet { background: color-mix(in srgb, var(--warning) 16%, transparent); color: var(--warning); }
.bill-type--market { background: var(--surface-chip-2); color: var(--text-secondary); }
.bill-type--gift { background: color-mix(in srgb, #ec4899 15%, transparent); color: #ec4899; }
/* 「查看全部」尾链：独立页入口，摘要模块不承载全量 */
.bill-more { margin-top: 9px; }
/* 摘要长名省略：单行截断 + 悬停气泡全文（td 作 tooltip 定位锚点） */
.bill-item { max-width: 240px; }
.bill-item .hl-tip-host { display: block; }
.bill-item__text { display: block; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }

.mini-bars { display: flex; align-items: flex-end; gap: 7px; height: 110px; padding-top: 8px; }
.mini-bars__col { flex: 1; display: flex; flex-direction: column; align-items: center; gap: 5px; height: 100%; justify-content: flex-end; }
.mini-bars__bar { width: 100%; max-width: 26px; border-radius: 4px 4px 0 0; background: linear-gradient(180deg, var(--accent-fill), var(--accent)); transition: height 0.8s var(--ease-out); position: relative; }
.mini-bars__bar:hover { filter: brightness(1.12); }
.mini-bars__bar--peak { background: linear-gradient(180deg, var(--warning), color-mix(in srgb, var(--warning) 70%, var(--accent))); }
.mini-bars__lbl { font-size: 10px; color: var(--text-dim); font-family: var(--font-mono); }

.ratio-row { display: flex; align-items: center; gap: 9px; margin-bottom: 9px; font-size: 12px; }
.ratio-row__name { width: 64px; color: var(--text-secondary); flex-shrink: 0; }
.ratio-row__track { flex: 1; height: 8px; border-radius: 999px; background: var(--surface-track); overflow: hidden; }
.ratio-row__fill { height: 100%; border-radius: 999px; transition: width 0.9s var(--ease-out); }
.ratio-row__val { width: 52px; text-align: right; font-family: var(--font-mono); color: var(--text-muted); font-size: 11px; flex-shrink: 0; }

/* CDK 批量激活 */
.key-area { width: 100%; min-height: 96px; resize: vertical; background: var(--input-bg); border: 1px solid var(--border-soft); border-radius: var(--radius); padding: 10px 12px; font-family: var(--font-mono); font-size: 12px; color: var(--text-primary); line-height: 1.7; transition: var(--transition); }
.key-area:focus { outline: none; border-color: var(--accent); box-shadow: 0 0 0 3px var(--accent-a15); }
.key-toolbar { display: flex; align-items: center; gap: 9px; margin: 11px 0; flex-wrap: wrap; }
.key-queue { max-height: 230px; overflow: auto; border: 1px solid var(--line-1); border-radius: var(--radius); background: var(--surface-inset); }
.key-row { display: flex; align-items: center; gap: 9px; padding: 7px 11px; font-size: 12px; border-bottom: 1px solid var(--row-border); font-family: var(--font-mono); }
.key-row:last-child { border-bottom: none; }
.key-row__idx { color: var(--text-dim); font-size: 10.5px; min-width: 16px; text-align: right; flex-shrink: 0; }
.key-row__code { color: var(--text-secondary); letter-spacing: 0.4px; }
.key-st { font-size: 11px; padding: 2px 9px; border-radius: 999px; white-space: nowrap; display: inline-flex; align-items: center; gap: 4px; font-family: var(--font-sans); }
.key-st::before { content: ''; width: 6px; height: 6px; border-radius: 50%; background: currentColor; }
.key-st--wait { background: var(--surface-chip-2); color: var(--text-dim); }
.key-st--doing { background: var(--accent-a15); color: var(--accent); }
.key-st--ok { background: var(--success-a15); color: var(--success); }
.key-st--fail { background: var(--danger-a15); color: var(--danger); }
.key-st--own { background: color-mix(in srgb, var(--warning) 18%, transparent); color: var(--warning); }
.key-progress { height: 8px; border-radius: 999px; background: var(--surface-track); overflow: hidden; margin: 10px 0 6px; }
.key-progress i { display: block; height: 100%; border-radius: 999px; background: linear-gradient(90deg, var(--accent), var(--accent-fill)); transition: width 0.4s linear; width: 0; }
.key-summary { display: grid; grid-template-columns: repeat(3, 1fr); gap: 8px; margin-top: 11px; }
.key-cell { border-radius: var(--radius); padding: 8px 10px; background: var(--surface-inset); border: 1px solid var(--line-1); text-align: center; }
.key-cell__n { font-size: 17px; font-weight: 700; font-family: var(--font-mono); }
.key-cell__t { font-size: 10.5px; color: var(--text-muted); margin-top: 2px; }

/* ── CDK 批量激活（框架 cdk-split 标准布局）── */
.cdk-split { display: grid; grid-template-columns: 38% 1fr; gap: 14px; }
.cdk-left { display: flex; flex-direction: column; gap: 8px; min-width: 0; }
.cdk-right { display: flex; flex-direction: column; gap: 8px; min-width: 0; }
.cdk-limit-bar {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 6px 10px;
  background: var(--surface-chip-2);
  border: 1px solid var(--line-1);
  border-radius: 6px;
  font-size: 10.5px;
}
.cdk-limit-bar .cdk-limit-icon { color: var(--warning); flex-shrink: 0; }
.cdk-limit-bar .cdk-limit-text { color: var(--text-secondary); flex: 1; }
.cdk-limit-bar .cdk-limit-count { font-family: var(--font-mono); font-weight: 700; color: var(--text-primary); }
.cdk-result-head { display: flex; align-items: center; justify-content: space-between; margin-bottom: 4px; }
.cdk-copy-btn {
  width: 30px;
  height: 30px;
  border-radius: 6px;
  border: 1px solid var(--border-soft);
  background: var(--surface-chip);
  color: var(--text-secondary);
  cursor: pointer;
  display: grid;
  place-items: center;
  transition: var(--transition);
  flex-shrink: 0;
  font-size: 13px;
}
.cdk-copy-btn:hover { border-color: var(--accent); color: var(--accent); background: var(--accent-a10); }
.cdk-copy-btn.copied { border-color: var(--success); color: var(--success); background: var(--success-a15); }
.cdk-result-scroll { max-height: 320px; overflow-y: auto; border: 1px solid var(--line-1); border-radius: 6px; }

/* 激活历史（账本投影）：复用结果表徽章色，行高收紧；表头冻结不随滚动 */
.cdk-history-scroll { max-height: 260px; overflow-y: auto; border: 1px solid var(--line-1); border-radius: 6px; margin-top: 8px; }
.cdk-history-scroll .bill-tbl th { position: sticky; top: 0; background: var(--bg-card); }
.cdk-history-tools { display: flex; align-items: center; gap: 10px; flex-wrap: wrap; margin-top: 8px; }
.cdk-history-search {
  width: 240px;
  height: 30px;
  background: var(--input-bg, var(--surface-inset));
  border: 1px solid var(--border-soft);
  border-radius: 6px;
  padding: 0 10px;
  font-size: 11.5px;
  color: var(--text-primary);
  font-family: inherit;
}
.cdk-history-search:focus { outline: none; border-color: var(--accent-a40); }
.cdk-history__keycell { max-width: 200px; }
.cdk-history__keycell span { display: block; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.cdk-history__key {
  display: block;
  width: 100%;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  background: none;
  border: none;
  padding: 0;
  font-family: var(--font-mono);
  font-size: 11px;
  letter-spacing: 0.3px;
  color: var(--text-secondary);
  text-align: left;
  cursor: pointer;
}
.cdk-history__key:hover { color: var(--accent); text-decoration: underline; }
.cdk-history__key.is-copied { color: var(--success); }
.cdk-history__item { max-width: 220px; }
.cdk-history__acct { max-width: 110px; }
.cdk-history__acct span { display: block; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.cdk-history__item span { display: block; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.cdk-history__key { font-family: var(--font-mono); font-size: 11px; letter-spacing: 0.3px; color: var(--text-secondary); }
.cdk-history__detail { font-size: 11px; color: var(--text-secondary); }

/* ── 结果三态徽章（个性化设计：胶囊 + 图标 + 左侧色条，非原脚本纯文本红绿字）── */
.cdk-badge {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  padding: 3px 10px 3px 8px;
  border-radius: 6px;
  font-size: 11.5px;
  font-weight: 600;
  line-height: 1.4;
  white-space: nowrap;
  border: 1px solid transparent;
}
.cdk-badge--ok {
  color: var(--success);
  background: var(--success-a15);
  border-color: color-mix(in srgb, var(--success) 32%, transparent);
  box-shadow: inset 2px 0 0 var(--success);
}
.cdk-badge--own {
  color: var(--warning);
  background: color-mix(in srgb, var(--warning) 14%, transparent);
  border-color: color-mix(in srgb, var(--warning) 32%, transparent);
  box-shadow: inset 2px 0 0 var(--warning);
}
.cdk-badge--fail {
  color: var(--danger);
  background: var(--danger-a15);
  border-color: color-mix(in srgb, var(--danger) 32%, transparent);
  box-shadow: inset 2px 0 0 var(--danger);
}
.cdk-badge--doing {
  color: var(--accent);
  background: var(--accent-a15);
  border-color: color-mix(in srgb, var(--accent) 30%, transparent);
  box-shadow: inset 2px 0 0 var(--accent);
}
.cdk-badge--wait { color: var(--text-dim); background: var(--surface-chip-2); }
.cdk-badge__pulse {
  width: 7px;
  height: 7px;
  border-radius: 50%;
  background: currentColor;
  animation: cdk-pulse 1s ease-in-out infinite;
}
@keyframes cdk-pulse {
  0%, 100% { opacity: 1; transform: scale(1); }
  50% { opacity: 0.35; transform: scale(0.7); }
}

/* 结果行左缘按状态着色（视觉分组，一眼扫出成功/失败） */
.cdk-result-table tbody tr.is-ok td:first-child { box-shadow: inset 2px 0 0 var(--success); }
.cdk-result-table tbody tr.is-own td:first-child { box-shadow: inset 2px 0 0 var(--warning); }
.cdk-result-table tbody tr.is-fail td:first-child { box-shadow: inset 2px 0 0 var(--danger); }

/* 详情单元格：失败原因文本 + 原文展开（跨行块，与文字间距收紧） */
.cdk-detail-cell { min-width: 0; }
.cdk-detail { font-size: 11px; color: var(--text-secondary); }
.cdk-detail--fail { color: var(--danger); }
.cdk-raw-toggle {
  width: 22px;
  height: 22px;
  border-radius: 6px;
  border: 1px dashed var(--border-soft);
  background: var(--surface-chip);
  color: var(--text-muted);
  cursor: pointer;
  transition: var(--transition);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  padding: 0;
  flex-shrink: 0;
}
.cdk-raw-toggle:hover { border-color: var(--accent); color: var(--accent); }
.cdk-raw-toggle.is-open { border-style: solid; border-color: var(--accent); color: var(--accent); background: var(--accent-a10); }
.cdk-raw {
  margin: 7px 0 2px;
  padding: 8px 10px;
  border-radius: 6px;
  background: var(--surface-inset);
  border: 1px solid var(--line-1);
  font-family: var(--font-mono);
  font-size: 10.5px;
  line-height: 1.6;
  color: var(--text-secondary);
  white-space: pre-wrap;
  word-break: break-all;
  max-height: 180px;
  overflow-y: auto;
}

.cdk-result-table { width: 100%; border-collapse: collapse; font-size: 12px; }
.cdk-result-table th {
  text-align: left;
  font-weight: 600;
  color: var(--text-muted);
  font-size: 10.5px;
  padding: 7px 10px;
  border-bottom: 1px solid var(--line-2);
  background: var(--surface-inset);
  position: sticky;
  top: 0;
}
/* 列宽：序号定宽 / CDK 等宽不换行 / 结果窄（徽章固定宽）/ 详情自适应 / SubID 定宽等宽数字 / 版本名吃余量 */
.cdk-result-table .cdk-col-idx { width: 46px; }
.cdk-result-table .cdk-col-result { width: 118px; }
.cdk-result-table .cdk-col-sub { width: 92px; }
.cdk-idx { font-family: var(--font-mono); font-size: 11px; color: var(--text-dim); }
.cdk-col-code { font-family: var(--font-mono); font-size: 11px; letter-spacing: 0.3px; color: var(--text-secondary); white-space: nowrap; }
.cdk-code-line { display: inline-flex; align-items: center; gap: 4px; min-width: 0; }
.cdk-ok-badge {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 17px;
  height: 17px;
  padding: 0;
  border: none;
  border-radius: 50%;
  background: none;
  color: var(--success);
  cursor: pointer;
  flex-shrink: 0;
}
.cdk-ok-badge:hover, .cdk-ok-badge.is-open { background: var(--success-a15); }
/* 历史成功记录块（角标展开）：成功色调的小信息块 */
.cdk-ok-records {
  margin: 7px 0 2px;
  padding: 7px 9px;
  border-radius: 6px;
  background: var(--success-a15);
  border: 1px solid color-mix(in srgb, var(--success) 32%, transparent);
  font-size: 11px;
  color: var(--text-secondary);
}
.cdk-ok-records__head { color: var(--success); font-weight: 600; margin-bottom: 3px; }
.cdk-ok-records__row { display: flex; gap: 9px; align-items: baseline; padding: 2px 0; flex-wrap: wrap; }
.cdk-ok-records__acct { color: var(--success); font-weight: 600; }
.cdk-ok-records__time { color: var(--text-dim); font-family: var(--font-mono); font-size: 10.5px; }
.cdk-ok-records__item { color: var(--text-secondary); }
.cdk-result-table td { padding: 7px 10px; border-bottom: 1px solid var(--row-border); vertical-align: middle; }
.cdk-result-table td.cdk-col-sub, .cdk-result-table td.cdk-col-result { white-space: nowrap; }
.cdk-result-cell { display: inline-flex; align-items: center; gap: 5px; }
.cdk-result-table tbody tr { transition: background 0.15s; }
.cdk-result-table tbody tr:hover { background: var(--hover-soft); }
.cdk-result-table tbody tr.is-wait td { color: var(--text-dim); opacity: 0.6; }
.cdk-result-table tbody tr.is-doing td { color: var(--text-secondary); }
.cdk-batch-indicator {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  font-size: 10px;
  padding: 2px 8px;
  border-radius: 999px;
  background: var(--info-a15);
  color: var(--info);
  font-weight: 600;
}
.cdk-batch-indicator.is-waiting { background: var(--warning-a15); color: var(--warning); }
.cdk-sub-id { font-family: var(--font-mono); }
.cdk-sub-empty { font-size: 11px; color: var(--text-dim); }
.cdk-limit-count.near-limit { color: var(--danger); }
.cdk-limit-bar .cdk-limit-count { font-family: var(--font-mono); font-weight: 700; color: var(--text-primary); }
@media (max-width: 1100px) {
  .cdk-split { grid-template-columns: 1fr; }
}
</style>

<!-- 系统级「减少动态效果」：CDK 角标的脉冲是无限循环动画，显式关掉（理由同上）。 -->
<style scoped>
@media (prefers-reduced-motion: reduce) {
  .cdk-badge__pulse { animation: none; }
}
</style>
