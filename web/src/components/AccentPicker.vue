<script setup lang="ts">
import { accentColors, type AccentColor } from '@/api/client'
import { HlIcon, message } from '@/components/ui'
import { useI18n } from '@/locales'
import { useThemeStore } from '@/stores/theme'

const theme = useThemeStore()
const { t } = useI18n()

async function select(color: AccentColor) {
  if (!await theme.setAccent(color)) message.error(t('settings.accent.failed'))
}
</script>

<template>
  <div class="accent-picker" role="radiogroup" :aria-label="t('settings.section.accent')">
    <label v-for="color in accentColors" :key="color" class="accent-option" :style="{ '--tone': 'var(--tone-' + color + ')' }">
      <input type="radio" name="theme-accent" :value="color" :checked="theme.accent === color" @change="select(color)" />
      <span class="swatch" aria-hidden="true">
        <HlIcon v-if="theme.accent === color" name="check" :size="16" />
      </span>
      {{ t(`settings.accent.${color}`) }}
    </label>
  </div>
</template>

<style scoped>
.accent-picker { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(122px, 100%), 1fr)); gap: 10px; width: 100%; padding-block: 6px 2px; }
.accent-option {
  position: relative;
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 10px 12px;
  color: var(--text-primary);
  border: 1px solid var(--border-soft);
  border-radius: var(--radius-md);
  font-size: 14px;
  cursor: pointer;
}
.accent-option:hover { border-color: var(--tone); }
.accent-option:has(:checked) { background: var(--accent-soft); border-color: var(--tone); }
.accent-option:has(:focus-visible) { outline: 2px solid var(--tone); outline-offset: 2px; }
.accent-option input { position: absolute; width: 1px; height: 1px; opacity: 0; }
.swatch { display: grid; place-items: center; width: 24px; height: 24px; border-radius: 50%; background: var(--tone); color: var(--on-accent); }
</style>
