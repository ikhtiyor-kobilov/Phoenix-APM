import { cleanup, createEvent, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { MemoryRouter, Route, Routes, useLocation } from 'react-router'

import { ServiceMap } from './ServiceMap'
import { I18nProvider } from '../i18n/I18nProvider'
import { QueryProvider } from '../state/query'
import type { RED, Topology } from '../lib/api'

/*
 * The map page: the flow map's cards are buttons, a selection lives in the
 * URL, and the side panel describes whatever is selected — down to the
 * requests behind each number.
 */

const red = (over: Partial<RED> = {}): RED => ({
  calls: 100,
  errors: 0,
  error_rate: 0,
  calls_per_sec: 1,
  latency: { p50_ns: 1e6, p95_ns: 2e6, p99_ns: 1e7 },
  ...over,
})

const topology: Topology = {
  range: { from: '2026-09-14T09:00:00Z', to: '2026-09-14T10:00:00Z' },
  nodes: [
    {
      name: 'checkout',
      kind: 'service',
      environments: ['production'],
      versions: null,
      last_seen: '2026-09-14T10:00:00Z',
      ...red({ errors: 12, error_rate: 0.12 }),
    },
    {
      name: 'payment',
      kind: 'service',
      environments: ['production'],
      versions: null,
      last_seen: '2026-09-14T10:00:00Z',
      ...red({ calls: 900 }),
    },
  ],
  edges: [{ client: 'checkout', server: 'payment', connection_type: 'http', timeout_rate: 0, ...red() }],
}

const breakdown = {
  calls: 120, normal: 100, slow: 8, very_slow: 3, stalled: 1, errors: 8, http_4xx: 2, http_5xx: 5, suspicious: 1,
  duration_sum_ns: 120 * 30e6, p50_ns: 2e7, p95_ns: 9e7, p99_ns: 2e8,
}

let requested: string[] = []
let denied: string[] = []
vi.mock('../auth/AuthProvider', async (original) => ({
  ...(await original<object>()),
  useCanSee: () => (section: string | undefined) => !section || !denied.includes(section),
}))
let current: Topology = topology
let inspection: object = {}
let applications: { name: string; services: string[] }[] = []

/** An estate past the clustering threshold: two families of 65 services. */
const estate: Topology = {
  range: topology.range,
  nodes: ['orders', 'billing'].flatMap((family) =>
    Array.from({ length: 65 }, (_, i) => ({
      name: `${family}-${i + 1}`,
      kind: 'service' as const,
      environments: ['production'],
      versions: null,
      last_seen: '2026-09-14T10:00:00Z',
      ...red(),
    })),
  ),
  edges: [{ client: 'orders-1', server: 'billing-1', connection_type: 'http', timeout_rate: 0, ...red() }],
}

function stub() {
  requested = []
  vi.stubGlobal(
    'fetch',
    vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input)
      requested.push(url)
      const body = url.includes('/investigation')
        ? inspection
        : url.includes('/logs?')
        ? { lines: [{ timestamp: '2026-09-14T09:30:00Z', service: 'payment', level: 'error', body: 'card gateway refused', pattern_hash: '1' }] }
        : url.includes('/backends/shop-db')
        ? { ...red(), name: 'shop-db', technology: 'postgresql', connection_type: 'db', total_ns: 9e9, callers: ['checkout'],
            range: topology.range, caller_detail: [{ service: 'checkout', ...red(), total_ns: 9e9 }],
            statements: [
              { statement: 'SELECT * FROM orders WHERE id = ?', database: 'shop', services: ['checkout'],
                calls: 900, errors: 0, total_ns: 9e9, avg_ns: 1e7, p95_ns: 3e7, max_ns: 9e7 },
              { statement: 'SELECT count(*) FROM report', database: 'shop', services: ['checkout'],
                calls: 2, errors: 0, total_ns: 4e9, avg_ns: 2e9, p95_ns: 3e9, max_ns: 3e9 },
            ] }
        : url.includes('/databases/shop-db')
          ? { range: topology.range, collected: false, samples: 0, wait_states: [], queries: [] }
        : url.includes('/edges/red')
        ? { service: 'checkout', operation: '-> payment', range: topology.range, step_seconds: 60, points: [] }
        : url.includes('/explain')
        ? { subject: 'checkout', reasons: ['error rate 12% against 0.1% before'], summary: 'checkout started failing after a deploy',
            candidate: { component: 'payment', score_label: 'strong', summary: '', kind: 'service', score: 80, terms: [], evidence: [] } }
        : url.includes('/playbook')
          ? { service: 'checkout', playbooks: [{ id: 'p', title: 'Roll back the last deploy', condition: '', confidence: 0.8, matched: [],
              diagnostics: [{ order: 1, action: 'Compare the versions' }], remediation: [] }] }
          : url.includes('/topology')
        ? current
        : url.includes('/requests/summary')
          ? { range: topology.range, totals: breakdown, previous: { ...breakdown, slow: 2 }, series: [], problems: [] }
          : url.includes('/requests')
            ? {
                range: topology.range,
                requests: [
                  { trace_id: 'abc123', ts: '2026-09-14T09:30:00Z', service: 'checkout', operation: 'POST /pay',
                    duration_ns: 9e8, status: 'ok', category: 'slow', slow_ns: 1e8 },
                ],
              }
            : url.includes('/applications')
              ? { applications, unassigned: [], range: topology.range }
              : url.includes('/alerts')
                ? { alerts: [] }
                : url.includes('/slos')
                  ? { slos: [] }
                  : url.includes('/changes')
                    ? { changes: [] }
                    : {}
      return { ok: true, status: 200, statusText: '200', json: async () => body } as Response
    }),
  )
}

function Here() {
  const { search } = useLocation()
  return <p data-testid="here">{search}</p>
}

function show(path = '/map') {
  stub()
  return render(
    <MemoryRouter initialEntries={[path]}>
      <I18nProvider initial="en">
        <QueryProvider>
          <ServiceMap />
          <Routes>
            <Route path="*" element={<Here />} />
          </Routes>
        </QueryProvider>
      </I18nProvider>
    </MemoryRouter>,
  )
}

afterEach(() => {
  vi.unstubAllGlobals()
  current = topology
  applications = []
  denied = []
})

const card = (name: string) => screen.findByRole('button', { name: new RegExp(`^${name}:`) })

describe('the service map page', () => {
  it('draws every service as a card and describes the whole system until one is picked', async () => {
    show()
    expect(await card('checkout')).toBeInTheDocument()
    expect(await card('payment')).toBeInTheDocument()
    expect(screen.getByRole('heading', { name: 'Whole system' })).toBeInTheDocument()
    // Every service's requests, not only those that entered the system: a
    // failure behind the first service is one too.
    await waitFor(() => expect(requested.some((u) => u.includes('/requests/summary'))).toBe(true))
    const summaries = requested.filter((u) => u.includes('/requests/summary'))
    expect(summaries.filter((u) => u.includes('entry=') || u.includes('services='))).toEqual([])
    expect(await screen.findByRole('button', { name: /^Slow\s*8/ })).toBeInTheDocument()
  })

  it("sums an application's services until one is picked, and goes back to the sum when it is let go", async () => {
    applications = [{ name: 'shop', services: ['checkout', 'payment'] }]
    show('/map?app=shop')
    const last = () => requested.filter((u) => u.includes('/requests/summary')).at(-1) ?? ''
    await waitFor(() => expect(last()).toContain('services=checkout%2Cpayment'))
    expect(last()).not.toContain('entry=')

    const checkout = await card('checkout')
    checkout.focus()
    await userEvent.keyboard('{Enter}')
    await waitFor(() => expect(last()).toMatch(/services=checkout(&|$)/))

    await userEvent.click(screen.getByRole('button', { name: 'Close' }))
    await waitFor(() => expect(last()).toContain('services=checkout%2Cpayment'))
  })

  it('narrows the map to a name, and says so when nothing matches', async () => {
    show()
    await card('checkout')
    await userEvent.type(screen.getByRole('searchbox', { name: 'Filter by name' }), 'payment')
    await waitFor(() => expect(screen.queryByRole('button', { name: /^checkout:/ })).toBeNull())
    expect(screen.getByRole('button', { name: /^payment:/ })).toBeInTheDocument()
    expect(screen.getByTestId('here').textContent).toContain('q=payment')

    await userEvent.type(screen.getByRole('searchbox', { name: 'Filter by name' }), 'zzz')
    expect(await screen.findByText(/Nothing on the map matches/)).toBeInTheDocument()
  })

  it('names the layout toggle once and shows its state by being pressed', async () => {
    show()
    await card('checkout')
    // A toggle whose label flips reads as the action on one side and the
    // state on the other; one name and a pressed state cannot be misread.
    const toggle = screen.getByRole('button', { name: 'Full-width map' })
    expect(toggle).toHaveAttribute('aria-pressed', 'false')
    await userEvent.click(toggle)
    expect(screen.getByRole('button', { name: 'Full-width map' })).toHaveAttribute('aria-pressed', 'true')
    expect(screen.getByTestId('here').textContent).toContain('wide=1')
  })

  it('turns the colours to what changed, and names what got worse and what is new', async () => {
    current = {
      ...topology,
      nodes: [
        // Twelve points worse than the window before: the regression.
        { ...topology.nodes[0]!, previous: red({ error_rate: 0.001 }) },
        // Failing at the same rate as before: red on health, not on change.
        { ...topology.nodes[1]!, ...red({ calls: 900, error_rate: 0.2 }), previous: red({ error_rate: 0.2 }) },
        { name: 'ledger', kind: 'service', environments: null, versions: null, last_seen: '2026-09-14T10:00:00Z', ...red() },
      ],
    }
    show()
    await card('checkout')

    const toggle = screen.getByRole('button', { name: 'What changed' })
    expect(toggle).toHaveAttribute('aria-pressed', 'false')
    await userEvent.click(toggle)
    expect(screen.getByTestId('here').textContent).toContain('lens=change')

    const summary = screen.getByRole('status')
    expect(within(summary).getByText('Worse than before:')).toBeInTheDocument()
    expect(within(summary).getByRole('button', { name: 'checkout' })).toBeInTheDocument()
    expect(within(summary).queryByRole('button', { name: 'payment' })).not.toBeInTheDocument()
    expect(within(summary).getByRole('button', { name: 'ledger' })).toBeInTheDocument()

    await userEvent.click(within(summary).getByRole('button', { name: 'checkout' }))
    expect(screen.getByTestId('here').textContent).toContain('service=checkout')
  })

  it('selects a card into the URL and turns the panel to that service', async () => {
    show()
    const checkout = await card('checkout')
    // The cards answer a pointer, as the map is used; the keyboard too.
    checkout.focus()
    await userEvent.keyboard('{Enter}')
    expect(screen.getByTestId('here').textContent).toContain('service=checkout')
    expect(await screen.findByRole('heading', { name: 'checkout' })).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Service page' })).toHaveAttribute('href', expect.stringContaining('/services/checkout'))
    await waitFor(() => expect(requested.some((u) => u.includes('/requests/summary') && u.includes('services=checkout'))).toBe(true))
    // checkout is failing, so the panel says why, and what to do first.
    expect(await screen.findByText('checkout started failing after a deploy')).toBeInTheDocument()
    expect(await screen.findByText('Roll back the last deploy')).toBeInTheDocument()
  })

  it('turns the panel to what a database is asked, slowest first on request', async () => {
    current = {
      ...topology,
      nodes: [...topology.nodes, { name: 'shop-db', kind: 'infrastructure', connection_type: 'db', environments: ['production'],
        versions: null, last_seen: '2026-09-14T10:00:00Z', facet: { technology: 'postgresql' }, ...red() }],
      edges: [...topology.edges, { client: 'checkout', server: 'shop-db', connection_type: 'db', timeout_rate: 0, ...red() }],
    }
    const { container } = show('/map?service=shop-db')
    // The statement is highlighted token by token; its title is the whole text.
    const order = () => [...container.querySelectorAll('.backends-statement code[title]')].map((c) => c.getAttribute('title'))
    await waitFor(() => expect(order()[0]).toContain('FROM orders'))
    expect(screen.getAllByText('from checkout').length).toBe(2)
    expect(screen.getByText(/^p95 3(\.0+)? ?s$/)).toBeInTheDocument()
    expect(requested.some((u) => u.includes('/backends/shop-db'))).toBe(true)

    await userEvent.click(screen.getByRole('button', { name: 'Slowest (p95)' }))
    expect(order()[0]).toContain('FROM report')
  })

  it('picks a line into the URL and turns the panel to the calls along it', async () => {
    const { container } = show()
    await card('checkout')
    const hit = container.querySelector('.flow-edge-hit')!
    fireEvent.pointerUp(hit)
    await waitFor(() => expect(screen.getByTestId('here').textContent).toContain('edge=checkout%3Epayment'))
    expect(await screen.findByRole('heading', { name: 'checkout → payment' })).toBeInTheDocument()
    await waitFor(() => expect(requested.some((u) => u.includes('/edges/red') && u.includes('client=checkout'))).toBe(true))

    // Picking a node from the panel replaces the line, rather than adding to it.
    await userEvent.click(screen.getByRole('button', { name: 'payment' }))
    await waitFor(() => expect(screen.getByTestId('here').textContent).toContain('service=payment'))
    expect(screen.getByTestId('here').textContent).not.toContain('edge=')
  })

  it('opens the slow requests behind the scorecard\'s count', async () => {
    show('/map?service=checkout')
    const slow = await screen.findByRole('button', { name: /^Slow\s*8/ })
    await userEvent.click(slow)
    const drawer = await screen.findByRole('dialog', { name: 'Requests' })
    expect(await within(drawer).findByText('POST /pay')).toBeInTheDocument()
    expect(within(drawer).getByRole('link', { name: /POST \/pay/ })).toHaveAttribute('href', expect.stringContaining('/traces/abc123'))
    expect(requested.some((u) => u.includes('/requests?') && u.includes('category=slow'))).toBe(true)
  })

  it("opens a node's own map on a double click: what it is connected to, and nothing else", async () => {
    applications = [{ name: 'shop', services: ['checkout', 'payment'] }, { name: 'money', services: ['ledger'] }]
    const service = (name: string) => ({ ...topology.nodes[0]!, ...red(), name })
    const call = (client: string, server: string) => ({ ...topology.edges[0]!, client, server })
    current = {
      ...topology,
      nodes: [...topology.nodes, service('ledger'), service('mailer'),
        { ...service('shop-db'), kind: 'infrastructure' as const, connection_type: 'db', facet: { technology: 'postgresql' } }],
      edges: [call('checkout', 'payment'), call('payment', 'shop-db'), call('payment', 'ledger'), call('ledger', 'mailer')],
    }
    show('/map?q=pay')
    const payment = await card('payment')
    fireEvent.pointerEnter(document.querySelector('.flow-node')!)
    expect(document.querySelector('.flow-hover')).not.toBeNull()
    for (const at of [1000, 1100]) {
      const click = createEvent.click(payment)
      Object.defineProperty(click, 'timeStamp', { value: at })
      fireEvent(payment, click)
    }
    // The card belonged to the map that was left.
    await waitFor(() => expect(document.querySelector('.flow-hover')).toBeNull())

    // The filter is left behind: it would hide the connections asked for.
    await waitFor(() => expect(screen.getByTestId('here').textContent).toBe('?focus=payment'))
    for (const name of ['checkout', 'payment', 'shop-db', 'ledger']) expect(await card(name)).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /^mailer:/ })).toBeNull()
    expect(screen.getByText('connected to: 3')).toBeInTheDocument()
    // Another application's service says whose it is.
    expect(await screen.findByText('money')).toBeInTheDocument()
    expect(screen.getByRole('heading', { name: 'payment' })).toBeInTheDocument()

    // From there to a neighbour's own map, and back out to the whole one.
    const ledger = await card('ledger')
    fireEvent.click(ledger)
    expect(await screen.findByRole('heading', { name: 'ledger' })).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Show its connections' }))
    expect(await card('mailer')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /^checkout:/ })).toBeNull()
    await userEvent.click(screen.getByRole('button', { name: /Whole map/ }))
    expect(await card('checkout')).toBeInTheDocument()
    expect(screen.getByTestId('here').textContent).toBe('')
  })

  it("leads the panel with the charts on a node's own map, and keeps them under the whole one", async () => {
    show('/map?focus=payment')
    const inPanel = () => document.querySelectorAll('.map-side .insight-compact-chart')
    await waitFor(() => expect(inPanel()).toHaveLength(3))
    expect(document.querySelector('.map-strip')).toBeNull()
    cleanup()
    show()
    await waitFor(() => expect(document.querySelectorAll('.map-strip .insight-chart')).toHaveLength(3))
    expect(inPanel()).toHaveLength(0)
  })

  it("asks for a service's map under its application, and for a database's across all of them", async () => {
    applications = [{ name: 'shop', services: ['checkout', 'payment'] }]
    show('/map?app=shop&focus=payment')
    const last = () => requested.filter((u) => u.includes('/topology?')).at(-1) ?? ''
    await waitFor(() => expect(last()).toContain('app=shop'))
    cleanup()
    show('/map?app=shop&focus=shop-db')
    await waitFor(() => expect(requested.some((u) => u.includes('/applications'))).toBe(true))
    await waitFor(() => expect(last()).not.toBe(''))
    expect(requested.filter((u) => u.includes('/topology?') && u.includes('app='))).toEqual([])
  })

  it('ties the problems together on request, with the main one on top', async () => {
    inspection = {
      range: topology.range,
      root_cause: { component: 'payment', score: 82 },
      certainty: { level: 'conclusive', reason: 'payment leads' },
      candidates: [{ component: 'payment', kind: 'service', score: 82, summary: 'payment failed first', evidence: [] }],
      issues: [
        { fingerprint: 'a', service: 'payment', exception: 'PoolTimeout', sample_message: 'no free connection', location: 'pool.py:41', advice: 'connections_full', occurrence_count: 30 },
        { fingerprint: 'b', service: 'mailer', exception: 'SMTPError', occurrence_count: 2 },
      ],
      causal_graph: { edges: [{ source_component: 'payment', target_component: 'checkout', relationship_type: 'caused', confidence_score: 0.9 }] },
      playbooks: [{ id: 'CONNECTION_REFUSED', title: '', condition: '', confidence: 1, matched: [], diagnostics: [], remediation: [{ order: 1, action: 'Restore an instance of the dependency', risk: 'low' }] }],
    }
    show('/map')
    await card('payment')
    expect(requested.some((u) => u.includes('/investigation'))).toBe(false)

    await userEvent.click(screen.getByRole('button', { name: 'Deep inspection' }))
    const main = await screen.findByRole('region', { name: 'main problem' })
    expect(within(main).getByRole('button', { name: 'payment' })).toBeInTheDocument()
    expect(main.textContent).toContain('PoolTimeout: no free connection')
    expect(main.textContent).toContain('pool.py:41')
    expect(main.textContent).toContain('Problems elsewhere that come from it: 1')
    const side = screen.getByRole('complementary')
    expect(side.textContent).toMatch(/What it led to.*broke:.*checkout.*Separate problems.*mailer/)
    // The advice is the error's own: a full database is not one to restart.
    expect(side.textContent).toContain('pg_stat_activity')
    expect(side.textContent).not.toContain('Restore an instance')

    // A problem opens its service, and the map keeps the mode.
    await userEvent.click(within(main).getByRole('button', { name: 'payment' }))
    await waitFor(() => expect(screen.getByTestId('here').textContent).toBe('?inspect=1&service=payment'))
  })

  it('does not offer the inspection to an account denied a section it quotes', async () => {
    denied = ['changes']
    show('/map?inspect=1')
    await card('payment')
    expect(screen.queryByRole('button', { name: 'Deep inspection' })).toBeNull()
    expect(requested.some((u) => u.includes('/investigation'))).toBe(false)
  })

  it.each(['insufficient', 'ambiguous'])('quotes the log of the strongest candidate when the inspection is %s', async (level) => {
    inspection = {
      range: topology.range,
      root_cause: { component: 'payment', service: 'payment', score: 31 },
      certainty: { level, reason: 'nobody can tell' },
      candidates: [{ component: 'payment', service: 'payment', kind: 'service', score: 31, summary: '', evidence: [] }],
      issues: [],
      causal_graph: { edges: [] },
      playbooks: [],
    }
    show('/map?inspect=1')
    expect(await screen.findByText('card gateway refused')).toBeInTheDocument()
    expect(screen.queryByText(/nobody can tell/)).toBeNull()
  })

  it('keeps a folded group lit when the main problem reached one of its services', async () => {
    current = estate
    inspection = {
      range: topology.range,
      root_cause: { component: 'orders-1', score: 82 },
      certainty: { level: 'conclusive', reason: '' },
      candidates: [{ component: 'orders-1', kind: 'service', score: 82, summary: '', evidence: [] }],
      issues: [],
      causal_graph: { edges: [{ source_component: 'orders-1', target_component: 'billing-7', relationship_type: 'caused', confidence_score: 0.9 }] },
      playbooks: [],
    }
    show('/map?inspect=1')
    await screen.findByRole('region', { name: 'main problem' })
    expect(screen.getByRole('button', { name: /^Group billing/ }).closest('.is-dim')).toBeNull()
    expect((await card('orders-2')).closest('.is-dim')).not.toBeNull()
  })

  it('groups an estate too big to draw node by node, and opens a group into the URL', async () => {
    current = estate
    show()
    const group = await screen.findByRole('button', { name: /^Group orders, 65 nodes/ })
    expect(screen.getByText(/130 nodes, grouped into 2/)).toBeInTheDocument()
    expect(screen.getAllByText(/65 nodes/).length).toBeGreaterThan(0)
    group.focus()
    await userEvent.keyboard('{Enter}')
    await waitFor(() => expect(screen.getByTestId('here').textContent).toContain('open=group%3Astem%3Aorders'))
    expect(await card('orders-17')).toBeInTheDocument()
    // The other family stays closed.
    expect(screen.getByRole('button', { name: /^Group billing/ })).toBeInTheDocument()
  })
})
