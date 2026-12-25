import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'

import { INBOX_LABEL_KEYS, inboxKinds } from '../src/lib/inboxCategories.ts'
import shell from '../src/locales/zh-CN/shell.ts'

const read = (path: string) => readFileSync(new URL(path, import.meta.url), 'utf8')
const surfaces = [
  '../src/components/business/HlInboxPopover.vue',
  '../src/mobile/views/MobileInboxView.vue',
]

test('收件箱分七类，新史低与史低各成一类，键序即展示顺序', () => {
  assert.deepEqual(inboxKinds(), [
    'new_low',
    'low_match',
    'drop',
    'discount',
    'free',
    'watch_update',
    'system_error',
  ])
  assert.deepEqual(
    inboxKinds().map((kind) => shell[INBOX_LABEL_KEYS[kind]]),
    ['新史低', '史低', '降价', '打折', '喜加一', '关注动态', '系统提示'],
  )
})

test('桌面铃铛与手机收件箱读同一张分类词表', () => {
  for (const file of surfaces) {
    const source = read(file)
    assert.match(source, /from '@\/lib\/inboxCategories'/, file)
    assert.match(source, /t\(INBOX_LABEL_KEYS\[/, file)
  }
  assert.doesNotMatch(
    read('../src/locales/zh-CN/mobile.ts'),
    /'mobile\.inbox\.(new_low|low_match|drop|discount|free|watch_update|system_error)'/,
  )
})

test('带站外领取页的提醒交给系统浏览器，不做站内跳转', () => {
  for (const file of surfaces) {
    const source = read(file)
    const start = source.indexOf('function openItem(')
    const body = source.slice(start, source.indexOf('\n}\n', start))
    assert.match(
      body,
      /if \(item\.actionUrl\) \{\s*window\.open\(item\.actionUrl, '_blank', 'noopener noreferrer'\)\s*return/,
      file,
    )
  }
})

test('桌面右上角铃铛不渲染未读数字角标且按未读分类计数', () => {
  const source = read('../src/components/business/HlInboxPopover.vue')
  assert.doesNotMatch(source, /hl-inbox-btn__badge/)
  assert.doesNotMatch(source, /99\+/)
  assert.match(source, /res\.groups\.filter\(\(g\) => g\.unreadCount > 0\)\.length/)
})
