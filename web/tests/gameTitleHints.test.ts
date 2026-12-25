import assert from 'node:assert/strict'
import { test } from 'node:test'
import { gameTitleHint } from '../src/locales/gameTitleHints.ts'

test('参考译名仅适用于没有中文名且英文原名完整匹配的游戏', () => {
  assert.equal(gameTitleHint('Tropico 7', 'Tropico 7 (PC)'), '海岛大亨 7')
  assert.equal(gameTitleHint('现有中文名', 'Tropico 7'), undefined)
  assert.equal(gameTitleHint('Tropico 7 Deluxe Edition', 'Tropico 7 Deluxe Edition'), undefined)
  assert.equal(gameTitleHint('Armatus'), undefined)
})

