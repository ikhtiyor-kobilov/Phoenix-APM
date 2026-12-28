import { describe, expect, it } from 'vitest'

import type { Topology } from '../lib/api'
import { connectionsOf } from './connections'

const edge = (client: string, server: string) => ({ client, server })

const topology = {
  range: { from: '', to: '' },
  nodes: [
    { name: 'web', kind: 'service' },
    { name: 'api', kind: 'service' },
    { name: 'billing', kind: 'service' },
    { name: 'postgresql', kind: 'infrastructure' },
    { name: 'mailer', kind: 'service' },
  ],
  edges: [edge('web', 'api'), edge('api', 'postgresql'), edge('api', 'billing'), edge('web', 'postgresql'), edge('billing', 'mailer')],
} as unknown as Topology

const names = (t: Topology) => t.nodes.map((node) => node.name)

describe("one node's connections", () => {
  it('keeps its callers and what it calls, and nothing further away', () => {
    const own = connectionsOf(topology, 'api')
    expect(names(own)).toEqual(['web', 'api', 'billing', 'postgresql'])
    // web also calls postgresql, which is not a connection of api's.
    expect(own.edges).toHaveLength(3)
  })

  it('shows a database with everybody who calls it, each under its application', () => {
    const own = connectionsOf(topology, 'postgresql', new Map([['web', 'shop'], ['api', 'shop']]))
    expect(names(own)).toEqual(['web', 'api', 'postgresql'])
    expect(own.nodes[0]).toMatchObject({ application: 'shop', boundary: true })
  })

  it("marks only another application's services as such", () => {
    const own = connectionsOf(topology, 'api', new Map([['web', 'shop'], ['api', 'shop'], ['billing', 'money']]))
    expect(own.nodes.filter((node) => node.boundary).map((node) => node.name)).toEqual(['billing'])
  })

  it('draws a node nobody calls on its own', () => {
    expect(names(connectionsOf({ ...topology, edges: [] }, 'api'))).toEqual(['api'])
  })
})
