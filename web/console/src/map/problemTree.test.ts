import { describe, expect, it } from 'vitest'

import type { Investigation } from '../lib/api'
import { componentsOf, problemForest } from './problemTree'

const link = (source_component: string, target_component: string, relationship_type = 'caused', confidence_score = 0.9) => ({
  source_component, target_component, relationship_type, confidence_score, source_event: '', target_event: '',
})
const candidate = (component: string, score: number) => ({ component, score, kind: 'service' })

const investigation = (over: object) =>
  ({
    candidates: [candidate('postgres', 80), candidate('payment', 50), candidate('mailer', 40), candidate('gateway', 20)],
    root_cause: candidate('postgres', 80),
    certainty: { level: 'conclusive', reason: '' },
    issues: [],
    causal_graph: { events: null, edges: [link('postgres', 'payment'), link('payment', 'gateway', 'propagated_to'), link('payment', 'gateway', 'caused', 0.5)] },
    ...over,
  }) as unknown as Investigation

describe('the problems of a window, tied together', () => {
  it('puts the cause on top and what it led to under it, step by step', () => {
    const { main, others } = problemForest(investigation({}))
    expect(componentsOf(main)).toEqual(['postgres', 'payment', 'gateway'])
    expect(main?.led[0]?.led[0]).toMatchObject({ component: 'gateway', via: 'propagated_to' })
    // Failing at the same time is not a link.
    expect(others.map((p) => p.component)).toEqual(['mailer'])
  })

  it('goes step by step where the cause is also linked straight to the top', () => {
    const { main } = problemForest(
      investigation({
        causal_graph: { events: null, edges: [link('postgres', 'gateway'), link('postgres', 'payment'), link('payment', 'gateway')] },
      }),
    )
    expect(main?.led.map((p) => p.component)).toEqual(['payment'])
    expect(main?.led[0]?.led.map((p) => p.component)).toEqual(['gateway'])
  })

  it('does not join what only moved together', () => {
    const { main, others } = problemForest(
      investigation({ causal_graph: { events: null, edges: [link('postgres', 'payment', 'correlated_with')] } }),
    )
    expect(componentsOf(main)).toEqual(['postgres'])
    expect(others.map((p) => p.component)).toEqual(['payment', 'mailer', 'gateway'])
  })

  it('names no main problem when the evidence does not', () => {
    const { main, others } = problemForest(investigation({ certainty: { level: 'insufficient', reason: '' } }))
    expect(main).toBeNull()
    expect(others.map((p) => p.component)).toEqual(['postgres', 'mailer'])
  })

  it('says so when a separate problem touches the main one', () => {
    const { others } = problemForest(
      investigation({ causal_graph: { events: null, edges: [link('postgres', 'payment'), link('mailer', 'payment')] } }),
    )
    expect(others.find((p) => p.component === 'mailer')?.also).toEqual(['payment'])
  })

  it('survives a circle, and files a failed call under what was called', () => {
    const { main, others } = problemForest(
      investigation({
        candidates: null,
        root_cause: undefined,
        issues: [{ service: 'web', dependency: 'api', occurrence_count: 3 }],
        causal_graph: { events: null, edges: [link('api', 'web'), link('web', 'api')] },
      }),
    )
    expect(main).toBeNull()
    expect(others).toHaveLength(1)
    expect(componentsOf(others[0]!)).toEqual(['api', 'web'])
    expect(others[0]!.issues).toHaveLength(1)
  })
})
