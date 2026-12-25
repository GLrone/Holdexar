<script setup lang="ts">
import { computed } from 'vue'
import { HlIcon, HlImg } from '@/components/ui'
import { useI18n } from '@/locales'
import { gameTitleHint } from '@/locales/gameTitleHints'

const props = defineProps<{
  game: { appid: number; name: string; nameEn?: string | null; headerImage?: string | null }
}>()
const name = computed(() => props.game.name?.trim() || props.game.nameEn?.trim() || '')
const english = computed(() => props.game.nameEn?.trim())
const { t } = useI18n()
const hint = computed(() => gameTitleHint(name.value, english.value))
const cover = computed(() => props.game.headerImage || (props.game.appid > 0
  ? `https://shared.akamai.steamstatic.com/store_item_assets/steam/apps/${props.game.appid}/header.jpg`
  : ''))
</script>

<template>
  <span class="game-identity">
    <span class="game-identity__cover" aria-hidden="true">
      <HlImg :src="cover" alt="" loading="lazy">
        <template #fallback><HlIcon name="gamepad" :size="18" /></template>
      </HlImg>
    </span>
    <span class="game-identity__text">
      <span v-if="hint" class="game-identity__name">{{ hint }} <small>{{ t('gameCard.referenceName') }}</small></span>
      <span v-else-if="name" class="game-identity__name">{{ name }}</span>
      <span v-if="english && (hint || english.toLowerCase() !== name.toLowerCase())" class="game-identity__en" lang="en">{{ english }}</span>
      <span v-if="game.appid > 0" class="game-identity__id">AppID {{ game.appid }}</span>
      <slot />
    </span>
  </span>
</template>

<style scoped>
.game-identity { display: flex; align-items: center; gap: 10px; min-width: 0; text-align: left; }
.game-identity__cover {
  position: relative;
  display: grid;
  place-items: center;
  flex: 0 0 var(--cover-width, 76px);
  aspect-ratio: 460 / 215;
  border-radius: var(--radius-sm);
  overflow: hidden;
  color: var(--text-muted);
  background: var(--surface-cover-1);
}
.game-identity__cover :deep(img) { position: absolute; inset: 0; width: 100%; height: 100%; object-fit: cover; }
.game-identity__text { display: grid; min-width: 0; gap: 2px; line-height: 1.35; white-space: normal; overflow-wrap: anywhere; }
.game-identity__name { font-weight: 600; }
.game-identity__name small { color: var(--text-muted); font-size: 11px; font-weight: 400; }
.game-identity__en { color: var(--text-secondary); font-size: 12px; }
.game-identity__text:lang(en) > .game-identity__en { order: -1; font-size: inherit; font-weight: 600; color: inherit; }
.game-identity__text:lang(en):has(> .game-identity__en) > .game-identity__name { font-size: 12px; color: var(--text-secondary); font-weight: 400; }
.game-identity__id { color: var(--text-muted); font: 11px/1.35 var(--font-mono); }
</style>
