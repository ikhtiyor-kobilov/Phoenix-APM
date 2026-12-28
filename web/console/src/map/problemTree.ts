import type { Investigation, Issue, Relationship, RootCauseCandidate } from '../lib/api'

/*
 * The problems of a window, tied together: what each one led to, with the one
 * everything comes from on top.
 *
 * The engine links events, a few hundred of them; a reader thinks in services
 * and databases. So the links are gathered per pair of components, and only
 * the ones that claim causation are used. Things that merely happened at the
 * same time stay apart: a list that joins them would name a cause nobody
 * proved.
 */

const CAUSAL: readonly Relationship[] = ['caused', 'propagated_to', 'amplified_by']

export interface Problem {
  component: string
  candidate?: RootCauseCandidate
  /** What the component recorded, most frequent first. */
  issues: Issue[]
  /** How the problem above led to this one. Absent on the top of a tree. */
  via?: Relationship
  /** Problems outside this branch it is also linked with. */
  also: string[]
  led: Problem[]
}

export interface ProblemForest {
  /** The one everything under it comes from, when the evidence names one. */
  main: Problem | null
  /** Problems with no proven link to the main one, strongest first. */
  others: Problem[]
}

export function problemForest(investigation: Investigation): ProblemForest {
  const candidates = new Map((investigation.candidates ?? []).map((c) => [c.component, c]))
  const issues = new Map<string, Issue[]>()
  for (const issue of investigation.issues ?? []) {
    // A failed call is the callee's problem, as the engine files it.
    const component = issue.dependency || issue.service
    if (component) issues.set(component, [...(issues.get(component) ?? []), issue])
  }
  for (const list of issues.values()) list.sort((a, b) => b.occurrence_count - a.occurrence_count)

  // One link a pair, the best supported one.
  const links = new Map<string, Map<string, { type: Relationship; confidence: number }>>()
  const linked = new Set<string>()
  for (const edge of investigation.causal_graph?.edges ?? []) {
    const { source_component: from, target_component: to } = edge
    if (!from || !to || from === to || !CAUSAL.includes(edge.relationship_type)) continue
    const out = links.get(from) ?? new Map()
    links.set(from, out)
    linked.add(from).add(to)
    if ((out.get(to)?.confidence ?? -1) < edge.confidence_score) out.set(to, { type: edge.relationship_type, confidence: edge.confidence_score })
  }

  // A cause is linked to everything above it, not only to the next step. Where
  // the step between is known the long way round is the story, so the shortcut
  // goes: the database broke orders, and orders broke the other hundred.
  const linksTo = (from: string, to: string) => links.get(from)?.has(to) ?? false
  const shortcuts: [string, string][] = []
  for (const [from, out] of links)
    for (const to of out.keys())
      if ([...out.keys()].some((step) => step !== to && linksTo(step, to) && !linksTo(step, from) && !linksTo(to, step))) shortcuts.push([from, to])
  for (const [from, to] of shortcuts) links.get(from)?.delete(to)

  const score = (name: string) => candidates.get(name)?.score ?? 0
  const count = (name: string) => (issues.get(name) ?? []).reduce((sum, issue) => sum + issue.occurrence_count, 0)
  const strongest = (a: string, b: string) => score(b) - score(a) || count(b) - count(a) || a.localeCompare(b)
  const names = [...new Set([...candidates.keys(), ...issues.keys(), ...linked])].sort(strongest)

  const placed = new Map<string, Problem>()
  const place = (component: string): Problem => {
    const top: Problem = { component, candidate: candidates.get(component), issues: issues.get(component) ?? [], also: [], led: [] }
    placed.set(component, top)
    // Breadth first, so a problem hangs under the nearest thing that led to it.
    const queue = [top]
    for (let at = queue.shift(); at; at = queue.shift()) {
      const next = [...(links.get(at.component) ?? [])].sort((a, b) => b[1].confidence - a[1].confidence || strongest(a[0], b[0]))
      for (const [name, link] of next) {
        if (placed.has(name)) {
          if (name !== top.component && placed.get(name) !== at) at.also.push(name)
          continue
        }
        const led: Problem = { component: name, candidate: candidates.get(name), issues: issues.get(name) ?? [], via: link.type, also: [], led: [] }
        placed.set(name, led)
        at.led.push(led)
        queue.push(led)
      }
    }
    return top
  }

  const root = investigation.root_cause?.component
  const main = root && investigation.certainty?.level !== 'insufficient' ? place(root) : null
  const others: Problem[] = []
  // Those nothing led to first, so a tree starts where it starts; what is
  // left after them goes round in a circle and starts at its strongest.
  const caused = new Set([...links.values()].flatMap((out) => [...out.keys()]))
  for (const name of [...names.filter((n) => !caused.has(n)), ...names]) if (!placed.has(name)) others.push(place(name))
  others.sort((a, b) => strongest(a.component, b.component))
  return { main, others }
}

/** Every component in a tree, its top first. */
export function componentsOf(problem: Problem | null): string[] {
  return problem ? [problem.component, ...problem.led.flatMap(componentsOf)] : []
}
