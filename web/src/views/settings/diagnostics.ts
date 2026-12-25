import type { SystemDiagnosticsResponse } from '@/api/client'
import type { MessageKey } from '@/locales'

const modes = new Map<string, MessageKey>([
  ['direct_only', 'proxies.strategy.directOnly.label'],
  ['direct_first', 'proxies.strategy.directFirst.label'],
  ['proxy_only', 'proxies.strategy.proxyOnly.label'],
  ['proxy_first', 'proxies.strategy.proxyFirst.label'],
])
const cycles = new Map<string, MessageKey>([
  ['planning', 'crawl.status.running'],
  ['running', 'crawl.status.running'],
  ['repairing', 'crawl.status.running'],
  ['finalizing', 'crawl.status.running'],
  ['completed', 'crawl.status.done'],
  ['failed', 'crawl.status.failed'],
  ['partial', 'settings.help.partialCycle'],
  ['cancelled', 'crawl.status.stopped'],
])

// Only validated values and local labels may reach the page or clipboard.
export function readDiagnostics(data: SystemDiagnosticsResponse) {
  const { identity, generated_at: time, signals } = data
  const version = identity?.app_version
  const exits = identity?.pool_available_exits
  const last = data.cycles?.last
  const mode = modes.get(identity?.strategy)
  const cycle = last === null ? 'settings.help.noCycle' : cycles.get(last?.status ?? '')
  const notices = new Map<MessageKey, string>()
  const sections = [identity, data.cycles, data.job_runs, data.write_ledger, data.backlog]
  if (!mode || !cycle || !Array.isArray(signals) || sections.some(section => !section || 'error' in section)) {
    notices.set('settings.help.incomplete', '/logs')
  }
  for (const signal of Array.isArray(signals) ? signals : []) {
    switch (signal?.code) {
      case 'last_cycle_failed': notices.set('settings.help.lastCycle', '/crawl#crawl.section.jobs'); break
      case 'write_lock_wait_high': notices.set('settings.help.slow', '/logs'); break
      case 'job_runs_failed': notices.set('settings.help.jobs', '/proxies#proxies.section.jobruns'); break
      case 'missing_backlog': notices.set('settings.help.pending', '/crawl#crawl.section.start'); break
      case 'proxy_pool_unavailable': notices.set('settings.help.noExits', '/proxies#proxies.section.clash'); break
      case 'network_hijacked':
        notices.set(identity?.strategy === 'direct_only' ? 'settings.help.networkDirect' : 'settings.help.networkPaused', '/proxies#proxies.section.routing')
        break
      default: notices.set('settings.help.other', '/logs')
    }
  }
  return {
    time: typeof time === 'string' && /^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d$/.test(time) ? time.replace('T', ' ') : '',
    version: typeof version === 'string' && /^v?\d{1,3}\.\d{1,3}\.\d{1,3}$/.test(version) ? version : null,
    exits: Number.isSafeInteger(exits) && exits >= 0 && exits <= 999999 ? exits : null,
    mode: mode ?? 'settings.help.unknown',
    cycle: cycle ?? 'settings.help.unknown',
    notices: Array.from(notices, ([key, to]) => ({ key, to })),
  } as const
}

export function diagnosticSummary(result: ReturnType<typeof readDiagnostics>, t: (key: MessageKey) => string) {
  const unavailable = t('settings.help.unknown')
  const fields = [
    [t('settings.help.version'), result.version ?? unavailable],
    [t('settings.help.network'), t(result.mode)],
    [t('settings.help.exits'), result.exits ?? unavailable],
    [t('settings.help.cycle'), t(result.cycle)],
  ]
  const details = result.notices.length ? result.notices.map(({ key }) => t(key)) : [t('settings.help.clear')]
  return { fields, text: ['Holdexar', ...fields.map(row => row.join(' · ')), ...details].join('\n') }
}
