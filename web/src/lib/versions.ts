/* 版本列表的展示口径——游戏卡 GPW 弹窗 / 详情页价格区块 / 走势抽屉三处共用。

   双层模型：
   1. 物理层（按 region × sub_id 隔离）：每条历史曲线与地区售价严格绑定各自真实 sub_id；
   2. 逻辑展示层（按 editionKey 跨区对齐）：同一逻辑版本在不同区使用不同 sub_id
      （如 CN / RU/CIS / WW）时，合并到同一个逻辑版本行横向比价，并在区名旁保留
      轻量区包溯源标记。 */

import type { GameVersionPrices } from '@/api/client'
import type { HlSelectOption } from '@/components/ui'
import type { MessageKey } from '@/locales'

/** 版本元信息（history 与 /versions 两处响应共有的字段） */
export interface VersionLike {
  subId: number | null
  suffix: string | null
  isGold: boolean
  editionKey?: string
  regionVariant?: string | null
  /** 商品归属：unknown=商品身份未知（社区源独立序列，不并入标准版） */
  product?: 'standard' | 'sub' | 'unknown'
}

/** 可选条目：subId 缺失的行选不了，排除在列表之外 */
export interface SelectableVersion extends VersionLike {
  subId: number
}

/** 商品身份未知序列（社区历史源；无 sub/版本/金版字段但不是标准版） */
export function isUnknownVersion(v: VersionLike): boolean {
  return v.product === 'unknown'
}

export function isStandardVersion(v: VersionLike): boolean {
  if (v.editionKey) return v.editionKey === 'standard' && !isUnknownVersion(v)
  return !v.suffix && !v.isGold && !isUnknownVersion(v)
}

/** 非标准版且 subId 可用的条目 */
export function selectableVariants(list: VersionLike[]): SelectableVersion[] {
  return list.filter(
    (v): v is SelectableVersion => !isStandardVersion(v) && typeof v.subId === 'number',
  )
}

/** subId → 展示标签（同签名多 sub 加 #subId 消歧） */
export function versionLabels(
  list: VersionLike[],
  t: (key: MessageKey) => string,
): Map<number, string> {
  const variants = selectableVariants(list)
  const sigCount = new Map<string, number>()
  for (const v of variants) {
    const sig = `${v.suffix ?? ''}|${v.isGold ? 1 : 0}`
    sigCount.set(sig, (sigCount.get(sig) ?? 0) + 1)
  }
  const labels = new Map<number, string>()
  for (const v of variants) {
    const sig = `${v.suffix ?? ''}|${v.isGold ? 1 : 0}`
    const base = v.suffix || (v.isGold ? t('trendDrawer.version.gold') : `#${v.subId}`)
    labels.set(v.subId, (sigCount.get(sig) ?? 0) > 1 ? `${base} #${v.subId}` : base)
  }
  return labels
}

/** 逻辑版本展示名（供跨区版本切换与全版本 chips 共用） */
export function logicalEditionLabel(
  v: GameVersionPrices,
  t: (key: MessageKey) => string,
  dupCount = 1,
): string {
  if (isStandardVersion(v)) return t('trendDrawer.version.standard')
  const base = v.label || v.suffix || (v.isGold ? t('trendDrawer.version.gold') : `#${v.subId}`)
  return dupCount > 1 ? `${base} #${v.subId}` : base
}

/** 解析某逻辑版本在指定地区的物理 sub_id（找不到则回退版本默认 subId） */
export function resolveRegionSubId(
  versions: GameVersionPrices[],
  editionKey: string,
  regionCode: string,
): number | null {
  const regUpper = regionCode.toUpperCase()
  const found = versions.find(
    (v) => (v.editionKey || (isStandardVersion(v) ? 'standard' : `sub:${v.subId}`)) === editionKey,
  )
  if (!found) return null
  return found.regions[regUpper]?.subId ?? (isStandardVersion(found) ? null : found.subId)
}

/** 版本下拉选项：首项固定「标准版」（value 0 = 请求侧缺省 subId），其后为
 *  各变体；存在商品身份未知序列时追加显式「版本未识别」项（value -1） */
export function versionSelectOptions(
  list: VersionLike[],
  t: (key: MessageKey) => string,
): HlSelectOption[] {
  const labels = versionLabels(list, t)
  const options: HlSelectOption[] = [
    { value: 0, label: t('trendDrawer.version.standard') },
    ...selectableVariants(list).map((v) => ({
      value: v.subId,
      label: labels.get(v.subId) ?? `#${v.subId}`,
    })),
  ]
  if (list.some(isUnknownVersion)) {
    options.push({ value: -1, label: t('trendDrawer.version.unknown') })
  }
  return options
}
