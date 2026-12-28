import { useCallback, useMemo } from 'react'
import { Link, useLocation, useSearchParams } from 'react-router'
import { NameSearch, matchesName, useNameQuery } from '../ui/NameSearch'
import { Pager, isPageParam, usePage } from '../ui/Pager'
import { SelectField } from '../ui/Field'

import { getApplications, getChanges, getErrorRules, getIncidents, getServiceTrends, getTransactionRules } from '../lib/api'
import { alignTrends, totalsOf } from '../lib/trends'
import { Sparkline } from '../charts/Sparkline'
import { WatchlistPanel } from '../watchlist/WatchlistPanel'
import type { Application, TransactionLevel } from '../lib/api'
import { DataTable } from '../ui/DataTable'
import type { Column, SortDirection } from '../ui/DataTable'
import { appExtras, isStale } from './appExtras'
import type { AppExtras } from './appExtras'
import { useResource } from '../hooks/useResource'
import { useAuth } from '../auth/AuthProvider'
import { useQueryState, useWindowResolver } from '../state/query'
import { useI18n, useT } from '../i18n/I18nProvider'
import { EmptyState, ErrorState, PageHeader, Panel, Spinner, StatusDot } from '../ui/primitives'
import { formatPercent, formatRate, formatRelative } from '../lib/format'
import { TX_LEVEL_HEALTH, TX_LEVEL_RANK } from '../transactions/status'
import { HEALTH_VAR } from '../lib/health'
import type { Health } from '../lib/health'
import { appInitials } from '../shell/AppSwitch'
import { retiredNames } from './RetiredNote'
import { ExcludedTransactions } from '../transactions/ExcludedTransactions'
import { ErrorRules } from '../transactions/ErrorRules'
import { TierCount } from './TierCount'
import { Switch } from '../ui/Switch'
import '../transactions/transactions.css'
import './routes.css'

/*
 * Applications: the estate as its owners describe it.
 *
 * A list of forty services answers "what is deployed"; it does not answer "is
 * the shop up". This page does, one card per application, judged by the worst
 * thing its customers are doing in it — its worst business transaction — and
 * by its own error rate beside that, so an application whose traffic is not
 * traced end to end is still judged.
 *
 * Applications come from service.namespace, and an operator can file a service
 * elsewhere in the registry. Services filed nowhere are not on this page: on a
 * real host they are mostly stray containers, and a wall of those under the
 * applications buried everything below it. The registry lists them, the header
 * button opens it on exactly those, and the picker in the top bar still selects
 * them as a group.
 *
 * Each card also carries what the other pages know about the application —
 * its open incidents, its last deploy and that its data stopped — and the
 * same rows can be read as a sortable table (?view=table), which is the better
 * shape for comparing them.
 *
 * A service that has sent nothing for as long as the settings allow is left
 * out, and so is an application with nothing else in it: this is a list of
 * what is running. The switch in the header (?stopped=1) brings them back. The
 * numbers, incidents and deploys on a card are still the whole application's:
 * an open incident on a service that crashed must not leave with it.
 *
 * The cards are paged. Twenty-four fills whole rows of two, three or four, and
 * is two screens at 1440 px. The order is the server's — worst first — until
 * the reader picks another, so page one is still where the trouble is.
 *
 * A hundred applications are narrowed before they are read: by verdict
 * (?health=critical), to those with an open incident (?incidents=1), by name.
 * The same filters hold for the cards and the table; the table's own headers
 * do the sorting there.
 */

const APPS_PER_PAGE = 24
/** Service names on a card; the rest are a count, and all of them its title. */
const CARD_SERVICES = 2

const LEVELS: readonly TransactionLevel[] = ['critical', 'warning', 'normal', 'unknown']

/** What the list sorts by: each is a column of the table too. */
const SORTS = ['status', 'name', 'rate', 'errors', 'incidents', 'deploy'] as const
type SortKey = (typeof SORTS)[number]

/** Ascending, as DataTable asks for them; both views share these, so "most
 *  errors" is the same order on the cards and in the table. */
function comparers(extras: ReadonlyMap<string, AppExtras>): Record<SortKey, (a: Application, b: Application) => number> {
  const incidents = (app: Application) => extras.get(app.name)?.incidents ?? 0
  const deployed = (app: Application) => Date.parse(extras.get(app.name)?.lastDeploy?.occurred_at ?? '') || 0
  return {
    status: (a, b) => TX_LEVEL_RANK[a.status.level] - TX_LEVEL_RANK[b.status.level],
    name: (a, b) => a.name.localeCompare(b.name),
    rate: (a, b) => a.calls - b.calls,
    errors: (a, b) => a.error_rate - b.error_rate,
    incidents: (a, b) => incidents(a) - incidents(b),
    deploy: (a, b) => deployed(a) - deployed(b),
  }
}

export function Applications() {
  const { t, tn } = useI18n()
  const { can } = useAuth()
  const { search } = useLocation()
  const resolveWindow = useWindowResolver()
  const { range, env, refresh, services } = useQueryState()
  const [params, setParams] = useSearchParams()
  const view = params.get('view') === 'table' ? 'table' : 'cards'
  const showStopped = params.get('stopped') === '1'
  const health = LEVELS.find((level) => level === params.get('health'))
  const sort = SORTS.find((key) => key === params.get('sort')) ?? 'status'
  const setParam = useCallback(
    (key: string, value: string) =>
      setParams(
        (previous) => {
          const out = new URLSearchParams(previous)
          if (value) out.set(key, value)
          else out.delete(key)
          // Another filter or order is another list: it starts on page one.
          for (const other of [...out.keys()]) if (isPageParam(other)) out.delete(other)
          return out
        },
        { replace: true },
      ),
    [setParams],
  )

  const loaded = useResource((signal) => getApplications(resolveWindow(), signal), [range.id, env], refresh.ms)
  // Each application's traffic over the window: its tiers' trends added up.
  const trends = useResource(
    (signal) => getServiceTrends({ ...resolveWindow(), buckets: 30 }, signal).catch(() => null),
    [range.id, env],
    refresh.ms,
  )

  // Side reads, each with its own permission and each allowed to fail: the
  // card then says "—" for that number rather than losing the page.
  const readIncidents = can('incidents:read')
  const incidents = useResource(
    (signal) => (readIncidents ? getIncidents({ status: 'unresolved', limit: 500 }, signal).catch(() => null) : Promise.resolve(null)),
    [readIncidents],
    refresh.ms,
  )
  // The last deploy may be older than the window; a week is how far back the
  // card looks for one.
  const deploys = useResource(
    (signal) => {
      const to = new Date()
      const from = new Date(to.getTime() - 7 * 24 * 3600 * 1000)
      return getChanges({ from: from.toISOString(), to: to.toISOString(), ...(env ? { env } : {}), kind: 'deploy,rollback', limit: 500 }, signal).catch(() => null)
    },
    [env],
    refresh.ms,
  )
  const [query] = useNameQuery()
  const allApps = loaded.data?.applications ?? []
  const allUnassigned = loaded.data?.unassigned ?? []
  const quiet = new Set(loaded.data?.quiet ?? [])
  const stopped = allApps.flatMap((app) => app.services).filter((service) => quiet.has(service)).length
  const listed = showStopped
    ? allApps
    : allApps
        .map((app) => ({ ...app, services: app.services.filter((service) => !quiet.has(service)) }))
        .filter((app) => app.services.length > 0)
  // An application matches by its own name or by any service in it: the
  // name an operator remembers during an incident is usually the service's.
  const named = listed.filter((app) => matchesName(query, app.name, ...app.services))

  // Transaction detection rules moved here with the transactions: what is
  // left out of every application's list is decided once, for all of them.
  const mayReadRules = can('services:read')
  const rules = useResource(
    (signal) => (mayReadRules ? getTransactionRules(signal) : Promise.resolve({ rules: [] })),
    [mayReadRules],
  )
  // Error detection lives beside it: both decide how the estate is judged.
  const errorRules = useResource(
    (signal) => (mayReadRules ? getErrorRules(signal) : Promise.resolve({ rules: [] })),
    [mayReadRules],
  )
  const serviceNames = [...new Set([...allApps.flatMap((app) => app.services), ...allUnassigned])].sort()
  const traffic = useMemo(() => {
    const aligned = alignTrends(trends.data?.trends ?? [], trends.data ?? undefined)
    const out = new Map<string, number[]>()
    if (aligned.timestamps.length < 2) return out
    for (const app of allApps) out.set(app.name, totalsOf(aligned, app.services).calls)
    return out
  }, [trends.data, allApps])
  // Which services took requests in the window, from the same read: a card
  // then counts tiers as the application page does.
  const active = useMemo(
    () =>
      trends.data
        ? new Set(trends.data.trends.filter((trend) => (trend.points ?? []).some((point) => point.calls > 0)).map((trend) => trend.service))
        : undefined,
    [trends.data],
  )
  const extras = useMemo(
    () =>
      appExtras(allApps, {
        services: services.data?.services ?? null,
        incidents: incidents.data ? (incidents.data.incidents ?? []) : null,
        changes: deploys.data ? (deploys.data.changes ?? []) : null,
      }),
    [allApps, services.data, incidents.data, deploys.data],
  )

  // A number on a filter is what pressing it would list, so each is counted
  // with the other one applied.
  const inTrouble = (app: Application) => (extras.get(app.name)?.incidents ?? 0) > 0
  const onlyIncidents = params.get('incidents') === '1' && incidents.data !== null
  const byIncidents = onlyIncidents ? named.filter(inTrouble) : named
  const byHealth = health ? named.filter((app) => app.status.level === health) : named
  const compare = comparers(extras)
  const direction = sort === 'name' ? 'asc' : 'desc'
  // Stable, so equals keep the server's order: worst first, then busiest.
  const apps = (health ? byIncidents.filter((app) => app.status.level === health) : [...byIncidents]).sort((a, b) =>
    direction === 'asc' ? compare[sort](a, b) : compare[sort](b, a),
  )
  const appPage = usePage(apps.length, APPS_PER_PAGE)

  return (
    <>
      <PageHeader
        title={t('apps.title')}
        meta={
          <>
            <span>{range.label.toLowerCase()}</span>
            {loaded.data && <span>{tn('apps.count', listed.length)}</span>}
          </>
        }
        actions={
          <>
            {allApps.length > 0 && (
              <Switch
                label={t('apps.showStopped', { count: stopped })}
                checked={showStopped}
                onChange={(on) => setParam('stopped', on ? '1' : '')}
              />
            )}
            {allApps.length > 0 && <NameSearch label={t('list.filter.search')} />}
            {allApps.length > 0 && (
              <div className="segmented" role="group" aria-label={t('apps.view')}>
                <button type="button" className="button" aria-pressed={view === 'cards'} onClick={() => setParam('view', '')}>
                  {t('apps.view.cards')}
                </button>
                <button type="button" className="button" aria-pressed={view === 'table'} onClick={() => setParam('view', 'table')}>
                  {t('apps.view.table')}
                </button>
              </div>
            )}
            {can('services:write') && (
              <Link className="button" to={allUnassigned.length > 0 ? '/admin/registry?unfiled=1' : '/admin/registry'}>
                {t('apps.assign')}
              </Link>
            )}
          </>
        }
      />

      <WatchlistPanel services={services.data?.services ?? null} trends={trends.data} />

      {listed.length > 0 && (
        <div className="app-filters">
          <div className="tx-levels" role="group" aria-label={t('apps.filter')}>
            <FilterButton label={t('txs.level.all')} count={byIncidents.length} on={!health} onClick={() => setParam('health', '')} />
            {LEVELS.map((level) => (
              <FilterButton
                key={level}
                label={t(`txs.level.${level}`)}
                health={TX_LEVEL_HEALTH[level]}
                count={byIncidents.filter((app) => app.status.level === level).length}
                on={health === level}
                onClick={() => setParam('health', health === level ? '' : level)}
              />
            ))}
          </div>
          {incidents.data && (
            <FilterButton
              label={t('apps.filter.incidents')}
              count={byHealth.filter(inTrouble).length}
              on={onlyIncidents}
              onClick={() => setParam('incidents', onlyIncidents ? '' : '1')}
            />
          )}
          {view === 'cards' && (
            <SelectField
              className="app-sort"
              label={t('registry.order')}
              value={sort}
              onChange={(value) => setParam('sort', value === 'status' ? '' : value)}
              options={SORTS.filter((key) => key !== 'incidents' || incidents.data).map((key) => ({ value: key, label: t(`apps.sort.${key}`) }))}
            />
          )}
        </div>
      )}

      {loaded.loading && !loaded.data ? (
        <Panel>
          <Spinner label={t('apps.loading')} />
        </Panel>
      ) : loaded.error ? (
        <Panel>
          <ErrorState error={loaded.error} onRetry={loaded.reload} />
        </Panel>
      ) : allApps.length === 0 ? (
        <Panel>
          <EmptyState title={t('apps.none')} hint={t('apps.none.hint')} />
        </Panel>
      ) : listed.length === 0 ? (
        <Panel>
          <EmptyState title={t('apps.allStopped')} hint={t('apps.allStopped.hint')} />
        </Panel>
      ) : apps.length === 0 ? (
        <Panel>
          <EmptyState title={t('list.filter.none')} />
        </Panel>
      ) : view === 'table' ? (
        <Panel flush>
          <AppTable apps={apps} extras={extras} traffic={traffic} initialSort={{ key: sort, direction }} search={search} />
        </Panel>
      ) : (
        <>
          <ul className="app-grid">
            {apps.slice(appPage.start, appPage.end).map((app) => (
              <li key={app.name}>
                <AppCard
                  app={app}
                  extras={extras.get(app.name)}
                  traffic={traffic.get(app.name)}
                  active={active}
                  quiet={quiet}
                  query={query}
                  search={search}
                />
              </li>
            ))}
          </ul>
          <Pager page={appPage} label={t('apps.pages')} />
        </>
      )}

      {mayReadRules && rules.data && (
        <ExcludedTransactions
          rules={rules.data.rules ?? []}
          services={serviceNames}
          mayEdit={can('services:write')}
          onChange={() => {
            rules.reload()
            loaded.reload()
          }}
        />
      )}

      {mayReadRules && errorRules.data && (
        <ErrorRules
          rules={errorRules.data.rules ?? []}
          services={serviceNames}
          mayEdit={can('services:write')}
          onChange={errorRules.reload}
        />
      )}
    </>
  )
}

function FilterButton({
  label,
  count,
  on,
  health,
  onClick,
}: {
  label: string
  count: number
  on: boolean
  health?: Health
  onClick: () => void
}) {
  return (
    <button type="button" className={on ? 'tx-level is-active' : 'tx-level'} aria-pressed={on} disabled={count === 0 && !on} onClick={onClick}>
      {health && <StatusDot health={health} decorative />}
      {label} <span className="num">{count}</span>
    </button>
  )
}

function AppCard({
  app,
  extras,
  traffic,
  active,
  quiet,
  query,
  search,
}: {
  app: Application
  extras: AppExtras | undefined
  traffic: number[] | undefined
  active: ReadonlySet<string> | undefined
  quiet: ReadonlySet<string>
  query: string
  search: string
}) {
  const { t } = useI18n()
  const level = app.status.level
  const counts = app.transactions
  // The services the filter matched come first, or a card found by its fifth
  // service would not say why it is here.
  const services = [...app.services].sort((a, b) => Number(matchesName(query, b)) - Number(matchesName(query, a)))
  const shown = services.slice(0, CARD_SERVICES)

  return (
    <Link className={`app-card app-card-${level}`} to={{ pathname: `/applications/${encodeURIComponent(app.name)}`, search }}>
      <header className="app-card-head">
        <span className="app-card-mark" aria-hidden="true">
          {appInitials(app.name)}
        </span>
        <div className="app-card-titles">
          <h2 className="app-card-name" title={app.name}>
            {app.name}
          </h2>
          <TierCount className="app-card-sub" members={app.services} active={active} />
        </div>
        <span className={`tx-verdict tx-verdict-${level}`}>
          <StatusDot health={TX_LEVEL_HEALTH[level]} />
          {t(`txs.level.${level}`)}
        </span>
      </header>

      {/* The application's calls over the window stand beside its numbers: a
          flat line and a cliff can have the same average. */}
      <div className="app-card-measures">
        <dl className="app-card-numbers">
          <div>
            <dt>{t('txs.stat.load')}</dt>
            <dd className="num">{formatRate(app.calls_per_sec)}</dd>
          </div>
          <div>
            <dt>{t('txs.stat.errors')}</dt>
            <dd className={app.errors > 0 ? 'num cell-bad' : 'num'}>{formatPercent(app.error_rate)}</dd>
          </div>
        </dl>
        {traffic && (
          <div className="app-card-trend">
            <Sparkline
              values={traffic}
              label={t('apps.trend.label', { app: app.name })}
              color={HEALTH_VAR[TX_LEVEL_HEALTH[level]]}
              width={120}
              height={32}
            />
          </div>
        )}
      </div>

      {/* Why the verdict is what it is, and nothing about what is fine. */}
      <p className="app-card-facts">
        {counts.critical > 0 && <span className="tx-reason-critical">{t('apps.tx.critical', { count: counts.critical })}</span>}
        {counts.warning > 0 && <span className="tx-reason-warning">{t('apps.tx.warning', { count: counts.warning })}</span>}
        {/* No button here: the card is one link. The application's page has the restore. */}
        {app.retired_sending?.length ? (
          <span className="tx-reason-warning">{t('retired.card', { services: retiredNames(app.retired_sending) })}</span>
        ) : null}
        {extras && <AppFacts extras={extras} />}
      </p>

      <ul className="app-card-services" title={app.services.join(' · ')}>
        {shown.map((service) => (
          <li key={service}>{quiet.has(service) ? t('apps.service.stopped', { service }) : service}</li>
        ))}
        {services.length > shown.length && <li className="more">+{services.length - shown.length}</li>}
      </ul>
    </Link>
  )
}

/** What other pages know about the application: its open incidents, its last
 *  deploy, and that its data stopped. What could not be read is left out. */
function AppFacts({ extras }: { extras: AppExtras }) {
  const { t, tn } = useI18n()
  const deploy = extras.lastDeploy
  return (
    <>
      {extras.incidents ? <span className="cell-bad">{tn('apps.fact.incidents', extras.incidents)}</span> : null}
      {deploy && (
        <span className={deploy.verdict?.verdict === 'regressed' ? 'cell-bad' : undefined}>
          {t('apps.fact.deploy', { when: formatRelative(deploy.occurred_at), service: deploy.service })}
          {deploy.verdict?.verdict === 'regressed' && ` · ${t('apps.fact.regressed')}`}
        </span>
      )}
      {extras.lastSeen && isStale(extras.lastSeen) && (
        <span className="cell-bad">{t('apps.fact.stale', { when: formatRelative(extras.lastSeen) })}</span>
      )}
    </>
  )
}

function AppTable({
  apps,
  extras,
  traffic,
  initialSort,
  search,
}: {
  apps: Application[]
  extras: Map<string, AppExtras>
  traffic: Map<string, number[]>
  initialSort: { key: SortKey; direction: SortDirection }
  search: string
}) {
  const t = useT()
  const x = (app: Application) => extras.get(app.name)
  const compare = comparers(extras)
  const columns: Column<Application>[] = [
    {
      key: 'name',
      grow: true,
      header: t('apps.column.name'),
      compare: compare.name,
      render: (app) => <span className="cell-name">{app.name}</span>,
    },
    {
      key: 'status',
      header: t('common.status'),
      compare: compare.status,
      render: (app) => (
        <span className={`tx-verdict tx-verdict-${app.status.level}`}>
          <StatusDot health={TX_LEVEL_HEALTH[app.status.level]} decorative />
          {t(`txs.level.${app.status.level}`)}
        </span>
      ),
    },
    {
      key: 'trend',
      drop: 1,
      header: t('overview.column.trend'),
      render: (app) => {
        const calls = traffic.get(app.name)
        return calls ? (
          <Sparkline values={calls} label={t('apps.trend.label', { app: app.name })} color={HEALTH_VAR[TX_LEVEL_HEALTH[app.status.level]]} width={112} height={24} />
        ) : (
          <span className="cell-sub">—</span>
        )
      },
    },
    { key: 'tiers', drop: 4, header: t('txs.column.tiers'), numeric: true, align: 'right', compare: (a, b) => a.services.length - b.services.length, render: (app) => app.services.length },
    {
      key: 'rate',
      header: t('txs.column.rate'),
      numeric: true,
      align: 'right',
      compare: compare.rate,
      magnitude: (app) => app.calls,
      render: (app) => formatRate(app.calls_per_sec),
    },
    {
      key: 'errors',
      header: t('txs.column.errors'),
      numeric: true,
      align: 'right',
      compare: compare.errors,
      magnitude: (app) => app.error_rate,
      magnitudeColor: () => 'var(--error)',
      render: (app) => <span className={app.errors > 0 ? 'cell-bad' : undefined}>{formatPercent(app.error_rate)}</span>,
    },
    {
      key: 'incidents',
      header: t('tiers.column.incidents'),
      numeric: true,
      align: 'right',
      compare: compare.incidents,
      render: (app) => {
        const n = x(app)?.incidents ?? null
        return n === null ? <span className="cell-sub">—</span> : <span className={n > 0 ? 'cell-bad' : undefined}>{n}</span>
      },
    },
    {
      key: 'deploy',
      drop: 2,
      header: t('apps.column.deploy'),
      numeric: true,
      align: 'right',
      compare: compare.deploy,
      render: (app) => {
        const deploy = x(app)?.lastDeploy
        if (!deploy) return <span className="cell-sub">—</span>
        return (
          <span className={deploy.verdict?.verdict === 'regressed' ? 'cell-bad' : undefined} title={`${deploy.service} ${deploy.version ?? ''}`.trim()}>
            {formatRelative(deploy.occurred_at)}
          </span>
        )
      },
    },
    {
      key: 'seen',
      drop: 3,
      header: t('apps.column.seen'),
      numeric: true,
      align: 'right',
      compare: (a, b) => Date.parse(x(a)?.lastSeen ?? '0') - Date.parse(x(b)?.lastSeen ?? '0'),
      render: (app) => {
        const seen = x(app)?.lastSeen
        if (!seen) return <span className="cell-sub">—</span>
        return isStale(seen) ? <span className="cell-bad">{formatRelative(seen)}</span> : formatRelative(seen)
      },
    },
  ]
  return (
    <DataTable
      caption={t('apps.title')}
      columns={columns}
      rows={apps}
      rowKey={(app) => app.name}
      rowHref={(app) => `/applications/${encodeURIComponent(app.name)}${search}`}
      linkLabel={(app) => app.name}
      initialSort={initialSort}
      pageSize={50}
    />
  )
}
