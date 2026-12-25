import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { afterEach, beforeEach, test } from 'node:test'

import { activityManager } from '../src/components/ui/activity/activityManager.ts'
import { islandController } from '../src/components/ui/activity/islandController.ts'
import { beginTask, dropNotice, endTask, pushNotice, updateNotice, updateTask } from '../src/components/ui/island.ts'

beforeEach(() => {
  activityManager.clear()
  islandController.setHovered(false)
  islandController.collapseExpanded()
  islandController.setOverview(false)
})
afterEach(() => activityManager.clear())

const notice = { tone: 'info' as const, text: 'Notice', detail: '', sticky: false,
  duration: 0, retry: null, to: '', toLabel: '' }

test('new results supersede only successful notices for the same action', () => {
  const first = pushNotice({ ...notice, tone: 'success', replaceKey: 'board', text: '414', duration: 2400 })
  const progress = pushNotice({ ...notice, sticky: true, tone: 'progress', replaceKey: 'board' })
  const other = pushNotice({ ...notice, tone: 'success', replaceKey: 'bundle' })
  const failure = pushNotice({ ...notice, tone: 'error', replaceKey: 'board' })
  const last = pushNotice({ ...notice, tone: 'success', replaceKey: 'board', text: '252', duration: 2400 })
  assert.equal(activityManager.get(`notice:${first}`), undefined)
  for (const id of [progress, other, failure]) assert.ok(activityManager.get(`notice:${id}`))
  assert.equal(activityManager.get(`notice:${last}`)?.title, '252')
})

for (const [tone, interaction] of (['success', 'warning', 'info'] as const)
  .flatMap(tone => (['hover', 'expanded'] as const).map(interaction => [tone, interaction] as const))) {
  test(`notice lifetime: light ${tone} expires on schedule even under ${interaction}`, (t) => {
    t.mock.timers.enable({ apis: ['setTimeout'] })
    const id = pushNotice({ ...notice, tone, duration: 2400 })
    t.mock.timers.tick(1000)
    if (interaction === 'hover') islandController.setHovered(true)
    else islandController.openMain()
    t.mock.timers.tick(3000)
    assert.equal(activityManager.get(`notice:${id}`), undefined)
    islandController.setHovered(false)
    islandController.collapseExpanded()
    assert.equal(activityManager.count, 0)
    assert.equal(islandController.primaryActivity, null)
    assert.equal(islandController.expandedActivity, null)
  })
}

for (const interaction of ['hover', 'expanded'] as const) {
  test(`notice lifetime: error survives ${interaction} and expires after release`, (t) => {
    t.mock.timers.enable({ apis: ['setTimeout'] })
    const id = pushNotice({ ...notice, tone: 'error', duration: 2400 })
    t.mock.timers.tick(1000)
    if (interaction === 'hover') islandController.setHovered(true)
    else islandController.openMain()
    t.mock.timers.tick(3000)
    assert.ok(activityManager.get(`notice:${id}`))
    islandController.setHovered(false)
    islandController.collapseExpanded()
    t.mock.timers.tick(2399)
    assert.ok(activityManager.get(`notice:${id}`))
    t.mock.timers.tick(1)
    assert.equal(activityManager.count, 0)
    assert.equal(islandController.primaryActivity, null)
    assert.equal(islandController.expandedActivity, null)
  })
}

test('notice adapter: any removal is final and updates cannot resurrect it', () => {
  const id = pushNotice({ ...notice, text: 'Saved', iconImageUrl: 'https://example.test/cover.jpg' })
  assert.equal(activityManager.get(`notice:${id}`)?.iconImageUrl, 'https://example.test/cover.jpg')
  updateNotice(id, 'Updated')
  assert.equal(islandController.primaryActivity?.title, 'Updated')
  activityManager.remove(`notice:${id}`)
  updateNotice(id, 'Late update')
  dropNotice(id)
  assert.equal(activityManager.count, 0)
  assert.equal(islandController.primaryActivity, null)
})

test('notice adapter: unrelated messages and queue overflow leave each progress handle intact', () => {
  beginTask('bills-sync', 'Syncing')
  const loading = pushNotice({ ...notice, sticky: true, tone: 'progress' })
  const other = pushNotice({ ...notice, sticky: true, tone: 'progress' })
  const ids = Array.from({ length: 6 }, () => pushNotice(notice))
  assert.deepEqual(activityManager.activities.filter(a => a.source === 'notice' && a.status !== 'running').map(a => a.id),
    ids.slice(-4).map(id => `notice:${id}`))
  assert.ok(activityManager.get('task:bills-sync'))
  updateNotice(loading, 'Still running')
  assert.equal(activityManager.get(`notice:${loading}`)?.title, 'Still running')
  dropNotice(loading)
  assert.equal(activityManager.get(`notice:${loading}`), undefined)
  assert.ok(activityManager.get(`notice:${other}`))
  dropNotice(other)
  assert.equal(activityManager.activities.filter(a => a.source === 'notice').length, 4)
})

for (const count of [0, 1, 2, 4]) {
  test(`notice: each result gets its full text duration alongside ${count} running tasks`, (t) => {
    t.mock.timers.enable({ apis: ['setTimeout'] })
    for (let index = 0; index < count; index++) beginTask(String(index), 'Active')
    const original = islandController.layout
    pushNotice({ ...notice, text: 'First', tone: 'success', duration: 100 })
    t.mock.timers.tick(20)
    pushNotice({ ...notice, text: 'Second', tone: 'warning', duration: 100 })
    t.mock.timers.tick(79)
    assert.equal(islandController.primaryActivity?.title, 'First')
    t.mock.timers.tick(1)
    assert.equal(islandController.primaryActivity?.title, 'Second')
    t.mock.timers.tick(99)
    assert.equal(islandController.primaryActivity?.title, 'Second')
    t.mock.timers.tick(1)
    assert.deepEqual(islandController.layout, original)
  })
}

for (const mode of ['hover', 'overview', 'expanded', 'solo', 'selected', 'pinned', 'urgent']) {
  test(`notice: a result does not interrupt ${mode}`, (t) => {
    t.mock.timers.enable({ apis: ['setTimeout'] })
    beginTask('one', 'Active')
    if (mode === 'hover') islandController.setHovered(true)
    if (mode === 'overview') islandController.setOverview(true)
    if (mode === 'solo') islandController.openMain()
    if (mode === 'expanded') {
      beginTask('two', 'Active')
      islandController.openSecondary()
    }
    if (mode === 'selected') islandController.selectPrimary('task:one')
    if (mode === 'pinned') islandController.pin('task:one')
    if (mode === 'urgent') pushNotice({ ...notice, tone: 'error' })
    const { mainId, expandedId } = islandController.layout
    pushNotice({ ...notice, text: 'Saved', duration: 100 })
    assert.equal(islandController.mainId, mainId)
    assert.equal(islandController.expandedId, expandedId)
    t.mock.timers.tick(200)
    assert.equal(islandController.mainId, mainId)
    assert.equal(islandController.expandedId, expandedId)
    if (mode === 'hover') islandController.setHovered(false)
    if (mode === 'overview') islandController.setOverview(false)
    if (mode === 'expanded' || mode === 'solo') islandController.collapseExpanded()
    if (mode === 'selected') islandController.resetUserSelection()
    if (mode === 'pinned') islandController.unpin()
    if (mode === 'urgent') activityManager.remove(mainId!)
    assert.equal(islandController.primaryActivity?.title, 'Saved')
    t.mock.timers.tick(100)
    assert.equal(islandController.mainId, 'task:one')
  })
}

test('notice: a burst of ordinary results cannot evict an error being read', () => {
  const id = pushNotice({ ...notice, tone: 'error' })
  islandController.openMain()
  const ids = Array.from({ length: 6 }, () => pushNotice(notice))
  assert.equal(islandController.expandedId, `notice:${id}`)
  assert.deepEqual(activityManager.activities.map(a => a.id),
    [id, ...ids.slice(-3)].map(item => `notice:${item}`))
})

test('notice: a timed result waits for the expanded idle view to close', (t) => {
  t.mock.timers.enable({ apis: ['setTimeout'] })
  islandController.openMain()
  pushNotice({ ...notice, text: 'Saved', duration: 100 })
  t.mock.timers.tick(200)
  assert.equal(islandController.isIdleExpanded, true)
  islandController.collapseExpanded()
  assert.equal(islandController.primaryActivity?.title, 'Saved')
  t.mock.timers.tick(100)
  assert.equal(activityManager.count, 0)
})

test('notice: a task ending during a result is not restored when the result expires', (t) => {
  t.mock.timers.enable({ apis: ['setTimeout'] })
  beginTask('one', 'First')
  beginTask('two', 'Second')
  beginTask('three', 'Third')
  pushNotice({ ...notice, text: 'Saved', duration: 100 })
  endTask('one')
  updateTask('two', 'Still working')
  assert.equal(islandController.primaryActivity?.title, 'Saved')
  t.mock.timers.tick(100)
  assert.equal(islandController.primaryActivity?.title, 'Still working')
  assert.equal(islandController.secondaryId, 'task:three')
  assert.deepEqual(islandController.waitingIds, [])
})

test('前台进度优先于自动采集，固定展开和未读结果仍然保留', () => {
  beginTask('auto', 'Background', { background: true })
  const result = pushNotice({ ...notice, text: 'Saved', duration: 2400 })
  const progress = pushNotice({ ...notice, text: 'Loading', tone: 'progress', sticky: true })
  assert.equal(islandController.primaryActivity?.title, 'Loading')
  dropNotice(progress)
  assert.equal(islandController.primaryActivity?.title, 'Saved')
  dropNotice(result)
  beginTask('manual', 'Manual')
  assert.equal(islandController.primaryActivity?.title, 'Manual')
  endTask('manual')
  assert.equal(islandController.primaryActivity?.title, 'Background')
  islandController.pin('task:auto')
  beginTask('new', 'New')
  assert.equal(islandController.primaryActivity?.title, 'Background')
})

test('notice retry retires the old record before publishing a replacement', () => {
  let calls = 0
  const id = pushNotice({ ...notice, tone: 'error', retry: () => {
    calls++
    assert.equal(activityManager.count, 0)
    pushNotice({ ...notice, text: 'Recovered' })
  } })
  islandController.openMain()
  activityManager.retry(`notice:${id}`)
  assert.equal(calls, 1)
  assert.equal(activityManager.get(`notice:${id}`), undefined)
  assert.equal(activityManager.count, 1)
  assert.equal(islandController.primaryActivity?.title, 'Recovered')
})

test('task adapter: update, repeat registration and removal share one record', () => {
  beginTask('bills-sync', 'Syncing', { percent: 10, to: '/bills' })
  beginTask('bills-sync', 'Continued', { percent: 20, to: '/bills' })
  assert.equal(activityManager.count, 1)
  islandController.openMain()
  updateTask('bills-sync', 'Halfway', 50)
  assert.equal(islandController.expandedActivity?.title, 'Halfway')
  assert.equal(islandController.expandedActivity?.progress, 50)
  assert.equal(islandController.expandedActivity?.to, '/bills')
  activityManager.remove('task:bills-sync')
  updateTask('bills-sync', 'Late update', 80)
  endTask('bills-sync')
  assert.equal(activityManager.count, 0)
  assert.equal(islandController.expandedActivity, null)
})

test('island architecture: the view has no secondary store or source-specific cleanup', () => {
  const source = readFileSync(new URL('../src/components/ui/HlIsland.vue', import.meta.url), 'utf8')
  const adapter = readFileSync(new URL('../src/components/ui/island.ts', import.meta.url), 'utf8')
  assert.doesNotMatch(source, /legacyNotice|legacyTask|dropNotice|endTask|armTimer|notice:|task:/)
  assert.doesNotMatch(adapter, /reactive\(|setTimeout|clearTimeout|export const island\b/)
  assert.match(source, /activityManager\.retry\(act\.id\)/)
})
