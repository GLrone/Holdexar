import type { GameVersionPrices, PriceAlertConfig, PriceAlertDraft } from '@/api/client'

export function alertEditionQuery(region: string, version?: GameVersionPrices | null, selectedSubId = 0) {
  const subId = version?.regions[region.toUpperCase()]?.subId
  if (selectedSubId && selectedSubId !== subId) return { region, subId: '-1' }
  if (!version || version.editionKey === 'standard') return { region }
  return { region, subId: String(subId || -1), editionLabel: version.label || version.suffix || '' }
}

export function editionText(config?: Pick<PriceAlertConfig, 'subId' | 'editionLabel'> | null) {
  if (!config?.subId) return ''
  const id = `#${config.subId}`
  return config.editionLabel && config.editionLabel !== id ? `${config.editionLabel} ${id}` : id
}

export function amountToMinor(input: string): number | null {
  const match = /^(\d+)(?:\.(\d{1,2}))?$/.exec(input.trim())
  if (!match) return null
  const minor = Number(match[1]) * 100 + Number((match[2] ?? '').padEnd(2, '0'))
  return Number.isSafeInteger(minor) ? minor : null
}

export function minorToInput(value: number | null | undefined): string {
  if (value == null) return ''
  return `${Math.trunc(value / 100)}.${String(value % 100).padStart(2, '0')}`
}

export function rulePriceText(value: number | null | undefined, currency?: string | null): string {
  return value == null ? '' : `${minorToInput(value)} ${currency || 'CNY'}`
}

type RuleForm = Pick<PriceAlertDraft, 'appid' | 'region' | 'targetType' | 'repeatMode'> & {
  amount: string
  subId?: number
  editionLabel?: string
  legacy?: boolean
  windowDays?: number
  repeatHours?: string
}

export function rulePayload(draft: RuleForm, currency: string, label: (key: string) => string): PriceAlertDraft {
  const { appid, region, targetType, repeatMode = 'once' } = draft
  if (!Number.isSafeInteger(appid) || appid <= 0 || !region) throw new Error(label('chooseGameRegion'))
  const config: PriceAlertConfig = { windowDays: draft.windowDays || null }
  if (draft.subId) {
    if (!Number.isSafeInteger(draft.subId) || draft.subId < 1) throw new Error(label('editionMissing'))
    if (!currency) throw new Error(label('unknownCurrency'))
    config.subId = draft.subId
    config.editionLabel = draft.editionLabel
    config.currency = currency
  }
  const payload: PriceAlertDraft = {
    appid, region: region.toUpperCase(), targetType, repeatMode, repeatHours: Number(draft.repeatHours ?? 24), config,
  }
  if (targetType === 'price') {
    if (!draft.legacy) {
      if (!currency) throw new Error(label('unknownCurrency'))
      config.currency = currency
    }
    const amount = amountToMinor(draft.amount)
    if (amount === null) throw new Error(label('invalidAmount'))
    payload.targetValue = amount
  } else if (targetType === 'pct') {
    const input = draft.amount.trim()
    if (!/^\d+$/.test(input) || Number(input) > 100) throw new Error(label('invalidPercent'))
    payload.targetValue = Number(input)
  }
  return payload
}
