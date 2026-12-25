<script setup lang="ts">
/**
 * ActivityItem — 活动总览列表项组件脚手架
 * 呈现单个活动的模块标识、标题、进度或异常状态，并支持设为主岛或跳转。
 * 保持展示一致：模块专属标识永不被通用 Spinner 替代。
 */
import { computed } from 'vue'

import HlIcon from '@/components/ui/HlIcon.vue'
import { useI18n } from '@/locales'

import ActivityMark from './ActivityMark.vue'
import { resolvePresentation } from './presentationResolver'
import type { Activity } from './types'

const props = defineProps<{
  activity: Activity
  isPrimary?: boolean
  isPinned?: boolean
}>()

const emit = defineEmits<{
  (e: 'select', id: string): void
  (e: 'pin', id: string): void
  (e: 'action', activity: Activity): void
}>()

const { t } = useI18n()

const presentation = computed(() => resolvePresentation(props.activity))

function onRowClick() {
  emit('select', props.activity.id)
}

function onKeydown(e: KeyboardEvent) {
  if (e.target !== e.currentTarget) return
  if (e.key === 'Enter' || e.key === ' ') {
    e.preventDefault()
    emit('select', props.activity.id)
  }
}

function onActionClick(e: MouseEvent) {
  e.stopPropagation()
  emit('action', props.activity)
}
</script>

<template>
  <div
    class="hl-activity-item"
    :class="{ 'is-primary': isPrimary, 'is-attention': activity.needsAttention }"
    role="button"
    tabindex="0"
    @click="onRowClick"
    @keydown="onKeydown"
  >
    <!-- 模块专属标识（进度加载动效完整嵌入 Logo 环，杜绝外部悬挂与通用覆盖） -->
    <ActivityMark
      class="hl-activity-item__lead"
      :presentation="presentation"
      :progress="activity.progress"
      :image-url="activity.iconImageUrl"
      :animation-key="activity.id"
      :icon-size="14"
    />

    <div class="hl-activity-item__content">
      <div class="hl-activity-item__header">
        <span class="hl-activity-item__title">{{ activity.title }}</span>
        <span v-if="isPrimary" class="hl-activity-item__badge">{{ t('island.view') }}</span>
      </div>
      <p v-if="activity.detail" class="hl-activity-item__detail">{{ activity.detail }}</p>

      <div v-if="activity.progress !== undefined" class="hl-activity-item__bar">
        <div
          class="hl-activity-item__fill"
          :style="activity.progress !== null ? { width: `${activity.progress}%` } : undefined"
          :class="{ 'is-slide': activity.progress === null }"
        />
      </div>
    </div>

    <div class="hl-activity-item__actions">
      <button
        type="button"
        class="hl-activity-item__pin-btn"
        :class="{ 'is-pinned': isPinned }"
        :title="isPinned ? t('island.unpin') : t('island.pin')"
        :aria-label="isPinned ? t('island.unpin') : t('island.pin')"
        @click.stop="emit('pin', activity.id)"
      >
        <HlIcon name="target" :size="12" />
      </button>

      <button
        v-if="activity.onOpen || activity.to"
        type="button"
        class="hl-activity-item__btn"
        @click="onActionClick"
      >
        {{ activity.toLabel || t('island.view') }}
      </button>
    </div>
  </div>
</template>

<style scoped>
.hl-activity-item {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 8px 10px;
  border-radius: 10px;
  background: var(--island-btn);
  cursor: pointer;
  transition: background var(--transition);
}

.hl-activity-item:hover {
  background: var(--surface-hover);
}

.hl-activity-item.is-attention {
  background: color-mix(in srgb, var(--danger) 12%, var(--island-panel-surface));
}

.hl-activity-item__content {
  flex: 1 1 auto;
  min-width: 0;
}

.hl-activity-item__header {
  display: flex;
  align-items: center;
  gap: 6px;
}

.hl-activity-item__title {
  font-size: 12px;
  font-weight: 500;
  color: var(--text-primary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.hl-activity-item__badge {
  font-size: 10px;
  padding: 1px 4px;
  border-radius: 4px;
  background: var(--accent-fill);
  color: var(--on-accent-fill);
}

.hl-activity-item__detail {
  margin: 2px 0 0;
  font-size: 11px;
  color: var(--text-muted);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.hl-activity-item__bar {
  position: relative;
  height: 2px;
  background: var(--surface-track);
  border-radius: 1px;
  overflow: hidden;
  margin-top: 4px;
}

.hl-activity-item__fill {
  position: absolute;
  top: 0;
  bottom: 0;
  left: 0;
  background: var(--accent);
}

.hl-activity-item__fill.is-slide {
  width: 40%;
  animation: hlIslandBar 1.4s var(--ease-inout) infinite;
}

.hl-activity-item__actions {
  display: flex;
  align-items: center;
  gap: 4px;
}

.hl-activity-item__pin-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 22px;
  height: 22px;
  border-radius: 4px;
  border: none;
  background: transparent;
  color: var(--text-muted);
  cursor: pointer;
  transition: color var(--transition), background var(--transition);
}

.hl-activity-item__pin-btn:hover {
  background: var(--surface-hover);
  color: var(--text-primary);
}

.hl-activity-item__pin-btn.is-pinned {
  color: var(--accent);
}

.hl-activity-item__btn {
  border: none;
  background: transparent;
  color: var(--accent);
  font-size: 11px;
  cursor: pointer;
  padding: 2px 6px;
  border-radius: 4px;
}

.hl-activity-item__btn:hover {
  text-decoration: underline;
}

@media (prefers-reduced-motion: reduce) {
  .hl-activity-item__fill.is-slide {
    animation: none;
  }
}
</style>
