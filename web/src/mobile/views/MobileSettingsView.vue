<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import { notificationsApi } from '@/api/client'
import { regionSelectOptions } from '@/api/selectOptions'
import { useMobileShell } from '@/composables/useMobileShell'
import { errorText } from '@/lib/errorText'
import { useRegionsStore } from '@/stores/regions'
import { useI18n } from '@/locales'
import { HlButton, HlSelect, HlSkeleton, HlSwitch, message } from '@/components/ui'
import RegionFlag from '@/components/RegionFlag.vue'

defineOptions({ name: 'MobileSettingsView' })

const router = useRouter()
const { t } = useI18n()
const regionsStore = useRegionsStore()
const { setUiMode } = useMobileShell()

const loading = ref(true)
const saving = ref(false)
const enabledRegions = ref<string[]>([])
const notifyEnabled = ref(false)
const notifyRegion = ref('')

const regionOptions = computed(() => regionSelectOptions(undefined, { withCurrency: true }))

async function load() {
  loading.value = true
  try {
    await regionsStore.load(true)
    enabledRegions.value = [...regionsStore.enabledCodes]
    const prefs = await notificationsApi.prefs()
    notifyEnabled.value = Boolean(prefs.enabled)
    notifyRegion.value = prefs.manualRegion?.toLowerCase() ?? ''
  } catch (err) {
    message.error(errorText(err))
  } finally {
    loading.value = false
  }
}

function toggleRegion(code: string) {
  const lower = code.toLowerCase()
  if (enabledRegions.value.includes(lower)) {
    enabledRegions.value = enabledRegions.value.filter((c) => c !== lower)
  } else {
    enabledRegions.value = [...enabledRegions.value, lower]
  }
}

async function save() {
  if (saving.value) return
  saving.value = true
  try {
    await regionsStore.setEnabled(enabledRegions.value)
    await notificationsApi.updatePrefs({
      enabled: notifyEnabled.value,
      manualRegion: notifyRegion.value ? notifyRegion.value.toUpperCase() : null,
    })
    message.success(t('mobile.settings.saved'))
  } catch (err) {
    message.error(errorText(err))
  } finally {
    saving.value = false
  }
}

function openDesktop() {
  setUiMode('desktop')
  void router.push('/dashboard')
}

onMounted(() => void load())
</script>

<template>
  <div class="m-page">
    <HlSkeleton v-if="loading" variant="card" :count="2" />

    <template v-else>
      <section class="m-card mst-sec">
        <h2 class="m-section-title">{{ t('mobile.settings.notifications') }}</h2>
        <div class="m-list-row">
          <span class="m-list-row__title">{{ t('alerts.center.notificationSwitch') }}</span>
          <HlSwitch v-model="notifyEnabled" />
        </div>
        <p class="mst-hint">{{ t('alerts.center.inAppHint') }}</p>
        <label class="mst-field">
          <span class="mst-field__lbl">{{ t('mobile.settings.notifyRegion') }}</span>
          <HlSelect v-model="notifyRegion" :options="regionOptions" searchable />
        </label>
      </section>

      <section class="m-card mst-sec">
        <h2 class="m-section-title">{{ t('mobile.settings.regions') }}</h2>
        <p class="mst-hint">{{ t('mobile.settings.regionsHint') }}</p>
        <div class="mst-regions">
          <button
            v-for="r in regionsStore.list"
            :key="r.code"
            type="button"
            class="m-chip"
            :class="{ 'is-active': enabledRegions.includes(r.code.toLowerCase()) }"
            @click="toggleRegion(r.code)"
          >
            <RegionFlag :code="r.code" />
          </button>
        </div>
      </section>

      <HlButton block variant="primary" :loading="saving" @click="save">
        {{ t('mobile.settings.save') }}
      </HlButton>

      <section class="m-card mst-sec">
        <h2 class="m-section-title">{{ t('mobile.settings.desktopMode') }}</h2>
        <p class="mst-hint">{{ t('mobile.settings.desktopHint') }}</p>
        <HlButton block @click="openDesktop">
          {{ t('mobile.settings.openDesktop') }}
        </HlButton>
      </section>
    </template>
  </div>
</template>

<style scoped>
.mst-sec {
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.mst-hint {
  margin: 0;
  font-size: 12px;
  color: var(--text-muted);
}

.mst-field {
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.mst-field__lbl {
  font-size: 13px;
  color: var(--text-secondary);
}

.mst-regions {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
}
</style>
