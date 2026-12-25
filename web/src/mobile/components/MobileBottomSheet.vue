<script setup lang="ts">
import { onBeforeUnmount, watch } from 'vue'
import { useI18n } from '@/locales'
import { HlIcon } from '@/components/ui'

const props = defineProps<{
  open: boolean
  title: string
}>()

const emit = defineEmits<{
  (e: 'close'): void
}>()

const { t } = useI18n()

function onKeyDown(e: KeyboardEvent) {
  if (e.key === 'Escape' && props.open) emit('close')
}

watch(
  () => props.open,
  (isOpen) => {
    if (typeof document === 'undefined') return
    if (isOpen) {
      document.addEventListener('keydown', onKeyDown)
      document.body.style.overflow = 'hidden'
    } else {
      document.removeEventListener('keydown', onKeyDown)
      document.body.style.overflow = ''
    }
  },
  { immediate: true },
)

onBeforeUnmount(() => {
  if (typeof document !== 'undefined') {
    document.removeEventListener('keydown', onKeyDown)
    document.body.style.overflow = ''
  }
})
</script>

<template>
  <Teleport to="body">
    <div v-if="open" class="m-sheet-backdrop" role="dialog" aria-modal="true" :aria-label="title" @click.self="emit('close')">
      <div class="m-sheet">
        <div class="m-sheet__head">
          <h3 class="m-sheet__title">{{ title }}</h3>
          <button type="button" class="m-icon-btn" :aria-label="t('common.close')" @click="emit('close')">
            <HlIcon name="close" :size="18" />
          </button>
        </div>
        <div class="m-sheet__body">
          <slot />
        </div>
      </div>
    </div>
  </Teleport>
</template>
