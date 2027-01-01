import type { TopologyEdge } from '../lib/api'
import { CENTER_Y, NODE_W, radiusOf } from './layout'
import type { PlacedEdge, PlacedNode } from './layout'
import { bezier, tangent } from './particles'

/*
 * Where each line's label goes, so that no two labels and no label and tier
 * sit on top of each other.
 *
 * A label belongs somewhere on its own line, and the middle is where the eye
 * looks first. When the middle is taken — by a tier the line passes over, or
 * by the label of a line that crosses it there — the label slides along the
 * line to the nearest free spot, alternating either side of the middle. If
 * the whole line is crowded it takes the spot it overlaps least. Greedy, in
 * order of traffic, so the busiest line keeps the middle.
 *
 * Screen pixels throughout: labels are drawn at a fixed size whatever the
 * zoom, while tiers scale with it. Pure, so it is tested without a DOM.
 */

export interface Box {
  x: number
  y: number
  w: number
  h: number
}

export interface LabelSize {
  w: number
  h: number
}

const SLIDES = [0.5, 0.45, 0.55, 0.4, 0.6, 0.32, 0.68, 0.24, 0.76, 0.16, 0.84]
/** Breathing room around every box, so two labels never touch. */
const MARGIN = 3
/** Clear space around a tier's ring, in screen pixels: a label's halo and
 *  the technology badge on the ring reach past the circle itself. */
const RING_CLEAR = 6

function overlap(a: Box, b: Box): number {
  const w = Math.min(a.x + a.w, b.x + b.w) - Math.max(a.x, b.x) + MARGIN
  const h = Math.min(a.y + a.h, b.y + b.h) - Math.max(a.y, b.y) + MARGIN
  return w > 0 && h > 0 ? w * h : 0
}

/** The screen boxes a tier takes up: its ring, its badge, and the name under it.
 *  Apart, because as one box the room beside a ring counted as taken by a name that is
 *  below it, and a label gave way to that by sliding onto the next ring. */
function nodeBoxes(p: PlacedNode, view: { x: number; y: number; k: number }): Box[] {
  const r = radiusOf(p.node) * view.k
  const cx = view.x + (p.x + NODE_W / 2) * view.k
  const cy = view.y + (p.y + CENTER_Y) * view.k
  // The name under the circle stops shrinking at 0.9 of its size (labels.tsx),
  // so below that zoom it covers more of the screen than the circle does.
  const text = Math.max(view.k, 0.9)
  const name = Math.max(10, Math.min(p.node.name.length, 24)) * 7 * text
  return [
    { x: cx - r - RING_CLEAR, y: cy - r - RING_CLEAR, w: (r + RING_CLEAR) * 2, h: (r + RING_CLEAR) * 2 },
    { x: cx - name / 2, y: cy + r, w: name, h: 38 * text },
    // The technology badge on a tier's lower left (labels.tsx, TierBadge).
    ...(p.node.kind === 'service' ? [{ x: cx - r * 1.5, y: cy + r * 0.22, w: r * 0.8, h: r * 0.8 }] : []),
  ]
}

export function placeEdgeLabels(
  edges: readonly PlacedEdge[],
  nodes: readonly PlacedNode[],
  view: { x: number; y: number; k: number },
  sizeOf: (edge: TopologyEdge) => LabelSize,
): Map<PlacedEdge, { x: number; y: number }> {
  const obstacles: Box[] = nodes.flatMap((p) => nodeBoxes(p, view))
  const out = new Map<PlacedEdge, { x: number; y: number }>()
  const order = [...edges].sort((a, b) => b.edge.calls - a.edge.calls)
  for (const placed of order) {
    const size = sizeOf(placed.edge)
    let best: { x: number; y: number; cost: number } | null = null
    search: for (const t of SLIDES) {
      const [wx, wy] = bezier(placed.curve, t)
      const [dx, dy] = tangent(placed.curve, t)
      // A steep line only crosses its label, so there the label sits on it. A
      // flat one runs the length of the words and strikes them out: just above
      // or below, which still reads as the line's own label. Further out only when
      // the line is shorter than the words: clear of the rings at its ends.
      const flat = Math.abs(dy) < Math.abs(dx) * 0.4
      for (const [turn, shift] of (flat ? [-0.62, 0.62, 0, -1.6, 1.6] : [0, -0.62, 0.62]).entries()) {
        const x = view.x + wx * view.k
        const y = view.y + wy * view.k + shift * size.h
        const box = { x: x - size.w / 2, y: y - size.h / 2, w: size.w, h: size.h }
        let cost = 0
        for (const o of obstacles) cost += overlap(box, o)
        // A small price for leaving the middle, and for the second choice of
        // side, so of two free spots the better one wins.
        cost += Math.abs(t - 0.5) * 2 + turn * 0.25
        if (!best || cost < best.cost) best = { x, y, cost }
        if (cost < 1) break search
      }
    }
    out.set(placed, { x: best!.x, y: best!.y })
    obstacles.push({ x: best!.x - size.w / 2, y: best!.y - size.h / 2, w: size.w, h: size.h })
  }
  return out
}
