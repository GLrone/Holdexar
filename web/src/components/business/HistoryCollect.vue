<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { gamesApi } from '@/api/client'
import { HlButton, message } from '@/components/ui'
import { errorText } from '@/lib/errorText'
import { useI18n } from '@/locales'
import { useHistoryTasksStore } from '@/stores/historyTasks'

const props = defineProps<{ appid: number; region: string; disabled?: boolean }>()
const emit = defineEmits<{ settled: [] }>()
const { t } = useI18n()
const history = useHistoryTasksStore()
const submitted = ref<number>()
const submitting = ref(false)
const task = computed(() => history.tasks.find(item =>
  item.appid === props.appid && item.region === props.region.toUpperCase() && !item.automatic,
))
const running = computed(() => task.value && history.active(task.value))

watch(task, (item, before) => {
  if (!item || history.active(item)) return
  if (item.id === submitted.value || (before?.id === item.id && history.active(before))) {
    submitted.value = undefined
    emit('settled')
  }
})

async function collect() {
  if (submitting.value || running.value) return
  submitting.value = true
  const close = message.loading(t('historyTasks.waiting'))
  try {
    const result = await gamesApi.historyCollect(props.appid, props.region)
    submitted.value = result.taskId
    await history.poll()
    if (history.loadFailed) {
      message.warning(t('historyTasks.readFailed'), {
        detail: t(result.created ? 'historyTasks.queued' : 'historyTasks.inProgress'), to: history.to,
      })
    }
  } catch (error) {
    message.error(errorText(error))
  } finally {
    submitting.value = false
    close()
  }
}
</script>

<template>
  <div class="history-collect">
    <HlButton size="sm" :loading="submitting" :disabled="disabled || !!running || history.providerAvailable === false" @click="collect">
      {{ t('historyTasks.fetchNow') }}
    </HlButton>
    <slot v-if="!running" />
    <span v-if="region.toLowerCase() !== 'cn'">{{ t('historyTasks.chartCny') }}</span>
    <span role="status">
      <template v-if="history.loadFailed">{{ t('historyTasks.readFailed') }}</template>
      <template v-else-if="history.providerAvailable === false">{{ t('historyTasks.unavailable') }}</template>
      <template v-else-if="task">
        {{ [history.stateText(task), history.reason(task), history.recordText(task), task.updatedAt].filter(part => part && part !== '—').join(' · ') }}
      </template>
    </span>
  </div>
</template>

<style scoped>
.history-collect { display: flex; gap: 8px; align-items: center; flex-wrap: wrap; margin-block: 10px; color: var(--text-secondary); font-size: 12px; }
</style>
