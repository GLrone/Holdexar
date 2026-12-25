<script setup lang="ts">
import { ref, watch } from 'vue'
import { gamesApi } from '@/api/client'
import { aliasRevision } from '@/composables/useGameMatches'
import { HlButton, HlDialog, HlIcon, HlInput, message } from '@/components/ui'
import { errorText } from '@/lib/errorText'
import { useI18n } from '@/locales'

const props = defineProps<{ appid: number }>()
const { t } = useI18n()
const open = ref(false)
const draft = ref<string[]>([])
const saving = ref(false)
watch(() => props.appid, () => { open.value = false })

async function edit() {
  const id = props.appid
  try {
    const { aliases } = await gamesApi.aliases(id)
    if (props.appid !== id) return
    draft.value = aliases.length ? aliases : ['']
    open.value = true
  } catch (e) {
    message.error(errorText(e))
  }
}

async function save() {
  if (saving.value) return
  saving.value = true
  try {
    await gamesApi.saveAliases(props.appid, draft.value.map(s => s.trim()).filter(Boolean))
    aliasRevision.value++
    open.value = false
    message.success(t('library.aliases.saved'))
  } catch (e) {
    message.error(errorText(e))
  } finally {
    saving.value = false
  }
}
</script>

<template>
  <HlButton size="sm" variant="ghost" aria-haspopup="dialog" :disabled="saving" @click="edit">
    <HlIcon name="tag" :size="14" /> {{ t('library.aliases.title') }}
  </HlButton>
  <HlDialog v-model="open" :title="t('library.aliases.title')" :mask-closable="false">
    <p class="alias-hint">{{ t('library.aliases.hint') }}</p>
    <div v-for="(_, i) in draft" :key="i" class="alias-row">
      <HlInput
        v-model="draft[i]" :aria-label="t('library.aliases.input', { n: i + 1 })"
        :placeholder="t('library.aliases.example')" :disabled="saving" autocomplete="off" :spellcheck="false"
      />
      <HlButton
        size="sm" variant="ghost" :aria-label="t('library.aliases.removeLabel', { n: i + 1 })"
        :disabled="saving" @click="draft.splice(i, 1)"
      >{{ t('library.aliases.remove') }}</HlButton>
    </div>
    <HlButton size="sm" :disabled="saving || draft.length >= 32" @click="draft.push('')">
      <HlIcon name="plus" :size="14" /> {{ t('library.aliases.add') }}
    </HlButton>
    <template #footer>
      <HlButton :disabled="saving" @click="open = false">{{ t('common.cancel') }}</HlButton>
      <HlButton variant="primary" :loading="saving" @click="save">{{ t('common.save') }}</HlButton>
    </template>
  </HlDialog>
</template>

<style scoped>
.alias-hint { margin: 0 0 16px; padding: 12px 14px; line-height: 1.6; font-size: 13px; color: var(--text-secondary); background: var(--accent-a08); border-radius: var(--radius); }
.alias-row :deep(.hl-input-wrap) { width: 100%; }
.alias-row { display: grid; grid-template-columns: minmax(0, 1fr) auto; gap: 8px; margin-bottom: 8px; }
</style>
