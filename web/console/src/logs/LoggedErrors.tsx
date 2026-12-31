import type { ReactNode } from 'react'
import { Link } from 'react-router'

import { getLogs } from '../lib/api'
import type { LogLine } from '../lib/api'
import { causeText } from '../analysis/failureText'
import { useResource } from '../hooks/useResource'
import { useT } from '../i18n/I18nProvider'
import { formatClock } from '../lib/format'
import { Spinner } from '../ui/primitives'
import { ABSOLUTE_RANGE_ID } from '../lib/timeRange'
import { clipText } from './LogRootCause'
import '../routes/logs.css'

/*
 * What a service wrote to its log at ERROR and above, shown where the analysis
 * names no cause or is not sure of one.
 *
 * The lines are quoted under the service's name and never called the cause:
 * nobody proved that. `otherwise` is what the page says when there is no such
 * line, or the reader may not see logs.
 */

/** The newest lines read: enough to see past one line repeated in a loop. */
const READ = 50
const MAX_LINES = 3
const MAX_CHARS = 300

/** The exception a line leaves to its attributes: a servlet container's text
 *  ends at "with root cause" and the cause itself is only there. Empty when the
 *  text already says it. */
function thrown(line: LogLine): string {
  const type = line.attributes?.['exception.type'] ?? ''
  const message = line.attributes?.['exception.message'] ?? ''
  return line.body.includes(message || type) ? '' : causeText({ type, message })
}

/** One kind of error: the line's shape and what it was thrown with. */
const kindOf = (line: LogLine) => `${line.pattern_hash} ${line.attributes?.['exception.type'] ?? ''}`

export function LoggedErrors({
  service,
  from,
  to,
  env,
  otherwise = null,
}: {
  service: string | undefined
  /** The window; fixed instants, not a new "now" on every render. */
  from: string
  to: string
  env?: string
  otherwise?: ReactNode
}) {
  const t = useT()
  const logs = useResource(
    (signal) =>
      service ? getLogs({ service, level: 'error', from, to, ...(env ? { env } : {}), limit: READ }, signal) : Promise.resolve(null),
    [service, from, to, env],
  )
  if (logs.loading) return otherwise ? <Spinner label={t('logs.loading')} /> : null

  const seen = new Set<string>()
  const lines = (logs.data?.lines ?? [])
    .filter((line) => line.body.trim() && !seen.has(kindOf(line)) && seen.add(kindOf(line)))
    .slice(0, MAX_LINES)
  const first = lines[0]
  if (!first) return <>{otherwise}</>

  const search = new URLSearchParams({ service: first.service, level: 'error', range: ABSOLUTE_RANGE_ID, from, to, ...(env ? { env } : {}) })
  return (
    <div role="note">
      <strong>{t('loggedErrors.title', { service: first.service })}</strong>
      <ul className="lrc-list">
        {lines.map((line) => (
          <li key={kindOf(line)}>
            <span className="lrc-muted">{formatClock(line.timestamp)}</span>
            <code className="lrc-sample">
              {thrown(line) && <strong className="lrc-thrown">{clipText(thrown(line), MAX_CHARS)}</strong>}
              {clipText(line.body.trim(), MAX_CHARS)}
            </code>
          </li>
        ))}
      </ul>
      <Link className="lrc-link" to={`/logs?${search}`}>
        {t('problem.open.logs')}
      </Link>
    </div>
  )
}
