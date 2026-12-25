import assert from 'node:assert/strict'
import { globSync, readFileSync } from 'node:fs'
import { test } from 'node:test'
import { fileURLToPath } from 'node:url'
import { NodeTypes, type TemplateChildNode } from '@vue/compiler-core'
import { parse } from '@vue/compiler-sfc'

test('navigation actions keep a visible control and a single focus target', () => {
  const root = fileURLToPath(new URL('../src/', import.meta.url))
  for (const file of globSync('**/*.vue', { cwd: root })) {
    const source = readFileSync(root + file, 'utf8')
    if (!/<(?:a\b|router-?link\b)|data-jump/i.test(source)) continue
    const rootNode = parse(source).descriptor.template?.ast
    if (!rootNode) continue
    for (const node of rootNode.children) visit(node)

    function visit(node: TemplateChildNode, insideLink = false) {
      if (node.type !== NodeTypes.ELEMENT) return
      const link = /^(a|router-?link)$/i.test(node.tag)
      const marker = node.props.some(p => p.type === NodeTypes.ATTRIBUTE && p.name === 'data-jump')
      const where = file + ':' + node.loc.start.line
      if (link && !node.children.some(c => c.type === NodeTypes.ELEMENT)) {
        const badge = node.props.some(p => p.type === NodeTypes.ATTRIBUTE && p.name === 'class' && p.value?.content === 'appid-badge')
        assert.ok(marker || badge, where + ' plain navigation label')
      }
      if (marker) {
        assert.ok(link || /^(HlButton|button)$/.test(node.tag) || (insideLink && node.tag === 'span'), where)
        assert.doesNotMatch(node.loc.source, /[→↗←]|name="(?:chevron|arrow)-(?:left|right)"/, where + ' duplicate direction indicator')
      }
      if (insideLink) assert.ok(!link && !/^(HlButton|button)$/.test(node.tag), where + ' nested control')
      for (const child of node.children) visit(child, insideLink || link)
    }
  }
})
