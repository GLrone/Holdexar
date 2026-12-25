<script setup lang="ts">
import { useThemeStore } from '@/stores/theme'
import { useI18n } from '@/locales'
import { HlIcon } from '@/components/ui'
import BorderGlow from '@/components/ui/BorderGlow.vue'
import { SPONSORS, SUPPORT_CHANNELS } from '@/lib/sponsors'

const { t } = useI18n()
const themeStore = useThemeStore()

const REPO_URL = 'https://github.com/GLrone/Holdexar'
const PLUS_REPO_URL = 'https://github.com/Solvora-orbit/HoldexarPlus'
const QQ_GROUP_URL = 'https://qm.qq.com/q/yVrMZEzIKA'
</script>

<template>
  <section class="sponsor-page">
    <BorderGlow :light="!themeStore.isDark">
      <div class="sponsor-hero">
        <div class="sponsor-hero__icon">
          <HlIcon name="heart" :size="26" />
        </div>
        <div class="sponsor-hero__main">
          <div class="sponsor-hero__title-row">
            <h2>{{ t('sponsor.hero.title') }}</h2>
            <span class="sponsor-order-tag">{{ t('sponsor.orderNote') }}</span>
          </div>
          <p class="sponsor-hero__desc">{{ t('sponsor.hero.desc') }}</p>
        </div>
      </div>
    </BorderGlow>

    <!-- 捐赠支持（排名不分先后） -->
    <div class="sec-title">
      <span>{{ t('sponsor.section.list') }}</span>
      <span class="sec-sub">{{ t('sponsor.orderNote') }}</span>
    </div>
    <BorderGlow :light="!themeStore.isDark">
      <div v-if="SPONSORS.length > 0" class="sponsor-grid">
        <div
          v-for="item in SPONSORS"
          :key="item.name"
          class="sponsor-card"
        >
          <div class="sponsor-card__head">
            <a
              v-if="item.url"
              data-jump
              :href="item.url"
              target="_blank"
              rel="noopener noreferrer"
              class="sponsor-card__name"
            >{{ item.name }}</a>
            <span v-else class="sponsor-card__name">{{ item.name }}</span>
            <span v-if="item.since" class="sponsor-card__since">{{ item.since }}</span>
          </div>
          <p v-if="item.note" class="sponsor-card__note">{{ item.note }}</p>
        </div>
      </div>
      <div v-else class="sponsor-empty">
        <HlIcon name="heart" :size="22" class="sponsor-empty__icon" />
        <p class="sponsor-empty__title">{{ t('sponsor.empty.title') }}</p>
        <p class="sponsor-empty__desc">{{ t('sponsor.empty.desc') }}</p>
      </div>
    </BorderGlow>

    <!-- 收款渠道（仅在配置真实渠道时显示） -->
    <template v-if="SUPPORT_CHANNELS.length > 0">
      <div class="sec-title">{{ t('sponsor.section.channels') }}</div>
      <div class="sponsor-channels">
        <BorderGlow
          v-for="ch in SUPPORT_CHANNELS"
          :key="ch.id"
          :light="!themeStore.isDark"
        >
          <div class="sponsor-channel">
            <div class="sponsor-channel__label">{{ ch.label }}</div>
            <img
              v-if="ch.qrImage"
              :src="ch.qrImage"
              :alt="ch.label"
              class="sponsor-channel__qr"
            />
            <a
              v-if="ch.url"
              data-jump
              :href="ch.url"
              target="_blank"
              rel="noopener noreferrer"
            >{{ t('sponsor.channel.open') }}</a>
            <p v-if="ch.note" class="sponsor-channel__note">{{ ch.note }}</p>
          </div>
        </BorderGlow>
      </div>
    </template>

    <!-- 仓库分支与技术支持 -->
    <div class="sec-title">{{ t('sponsor.section.tech') }}</div>
    <div class="sponsor-ways">
      <BorderGlow :light="!themeStore.isDark">
        <div class="sponsor-way">
          <div class="sponsor-way__icon"><HlIcon name="github" :size="18" /></div>
          <div class="sponsor-way__body">
            <div class="sponsor-way__title">{{ t('sponsor.repo.main.title') }}</div>
            <p class="sponsor-way__desc">{{ t('sponsor.repo.main.desc') }}</p>
            <a
              data-jump
              :href="REPO_URL"
              target="_blank"
              rel="noopener noreferrer"
              class="sponsor-way__link"
            >{{ t('sponsor.repo.main.action') }}</a>
          </div>
        </div>
      </BorderGlow>

      <BorderGlow :light="!themeStore.isDark">
        <div class="sponsor-way">
          <div class="sponsor-way__icon"><HlIcon name="code" :size="18" /></div>
          <div class="sponsor-way__body">
            <div class="sponsor-way__title">{{ t('sponsor.repo.plus.title') }}</div>
            <p class="sponsor-way__desc">{{ t('sponsor.repo.plus.desc') }}</p>
            <a
              data-jump
              :href="PLUS_REPO_URL"
              target="_blank"
              rel="noopener noreferrer"
              class="sponsor-way__link"
            >{{ t('sponsor.repo.plus.action') }}</a>
          </div>
        </div>
      </BorderGlow>

      <BorderGlow :light="!themeStore.isDark">
        <div class="sponsor-way">
          <div class="sponsor-way__icon">
            <span class="sponsor-way__qq-mark" aria-hidden="true" />
          </div>
          <div class="sponsor-way__body">
            <div class="sponsor-way__title">{{ t('sponsor.way.community.title') }}</div>
            <p class="sponsor-way__desc">{{ t('sponsor.way.community.desc') }}</p>
            <a
              data-jump
              :href="QQ_GROUP_URL"
              target="_blank"
              rel="noopener noreferrer"
              class="sponsor-way__link"
            >{{ t('sponsor.way.community.action') }}</a>
          </div>
        </div>
      </BorderGlow>
    </div>

    <div class="sponsor-back">
      <RouterLink data-jump to="/about">{{ t('sponsor.backAbout') }}</RouterLink>
    </div>
  </section>
</template>

<style scoped>
.sponsor-page {
  max-width: 1080px;
  margin: 0 auto;
  display: grid;
  gap: 16px;
}

.sponsor-hero {
  display: flex;
  align-items: center;
  gap: 18px;
  padding: 24px 28px;
}

.sponsor-hero__icon {
  width: 56px;
  height: 56px;
  flex-shrink: 0;
  border-radius: 14px;
  display: grid;
  place-items: center;
  background: var(--accent-a15);
  color: var(--accent);
}

.sponsor-hero__main { display: grid; gap: 8px; }
.sponsor-hero__title-row { display: flex; flex-wrap: wrap; align-items: center; gap: 10px; }
.sponsor-hero__title-row h2 {
  margin: 0;
  font-size: 20px;
  font-weight: 800;
  color: var(--text-primary);
}

.sponsor-order-tag {
  font-size: 11.5px;
  font-weight: 600;
  padding: 2px 9px;
  border-radius: 999px;
  background: var(--accent-a15);
  color: var(--accent);
}

.sponsor-hero__desc {
  margin: 0;
  font-size: 13px;
  line-height: 1.85;
  color: var(--text-secondary);
  max-width: 720px;
}

.sec-title {
  font-size: 13px;
  font-weight: 700;
  color: var(--text-primary);
  display: flex;
  align-items: center;
  gap: 8px;
  margin-top: 6px;
}
.sec-title::before {
  content: '';
  width: 3px;
  height: 13px;
  border-radius: 2px;
  background: var(--accent-fill);
}
.sec-sub {
  font-size: 11.5px;
  font-weight: 500;
  color: var(--text-muted);
}

.sponsor-grid {
  padding: 18px 20px;
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(220px, 1fr));
  gap: 12px;
}

.sponsor-card {
  padding: 12px 14px;
  border-radius: var(--radius, 8px);
  background: var(--surface-panel);
  border: 1px solid var(--row-border);
  display: grid;
  gap: 6px;
}

.sponsor-card__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}

.sponsor-card__name {
  font-size: 13.5px;
  font-weight: 700;
  color: var(--text-primary);
}

.sponsor-card__since {
  font-size: 11px;
  color: var(--text-dim);
  font-family: var(--font-mono, monospace);
}

.sponsor-card__note {
  margin: 0;
  font-size: 12px;
  color: var(--text-muted);
  line-height: 1.6;
}

.sponsor-empty {
  padding: 36px 24px;
  display: grid;
  justify-items: center;
  gap: 8px;
  text-align: center;
}

.sponsor-empty__icon { color: var(--accent); opacity: 0.75; }
.sponsor-empty__title {
  margin: 0;
  font-size: 14px;
  font-weight: 700;
  color: var(--text-primary);
}
.sponsor-empty__desc {
  margin: 0;
  font-size: 12.5px;
  color: var(--text-muted);
  max-width: 520px;
  line-height: 1.75;
}

.sponsor-channels {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(220px, 1fr));
  gap: 12px;
}

.sponsor-channel {
  padding: 16px;
  display: grid;
  justify-items: center;
  gap: 10px;
  text-align: center;
}

.sponsor-channel__label { font-size: 13.5px; font-weight: 700; color: var(--text-primary); }
.sponsor-channel__qr { width: 168px; height: 168px; border-radius: 8px; object-fit: contain; }
.sponsor-channel__note { margin: 0; font-size: 12px; color: var(--text-muted); }

.sponsor-ways {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(260px, 1fr));
  gap: 12px;
}

.sponsor-way {
  display: flex;
  gap: 14px;
  padding: 16px 18px;
  height: 100%;
  box-sizing: border-box;
}

.sponsor-way__icon {
  width: 36px;
  height: 36px;
  flex-shrink: 0;
  border-radius: var(--radius, 8px);
  display: grid;
  place-items: center;
  background: var(--accent-a15);
  color: var(--accent);
}

.sponsor-way__qq-mark {
  display: inline-block;
  width: 19px;
  height: 19px;
  background-color: currentColor;
  -webkit-mask-image: url('/assets/qq_mark.png');
  mask-image: url('/assets/qq_mark.png');
  -webkit-mask-size: contain;
  mask-size: contain;
  -webkit-mask-repeat: no-repeat;
  mask-repeat: no-repeat;
  -webkit-mask-position: center;
  mask-position: center;
}

.sponsor-way__body { display: grid; gap: 6px; align-content: start; }
.sponsor-way__title { font-size: 13.5px; font-weight: 700; color: var(--text-primary); }
.sponsor-way__desc { margin: 0; font-size: 12px; color: var(--text-muted); line-height: 1.7; }
.sponsor-way__link { justify-self: start; margin-top: 4px; }

.sponsor-back {
  display: flex;
  justify-content: flex-start;
  padding-top: 2px;
}
</style>
