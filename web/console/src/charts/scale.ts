/*
 * Chart geometry.
 *
 * Everything here maps a series onto an SVG viewBox and nothing here knows
 * about React. The console draws its own charts rather than pulling in a
 * plotting library: the two shapes it needs — a line over time and a band
 * between two percentiles — are a few dozen lines of path building, and a
 * library would be a larger dependency than the console itself.
 */

/** The viewBox and its padding. The plot is what is left inside the padding,
 *  which is where the axis labels live. */
export interface Geometry {
  width: number
  height: number
  top: number
  right: number
  bottom: number
  left: number
}

/** A missing bucket is null, never zero: the API returning nothing for a
 *  minute means it has no measurement, not that the service handled no calls. */
export type Series = readonly (number | null)[]

// Deliberately few: an axis that tops out at 4 is not wrong, but 2.5 and 5
// are the numbers a reader divides in their head without stopping.
const STEPS = [1, 1.5, 2, 2.5, 5, 10]

/** Rounds an axis maximum up to a number a person would have chosen. */
export function niceCeiling(value: number): number {
  if (!Number.isFinite(value) || value <= 0) return 1

  const magnitude = 10 ** Math.floor(Math.log10(value))
  const ratio = value / magnitude
  const step = STEPS.find((candidate) => ratio <= candidate) ?? 10
  return Number((step * magnitude).toPrecision(12))
}

/** Evenly spaced ticks from zero to `max` inclusive. */
export function ticksTo(max: number, count = 4): number[] {
  const ticks: number[] = []
  for (let i = 0; i <= count; i += 1) ticks.push(Number(((max / count) * i).toPrecision(12)))
  return ticks
}

/*
 * Ticks whose labels say different things.
 *
 * Four steps from zero to a small maximum, rounded by a unit formatter, came
 * out as "1/min 1/min 1/min 0/min": four lines claiming the same value, which
 * reads as a broken chart rather than a quiet one. Fewer ticks are tried until
 * every label is distinct; zero and the top are always distinct, or the top
 * alone is labelled.
 */
export function readableTicks(max: number, format: (value: number, step?: number) => string): number[] {
  // Steps of 1, 2 or 5 of a power of ten first: four steps of a 50 were 12.5
  // apart and a count axis printed them "13, 25, 38".
  for (const count of [...[4, 5, 3].filter((n) => isNiceStep(max / n)), 4, 2, 1]) {
    const ticks = ticksTo(max, count)
    const labels = ticks.map((tick) => format(tick, ticks[1]))
    if (new Set(labels).size === labels.length) return ticks
  }
  return [max]
}

function isNiceStep(step: number): boolean {
  if (!(step > 0) || !Number.isFinite(step)) return false
  const mantissa = step / 10 ** Math.floor(Math.log10(step))
  return [1, 2, 5, 10].some((nice) => Math.abs(mantissa - nice) < 1e-9)
}

/** The largest value in any of the given series, ignoring gaps. */
export function maxOf(...series: Series[]): number {
  let max = 0
  for (const values of series) {
    for (const value of values) {
      if (value !== null && Number.isFinite(value) && value > max) max = value
    }
  }
  return max
}

export function xAt(index: number, count: number, g: Geometry): number {
  const plot = g.width - g.left - g.right
  if (count <= 1) return round(g.left)
  return round(g.left + (index / (count - 1)) * plot)
}

/*
 * xAtTime maps a wall-clock moment onto the plot.
 *
 * Annotations are the reason this exists: a deploy did not happen on a bucket
 * boundary, and snapping it to the nearest one would move the marker by up to
 * half a bucket — which is exactly the distance the reader is trying to judge.
 * Returns null when the moment is outside the window, so the caller draws
 * nothing rather than clamping a marker onto the edge and implying it happened
 * there.
 */
export function xAtTime(
  at: number,
  from: number,
  to: number,
  g: Geometry,
): number | null {
  if (!Number.isFinite(at) || to <= from) return null
  if (at < from || at > to) return null
  const plot = g.width - g.left - g.right
  return round(g.left + ((at - from) / (to - from)) * plot)
}

export function yAt(value: number, max: number, g: Geometry): number {
  const plot = g.height - g.top - g.bottom
  const fraction = max > 0 ? Math.min(1, Math.max(0, value / max)) : 0
  return round(g.top + plot - fraction * plot)
}

/** A polyline, broken wherever the series has a gap. */
export function linePath(values: Series, max: number, g: Geometry): string {
  return runsOf(values)
    .map((run) => {
      const points = run.map((index) => `${xAt(index, values.length, g)},${yAt(values[index]!, max, g)}`)
      // A bucket measured between two gaps: no length, which a round cap draws
      // as a dot. A move on its own draws nothing.
      return points.length === 1 ? `M${points[0]} h0` : `M${points.join(' L')}`
    })
    .join(' ')
}

/** The same line, each stretch of it closed down to the baseline so it can be
 *  filled. Closed once as a whole, the fill ran under the gaps too: a slope
 *  from the first bucket to the far side of an hour with no calls. */
export function areaPath(values: Series, max: number, g: Geometry): string {
  const baseline = round(g.height - g.bottom)
  return runsOf(values)
    .map((run) => {
      const points = run.map((index) => `${xAt(index, values.length, g)},${yAt(values[index]!, max, g)}`)
      return `M${points.join(' L')} L${xAt(run.at(-1)!, values.length, g)},${baseline} L${xAt(run[0]!, values.length, g)},${baseline} Z`
    })
    .join(' ')
}

/** The stretches of buckets that were measured, as indexes. */
function runsOf(values: Series): number[][] {
  const runs: number[][] = []
  let open = false
  values.forEach((value, index) => {
    const measured = value !== null && Number.isFinite(value)
    if (measured && open) runs.at(-1)!.push(index)
    else if (measured) runs.push([index])
    open = measured
  })
  return runs
}

/** The region between two series — a latency band, drawn out along the upper
 *  edge and back along the lower one. */
export function bandPath(lower: Series, upper: Series, max: number, g: Geometry): string {
  if (lower.length !== upper.length) return ''
  // A band needs both edges. One missing edge is a gap, not a half band, and
  // the band goes on after it.
  return runsOf(upper.map((high, index) => (lower[index] === null ? null : high)))
    .map((run) => {
      const edge = (values: Series) => run.map((index) => `${xAt(index, values.length, g)},${yAt(values[index]!, max, g)}`)
      return `M${[...edge(upper), ...edge(lower).reverse()].join(' L')} Z`
    })
    .join(' ')
}

/** The bucket a pointer at `fraction` across the plot is nearest to, or -1
 *  when there is no series to point at. */
export function indexAtFraction(fraction: number, count: number): number {
  if (count <= 0) return -1
  const index = Math.round(fraction * (count - 1))
  return Math.min(count - 1, Math.max(0, index))
}

function round(value: number): number {
  return Number(value.toFixed(2))
}
