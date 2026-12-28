import type { Topology } from '../lib/api'

/*
 * One node's own map: it, everything that calls it, everything it calls.
 *
 * A double click on the service map opens it. The map around a node says who
 * talks to whom in the whole system; this one answers a single question —
 * which applications, databases, brokers and outside services this node is
 * connected to — so a line between two of its neighbours is left out.
 */

export function connectionsOf(
  topology: Topology,
  name: string,
  /** Every service's application, to say whose a neighbour is when the
   *  server has not said it already. */
  owners?: ReadonlyMap<string, string>,
): Topology {
  const edges = topology.edges.filter((edge) => edge.client === name || edge.server === name)
  const near = new Set([name, ...edges.flatMap((edge) => [edge.client, edge.server])])
  const home = owners?.get(name)
  return {
    range: topology.range,
    nodes: topology.nodes
      .filter((node) => near.has(node.name))
      .map((node) => {
        if (node.kind !== 'service' || node.application) return node
        const application = owners?.get(node.name)
        return application ? { ...node, application, boundary: application !== home } : node
      }),
    edges,
  }
}
