export function estimateBundleCompletion(
  prices: Iterable<readonly [number | null | undefined, number | null | undefined]>,
  baseDiscount: number,
): { cnyFen: number | null; foreignMinor: number | null; validCount: number }
export function formatForeignMinor(amountMinor: number | null, currency: string | null): string
