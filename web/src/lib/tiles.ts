// Column maths for a grid of cards that should tile with no holes: every row
// full, every card in a row the same width. Tested by tiles.test.ts.

/** maxColumns is how many columns of at least minWidth fit in width (px),
 * with gap (px) between them; at least 1. */
export function maxColumns(width: number, minWidth: number, gap: number): number {
  if (!(width > 0)) return 1
  return Math.max(1, Math.floor((width + gap) / (minWidth + gap)))
}

/** tileColumns picks the column count for count cards: the widest layout up
 * to max, but one column narrower when that makes every row full. */
export function tileColumns(count: number, max: number): number {
  if (count <= 0 || max <= 1) return 1
  const cap = Math.min(max, count)
  for (let c = cap; c >= Math.max(1, cap - 1); c--) {
    if (count % c === 0) return c
  }
  return cap
}

/** lastSpan is how many columns the last card spans so a short last row
 * still reaches the right edge (1 when the last row is full). */
export function lastSpan(count: number, columns: number): number {
  if (columns <= 1 || count <= 0) return 1
  const rest = count % columns
  return rest === 0 ? 1 : columns - rest + 1
}
