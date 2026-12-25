import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import { ref } from 'vue'
import ts from 'typescript'

const source = readFileSync(new URL('../src/composables/usePasteAdd.ts', import.meta.url), 'utf8')
const js = ts.transpileModule(source.replace(/^import .*$/gm, '').replace(/^export /gm, ''), {
  compilerOptions: { target: ts.ScriptTarget.ESNext },
}).outputText

test('pasted games keep their input until the server registers the price request', async () => {
  class ApiError extends Error { status = 409 }
  for (const outcome of ['busy', 'empty', 'started']) {
    const batches: number[] = []
    const events: string[] = []
    const bindings = {
      ref, ApiError, useI18n: () => ({ t: (k: string) => k }),
      parseAppRefs: () => ({ appids: Array.from({ length: 201 }, (_, i) => i + 1), invalid: [] }),
      crawlApi: {
        async importApps(ids: number[]) {
          batches.push(ids.length)
          return { results: ids.map(appid => ({ appid, status: appid === 1 ? 'own' : 'ok' })) }
        },
        async run(scope: string, ids: number[]) {
          assert.equal(scope, 'appids')
          assert.equal(ids.length, 200)
          assert.equal(ids.includes(1), false)
          if (outcome === 'busy') throw new ApiError()
          return outcome === 'empty' ? { id: null, count: 0 } : { id: 1, count: 200 }
        },
      },
      message: {
        progress: () => ({ update() {}, close: () => events.push('closed') }),
        error: () => events.push('failed'), success: () => events.push('started'),
      },
    }
    const importer = new Function(...Object.keys(bindings), js + '\nreturn usePasteAdd({ onSettled() {} })')(...Object.values(bindings))
    importer.addText.value = 'input'
    importer.addOpen.value = true
    await importer.submitAdd()
    assert.deepEqual(batches, [100, 100, 1])
    assert.equal(importer.addBusy.value, false)
    assert.equal(importer.addOpen.value, outcome !== 'started')
    assert.equal(importer.addText.value, outcome === 'started' ? '' : 'input')
    assert.deepEqual(events, [outcome === 'started' ? 'started' : 'failed', 'closed'])
  }
})

test('mixed pastes retain unrecognized, rejected and newly edited entries', async () => {
  const notices: string[] = []
  const bindings = {
    ref, useI18n: () => ({ t: (k: string) => k }),
    parseAppRefs: () => ({ appids: [620, 730], invalid: ['typo'] }),
    crawlApi: {
      importApps: async () => ({ results: [{ appid: 620, status: 'ok' }, { appid: 730, status: 'fail' }] }),
      run: async () => ({ id: 1, count: 1 }),
    },
    message: { progress: () => ({ update() {}, close() {} }), warning: (text: string) => notices.push(text) },
  }
  const importer = new Function(...Object.keys(bindings), js + '\nreturn usePasteAdd({ onSettled() {} })')(...Object.values(bindings))
  importer.addText.value = '620 730 typo'
  await importer.submitAdd()
  assert.equal(importer.addText.value, 'typo\n730')
  assert.equal(importer.addOpen.value, true)
  assert.match(notices[0], /crawl.import.unrecognized/)
  importer.addText.value = '620 730 typo'
  const pending = importer.submitAdd()
  importer.addText.value = '400'
  await pending
  assert.equal(importer.addText.value, '400')
})
