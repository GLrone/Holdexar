<script setup lang="ts">
import { HlButton, HlSpinner, HlSwitch } from '@/components/ui'
import { useI18n } from '@/locales'
import { useHistoryTasksStore } from '@/stores/historyTasks'

const history = useHistoryTasksStore()
const { t } = useI18n()
</script>

<template>
  <div class="history-auto" :aria-busy="history.saving">
    <HlSwitch
      v-if="history.automatic !== null"
      accent
      :model-value="history.automatic"
      :disabled="history.saving"
      :label="t('historyTasks.autoLabel')"
      @update:model-value="history.setAutomatic"
    />
    <HlSpinner v-if="history.saving || (history.automatic === null && !history.loadFailed)" />
    <template v-if="history.loadFailed">
      <span role="alert">{{ t('historyTasks.readFailed') }}</span>
      <HlButton size="sm" @click="history.poll">{{ t('common.retry') }}</HlButton>
    </template>
  </div>
</template>

<style scoped>
.history-auto { display: flex; align-items: center; flex-wrap: wrap; gap: 8px; }
</style>
