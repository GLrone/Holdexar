import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'
import ts from 'typescript'
import * as vue from 'vue'

const source = readFileSync(new URL('../src/composables/useReportFiles.ts', import.meta.url), 'utf8')
const { outputText } = ts.transpileModule(source, {
  compilerOptions: { target: ts.ScriptTarget.ESNext, module: ts.ModuleKind.CommonJS },
})

for (const format of ['data', 'html', 'xlsx'] as const) {
  test(`${format} file list distinguishes failure, retry, rejected removal and confirmed removal`, async () => {
    const prefix = format === 'data' ? 'export' : `${format}Report`
    const notices: string[] = []
    const retired: number[] = []
    let failed = true
    let removed = false
    const systemApi = {
      [`${prefix}List`]: async () => {
        if (failed) throw new Error('unavailable')
        return { items: removed ? [] : [{ name: 'sample' }] }
      },
      [`${prefix}Remove`]: async () => ({ removed }),
    }
    const modules: Record<string, unknown> = {
      vue, '@/api/client': { systemApi },
      '@/components/ui/island': { dropNotice: (id: number) => retired.push(id) },
      '@/locales': { useI18n: () => ({ t: (k: string) => k }) },
      '@/components/ui': { message: { success: (s: string) => notices.push(s), error: (s: string) => notices.push(s) } },
    }
    const exports = {} as typeof import('../src/composables/useReportFiles.ts')
    new Function('require', 'exports', outputText)((name: string) => modules[name], exports)
    const scope = vue.effectScope()
    const files = scope.run(() => exports.useReportFiles(format))!
    await vue.nextTick()
    assert.equal(files.listState.value, 'failed')
    failed = false
    await files.loadList()
    assert.equal(files.listState.value, 'ready')
    await files.removeReport('sample')
    assert.equal(files.items.value.length, 1)
    assert.deepEqual(notices, ['share.fileNotRemoved'])
    removed = true
    await files.removeReport('sample')
    assert.equal(files.items.value.length, 0)
    assert.deepEqual(retired, [1])
    assert.equal(notices.at(-1), format === 'data' ? 'settings.export.removed' : `share.${format}.removed`)
    scope.stop()
  })
}
