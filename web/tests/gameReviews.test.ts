import assert from 'node:assert/strict'
import { test } from 'node:test'
import { effectScope, nextTick, ref } from 'vue'
import { useGameReviews } from '../src/composables/useGameReviews.ts'
import type { GameReviewPage } from '../src/api/gameReviews.ts'

function page(appid: number, nextCursor = ''): GameReviewPage {
  return {
    appid, nextCursor,
    items: ['闪退', 'A CRASH 闪退 ' + '字'.repeat(20), '🎮'.repeat(19), '字'.repeat(20)].map((text, i) => ({
      id: String(i), text, language: 'schinese', positive: false, minutes: 121, createdAt: 1797607305,
      lowInfo: i > 1, textKey: String(i), topics: i < 2 ? ['stability'] : [],
    })),
  }
}

test('跨页检索复用已读内容，保留简短问题，按差评去重计数，切换评价后清空样本', async () => {
  const scope = effectScope()
  const calls: string[] = []
  const state = scope.run(() => useGameReviews(ref(620), async (id, filters, cursor) => {
    calls.push([id, filters.language, filters.sentiment, filters.minHours, cursor].join('/'))
    const data = page(id, '+/=')
    if (cursor) data.items = [
      data.items[0],
      { ...data.items[0], id: '4', text: '闪退！' },
      { ...data.items[0], id: '5', text: '联机闪退', textKey: '5', topics: ['network', 'stability'] },
      { ...data.items[0], id: '6', text: '联机不错', positive: true, textKey: '6', topics: ['network'] },
    ]
    return data
  }))!
  assert.equal(calls.length, 0)
  await state.toggle()
  assert.deepEqual(calls, ['620/schinese/negative/2/'])
  state.keyword.value = ' crash '
  assert.equal(state.visible.value.length, 1)
  await nextTick()
  assert.equal(calls[1], '620/schinese/negative/2/+/=')
  assert.equal(state.page.value?.nextCursor, '')
  state.keyword.value = '闪退'
  assert.equal(state.visible.value.length, 3)
  state.hideDuplicates.value = false
  assert.equal(state.visible.value.length, 4)
  assert.deepEqual(state.sample.value.issues, [['stability', 3], ['network', 1]])
  state.hideDuplicates.value = true
  state.hideShort.value = true
  assert.equal(state.visible.value.length, 3)
  state.keyword.value = ''
  await nextTick()
  assert.equal(state.visible.value.length, 4)
  assert.equal(state.page.value?.items.length, 7)
  state.topic.value = 'network'
  assert.deepEqual(state.visible.value.map(r => r.id), ['5'])
  state.topic.value = undefined
  await state.toggle()
  await state.toggle()
  assert.equal(calls.length, 2)
  state.filters.sentiment = 'positive'
  await nextTick()
  assert.equal(calls[2], '620/schinese/positive/2/')
  assert.equal(state.pageNo.value, 1)
  assert.equal(state.page.value?.items.length, 4)
  scope.stop()
})

test('切换游戏时取消在途请求，晚到的旧评测不能覆盖新游戏', async () => {
  const scope = effectScope()
  const appid = ref(620)
  const slow = Promise.withResolvers<ReturnType<typeof page>>()
  let pending: AbortSignal | undefined
  const state = scope.run(() => useGameReviews(appid, async (id, _, __, signal) => {
    if (id !== 620) return page(id)
    pending = signal
    return slow.promise
  }))!
  const first = state.toggle()
  appid.value = 10
  await nextTick()
  assert.equal(pending?.aborted, true)
  assert.equal(state.open.value, false)
  await state.toggle()
  slow.resolve(page(620))
  await first
  assert.equal(state.page.value?.appid, 10)
  scope.stop()
})

test('翻页失败后可以重试相同页面并退回上一页', async () => {
  const scope = effectScope()
  const calls: string[] = []
  const state = scope.run(() => useGameReviews(ref(10), async (id, _, cursor) => {
    calls.push(cursor)
    if (calls.length === 2) throw Error()
    const data = page(id, cursor ? '' : 'more')
    if (cursor) data.items = Array.from({ length: 20 }, (_, i) => ({
      ...data.items[0], id: 'n' + i, textKey: 'n' + i,
    }))
    return data
  }))!
  await state.toggle()
  await state.next()
  assert.equal(state.failed.value, true)
  assert.equal(state.visible.value.length, 4)
  await state.load()
  assert.equal(state.failed.value, false)
  await state.next()
  assert.equal(state.pageNo.value, 2)
  assert.equal(state.visible.value.length, 4)
  await state.previous()
  assert.equal(state.visible.value.length, 20)
  assert.deepEqual(calls, ['', 'more', 'more'])
  scope.stop()
})

test('首次检索扩大一次范围，继续检索可找到更早的评测，重复游标自动停止', async () => {
  const scope = effectScope()
  const calls: string[] = []
  const state = scope.run(() => useGameReviews(ref(10), async (id, _, cursor) => {
    calls.push(cursor)
    const data = page(id, cursor === 'a' ? 'b' : 'a')
    data.items = [{ ...data.items[0], id: cursor || '0', textKey: cursor || '0', text: cursor === 'b' ? '手柄失效' : '闪退' }]
    return data
  }))!
  await state.toggle()
  state.keyword.value = '手柄'
  await nextTick()
  assert.deepEqual(calls, ['', 'a'])
  assert.equal(state.visible.value.length, 0)
  assert.equal(state.page.value?.nextCursor, 'b')
  await state.load()
  assert.equal(state.visible.value[0].text, '手柄失效')
  assert.equal(state.page.value?.nextCursor, '')
  await state.load()
  assert.deepEqual(calls, ['', 'a', 'b'])
  scope.stop()
})

test('翻页中输入关键词只更新检索范围，停留在首批匹配项', async () => {
  const scope = effectScope()
  const slow = Promise.withResolvers<GameReviewPage>()
  const state = scope.run(() => useGameReviews(ref(10), async (id, _, cursor) => {
    if (cursor) return slow.promise
    return page(id, 'a')
  }))!
  await state.toggle()
  const older = state.next()
  state.keyword.value = '闪退'
  const data = page(10)
  data.items = Array.from({ length: 21 }, (_, i) => ({ ...data.items[0], id: 'new' + i, textKey: 'new' + i }))
  slow.resolve(data)
  await older
  assert.equal(state.pageNo.value, 1)
  assert.equal(state.totalPages.value, 2)
  assert.equal(state.visible.value[0].id, '0')
  scope.stop()
})
