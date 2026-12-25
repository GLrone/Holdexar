/* English 词典 · family —— views/family/Index.vue（与 zh-CN/family.ts 同构，key 必须逐一对齐）。
   术语锁定：Family / family library / shared library（另一个集合）/ contribution split / acquisition heatmap /
   value insights / Member insights / Purchase activity / Play activity / Exclusive。
   不变量：family.member.recent30 口径是入库非游玩，用 "Acquired in last 30 days"、不用 active；
   family.role.family（'Family'）与 family.role.familyMember（'family member'）是长短分工，不统一成一条。 */

import type { MessageKey } from '../zh-CN'

const family: Partial<Record<MessageKey, string>> = {
  /* Module head (shared by the data-section anchor and the title) */
  'family.section.module': 'Steam family library',
  'family.section.activity': 'Family activity',
  'family.module.sub': 'Up to 6 members · Contribution / Heatmap / Purchases / Wishlist',

  /* Tabs */
  'family.tab.contrib': 'Contribution split',
  'family.tab.heat': 'Acquisition heatmap',
  'family.tab.value': 'Value insights',
  'family.tab.insights': 'Member insights',
  'family.tab.buy': 'Purchase activity',
  'family.tab.play': 'Play activity',
  'family.tab.wish': 'Family wishlist',
  'family.tab.lib': 'Family library',

  /* Roles (D8: short 'Family' for the badge, 'family member' in prose) */
  'family.role.primary': 'Primary',
  'family.role.family': 'Family',
  'family.role.familyMember': 'family member',

  /* Member row */
  'family.member.unnamed': 'Member {id}',
  'family.member.friendCode': 'Steam friend code · {code}',
  'family.member.notLinked': 'Not linked',
  'family.member.owned': 'Owned {n}',
  'family.member.exclusive': 'Exclusive {n}',
  'family.member.recent30': 'Acquired in last 30 days {n}',
  'family.member.remove': 'Remove',
  'family.member.removeConfirm': 'Remove {name}? Tracking stops: manual entries are deleted, Steam family members are excluded from sync.',
  'family.remove.failed': 'Failed to remove member: {err}',

  /* Region popover */
  'family.regionPop.who': '{role} · currently {region}',
  'family.regionPop.search': 'Search regions (name / code)…',
  'family.regionPop.empty': 'No matching regions',

  /* Sync family group (multi-account discovery) */
  'family.action.syncing': 'Syncing…',
  'family.action.sync': '⟳ Sync family group',
  'family.sync.all': 'Synced {n} family group(s) — members now tracked',
  'family.sync.none': 'None of the bound accounts is in a Steam family',
  'family.sync.partial': 'Synced {joined} family group(s); {failed} account(s) failed — retry later',
  'family.group.unnamed': 'Unnamed',
  'family.group.notJoined': 'This account is not in any Steam family (max 6 members — create or join one in the Steam client)',
  'family.group.notSynced': 'Family not synced for this account yet — hit “Sync family group” to start',

  /* Member region (server-resolved: manual > wallet > profile country; no CN fallback) */
  'family.member.regionUnset': 'Region unset',

  /* Add member */
  'family.add.placeholder': 'Enter a Steam friend code or SteamID64',
  'family.identity.save': 'Save as my SteamID',
  'family.identity.saving': 'Saving your SteamID',
  'family.identity.hint': 'Save your own ID locally. Sign in to Steam to sync your family.',
  'family.identity.saved': 'SteamID {id} saved. Sign in on the account page.',
  'family.add.needInput': 'Enter a friend code or SteamID64 first — the account must resolve before it can be added',
  'family.add.trackFailed': 'Added to the list, but tracking failed: {err}',
  'family.add.success': 'Added {name} — now tracked in Following. Link a cookie and run “Sync family group” to fill in the rest.',
  'family.add.failed': 'Failed to add member: {err}',
  'family.add.confirming': 'Adding…',
  'family.add.action': 'Add',
  'family.add.invite': '＋ Add to local family list ({n} / 6 — room for {left} more, drag to reorder)',

  /* Friend-code resolve preview */
  'family.resolve.loading': 'Resolving account…',
  'family.resolve.noName': '(no nickname — profile may be private)',
  'family.resolve.ok': 'Resolved · press Enter or click Add',
}

export default family
