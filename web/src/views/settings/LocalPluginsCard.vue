<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import {
  discoverPlugins,
  getPluginSources,
  installGitHubPlugin,
  installRemotePlugin,
  listPlugins,
  rescanPlugins,
  savePluginSources,
  setPluginEnabled,
  uninstallLocalPlugin,
  type DiscoveredCatalogPlugin,
  type DiscoveredTopicRepo,
  type LocalPlugin,
  type PluginDiscoverError,
} from '@/api/plugins'
import {
  HlButton,
  HlEmpty,
  HlIcon,
  HlInput,
  HlPopconfirm,
  HlSkeleton,
  HlSwitch,
  HlTag,
  message,
} from '@/components/ui'
import { errorText } from '@/lib/errorText'
import { useI18n, type MessageKey } from '@/locales'

const { t } = useI18n()

const loading = ref(true)
const rescanning = ref(false)
const togglingId = ref('')
const uninstallingId = ref('')
const errorMsg = ref('')
const pluginDir = ref('')
const plugins = ref<LocalPlugin[]>([])

const catalogUrls = ref<string[]>([])
const githubTopicEnabled = ref(false)
const githubTopic = ref('holdexar-plugin')
const newCatalogUrl = ref('')
const savingSources = ref(false)
const sourcesError = ref('')

const discovering = ref(false)
const hasDiscovered = ref(false)
const searchQuery = ref('')
const discoverError = ref('')
const discoverErrors = ref<PluginDiscoverError[]>([])
const catalogPlugins = ref<DiscoveredCatalogPlugin[]>([])
const topicRepos = ref<DiscoveredTopicRepo[]>([])
const installingId = ref('')
const installingRepo = ref('')
const installErrors = ref<Record<string, string>>({})
const repoInstallErrors = ref<Record<string, string>>({})

const canDiscover = computed(() => catalogUrls.value.length > 0 || githubTopicEnabled.value)
const isInstalling = computed(() => Boolean(installingId.value || installingRepo.value))

function notifyLocalPluginsChanged() {
  window.dispatchEvent(new CustomEvent('holdexar:local-plugins-changed'))
}

function normalizeRepoUrl(url?: string): string {
  return (url ?? '').trim().replace(/\/+$/, '').toLowerCase()
}

function applyResponse(res: { plugin_dir?: string; plugins?: LocalPlugin[] }) {
  pluginDir.value = res.plugin_dir ?? ''
  plugins.value = Array.isArray(res.plugins) ? res.plugins : []
}

function applySourcesResponse(res: {
  catalog_urls?: string[]
  github_topic_enabled?: boolean
  topic?: string
}) {
  catalogUrls.value = Array.isArray(res.catalog_urls) ? res.catalog_urls : []
  githubTopicEnabled.value = Boolean(res.github_topic_enabled)
  if (res.topic) githubTopic.value = res.topic
}

function syncDiscoveredInstalledState() {
  const byId = new Map(plugins.value.map((p) => [p.id.toLowerCase(), p]))
  const installedHomepages = new Set(
    plugins.value.map((p) => normalizeRepoUrl(p.homepage)).filter(Boolean),
  )
  catalogPlugins.value = catalogPlugins.value.map((item) => {
    const local = byId.get(item.id.toLowerCase())
    return {
      ...item,
      installed: Boolean(local),
      installed_version: local?.version,
    }
  })
  topicRepos.value = topicRepos.value.map((repo) => {
    const normHtml = normalizeRepoUrl(repo.html_url)
    const installed =
      byId.has(repo.name.toLowerCase()) ||
      (Boolean(normHtml) && installedHomepages.has(normHtml))
    return {
      ...repo,
      installed,
    }
  })
}

async function load() {
  loading.value = true
  errorMsg.value = ''
  try {
    applyResponse(await listPlugins())
    syncDiscoveredInstalledState()
  } catch (e) {
    errorMsg.value = errorText(e)
  } finally {
    loading.value = false
  }
}

async function loadSources() {
  sourcesError.value = ''
  try {
    applySourcesResponse(await getPluginSources())
  } catch (e) {
    sourcesError.value = errorText(e)
  }
}

async function handleRescan() {
  if (rescanning.value) return
  rescanning.value = true
  errorMsg.value = ''
  try {
    const res = await rescanPlugins()
    applyResponse(res)
    syncDiscoveredInstalledState()
    notifyLocalPluginsChanged()
    message.success(t('settings.localPlugins.rescanned', { n: plugins.value.length }))
  } catch (e) {
    message.error(errorText(e))
  } finally {
    rescanning.value = false
  }
}

async function handleToggle(plugin: LocalPlugin, enabled: boolean) {
  if (togglingId.value) return
  togglingId.value = plugin.id
  try {
    const updated = await setPluginEnabled(plugin.id, enabled)
    const idx = plugins.value.findIndex((p) => p.id === plugin.id)
    if (idx !== -1) plugins.value[idx] = updated
    notifyLocalPluginsChanged()
    message.success(
      t(enabled ? 'settings.localPlugins.enabledToast' : 'settings.localPlugins.disabledToast', {
        name: updated.name || updated.id,
      }),
    )
  } catch (e) {
    message.error(errorText(e))
    await load()
  } finally {
    togglingId.value = ''
  }
}

async function handleUninstall(plugin: LocalPlugin) {
  if (uninstallingId.value) return
  uninstallingId.value = plugin.id
  try {
    await uninstallLocalPlugin(plugin.id)
    await load()
    notifyLocalPluginsChanged()
    message.success(
      t('settings.localPlugins.uninstalledToast', { name: plugin.name || plugin.id }),
    )
  } catch (e) {
    message.error(errorText(e))
  } finally {
    uninstallingId.value = ''
  }
}

async function handleAddCatalogUrl() {
  const url = newCatalogUrl.value.trim()
  if (!url || savingSources.value) return
  if (catalogUrls.value.includes(url)) {
    message.warning(t('settings.localPlugins.catalogDuplicate'))
    return
  }
  savingSources.value = true
  sourcesError.value = ''
  try {
    const saved = await savePluginSources({
      catalog_urls: [...catalogUrls.value, url],
      github_topic_enabled: githubTopicEnabled.value,
    })
    applySourcesResponse(saved)
    newCatalogUrl.value = ''
    message.success(t('settings.localPlugins.catalogAdded'))
  } catch (e) {
    const msg = errorText(e)
    sourcesError.value = msg
    message.error(msg)
  } finally {
    savingSources.value = false
  }
}

async function handleRemoveCatalogUrl(url: string) {
  if (savingSources.value) return
  savingSources.value = true
  sourcesError.value = ''
  try {
    const saved = await savePluginSources({
      catalog_urls: catalogUrls.value.filter((u) => u !== url),
      github_topic_enabled: githubTopicEnabled.value,
    })
    applySourcesResponse(saved)
    message.success(t('settings.localPlugins.catalogRemoved'))
  } catch (e) {
    const msg = errorText(e)
    sourcesError.value = msg
    message.error(msg)
  } finally {
    savingSources.value = false
  }
}

async function handleToggleGithubTopic(enabled: boolean) {
  if (savingSources.value) return
  const prev = githubTopicEnabled.value
  githubTopicEnabled.value = enabled
  savingSources.value = true
  sourcesError.value = ''
  try {
    const saved = await savePluginSources({
      catalog_urls: catalogUrls.value,
      github_topic_enabled: enabled,
    })
    applySourcesResponse(saved)
    message.success(
      t(enabled ? 'settings.localPlugins.githubTopicOn' : 'settings.localPlugins.githubTopicOff'),
    )
  } catch (e) {
    githubTopicEnabled.value = prev
    const msg = errorText(e)
    sourcesError.value = msg
    message.error(msg)
  } finally {
    savingSources.value = false
  }
}

async function handleDiscover() {
  if (discovering.value || !canDiscover.value) return
  discovering.value = true
  discoverError.value = ''
  discoverErrors.value = []
  installErrors.value = {}
  repoInstallErrors.value = {}
  try {
    const res = await discoverPlugins(searchQuery.value)
    catalogPlugins.value = Array.isArray(res.catalog_plugins) ? res.catalog_plugins : []
    topicRepos.value = Array.isArray(res.topic_repos) ? res.topic_repos : []
    discoverErrors.value = Array.isArray(res.errors) ? res.errors : []
    syncDiscoveredInstalledState()
    hasDiscovered.value = true
  } catch (e) {
    discoverError.value = errorText(e)
  } finally {
    discovering.value = false
  }
}

async function handleInstallRemote(item: DiscoveredCatalogPlugin) {
  if (isInstalling.value || !item.downloadUrl) return
  const wasInstalled = item.installed
  installingId.value = item.id
  delete installErrors.value[item.id]
  try {
    const installed = await installRemotePlugin({
      id: item.id,
      download_url: item.downloadUrl,
      sha256: item.sha256 || '',
    })
    await load()
    notifyLocalPluginsChanged()
    message.success(
      t(wasInstalled ? 'settings.localPlugins.updatedToast' : 'settings.localPlugins.installedToast', {
        name: installed.name || installed.id,
      }),
    )
  } catch (e) {
    const msg = errorText(e)
    installErrors.value = { ...installErrors.value, [item.id]: msg }
    message.error(msg)
  } finally {
    installingId.value = ''
  }
}

async function handleInstallGitHub(repo: DiscoveredTopicRepo) {
  if (isInstalling.value || !repo.full_name) return
  const wasInstalled = Boolean(repo.installed)
  installingRepo.value = repo.full_name
  delete repoInstallErrors.value[repo.full_name]
  try {
    const installed = await installGitHubPlugin(repo.full_name)
    await load()
    notifyLocalPluginsChanged()
    message.success(
      t(wasInstalled ? 'settings.localPlugins.updatedToast' : 'settings.localPlugins.installedToast', {
        name: installed.name || installed.id,
      }),
    )
  } catch (e) {
    const msg = errorText(e)
    repoInstallErrors.value = { ...repoInstallErrors.value, [repo.full_name]: msg }
    message.error(msg)
  } finally {
    installingRepo.value = ''
  }
}

async function copyPluginDir() {
  if (!pluginDir.value) return
  try {
    await navigator.clipboard.writeText(pluginDir.value)
    message.success(t('settings.localPlugins.pathCopied'))
  } catch {
    message.error(t('settings.localPlugins.pathCopyFailed'))
  }
}

function capabilityLabel(cap: string): string {
  const key = `settings.localPlugins.cap.${cap}` as MessageKey
  const localized = t(key)
  return localized === key ? cap : localized
}

onMounted(() => {
  void Promise.all([load(), loadSources()])
})
</script>

<template>
  <section class="card local-plugins-card" data-section="settings.section.localPlugins">
    <div class="local-plugins__header">
      <div>
        <div class="section-title">{{ t('settings.section.localPlugins') }}</div>
        <div class="section-desc">{{ t('settings.localPlugins.desc') }}</div>
      </div>
      <HlButton
        art="outline"
        size="sm"
        :loading="rescanning"
        :disabled="loading || rescanning"
        @click="handleRescan"
      >
        <HlIcon v-if="!rescanning" name="refresh" />
        {{ rescanning ? t('settings.localPlugins.rescanning') : t('settings.localPlugins.rescan') }}
      </HlButton>
    </div>

    <div class="local-plugins__notice" role="note">
      <HlIcon name="info" class="local-plugins__notice-icon" />
      <span>{{ t('settings.localPlugins.privacyNotice') }}</span>
    </div>

    <div v-if="pluginDir" class="local-plugins__dir-row">
      <span class="local-plugins__dir-label">{{ t('settings.localPlugins.dirLabel') }}</span>
      <code class="local-plugins__dir-path">{{ pluginDir }}</code>
      <HlButton variant="text" size="sm" @click="copyPluginDir">
        <HlIcon name="copy" />
        {{ t('settings.localPlugins.copyPath') }}
      </HlButton>
    </div>

    <HlSkeleton v-if="loading" variant="text" :rows="3" :count="1" />

    <div v-else-if="errorMsg" class="local-plugins__error" role="alert">
      <span>{{ errorMsg }}</span>
      <HlButton variant="text" size="sm" @click="load">{{ t('common.retry') }}</HlButton>
    </div>

    <div v-else-if="plugins.length" class="local-plugins__list">
      <article v-for="plugin in plugins" :key="plugin.id" class="local-plugins__item">
        <div class="local-plugins__meta">
          <div class="local-plugins__title-row">
            <strong class="local-plugins__name">{{ plugin.name || plugin.id }}</strong>
            <span v-if="plugin.version" class="local-plugins__version">v{{ plugin.version }}</span>
            <HlTag v-if="!plugin.executable_exists" type="danger">
              {{ t('settings.localPlugins.missingExecutable') }}
            </HlTag>
          </div>
          <p v-if="plugin.description" class="section-desc local-plugins__desc">
            {{ plugin.description }}
          </p>
          <div v-if="plugin.capabilities.length" class="local-plugins__caps">
            <HlTag v-for="cap in plugin.capabilities" :key="cap" type="info">
              {{ capabilityLabel(cap) }}
            </HlTag>
          </div>
        </div>
        <div class="local-plugins__control">
          <HlSwitch
            :model-value="plugin.enabled"
            accent
            :disabled="
              togglingId === plugin.id ||
              uninstallingId === plugin.id ||
              !plugin.executable_exists
            "
            :label="
              plugin.enabled
                ? t('settings.localPlugins.statusEnabled')
                : t('settings.localPlugins.statusDisabled')
            "
            @update:model-value="(on: boolean) => handleToggle(plugin, on)"
          />
          <HlPopconfirm
            v-if="plugin.source === 'manifest'"
            :text="
              t('settings.localPlugins.uninstallConfirm', { name: plugin.name || plugin.id })
            "
            :confirm-label="t('settings.localPlugins.uninstall')"
            @confirm="handleUninstall(plugin)"
          >
            <HlButton
              variant="text"
              size="sm"
              class="local-plugins__uninstall-btn"
              :loading="uninstallingId === plugin.id"
              :disabled="Boolean(uninstallingId)"
            >
              <HlIcon v-if="uninstallingId !== plugin.id" name="delete" />
              {{
                uninstallingId === plugin.id
                  ? t('settings.localPlugins.uninstalling')
                  : t('settings.localPlugins.uninstall')
              }}
            </HlButton>
          </HlPopconfirm>
        </div>
      </article>
    </div>

    <div v-else class="local-plugins__empty">
      <HlEmpty size="sm" icon="" :text="t('settings.localPlugins.emptyTitle')" />
      <p class="section-desc local-plugins__empty-hint">
        {{ t('settings.localPlugins.emptyHint') }}
      </p>
    </div>

    <div class="local-plugins__sources">
      <div class="local-plugins__header">
        <div>
          <div class="local-plugins__subtitle">{{ t('settings.localPlugins.sourcesTitle') }}</div>
          <div class="section-desc">{{ t('settings.localPlugins.sourcesDesc') }}</div>
        </div>
        <HlButton
          art="outline"
          size="sm"
          :loading="discovering"
          :disabled="discovering || !canDiscover"
          @click="handleDiscover"
        >
          <HlIcon v-if="!discovering" name="refresh" />
          {{
            discovering
              ? t('settings.localPlugins.discovering')
              : t('settings.localPlugins.discover')
          }}
        </HlButton>
      </div>

      <div class="local-plugins__url-form">
        <HlInput
          v-model="searchQuery"
          class="local-plugins__url-input"
          :placeholder="t('settings.localPlugins.searchPlaceholder')"
          :disabled="discovering"
          @keydown.enter="handleDiscover"
        />
        <HlButton
          art="outline"
          size="sm"
          :loading="discovering"
          :disabled="discovering || !canDiscover"
          @click="handleDiscover"
        >
          <HlIcon v-if="!discovering" name="search" />
          {{
            discovering
              ? t('settings.localPlugins.searching')
              : t('settings.localPlugins.search')
          }}
        </HlButton>
      </div>

      <div class="local-plugins__url-form">
        <HlInput
          v-model="newCatalogUrl"
          class="local-plugins__url-input"
          inputmode="url"
          :placeholder="t('settings.localPlugins.catalogUrlPlaceholder')"
          :disabled="savingSources"
          @keydown.enter="handleAddCatalogUrl"
        />
        <HlButton
          art="outline"
          size="sm"
          :loading="savingSources"
          :disabled="savingSources || !newCatalogUrl.trim()"
          @click="handleAddCatalogUrl"
        >
          <HlIcon v-if="!savingSources" name="plus" />
          {{ t('settings.localPlugins.addCatalog') }}
        </HlButton>
      </div>

      <ul v-if="catalogUrls.length" class="local-plugins__url-list">
        <li v-for="url in catalogUrls" :key="url" class="local-plugins__url-item">
          <code class="local-plugins__url-text">{{ url }}</code>
          <HlButton
            variant="text"
            size="sm"
            :disabled="savingSources"
            @click="handleRemoveCatalogUrl(url)"
          >
            <HlIcon name="delete" />
            {{ t('settings.localPlugins.removeCatalog') }}
          </HlButton>
        </li>
      </ul>

      <div class="local-plugins__topic-row">
        <HlSwitch
          :model-value="githubTopicEnabled"
          accent
          :disabled="savingSources"
          :label="t('settings.localPlugins.githubTopicLabel', { topic: githubTopic })"
          @update:model-value="handleToggleGithubTopic"
        />
        <p class="section-desc local-plugins__topic-hint">
          {{ t('settings.localPlugins.githubTopicHint') }}
        </p>
      </div>

      <div v-if="sourcesError" class="local-plugins__error" role="alert">
        <span>{{ sourcesError }}</span>
      </div>

      <p v-if="!canDiscover" class="section-desc local-plugins__discover-hint">
        {{ t('settings.localPlugins.discoverHintEmpty') }}
      </p>

      <div v-if="discoverError" class="local-plugins__error" role="alert">
        <span>{{ discoverError }}</span>
      </div>

      <div v-if="discoverErrors.length" class="local-plugins__discover-errors" role="alert">
        <div
          v-for="(err, idx) in discoverErrors"
          :key="`${err.source}-${idx}`"
          class="local-plugins__discover-error-row"
        >
          <HlIcon name="warning" class="local-plugins__notice-icon" />
          <span>
            <code v-if="err.source">{{ err.source }}</code>
            <template v-if="err.source"> — </template>
            {{ err.message }}
          </span>
        </div>
      </div>

      <div v-if="catalogPlugins.length" class="local-plugins__sublist">
        <div class="local-plugins__sublist-title">
          {{ t('settings.localPlugins.discoveredCatalogTitle', { n: catalogPlugins.length }) }}
        </div>
        <div class="local-plugins__list">
          <article
            v-for="item in catalogPlugins"
            :key="`${item.source_url}::${item.id}`"
            class="local-plugins__item"
          >
            <div class="local-plugins__meta">
              <div class="local-plugins__title-row">
                <strong class="local-plugins__name">{{ item.name || item.id }}</strong>
                <span v-if="item.version" class="local-plugins__version">v{{ item.version }}</span>
                <HlTag v-if="item.prerelease" type="warning">
                  {{ t('settings.localPlugins.prereleaseBadge') }}
                </HlTag>
                <HlTag v-if="item.installed" type="success">
                  {{ t('settings.localPlugins.installedBadge') }}
                </HlTag>
              </div>
              <p v-if="item.description" class="section-desc local-plugins__desc">
                {{ item.description }}
              </p>
              <div class="local-plugins__caps">
                <HlTag v-for="cap in item.capabilities" :key="cap" type="info">
                  {{ capabilityLabel(cap) }}
                </HlTag>
                <a
                  v-if="item.homepage"
                  :href="item.homepage"
                  target="_blank"
                  rel="noopener noreferrer"
                  class="local-plugins__ext-link"
                >
                  <HlIcon name="globe" :size="12" />
                  {{ t('settings.localPlugins.openHomepage') }}
                </a>
              </div>
              <div v-if="installErrors[item.id]" class="local-plugins__item-error" role="alert">
                {{ installErrors[item.id] }}
              </div>
            </div>
            <div class="local-plugins__control">
              <HlButton
                art="outline"
                size="sm"
                :loading="installingId === item.id"
                :disabled="isInstalling || !item.downloadUrl"
                @click="handleInstallRemote(item)"
              >
                <HlIcon v-if="installingId !== item.id" name="download" />
                {{
                  installingId === item.id
                    ? item.installed
                      ? t('settings.localPlugins.updating')
                      : t('settings.localPlugins.installing')
                    : item.installed
                      ? t('settings.localPlugins.update')
                      : t('settings.localPlugins.install')
                }}
              </HlButton>
            </div>
          </article>
        </div>
      </div>

      <div v-if="topicRepos.length" class="local-plugins__sublist">
        <div class="local-plugins__sublist-title">
          {{ t('settings.localPlugins.discoveredTopicTitle', { n: topicRepos.length }) }}
        </div>
        <div class="local-plugins__list">
          <article v-for="repo in topicRepos" :key="repo.full_name" class="local-plugins__item">
            <div class="local-plugins__meta">
              <div class="local-plugins__title-row">
                <HlIcon name="github" :size="14" />
                <strong class="local-plugins__name">{{ repo.full_name }}</strong>
                <span v-if="repo.stargazers_count > 0" class="local-plugins__stars">
                  <HlIcon name="star" :size="12" />
                  {{ repo.stargazers_count }}
                </span>
                <HlTag v-if="repo.installed" type="success">
                  {{ t('settings.localPlugins.installedBadge') }}
                </HlTag>
              </div>
              <p v-if="repo.description" class="section-desc local-plugins__desc">
                {{ repo.description }}
              </p>
              <div
                v-if="repoInstallErrors[repo.full_name]"
                class="local-plugins__item-error"
                role="alert"
              >
                {{ repoInstallErrors[repo.full_name] }}
              </div>
            </div>
            <div class="local-plugins__control">
              <a
                :href="repo.html_url"
                target="_blank"
                rel="noopener noreferrer"
                class="local-plugins__ext-link"
              >
                <HlIcon name="github" :size="13" />
                {{ t('settings.localPlugins.openGithub') }}
              </a>
              <HlButton
                art="outline"
                size="sm"
                :loading="installingRepo === repo.full_name"
                :disabled="isInstalling"
                @click="handleInstallGitHub(repo)"
              >
                <HlIcon v-if="installingRepo !== repo.full_name" name="download" />
                {{
                  installingRepo === repo.full_name
                    ? repo.installed
                      ? t('settings.localPlugins.updating')
                      : t('settings.localPlugins.installing')
                    : repo.installed
                      ? t('settings.localPlugins.update')
                      : t('settings.localPlugins.install')
                }}
              </HlButton>
            </div>
          </article>
        </div>
      </div>

      <p
        v-if="
          hasDiscovered &&
          !discovering &&
          !catalogPlugins.length &&
          !topicRepos.length &&
          !discoverErrors.length &&
          !discoverError
        "
        class="section-desc local-plugins__discover-hint"
      >
        {{ t('settings.localPlugins.discoverEmpty') }}
      </p>
    </div>
  </section>
</template>

<style scoped>
.local-plugins-card {
  padding: 20px 24px;
  display: flex;
  flex-direction: column;
  gap: 14px;
}

.local-plugins__header {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
}

.local-plugins__notice {
  display: flex;
  align-items: flex-start;
  gap: 8px;
  padding: 10px 12px;
  border: 1px solid var(--border-soft);
  border-radius: var(--radius);
  background: var(--bg-soft);
  font-size: 12.5px;
  line-height: 1.5;
  color: var(--text-secondary);
}

.local-plugins__notice-icon {
  flex-shrink: 0;
  margin-top: 2px;
  color: var(--text-muted);
}

.local-plugins__dir-row {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
  font-size: 12.5px;
}

.local-plugins__dir-label {
  color: var(--text-muted);
  flex-shrink: 0;
}

.local-plugins__dir-path {
  font-family: var(--font-mono, monospace);
  font-size: 12px;
  padding: 2px 8px;
  border: 1px solid var(--border-soft);
  border-radius: var(--radius);
  background: var(--bg-soft);
  color: var(--text-primary);
  word-break: break-all;
}

.local-plugins__error {
  display: flex;
  align-items: center;
  gap: 8px;
  color: var(--danger);
  font-size: 13px;
}

.local-plugins__list {
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.local-plugins__item {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 16px;
  padding: 12px 14px;
  border: 1px solid var(--border-soft);
  border-radius: var(--radius);
  background: var(--bg-soft);
}

.local-plugins__meta {
  min-width: 0;
  flex: 1;
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.local-plugins__title-row {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}

.local-plugins__name {
  font-size: 13.5px;
  color: var(--text-primary);
}

.local-plugins__version {
  font-size: 12px;
  font-family: var(--font-mono, monospace);
  color: var(--text-muted);
}

.local-plugins__desc {
  margin: 0;
}

.local-plugins__caps {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
}

.local-plugins__control {
  flex-shrink: 0;
  display: flex;
  align-items: center;
  gap: 10px;
  padding-top: 2px;
}

.local-plugins__control :deep(.hl-popconfirm) {
  left: auto;
  right: 0;
}

.local-plugins__uninstall-btn {
  color: var(--danger);
}

.local-plugins__empty {
  padding: 8px 0 4px;
  text-align: center;
}

.local-plugins__empty-hint {
  margin: 4px auto 0;
  max-width: 540px;
}

.local-plugins__sources {
  margin-top: 6px;
  padding-top: 16px;
  border-top: 1px solid var(--border-soft);
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.local-plugins__subtitle {
  font-size: 14px;
  font-weight: 600;
  color: var(--text-primary);
}

.local-plugins__url-form {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}

.local-plugins__url-input {
  flex: 1;
  min-width: 240px;
}

.local-plugins__url-list {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.local-plugins__url-item {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  padding: 6px 10px;
  border: 1px solid var(--border-soft);
  border-radius: var(--radius);
  background: var(--bg-soft);
}

.local-plugins__url-text {
  font-family: var(--font-mono, monospace);
  font-size: 12px;
  color: var(--text-primary);
  word-break: break-all;
}

.local-plugins__topic-row {
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.local-plugins__topic-hint,
.local-plugins__discover-hint {
  margin: 0;
}

.local-plugins__discover-errors {
  display: flex;
  flex-direction: column;
  gap: 6px;
  padding: 10px 12px;
  border: 1px solid var(--danger);
  border-radius: var(--radius);
  background: var(--bg-soft);
  font-size: 12.5px;
  color: var(--danger);
}

.local-plugins__discover-error-row {
  display: flex;
  align-items: flex-start;
  gap: 8px;
}

.local-plugins__sublist {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.local-plugins__sublist-title {
  font-size: 12.5px;
  font-weight: 600;
  color: var(--text-secondary);
}

.local-plugins__ext-link {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  font-size: 12.5px;
  color: var(--accent);
  text-decoration: none;
}

.local-plugins__ext-link:hover {
  text-decoration: underline;
}

.local-plugins__stars {
  display: inline-flex;
  align-items: center;
  gap: 3px;
  font-size: 12px;
  color: var(--text-muted);
}

.local-plugins__item-error {
  font-size: 12.5px;
  color: var(--danger);
  margin-top: 2px;
}
</style>
