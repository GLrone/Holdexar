/* English 词典 · toolbox —— views/toolbox/Index.vue（与 zh-CN/toolbox.ts 同构，key 必须逐一对齐）。 */

import type { MessageKey } from '../zh-CN'

const toolbox: Partial<Record<MessageKey, string>> = {
  /* Tabs */
  'toolbox.tab.cdk': 'Bulk CDK activation',

  /* Section anchors (data-section value = module title) */
  'toolbox.section.cdk': 'Bulk CDK activation',

  /* Account switcher */
  'toolbox.account.noNickname': 'Nickname not synced',
  'toolbox.account.optionLabel': '{name} · Friend code {code}',
  'toolbox.account.switched': 'Account switched — the activation quota starts over for it',

  /* Bulk CDK activation */
  'toolbox.cdk.subtitle':
    'Calls the real Steam activation endpoint (signed-in cookie) · 9 keys per batch · 20s between batches · Results carry SubID + edition name',

  'toolbox.cdk.needCookie.title': 'Activation requires a signed-in Steam account',
  'toolbox.cdk.needCookie.hint':
    'Click “Sign in with password” on the Steam Account page (or paste credentials) to bulk-activate right here',
  'toolbox.cdk.needCookie.action': 'Go to Steam Account page',
  'toolbox.cdk.quotaMissing':
    'No Steam account bound yet — sign in on the Steam Account page before activating',
  'toolbox.cdk.bindFirst': 'Sign in on the Steam Account page before activating',

  /* Input and progress */
  'toolbox.cdk.input.title': 'Activation keys (one per line)',
  'toolbox.cdk.input.placeholder':
    'Bulk activation: paste any block of text and XXXXX-XXXXX-XXXXX keys are picked out automatically',
  'toolbox.cdk.start': 'Start',
  'toolbox.cdk.reset': 'Reset',
  'toolbox.cdk.resetDone': 'Activation status reset. Your input is unchanged.',
  'toolbox.cdk.enterCodes': 'Enter a valid activation code first.',
  'toolbox.cdk.noResults': 'No package details to copy yet.',
  'toolbox.cdk.copiedCount': 'Copied {n} package details',
  'toolbox.cdk.batch.label': 'Batch {current} / {total}',

  'toolbox.cdk.progress.ready': 'Ready · not started',
  'toolbox.cdk.progress.running': 'Activating',
  'toolbox.cdk.progress.batchWait': 'Waiting 20s between batches (Steam attempt limit)',
  'toolbox.cdk.progress.done': 'Activation complete',
  'toolbox.cdk.progress.limitReached':
    'This account has hit its activation limit (10 per 30 minutes) — switch accounts to start over, or try again later',
  'toolbox.cdk.progress.noCookie': 'No Steam account bound',

  'toolbox.cdk.limit.hint':
    'Activation limit is per account: 10 attempts per 30 minutes, success or not · switching accounts resets it · up to 9 keys per batch',
  'toolbox.cdk.limit.used': 'Used {used} / {total} on this account',

  /* Queue */
  'toolbox.cdk.queue.title': 'Activation queue',
  'toolbox.cdk.queue.empty': 'Paste keys on the left and the queue shows up here',

  /* Statuses */
  'toolbox.cdk.status.wait': 'Waiting',
  'toolbox.cdk.status.doing': 'Activating',
  'toolbox.cdk.status.queueOk': 'Activated',
  'toolbox.cdk.status.ok': 'Success',
  'toolbox.cdk.status.own': 'Already owned',
  'toolbox.cdk.status.fail': 'Failed',
  'toolbox.cdk.summary.fail': 'Invalid / failed',
  'toolbox.cdk.summary.own': 'Owned / duplicate',

  /* Results table */
  'toolbox.cdk.result.title': 'Activation results',
  'toolbox.cdk.result.copyTitle': 'Copy all SubIDs + edition names (one per line)',
  'toolbox.cdk.result.col.index': '#',
  'toolbox.cdk.result.col.result': 'Result',
  'toolbox.cdk.result.col.detail': 'Details',
  'toolbox.cdk.result.col.game': 'Game / edition',
  'toolbox.cdk.raw.expand': 'Show the raw Steam response',
  'toolbox.cdk.raw.collapse': 'Hide the raw Steam response',
  'toolbox.cdk.failNoResult': 'Activation failed (no result in the response)',

  /* Completion toasts */
  'toolbox.cdk.done.ok': 'Done: {ok} activated · {own} already owned',
  'toolbox.cdk.done.okSkipped':
    'Done: {ok} activated · {own} already owned · {skipped} skipped (quota)',
  'toolbox.cdk.done.partial': 'Done: {ok} activated · {own} already owned · {fail} failed',
  'toolbox.cdk.done.partialSkipped':
    'Done: {ok} activated · {own} already owned · {fail} failed · {skipped} skipped',
  'toolbox.cdk.done.allFailed': 'Every activation failed ({fail}) — see the result list',
  'toolbox.cdk.done.allFailedSkipped':
    'Every activation failed ({fail}) — see the result list · {skipped} skipped (quota)',

  /* Activation history (server-side ledger: successes, already-owned, failures and free claims all kept) */
  'toolbox.cdk.history.title': 'Activation history',
  'toolbox.cdk.history.count': '{n} in total',
  'toolbox.cdk.history.loading': 'Loading history…',
  'toolbox.cdk.history.empty': 'No activation records yet',
  'toolbox.cdk.history.col.time': 'Time',
  'toolbox.cdk.history.col.result': 'Result',
  'toolbox.cdk.history.col.key': 'Key',
  'toolbox.cdk.history.col.item': 'Item',
  'toolbox.cdk.history.col.account': 'Account',
  'toolbox.cdk.history.col.detail': 'Notes',
  'toolbox.cdk.history.freeItem': 'Free claim · SubID {subid}',
  'toolbox.cdk.history.search': 'Search key, item, notes, account',
  'toolbox.cdk.history.emptyFiltered': 'No matching records',
  'toolbox.cdk.history.copy.title': 'Click to copy key',
  'toolbox.cdk.history.copied': 'Key copied',
  'toolbox.cdk.removeOk': 'Remove succeeded',
  'toolbox.cdk.removeOk.title': 'Remove keys that succeeded this run from the input, handy before switching accounts',
  'toolbox.cdk.okBadge.title': 'Activated successfully before · click for records',
  'toolbox.cdk.okBadge.records': 'Past success records for this key',
  'toolbox.cdk.history.loadMore': 'Load more',
  'toolbox.copy.failedHint': 'Copy failed — check browser clipboard permission and retry',
}

export default toolbox
