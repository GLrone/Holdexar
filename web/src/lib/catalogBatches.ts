export function chunkIds<T>(items: T[], size = 500): T[][] {
  const step = Math.max(1, size)
  return Array.from({ length: Math.ceil(items.length / step) }, (_, i) => items.slice(i * step, i * step + step))
}

// 目录移除、恢复及整包补充每次最多接收 500 个游戏。
export async function catalogBatches<T>(
  ids: number[],
  submit: (batch: number[]) => Promise<T>,
  progress?: (checked: number) => void,
  size = 500,
) {
  let checked = 0
  return Promise.allSettled(chunkIds(ids, size).map(async batch => {
    try {
      return { batch, result: await submit(batch) }
    } finally {
      checked += batch.length
      progress?.(checked)
    }
  }))
}
