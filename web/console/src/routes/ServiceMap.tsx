import { useCallback, useEffect, useMemo, useRef } from 'react'
import { Link, useLocation, useSearchParams } from 'react-router'

import { getApplications, getTopology, getTransactions, investigateWindow } from '../lib/api'
import { UNASSIGNED_APP } from '../lib/app'
import { useCanSee } from '../auth/AuthProvider'
import { INSPECTION_SECTIONS } from '../auth/sections'
import type { Investigation, Topology, TopologyEdge, TopologyNode } from '../lib/api'
import { useResource } from '../hooks/useResource'
import { useAppWindowResolver, useQueryState, useWindowResolver } from '../state/query'
import { applyFilters, changeHealthOf } from '../map/filters'
import { MapLensProvider } from '../flowmap/lens'
import { useOverlays } from '../map/useOverlays'
import { useTierNodes } from '../map/useTierNodes'
import { appDecor } from '../map/appDecor'
import { connectionsOf } from '../map/connections'
import { InspectPanel } from '../map/InspectPanel'
import { componentsOf, problemForest } from '../map/problemTree'
import { AppHealth } from '../map/AppHealth'
import { ServiceApis } from '../map/ApiList'
import { TransactionTable } from '../transactions/TransactionTable'
import '../transactions/transactions.css'
import { identify } from '../map/technology'
import { TechBadge } from '../map/TechBadge'
import { DOUBLE_CLICK_MS, FlowMap } from '../flowmap/FlowMap'
import { blastRadius } from '../flowmap/reach'
import type { NodeMark } from '../flowmap/FlowMap'
import { clusterTopology } from '../flowmap/cluster'
import { RequestInsight } from '../insight/RequestInsight'
import { RequestScorecard } from '../insight/RequestScorecard'
import { RequestCharts } from '../insight/RequestCharts'
import { ProblemList } from '../insight/ProblemList'
import { EdgePanel } from '../insight/EdgePanel'
import { BackendDetailPanel } from './BackendsSection'
import { Diagnosis } from '../insight/Diagnosis'
import { edgeKey } from '../flowmap/layout'
import { useI18n } from '../i18n/I18nProvider'
import { EmptyState, ErrorState, HealthBadge, Spinner } from '../ui/primitives'
import { NameSearch } from '../ui/NameSearch'
import { formatDurationNs, formatPercent, formatPerMinute, perMinuteUnit } from '../lib/format'
import { edgeHealthOf, healthOf, HEALTH_VAR } from '../lib/health'
import '../ui/Sections.css'
import './map.css'
import { WidenRange } from '../ui/WidenRange'

/*
 * The service map.
 *
 * Two halves of one question. On the left, the flow map: what calls what,
 * and how each part is doing, as cards that stay where they are. On the
 * right, the requests of whatever is selected — one service, or with nothing
 * selected the whole system (or one application) — sorted the way an
 * operator acts on them: slow, very slow, stalled, failed, 5xx, 4xx and
 * suspicious, each a click away from the requests themselves; with load,
 * response time and errors over the window against a baseline, and the
 * problems behind the failures.
 *
 * A double click opens a node's own map: it and everything it is connected to
 * — callers, services of other applications, databases, outside services —
 * and nothing else. Each one is a step in the browser's history, so Back
 * walks out the way the reader walked in.
 *
 * Every piece of state that could disagree is in the URL — the window, the
 * environment, the selected node, the application, the filters, the
 * comparison — so the left and the right always describe the same thing,
 * and a link pasted into a channel opens on the same view.
 */

export function ServiceMap() {
  const { t, tn } = useI18n()
  const resolveWindow = useWindowResolver()
  const resolveAppWindow = useAppWindowResolver()
  const { range, env, app, refresh } = useQueryState()
  const [params, setParams] = useSearchParams()
  const { search } = useLocation()

  const query = params.get('q') ?? ''
  const unhealthyOnly = params.get('unhealthy') === '1'
  const showRetired = params.get('retired') === '1'
  const pickedEdge = params.get('edge')
  // One node's own map. The panel is about that node until another one, or a
  // line, is picked on it.
  const focus = params.get('focus')
  const selected = params.get('service') ?? (pickedEdge ? null : focus)
  const wide = params.get('wide') === '1'
  // What the colours mean: health now, or how much worse than the window
  // before (flowmap/lens.tsx).
  const lens = params.get('lens') === 'change' ? 'change' : 'health'
  const tab = (params.get('tab') ?? 'dashboard') as 'dashboard' | 'transactions' | 'errors'
  // Opened groups, by id, in the URL like everything else on this page: a
  // link to an opened application opens it for whoever follows the link.
  const openParam = params.get('open') ?? ''
  const open = useMemo(() => new Set(openParam.split(',').filter(Boolean)), [openParam])

  const setParam = useCallback(
    (key: string, value: string) => {
      setParams(
        (previous) => {
          const next = new URLSearchParams(previous)
          if (value) next.set(key, value)
          else next.delete(key)
          return next
        },
        { replace: true },
      )
    },
    [setParams],
  )

  // With an application the server draws its part of the map: its services,
  // what they call, and the other applications' services at its edge.
  // Without one it is every service there is.
  const apps = useResource((signal) => getApplications(resolveWindow(), signal), [range.id, env])
  // Whose each service is, the unfiled ones included.
  const owners = useMemo(() => {
    const out = new Map<string, string>()
    for (const service of apps.data?.unassigned ?? []) out.set(service, UNASSIGNED_APP)
    for (const a of apps.data?.applications ?? []) for (const service of a.services) out.set(service, a.name)
    return out
  }, [apps.data])
  // A node's own map holds all of its connections. A service has them on its
  // application's map, neighbours and database names included; a database or
  // an outside service is called from any application, so it is asked for
  // across all of them.
  const topologyApp = focus ? (owners.get(focus) ?? '') : app
  const topology = useResource<Topology>(
    (signal) => getTopology({ ...resolveWindow(), ...(topologyApp ? { app: topologyApp } : {}) }, signal),
    [range.id, env, topologyApp],
    refresh.ms,
  )
  const appServices = useMemo(() => {
    if (!apps.data) return null
    if (app === UNASSIGNED_APP) return apps.data.unassigned
    return apps.data.applications.find((a) => a.name === app)?.services ?? null
  }, [apps.data, app])

  // Retired services that still send are left off the map unless asked for:
  // retiring one says it is not part of the picture any more, and a node
  // drawn anyway read as a live service of somebody else's.
  const retired = useMemo(
    () => new Set((apps.data?.applications ?? []).flatMap((a) => (a.retired_sending ?? []).map((r) => r.service))),
    [apps.data],
  )
  const visible = useMemo(() => {
    if (!topology.data) return null
    if (focus) return applyFilters(connectionsOf(topology.data, focus, owners), { query, unhealthyOnly, keep: focus })
    return applyFilters(topology.data, { query, unhealthyOnly, keep: selected, hide: showRetired ? undefined : retired })
  }, [topology.data, query, unhealthyOnly, selected, showRetired, retired, focus, owners])

  // Every service's application, for grouping an estate too big to draw
  // node by node.
  const appOf = useMemo(() => {
    const out = new Map<string, string>()
    for (const a of apps.data?.applications ?? []) for (const service of a.services) out.set(service, a.name)
    return out
  }, [apps.data])
  // Deep inspection: the problems in view tied together, the one they come from
  // on top. Asked for, never polled: it is the most expensive read there is.
  const canInspect = INSPECTION_SECTIONS.every(useCanSee())
  const inspecting = canInspect && params.get('inspect') === '1'
  const inspected = focus ? (owners.has(focus) ? { service: focus } : {}) : app ? { app } : {}
  const inspection = useResource<Investigation | null>(
    (signal) => (inspecting ? investigateWindow({ ...resolveWindow(), ...inspected }, signal) : Promise.resolve(null)),
    [inspecting, range.id, env, inspected.service, inspected.app],
  )
  const forest = useMemo(() => (inspecting && inspection.data ? problemForest(inspection.data) : null), [inspecting, inspection.data])
  const clustered = useMemo(
    () => (visible ? clusterTopology(visible, appOf, { open, keep: [selected, forest?.main?.component].filter((name) => name != null) }) : null),
    [visible, appOf, open, selected, forest],
  )
  const openGroup = (id: string) => setParam('open', [...open, id].join(','))

  const { byService: overlays } = useOverlays(refresh.ms)
  const tiers = useTierNodes(refresh.ms)
  const txs = useResource(
    (signal) => getTransactions({ ...resolveAppWindow(), limit: 500 }, signal),
    [range.id, env, app],
    refresh.ms,
  )
  const scopedTxs = useMemo(() => {
    const rows = txs.data?.transactions ?? []
    if (selected) return rows.filter((tx) => tx.service === selected || tx.services?.includes(selected))
    if (!appServices) return rows
    const members = new Set(appServices)
    return rows.filter((tx) => members.has(tx.service))
  }, [txs.data, appServices, selected])
  // The selected service's endpoints that are transactions of their own.
  const mapped = useMemo(
    () => new Set(scopedTxs.filter((tx) => tx.service === selected).map((tx) => tx.name)),
    [scopedTxs, selected],
  )
  const marks = useMemo(() => {
    const out = new Map<string, NodeMark>()
    for (const [service, overlay] of overlays) {
      if (!overlay.severity && overlay.deploys === 0) continue
      out.set(service, { severity: overlay.severity, deployed: overlay.deploys > 0 })
    }
    return out
  }, [overlays])

  // The main problem and all it led to, lit on the map while nothing is picked.
  const chain = useMemo(() => {
    const drawn = new Set(clustered?.topology.nodes.map((n) => n.name))
    const reached = componentsOf(forest?.main ?? null)
    // A closed group stands for its members: a chain that runs through a
    // hundred services must not look broken where they are folded into one.
    const members = new Set(reached)
    const folded = [...(clustered?.groups.values() ?? [])].filter((g) => g.members.some((name) => members.has(name)))
    return [...reached.filter((name) => drawn.has(name)), ...folded.map((g) => g.id)]
  }, [forest, clustered])

  // One selection at a time: a node or a line. Picking one clears the other,
  // in the same URL write, so the panel never describes both.
  const selectNode = (name: string | null) =>
    setParams(
      (previous) => {
        const next = new URLSearchParams(previous)
        next.delete('edge')
        if (name) next.set('service', name)
        else next.delete('service')
        return next
      },
      { replace: true },
    )
  // Another application's service is where this map ends: picking it goes to
  // that application's map rather than opening a panel about it here.
  const decor = useMemo(
    () => appDecor((focus ? visible?.nodes : topology.data?.nodes) ?? [], t, retired),
    [focus, visible, topology.data, t, retired],
  )
  const labels = useMemo(() => {
    const main = forest?.main?.component
    return main ? new Map(decor.labels).set(main, `${main} · ${t('map.inspect.main')}`) : decor.labels
  }, [decor.labels, forest, t])
  // Going there waits out a double click, which is about the node itself; on a
  // node's own map its neighbours are the subject, so there it is a selection.
  const leaving = useRef<number | undefined>(undefined)
  useEffect(() => () => window.clearTimeout(leaving.current), [])
  const pick = (name: string | null) => {
    window.clearTimeout(leaving.current)
    const node = name ? topology.data?.nodes.find((candidate) => candidate.name === name) : undefined
    const owner = node?.boundary && !focus ? node.application : undefined
    if (!owner) {
      selectNode(name)
      return
    }
    leaving.current = window.setTimeout(
      () =>
        setParams((previous) => {
          const next = new URLSearchParams(previous)
          next.set('app', owner)
          for (const key of ['service', 'edge', 'open']) next.delete(key)
          return next
        }),
      DOUBLE_CLICK_MS,
    )
  }
  // A step in the history rather than a replacement: Back returns to the map
  // the node was opened from. The filters stay behind, since one would hide
  // connections the reader came to see.
  const openConnections = (name: string) => {
    window.clearTimeout(leaving.current)
    setParams((previous) => {
      const next = new URLSearchParams(previous)
      for (const key of ['service', 'edge', 'open', 'q', 'unhealthy', 'tab']) next.delete(key)
      const owner = owners.get(name)
      if (next.get('app') && owner) next.set('app', owner)
      next.set('focus', name)
      return next
    })
  }
  const closeConnections = () =>
    setParams((previous) => {
      const next = new URLSearchParams(previous)
      for (const key of ['focus', 'service', 'edge', 'open', 'q', 'unhealthy']) next.delete(key)
      return next
    })
  const selectEdge = (picked: TopologyEdge | null) =>
    setParams(
      (previous) => {
        const next = new URLSearchParams(previous)
        next.delete('service')
        if (picked) next.set('edge', edgeKey(picked.client, picked.server))
        else next.delete('edge')
        return next
      },
      { replace: true },
    )
  const edge = pickedEdge && !selected ? topology.data?.edges.find((e) => edgeKey(e.client, e.server) === pickedEdge) : undefined

  const node = selected ? topology.data?.nodes.find((n) => n.name === selected) : undefined
  const isService = node ? node.kind === 'service' : false

  // A database never reports for itself: its requests are its callers' calls
  // to it, which the request endpoints do not grade. Selecting one shows its
  // callers' requests instead, and says so.
  //
  // With nothing selected it is the requests of every service in view, not
  // only the ones that entered the system: a slow or failed request behind
  // the first service has to show here before anybody knows which service to
  // click. A request that crosses three services counts once in each.
  const scope = useMemo(() => {
    if (selected && isService) return { services: [selected] }
    if (selected && node && topology.data) {
      const callers = topology.data.edges.filter((e) => e.server === selected).map((e) => e.client)
      return { services: callers }
    }
    if (appServices) return { services: appServices }
    return {}
  }, [selected, isService, node, topology.data, appServices])

  const title = selected ?? (app || t('map.side.system'))
  const inbound = selected && topology.data ? topology.data.edges.filter((e) => e.server === selected) : []
  const outbound = selected && topology.data ? topology.data.edges.filter((e) => e.client === selected) : []

  return (
    <div className="map-page">
      <header className="map-head">
        <div className="map-head-title">
          <h1 className="page-title">{t('nav.map')}</h1>
          <span className="page-meta">{range.label}</span>
        </div>
        <div className="map-tools">
          <NameSearch label={t('map.filter.search')} className="map-search" />
          <label className="map-toggle">
            <input
              type="checkbox"
              checked={unhealthyOnly}
              onChange={(event) => setParam('unhealthy', event.target.checked ? '1' : '')}
            />
            {t('map.filter.unhealthy')}
          </label>
          {retired.size > 0 && !focus && (
            <label className="map-toggle">
              <input type="checkbox" checked={showRetired} onChange={(event) => setParam('retired', event.target.checked ? '1' : '')} />
              {t('map.filter.retired', { count: retired.size })}
            </label>
          )}
          {open.size > 0 && (
            <button type="button" className="button" onClick={() => setParam('open', '')}>
              {tn('map.groups.close', open.size)}
            </button>
          )}
          {/* One name, and the pressed look for the state: a label that flipped
              between "Wide map" and "Show details beside the map" named the
              action on one side and was read as the state on the other. */}
          <button type="button" className="button" aria-pressed={wide} onClick={() => setParam('wide', wide ? '' : '1')}>
            {t('map.wide')}
          </button>
          {canInspect && (
            <button
              type="button"
              className="button"
              aria-pressed={inspecting}
              title={t('map.inspect.hint')}
              onClick={() => setParam('inspect', inspecting ? '' : '1')}
            >
              {t('map.inspect')}
            </button>
          )}
          <button
            type="button"
            className="button"
            aria-pressed={lens === 'change'}
            title={t('map.lens.change.hint', { range: range.label })}
            onClick={() => setParam('lens', lens === 'change' ? '' : 'change')}
          >
            {t('map.lens.change')}
          </button>
        </div>
      </header>

      <nav className="section-tabs" aria-label={t('map.tabs')}>
        {(['dashboard', 'transactions', 'errors'] as const).map((key) => (
          <button
            key={key}
            type="button"
            className={tab === key ? 'section-tab is-active' : 'section-tab'}
            aria-current={tab === key ? 'page' : undefined}
            onClick={() => setParam('tab', key === 'dashboard' ? '' : key)}
          >
            {t(`map.tab.${key}`)}
            {key === 'transactions' && scopedTxs.length > 0 && <span className="section-tab-count num">{scopedTxs.length}</span>}
          </button>
        ))}
        <Link className="section-tab" to={{ pathname: '/traces', search: selected && isService ? withParam(search, 'service', selected) : search }}>
          {t('map.tab.snapshots')}
        </Link>
      </nav>

      <RequestInsight scope={scope} title={title}>
        {tab === 'transactions' ? (
          <section className="panel map-tab-panel">
            {scopedTxs.length === 0 ? (
              <EmptyState title={t('apps.transactions.none')} hint={t('apps.transactions.none.hint')} />
            ) : (
              <TransactionTable rows={scopedTxs} search={search} />
            )}
          </section>
        ) : tab === 'errors' ? (
          <section className="panel map-tab-panel">
            <ProblemList limit={50} />
          </section>
        ) : (
          <>
            <div className={wide ? 'map-body is-wide' : 'map-body'}>
              <div className="map-stage">
                {focus && (
                  <div className="map-focus">
                    <button type="button" className="button" onClick={closeConnections}>
                      ← {t('map.focus.back')}
                    </button>
                    <strong>{focus}</strong>
                    <span className="cell-sub">{t('map.focus.count', { count: Math.max(0, (visible?.nodes.length ?? 1) - 1) })}</span>
                  </div>
                )}
                {topology.loading && !topology.data ? (
                  <Spinner label={t('map.loading')} />
                ) : topology.error && !topology.data ? (
                  <ErrorState error={topology.error} onRetry={topology.reload} />
                ) : !visible || visible.nodes.length === 0 ? (
                  <EmptyState
                    title={query || unhealthyOnly ? t('map.filter.none') : t('map.empty.title')}
                    hint={query || unhealthyOnly ? t('map.roster.hint') : t('map.empty.hint')}
                    action={query || unhealthyOnly ? undefined : <WidenRange />}
                  />
                ) : (
                  <>
                    {clustered && clustered.groups.size > 0 && (
                      <p className="map-grouped cell-sub">
                        {t('map.groups.hint', { nodes: visible.nodes.length, shown: clustered.topology.nodes.length })}
                      </p>
                    )}
                    {lens === 'change' && <ChangeSummary nodes={visible.nodes} range={range.label} onSelect={pick} />}
                    <MapLensProvider lens={lens}>
                      <FlowMap
                        topology={clustered?.topology ?? visible}
                        selected={selected}
                        onSelect={pick}
                        onOpen={(name) => (name === focus ? selectNode(null) : openConnections(name))}
                        marks={marks}
                        nodeLabels={labels}
                        highlight={chain.length > 0 && !params.get('service') && !edge ? chain : null}
                        muted={focus ? null : decor.muted}
                        groups={clustered?.groups}
                        onOpenGroup={openGroup}
                        selectedEdge={edge ? pickedEdge : null}
                        onSelectEdge={selectEdge}
                        tiers={tiers}
                        height={680}
                        fitHeight
                        placesKey={`map:${env || '*'}:${focus ? `focus:${focus}` : app || '*'}`}
                      />
                    </MapLensProvider>
                  </>
                )}
              </div>

              <aside className="map-side" aria-label={t('map.side.label')}>
                {edge ? (
                  <>
                    <header className="map-side-head">
                      <div className="map-side-titles">
                        <h2>
                          {edge.client} → {edge.server}
                        </h2>
                        <div className="map-side-meta">
                          <HealthBadge health={edge.calls > 0 ? edgeHealthOf(edge) : 'idle'} />
                          <span className="cell-sub">{edge.connection_type}</span>
                        </div>
                      </div>
                      <button type="button" className="map-side-close" onClick={() => selectEdge(null)} aria-label={t('common.close')}>
                        ×
                      </button>
                    </header>
                    <nav className="map-side-links">
                      <button type="button" className="button" onClick={() => selectNode(edge.client)}>
                        {edge.client}
                      </button>
                      <button type="button" className="button" onClick={() => selectNode(edge.server)}>
                        {edge.server}
                      </button>
                      <Link className="button" to={{ pathname: '/traces', search: withParam(search, 'service', edge.client) }}>
                        {t('nav.traces')}
                      </Link>
                    </nav>
                    <section className="map-side-section">
                      <EdgePanel edge={edge} />
                    </section>
                  </>
                ) : (
                  <>
                    <header className="map-side-head">
                      {node ? (
                        <>
                          <span className="map-side-icon">
                            <TechBadge tech={identify(node)} size={22} />
                          </span>
                          <div className="map-side-titles">
                            <h2>{node.name}</h2>
                            <div className="map-side-meta">
                              <HealthBadge health={node.calls > 0 ? healthOf(node) : 'idle'} />
                              {!isService && <span className="cell-sub">{t('map.side.backendNote')}</span>}
                            </div>
                          </div>
                          <button type="button" className="map-side-close" onClick={() => (selected === focus ? closeConnections() : selectNode(null))} aria-label={t('common.close')}>
                            ×
                          </button>
                        </>
                      ) : (
                        <div className="map-side-titles">
                          <h2>{title}</h2>
                          <div className="map-side-meta cell-sub">{t('map.side.systemHint', { count: visible?.nodes.length ?? 0 })}</div>
                        </div>
                      )}
                    </header>

                    {node && (
                      <nav className="map-side-links">
                        {node.name !== focus && (
                          <button type="button" className="button" onClick={() => openConnections(node.name)}>
                            {t('map.focus.open')}
                          </button>
                        )}
                        {isService && (
                          <>
                            <Link className="button" to={{ pathname: `/services/${encodeURIComponent(node.name)}`, search }}>
                              {t('map.side.open')}
                            </Link>
                            <Link className="button" to={{ pathname: '/traces', search: withParam(search, 'service', node.name) }}>
                              {t('nav.traces')}
                            </Link>
                            <Link className="button" to={{ pathname: '/logs', search: withParam(search, 'service', node.name) }}>
                              {t('nav.logs')}
                            </Link>
                          </>
                        )}
                      </nav>
                    )}

                    {inspecting && (!node || node.name === focus) && (
                      <section className="map-side-section">
                        <InspectPanel inspection={inspection} forest={forest} onSelect={selectNode} />
                      </section>
                    )}

                    {/* Inside a node its charts lead the panel: beside the map
                        both are on screen, and the map keeps its height. */}
                    {focus && (
                      <section className="map-side-section">
                        <RequestCharts compact charts={['load', 'response', 'errors']} />
                      </section>
                    )}

                    <section className="map-side-section">
                      <AppHealth
                        services={selected ? [selected] : appServices}
                        tiers={tiers}
                        transactions={scopedTxs}
                        onTransactions={() => setParam('tab', 'transactions')}
                      />
                    </section>

                    {node && isService && node.calls > 0 && healthOf(node) !== 'ok' && (
                      <section className="map-side-section">
                        <h3 className="map-side-h">{t('map.why')}</h3>
                        <Diagnosis service={node.name} />
                      </section>
                    )}

                    {/* The tier's own endpoints, right under its health: what it
                        serves is the first thing to know about it. */}
                    {node && isService && (
                      <section className="map-side-section">
                        <ServiceApis service={node.name} mapped={mapped} />
                      </section>
                    )}

                    {/* A database, broker or third party sends nothing of its own:
                        what it is doing is what its callers ask of it, which is
                        the same panel the databases page opens. */}
                    {node && !isService && (
                      <section className="map-side-section">
                        <BackendDetailPanel name={node.name} refreshMs={refresh.ms} />
                      </section>
                    )}

                    <section className="map-side-section">
                      <h3 className="map-side-h">{t('map.dash.scorecard')}</h3>
                      <RequestScorecard compact />
                    </section>
                    <section className="map-side-section">
                      <h3 className="map-side-h">{t('insight.problems')}</h3>
                      <ProblemList compact limit={6} />
                    </section>

                    {node && (inbound.length > 0 || outbound.length > 0) && (
                      <section className="map-side-section">
                        <Calls title={t('map.side.inbound')} edges={inbound} far="client" onSelect={pick} />
                        <Calls title={t('map.side.outbound')} edges={outbound} far="server" onSelect={pick} />
                      </section>
                    )}

                    {node && topology.data && <BlastRadius edges={topology.data.edges} name={node.name} onSelect={pick} />}
                  </>
                )}
              </aside>
            </div>

            {/* A classic APM's strip under the flow map: load, response time and
                errors over the window, for whatever the map has selected. */}
            {!focus && (
              <div className="map-strip">
                <RequestCharts charts={['load', 'response', 'errors']} />
              </div>
            )}
          </>
        )}
      </RequestInsight>
    </div>
  )
}

/** How many hops' worth of names a list shows before it counts the rest. */
const blastShown = 8

/*
 * The map's ripple in words: every service a failure here reaches upstream,
 * and every one it leans on downstream, nearest first. The map shows how far;
 * this names them, for the incident channel.
 */
function BlastRadius({ edges, name, onSelect }: { edges: TopologyEdge[]; name: string; onSelect: (name: string) => void }) {
  const { t, tn } = useI18n()
  const { up, down } = useMemo(() => blastRadius(edges, name), [edges, name])
  if (up.size === 0 && down.size === 0) return null
  const list = (title: string, hops: Map<string, number>) =>
    hops.size > 0 && (
      <div className="map-calls">
        <h4 className="map-side-h">
          {title} <span className="num cell-sub">{hops.size}</span>
        </h4>
        <ul>
          {[...hops]
            .sort((a, b) => a[1] - b[1] || a[0].localeCompare(b[0]))
            .slice(0, blastShown)
            .map(([far, hop]) => (
              <li key={far}>
                <button type="button" onClick={() => onSelect(far)}>
                  <span className="map-calls-name">{far}</span>
                  <span className="num cell-sub">{tn('map.blast.hops', hop)}</span>
                </button>
              </li>
            ))}
        </ul>
        {hops.size > blastShown && <p className="cell-sub">{t('map.blast.more', { count: hops.size - blastShown })}</p>}
      </div>
    )
  return (
    <section className="map-side-section" aria-label={t('map.blast.title')}>
      <h3 className="map-side-h">{t('map.blast.title')}</h3>
      {list(t('map.blast.up'), up)}
      {list(t('map.blast.down'), down)}
    </section>
  )
}

function Calls({
  title,
  edges,
  far,
  onSelect,
}: {
  title: string
  edges: TopologyEdge[]
  far: 'client' | 'server'
  onSelect: (name: string) => void
}) {
  if (edges.length === 0) return null
  return (
    <div className="map-calls">
      <h3 className="map-side-h">{title}</h3>
      <ul>
        {[...edges]
          .sort((a, b) => b.calls - a.calls)
          .map((edge) => {
            const health = edge.calls > 0 ? edgeHealthOf(edge) : 'idle'
            return (
              <li key={`${edge.client}>${edge.server}`}>
                <button type="button" onClick={() => onSelect(edge[far])}>
                  <i style={{ background: HEALTH_VAR[health] }} />
                  <span className="map-calls-name">{edge[far]}</span>
                  <span className="num">{formatPerMinute(edge.calls_per_sec * 60)}{perMinuteUnit()}</span>
                  <span className={edge.error_rate > 0 ? 'num cell-bad' : 'num cell-sub'}>{formatPercent(edge.error_rate)}</span>
                  <span className="num cell-sub">{formatDurationNs(edge.latency.p95_ns)}</span>
                </button>
              </li>
            )
          })}
      </ul>
    </div>
  )
}

/*
 * The change lens in words: which tiers got worse than in the window before,
 * and which were not there at all. The colours say it at a glance; this says
 * it for the reader who needs names, and each name selects its tier.
 */
function ChangeSummary({
  nodes,
  range,
  onSelect,
}: {
  nodes: readonly TopologyNode[]
  range: string
  onSelect: (name: string) => void
}) {
  const { t } = useI18n()
  const ORDER = ['critical', 'error', 'warn'] as const
  const worse = nodes
    .filter((node) => node.calls > 0 && node.previous)
    .map((node) => ({ node, change: changeHealthOf(node) }))
    .filter(({ change }) => (ORDER as readonly string[]).includes(change))
    .sort((a, b) => ORDER.indexOf(a.change as (typeof ORDER)[number]) - ORDER.indexOf(b.change as (typeof ORDER)[number]))
  const fresh = nodes.filter((node) => node.calls > 0 && !node.previous)

  return (
    <div className="map-change" role="status">
      <p className="cell-sub">{t('map.lens.change.hint', { range })}</p>
      {worse.length === 0 ? (
        <p>{t('map.lens.calm')}</p>
      ) : (
        <p>
          {t('map.lens.worse')}{' '}
          {worse.map(({ node, change }, index) => (
            <span key={node.name}>
              {index > 0 && ', '}
              <button type="button" className="map-change-name" onClick={() => onSelect(node.name)}>
                <i style={{ background: HEALTH_VAR[change] }} aria-hidden="true" />
                {node.name}
              </button>
            </span>
          ))}
        </p>
      )}
      {fresh.length > 0 && (
        <p className="cell-sub">
          {t('map.lens.new')}{' '}
          {fresh.map((node, index) => (
            <span key={node.name}>
              {index > 0 && ', '}
              <button type="button" className="map-change-name" onClick={() => onSelect(node.name)}>
                {node.name}
              </button>
            </span>
          ))}
        </p>
      )}
    </div>
  )
}

function withParam(search: string, key: string, value: string): string {
  const next = new URLSearchParams(search)
  next.set(key, value)
  return `?${next.toString()}`
}
