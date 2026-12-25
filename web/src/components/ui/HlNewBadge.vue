<script setup lang="ts">
withDefaults(
  defineProps<{
    /** 胶囊尺寸：sm 用于侧栏/页签/小标题，md 用于页面主标题 */
    size?: 'sm' | 'md'
    /** 悬停说明文案（告知用户此处新增了什么） */
    hint?: string
  }>(),
  { size: 'sm', hint: undefined },
)

defineOptions({ name: 'HlNewBadge' })
</script>

<template>
  <span
    class="hl-new-badge"
    :class="`hl-new-badge--${size}`"
    :title="hint"
    :aria-label="hint || 'NEW'"
  >NEW</span>
</template>

<style scoped>
.hl-new-badge {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
  border-radius: 999px;
  font-weight: 700;
  letter-spacing: 0.06em;
  line-height: 1;
  text-transform: uppercase;
  user-select: none;
  vertical-align: middle;
  color: var(--accent);
  background: linear-gradient(
    135deg,
    color-mix(in srgb, var(--accent) 22%, transparent),
    color-mix(in srgb, var(--accent) 10%, transparent)
  );
  border: 1px solid color-mix(in srgb, var(--accent) 42%, transparent);
  box-shadow: 0 0 8px color-mix(in srgb, var(--accent) 22%, transparent);
}

.hl-new-badge--sm {
  font-size: 9.5px;
  padding: 2px 6px;
}

.hl-new-badge--md {
  font-size: 10.5px;
  padding: 3px 7px;
}
</style>
