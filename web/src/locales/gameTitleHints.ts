// 只为缺少中文名的卡片提供参考译名，不参与搜索绑定或写回游戏资料。
const titleHints = new Map([
  ['schedule i', '一级管制'],
  ['there are no ghosts at the grand', '大酒店里没有鬼'],
  ['arkheron', '阿克赫隆'],
  ['the elder scrolls iii: morrowind', '上古卷轴 3：晨风'],
  ['hope in the city', '城中希望'],
  ['microsoft sudoku', '微软数独'],
  ['pit of goblin', '哥布林深坑'],
  ['gravhounds', '重力猎犬'],
  ['armatus', '阿玛塔斯'],
  ["nubby's number factory", '纳比的数字工厂'],
  ['tropico 7', '海岛大亨 7'],
  ['alien deathstorm', '外星死亡风暴'],
  ['join us', '加入我们'],
])

export function gameTitleHint(name: string, english?: string) {
  if (!english || /\p{Script=Han}/u.test(name)) return
  return titleHints.get(english.trim().toLowerCase().replace(/ \(pc\)$/, ''))
}
