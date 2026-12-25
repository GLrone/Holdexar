<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import { logoutAccess, systemApi, type NasSummary } from '@/api/client'
import { useAccountStore } from '@/stores/account'
import { useLocaleStore } from '@/stores/locale'
import { useThemeStore } from '@/stores/theme'
import { useI18n } from '@/locales'
import { HlButton, HlIcon, HlImg, HlSwitch, message } from '@/components/ui'
import AccentPicker from '@/components/AccentPicker.vue'
import { errorText } from '@/lib/errorText'

defineOptions({ name: 'MobileMeView' })

const router = useRouter()
const { t } = useI18n()
const accountStore = useAccountStore()
const themeStore = useThemeStore()
const localeStore = useLocaleStore()

const summary = ref<NasSummary | null>(null)
const darkMode = computed({
  get: () => themeStore.isDark,
  set: () => {
    void themeStore.toggle()
  },
})

const profile = computed(() => accountStore.status?.profile ?? null)
const wallet = computed(() => accountStore.primary?.wallet ?? null)

const statusBadge = computed(() => {
  const st = summary.value?.status ?? 'healthy'
  if (st === 'error') return { cls: 'm-badge--danger', text: t('mobile.status.error') }
  if (st === 'warning') return { cls: 'm-badge--warning', text: t('mobile.status.warning') }
  return { cls: 'm-badge--success', text: t('mobile.status.healthy') }
})

async function lockSession() {
  try {
    await logoutAccess()
    message.info(t('mobile.me.lockedOut'))
    window.location.assign('/unlock')
  } catch (err) {
    message.error(errorText(err))
  }
}

onMounted(async () => {
  try {
    summary.value = await systemApi.nasSummary()
  } catch {
    /* ignore */
  }
})
</script>

<template>
  <div class="m-page">
    <section class="m-card mm-profile" @click="router.push('/account')">
      <HlImg class="mm-profile__ava" :src="profile?.avatar_url || '/assets/logo_steam.png'" :alt="profile?.persona_name || ''" />
      <div class="mm-profile__info">
        <div class="mm-profile__name">
          {{ profile?.persona_name || t('mobile.me.accountUnbound') }}
        </div>
        <div class="mm-profile__sub">
          {{ wallet?.balance_display || t('mobile.me.accountBindHint') }}
        </div>
      </div>
      <HlIcon name="chevron-right" :size="18" />
    </section>

    <section class="m-card mm-service" @click="router.push('/m/status')">
      <div class="m-section-head">
        <span class="m-section-title">{{ t('mobile.me.serviceCard') }}</span>
        <span class="m-badge" :class="statusBadge.cls">{{ statusBadge.text }}</span>
      </div>
      <div class="mm-service__sub">
        <span>{{ t('mobile.me.serviceManage') }}</span>
        <HlIcon name="chevron-right" :size="16" />
      </div>
    </section>

    <div class="mm-nav-group">
      <router-link to="/m/alert-rules" class="m-list-row">
        <span class="m-list-row__main">
          <HlIcon name="bell" :size="18" />
          <span class="m-list-row__title">{{ t('mobile.me.alertRules') }}</span>
        </span>
        <HlIcon name="chevron-right" :size="16" />
      </router-link>

      <router-link to="/account" class="m-list-row">
        <span class="m-list-row__main">
          <HlIcon name="user" :size="18" />
          <span class="m-list-row__title">{{ t('mobile.me.accountManage') }}</span>
        </span>
        <HlIcon name="chevron-right" :size="16" />
      </router-link>

      <router-link to="/events" class="m-list-row">
        <span class="m-list-row__main">
          <HlIcon name="calendar" :size="18" />
          <span class="m-list-row__title">{{ t('mobile.me.events') }}</span>
        </span>
        <HlIcon name="chevron-right" :size="16" />
      </router-link>

      <router-link to="/settings?s=help" class="m-list-row">
        <span class="m-list-row__main">
          <HlIcon name="help" :size="18" />
          <span class="m-list-row__title">{{ t('settings.tab.help') }}</span>
        </span>
        <HlIcon name="chevron-right" :size="16" />
      </router-link>

      <router-link to="/m/settings" class="m-list-row">
        <span class="m-list-row__main">
          <HlIcon name="setting" :size="18" />
          <span class="m-list-row__title">{{ t('mobile.me.settings') }}</span>
        </span>
        <HlIcon name="chevron-right" :size="16" />
      </router-link>
    </div>

    <div class="mm-nav-group">
      <div class="m-list-row">
        <span class="m-list-row__main">
          <HlIcon :name="darkMode ? 'moon' : 'sun'" :size="18" />
          <span class="m-list-row__title">{{ t('mobile.me.appearance') }}</span>
        </span>
        <HlSwitch v-model="darkMode" />
      </div>
      <div class="m-list-row mm-accents">
        <span class="m-list-row__title">{{ t('settings.section.accent') }}</span>
        <AccentPicker />
      </div>

      <div class="m-list-row" @click="localeStore.toggle()">
        <span class="m-list-row__main">
          <HlIcon name="globe" :size="18" />
          <span class="m-list-row__title">{{ t('mobile.me.language') }}</span>
        </span>
        <span class="m-badge m-badge--muted">{{ t('mobile.me.langCurrent') }}</span>
      </div>
    </div>

    <HlButton block variant="danger" @click="lockSession">
      {{ t('mobile.me.lockNow') }}
    </HlButton>
  </div>
</template>

<style scoped>
.mm-profile {
  display: flex;
  align-items: center;
  gap: 12px;
  cursor: pointer;
}

.mm-profile__ava {
  width: 48px;
  height: 48px;
  border-radius: 999px;
  object-fit: cover;
  border: 1px solid var(--border-soft);
  flex-shrink: 0;
}

.mm-profile__info {
  flex: 1;
  min-width: 0;
}

.mm-profile__name {
  font-size: 15px;
  font-weight: 700;
  color: var(--text-primary);
}

.mm-profile__sub {
  margin-top: 2px;
  font-size: 12px;
  color: var(--accent);
}

.mm-service {
  display: flex;
  flex-direction: column;
  gap: 8px;
  cursor: pointer;
}

.mm-service__sub {
  display: flex;
  align-items: center;
  justify-content: space-between;
  font-size: 12px;
  color: var(--text-muted);
}

.mm-accents { flex-wrap: wrap; gap: 10px; }
.mm-nav-group {
  display: flex;
  flex-direction: column;
  gap: 8px;
}
</style>
