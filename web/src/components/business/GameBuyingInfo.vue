<script setup lang="ts">
import { computed, onUnmounted, ref, watch } from 'vue'
import { gameResources, getBuyingInfo } from '@/api/gameBuyingInfo'
import { formatCnyFen } from '@/api/regions'
import { formatForeignMinor } from '@/lib/bundleCalc'
import HlButton from '@/components/ui/HlButton.vue'
import HlIcon from '@/components/ui/HlIcon.vue'
import HlNewBadge from '@/components/ui/HlNewBadge.vue'
import { message } from '@/components/ui/message'
import { newFeatureHintKey, useNewFeatureSeen } from '@/lib/newFeatures'
import { useSettingsStore } from '@/stores/settings'
import GameIdentity from './GameIdentity.vue'
import { useI18n } from '@/locales'

const props = defineProps<{ appid: number; region: string }>()
const { t } = useI18n()
const settings = useSettingsStore()
const { show: showBuyingInfoNew, dismiss: dismissBuyingInfoNew } = useNewFeatureSeen(
  'gameDetail.buyingInfo',
  settings,
)
const links = computed(() => gameResources(props.appid))
const open = ref(false)
const loading = ref(false)
const info = ref<Awaited<ReturnType<typeof getBuyingInfo>>>()
const languages = computed(() => [
  { label: t('gameDetail.reviews.simplified'), value: info.value?.simplified },
  { label: t('gameDetail.reviews.traditional'), value: info.value?.traditional },
])

function support(value?: boolean | null) {
  return t(value == null ? 'gameDetail.buying.unknown' : value ? 'gameDetail.buying.yes' : 'gameDetail.buying.no')
}

let active: AbortController | undefined
watch(loading, (busy, _, onCleanup) => {
  if (busy) onCleanup(message.loading(t('gameDetail.buying.loading')))
  else if (active?.signal.aborted) return
  else if (!info.value) message.error(t('gameDetail.buying.failed'))
  else if (info.value.partial) message.warning(t('gameDetail.buying.partial'))
  else message.success(t('gameDetail.buying.loaded'))
}, { flush: 'sync' })

async function load() {
  const controller = new AbortController()
  active = controller
  loading.value = true
  try {
    const result = await getBuyingInfo(props.appid, props.region, controller.signal)
    if (!controller.signal.aborted) info.value = result
  } catch {
    if (!controller.signal.aborted) info.value = undefined
  } finally {
    if (!controller.signal.aborted) loading.value = false
  }
}

function toggle() {
  dismissBuyingInfoNew()
  open.value = !open.value
  if (open.value && !info.value && !loading.value) void load()
}

watch([() => props.appid, () => props.region], () => {
  active?.abort()
  info.value = undefined
  loading.value = false
  if (open.value) void load()
})
onUnmounted(() => active?.abort())
</script>

<template>
  <section class="buying">
    <HlButton class="toggle" variant="ghost" block :aria-expanded="open" @click="toggle">
      <strong>{{ t('gameDetail.buying.title') }}</strong>
      <HlNewBadge
        v-if="showBuyingInfoNew"
        size="sm"
        :hint="t(newFeatureHintKey('gameDetail.buyingInfo'))"
      />
      <span>{{ t('gameDetail.buying.summary') }}</span>
      <HlIcon name="chevron-down" aria-hidden="true" />
    </HlButton>
    <div class="links">
      <a data-jump :href="links.guides" target="_blank" rel="noreferrer">{{ t('gameDetail.buying.guides') }}</a>
      <a data-jump :href="links.wiki" target="_blank" rel="noreferrer">PCGamingWiki</a>
      <a data-jump :href="links.proton" target="_blank" rel="noreferrer">ProtonDB</a>
    </div>
    <div v-if="open" class="body" aria-live="polite">
      <span v-if="loading">{{ t('common.loading') }}</span>
      <template v-else>
        <div v-if="!info || info.partial" class="retry">
          {{ t(info ? 'gameDetail.buying.partial' : 'gameDetail.buying.failed') }}
          <HlButton size="sm" @click="load">{{ t('common.retry') }}</HlButton>
        </div>
        <template v-if="info">
          <table>
            <thead>
              <tr>
                <th scope="col">{{ t('gameDetail.reviews.language') }}</th>
                <th scope="col">{{ t('gameDetail.buying.interface') }}</th>
                <th scope="col">{{ t('gameDetail.buying.subtitles') }}</th>
                <th scope="col">{{ t('gameDetail.buying.audio') }}</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="lang in languages" :key="lang.label">
                <th scope="row">{{ lang.label }}</th>
                <td>{{ support(lang.value?.supported) }}</td>
                <td>{{ support(lang.value?.subtitles) }}</td>
                <td>{{ support(lang.value?.full_audio) }}</td>
              </tr>
            </tbody>
          </table>
          <div><strong>{{ t('gameDetail.buying.account') }}</strong> · {{ info.account || t('gameDetail.buying.unknown') }}</div>
          <div><strong>{{ t('gameDetail.buying.drm') }}</strong> · {{ info.drm || t('gameDetail.buying.unknown') }}</div>
          <div class="workshop">
            <strong>{{ t('gameDetail.buying.workshop') }}</strong> ·
            <a data-jump v-if="info.workshop" :href="links.workshop" target="_blank" rel="noreferrer">
              {{ t('gameDetail.buying.openWorkshop') }}
            </a>
            <span v-else>{{ t(info.workshop === false ? 'gameDetail.buying.unlisted' : 'gameDetail.buying.unknown') }}</span>
          </div>
          <strong>{{ t('gameDetail.buying.dlc', { region: info.region }) }}</strong>
          <span v-if="!info.dlc">{{ t('gameDetail.buying.notListed') }}</span>
          <span v-else-if="!info.dlc.length">{{ t('gameDetail.buying.empty') }}</span>
          <template v-else>
            <span v-if="info.count" class="total">
              {{ t('gameDetail.buying.subtotal', { count: info.count, price: formatForeignMinor(info.subtotal, info.currency) }) }}
            </span>
            <span v-else>{{ t(info.bound ? 'gameDetail.buying.noEstimate' : 'gameDetail.buying.unbound') }}</span>
            <span>{{ t('gameDetail.buying.scope') }}</span>
            <ul class="dlc">
              <li v-for="item in info.dlc" :key="item.appid">
                <a data-jump="game" :href="`https://store.steampowered.com/app/${item.appid}/?cc=${info.region}`" target="_blank" rel="noreferrer">
                  <GameIdentity :game="item" />
                </a>
                <span>{{ t(item.ownership === 'owned' ? 'gameCard.status.owned' : item.ownership === 'family'
                  ? 'gameCard.status.family' : item.ownership === 'wishlist' ? 'gameCard.status.wishlist' : 'gameDetail.buying.unknownOwner') }}</span>
                <span v-if="item.include" class="total">{{ t('gameDetail.buying.included') }}</span>
                <span v-if="item.priceMinor != null">
                  {{ formatForeignMinor(item.priceMinor, info.currency) }}
                  <template v-if="info.currency !== 'CNY' && item.cnyFen != null"> · {{ formatCnyFen(item.cnyFen) }}</template>
                </span>
                <span v-else>{{ t('gameDetail.buying.unknownPrice') }}</span>
              </li>
            </ul>
          </template>
        </template>
      </template>
    </div>
  </section>
</template>

<style scoped>
.buying {
  min-width: 0;
  color: var(--text-secondary);
  background: var(--bg-card);
  border: 1px solid var(--border-soft);
  border-radius: var(--radius-lg);
  box-shadow: var(--shadow-sm);
  font-size: 13px;
  line-height: 1.55;
  overflow-wrap: anywhere;
}
.toggle {
  justify-content: flex-start;
  gap: 10px;
  height: auto;
  padding: 12px 16px;
  white-space: normal;
  text-align: left;
}
.toggle strong { flex-shrink: 0; font-size: 15px; }
.toggle span { font-size: 12px; font-weight: 400; color: var(--text-secondary); }
.toggle :deep(svg) { flex-shrink: 0; margin-left: auto; }
.toggle[aria-expanded="true"] :deep(svg) { transform: rotate(180deg); }
.links, .retry, .dlc li { display: flex; align-items: center; flex-wrap: wrap; gap: 6px 14px; }
.links { padding: 0 16px 14px; gap: 8px; }
@media (max-width: 460px) {
  .links a { padding-inline: 7px; gap: 4px; }
}
.workshop { display: flex; gap: 6px; flex-wrap: wrap; align-items: baseline; }
.total { font-weight: 600; font-variant-numeric: tabular-nums; color: var(--accent); }
.body { display: grid; grid-template-columns: minmax(0, 1fr); gap: 10px; padding: 0 16px 16px; }
strong, th { color: var(--text-primary); }
table { width: 100%; border-spacing: 0; background: var(--accent-a08); border-radius: var(--radius); overflow: hidden; }
thead { background: var(--accent-a10); }
tbody tr:last-child :is(th, td) { border: none; }
th, td { padding: 9px clamp(3px, 1vw, 12px); text-align: center; border-bottom: 1px solid var(--border-soft); }
th:first-child { text-align: left; }
.dlc { margin: 0; padding: 0; max-height: min(50vh, 380px); overflow-y: auto; }
.dlc li { border-top: 1px solid var(--border-soft); padding: 10px 0; }
.dlc a { flex: 1 1 280px; min-width: 0; }
</style>
