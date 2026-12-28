import { Link, useLocation } from 'react-router'

import { getService } from '../lib/api'
import type { OperationSummary } from '../lib/api'
import { useResource } from '../hooks/useResource'
import { useQueryState, useWindowResolver } from '../state/query'
import { useT } from '../i18n/I18nProvider'
import { formatDurationNs, formatPercent, formatPerMinute } from '../lib/format'
import { HEALTH_VAR, healthOf } from '../lib/health'
import { txHref } from '../transactions/status'

/*
 * What a tier serves: its endpoints, busiest first.
 *
 * A classic APM opens a tier onto its business transactions and the calls it
 * answers; the map's panel showed this tier's callers and callees and, of its
 * own endpoints, only the ones that had failed. "What does orders actually
 * do" was a page away. Each row opens that endpoint's traces, and an endpoint
 * that is a business transaction has its own map beside it: every service,
 * database and outside call that one endpoint reaches.
 *
 * Only the work asked of the service — server and consumer operations — when
 * there is any: a service's client spans are its calls to others, which the
 * "Calls" list under this one already shows by peer.
 */

const SHOWN = 10

export function ServiceApis({ service, mapped }: { service: string; mapped?: ReadonlySet<string> }) {
  const resolveWindow = useWindowResolver()
  const { range, env, refresh } = useQueryState()
  const detail = useResource(
    (signal) => getService(service, resolveWindow(), signal).catch(() => null),
    [service, range.id, env],
    refresh.ms,
  )
  const operations = detail.data?.operations ?? []
  if (operations.length === 0) return null
  return <ApiList service={service} operations={operations} mapped={mapped} />
}

export function ApiList({
  service,
  operations,
  mapped,
}: {
  service: string
  operations: OperationSummary[]
  /** The endpoints that have a map of their own, by name. */
  mapped?: ReadonlySet<string>
}) {
  const t = useT()
  const { search } = useLocation()
  const served = operations.filter((op) => op.kind === 'server' || op.kind === 'consumer')
  const rows = [...(served.length > 0 ? served : operations)].sort((a, b) => b.calls - a.calls)
  const shown = rows.slice(0, SHOWN)
  const most = Math.max(1, ...shown.map((op) => op.calls))

  return (
    <div className="map-apis">
      <h3 className="map-side-h">
        {t('map.side.apis')} <span className="cell-sub num">{rows.length}</span>
      </h3>
      <ul>
        {shown.map((op) => {
          const params = new URLSearchParams(search)
          params.set('service', service)
          params.set('operation', op.name)
          return (
            <li key={`${op.kind}|${op.name}`}>
              <Link to={{ pathname: '/traces', search: `?${params}` }} title={t('map.side.apis.traces', { name: op.name })}>
                <span className="map-api-name">
                  <i style={{ background: HEALTH_VAR[healthOf(op)] }} aria-hidden="true" />
                  <span className="mono">{op.name}</span>
                </span>
                <span className="map-api-figures">
                  <span className="map-api-track" aria-hidden="true">
                    <span style={{ width: `${Math.max(2, (op.calls / most) * 100)}%` }} />
                  </span>
                  <span className="num">
                    {formatPerMinute(op.calls_per_sec * 60)}
                    <small>{t('map.unit.perMin')}</small>
                  </span>
                  <span className="num cell-sub">p95 {formatDurationNs(op.latency.p95_ns)}</span>
                  <span className={op.error_rate > 0 ? 'num cell-bad' : 'num cell-sub'}>{formatPercent(op.error_rate)}</span>
                </span>
              </Link>
              {mapped?.has(op.name) && (
                <Link
                  className="map-api-flow"
                  to={txHref({ service, name: op.name }, search)}
                  aria-label={t('map.side.apis.flow', { name: op.name })}
                  title={t('map.side.apis.flow', { name: op.name })}
                >
                  <svg viewBox="0 0 16 16" aria-hidden="true">
                    <path d="M4.6 7.2 11 4M4.6 8.8 11 12" />
                    <circle cx="3" cy="8" r="1.8" />
                    <circle cx="12.6" cy="3.4" r="1.8" />
                    <circle cx="12.6" cy="12.6" r="1.8" />
                  </svg>
                </Link>
              )}
            </li>
          )
        })}
      </ul>
      {rows.length > shown.length && (
        <Link className="map-apis-more" to={{ pathname: `/services/${encodeURIComponent(service)}`, search: withTab(search) }}>
          {t('map.side.apis.all', { count: rows.length })}
        </Link>
      )}
    </div>
  )
}

/** The service page's operations tab, keeping the window and the rest. */
function withTab(search: string): string {
  const params = new URLSearchParams(search)
  params.set('tab', 'operations')
  return `?${params}`
}
