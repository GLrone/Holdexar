/* 将 Holdexar 游戏商店样式源文件合并同步至 HTML 分享报告内嵌资产，保持视觉单一事实源。 */
import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const webRoot = path.resolve(__dirname, '..')
const stylesDir = path.join(webRoot, 'src', 'styles')
const outFile = path.resolve(webRoot, '..', 'server-go', 'internal', 'htmlreport', 'assets', 'store_shared.css')

const SOURCES = [
  'tokens.css',
  'hl-globals.css',
  'hl-gamecard.css',
  'hl-bundles.css',
  'hl-light.css',
]

const ASSET_PLACEHOLDERS = [
  ['/assets/logo_steampy.png', '__STEAMPY_ICON_B64__'],
  ['/assets/logo_steamcici.jpg', '__STEAMCICI_ICON_B64__'],
  ['/assets/missing', '__AUTHOR_ICON_B64__'],
  ['/assets/logo_steam.png', '__STEAM_ICON_B64__'],
  ['/assets/logo_family.png', '__FAMILY_ICON_B64__'],
  ['/assets/logo_card.png', '__CARD_ICON_B64__'],
  ['/assets/logo_xgp.ico', '__XGP_ICON_B64__'],
  ['/assets/logo_epic.ico', '__EPIC_ICON_B64__'],
  ['/assets/logo_hb.ico', '__HB_ICON_B64__'],
]

const chunks = [
  '/* Auto-synced from web/src/styles/ by web/scripts/sync-htmlreport-css.mjs — do not edit directly. */',
]

for (const name of SOURCES) {
  let css = fs.readFileSync(path.join(stylesDir, name), 'utf8')
  // 移除构建期 CSS @import（如 @import 'tailwindcss'），避免离线单文件触发 CSP 或网络请求
  css = css.replace(/^\s*@import\s+[^;]+;\s*$/gm, '')
  for (const [from, to] of ASSET_PLACEHOLDERS) {
    css = css.split(from).join(to)
  }
  chunks.push(`/* === ${name} === */\n${css}`)
}

fs.mkdirSync(path.dirname(outFile), { recursive: true })
const next = chunks.join('\n\n') + '\n'
const prev = fs.existsSync(outFile) ? fs.readFileSync(outFile, 'utf8') : ''
if (next !== prev) {
  fs.writeFileSync(outFile, next, 'utf8')
  console.log(`[sync-report-css] 已同步 ${SOURCES.length} 份游戏商店样式 → ${path.relative(webRoot, outFile)} (${Math.round(next.length / 1024)} KB)`)
} else {
  console.log(`[sync-report-css] ✓ 共享样式已是最新 (${Math.round(next.length / 1024)} KB)`)
}
