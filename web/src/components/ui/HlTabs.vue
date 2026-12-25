<script setup lang="ts">
import HlNewBadge from './HlNewBadge.vue'
import type { HlTabItem } from './types'
export type { HlTabItem }

defineProps<{ tabs: HlTabItem[] }>()

const model = defineModel<string>({ default: '' })

function select(t: HlTabItem) {
  model.value = t.key
  t.markNew?.()
}
</script>

<template>
  <div>
    <div class="hl-tabs__head">
      <button
        v-for="t in tabs"
        :key="t.key"
        type="button"
        class="hl-tabs__item"
        :aria-pressed="model === t.key"
        :class="{ 'is-on': model === t.key }"
        @click="select(t)"
      >
        <span>{{ t.label }}</span>
        <HlNewBadge v-if="t.isNew" size="sm" :hint="t.newHint" class="hl-tabs__new" />
      </button>
    </div>
    <div class="hl-tabs__body">
      <slot :active="model" />
    </div>
  </div>
</template>

<style scoped>
.hl-tabs__new {
  margin-left: 6px;
}
</style>
