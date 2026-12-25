import { request } from '@/api/client'

export interface LocalPlugin {
  id: string
  name: string
  version: string
  description: string
  capabilities: string[]
  enabled: boolean
  source: 'manifest' | 'legacy'
  executable_exists: boolean
  author?: string
  homepage?: string
}

export interface LocalPluginsResponse {
  plugin_dir: string
  plugins: LocalPlugin[]
}

export interface PluginSourcesConfig {
  catalog_urls: string[]
  github_topic_enabled: boolean
  topic: string
}

export interface PluginSourcesPayload {
  catalog_urls: string[]
  github_topic_enabled: boolean
}

export interface DiscoveredCatalogPlugin {
  id: string
  name: string
  version: string
  prerelease: boolean
  description: string
  capabilities: string[]
  homepage?: string
  downloadUrl: string
  sha256: string
  source_url: string
  installed: boolean
  installed_version?: string
}

export interface DiscoveredTopicRepo {
  full_name: string
  name: string
  description: string
  html_url: string
  stargazers_count: number
  updated_at: string
  installed?: boolean
}

export interface PluginDiscoverError {
  source: string
  message: string
}

export interface PluginDiscoverResponse {
  catalog_plugins: DiscoveredCatalogPlugin[]
  topic_repos: DiscoveredTopicRepo[]
  errors: PluginDiscoverError[]
}

export interface InstallRemotePluginPayload {
  id: string
  download_url: string
  sha256?: string
}

export interface UninstallLocalPluginResponse {
  deleted: string
}

export function listPlugins(): Promise<LocalPluginsResponse> {
  return request<LocalPluginsResponse>('GET', '/plugins', undefined, { noCache: true })
}

export function setPluginEnabled(id: string, enabled: boolean): Promise<LocalPlugin> {
  return request<LocalPlugin>('PUT', `/plugins/${encodeURIComponent(id)}/enabled`, { enabled })
}

export function rescanPlugins(): Promise<LocalPluginsResponse> {
  return request<LocalPluginsResponse>('POST', '/plugins/rescan', undefined, { noCache: true })
}

export function getPluginSources(): Promise<PluginSourcesConfig> {
  return request<PluginSourcesConfig>('GET', '/plugins/sources', undefined, { noCache: true })
}

export function savePluginSources(payload: PluginSourcesPayload): Promise<PluginSourcesConfig> {
  return request<PluginSourcesConfig>('PUT', '/plugins/sources', payload)
}

export function discoverPlugins(q?: string): Promise<PluginDiscoverResponse> {
  const trimmed = q?.trim()
  const qs = trimmed ? `?q=${encodeURIComponent(trimmed)}` : ''
  return request<PluginDiscoverResponse>('GET', `/plugins/discover${qs}`, undefined, {
    noCache: true,
  })
}

export function installRemotePlugin(payload: InstallRemotePluginPayload): Promise<LocalPlugin> {
  return request<LocalPlugin>('POST', '/plugins/install-remote', payload, { timeoutMs: 70_000 })
}

export function installGitHubPlugin(repo: string): Promise<LocalPlugin> {
  return request<LocalPlugin>('POST', '/plugins/install-github', { repo }, { timeoutMs: 70_000 })
}

export function uninstallLocalPlugin(id: string): Promise<UninstallLocalPluginResponse> {
  return request<UninstallLocalPluginResponse>('DELETE', `/plugins/${encodeURIComponent(id)}`)
}
