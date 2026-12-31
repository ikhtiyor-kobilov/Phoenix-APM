import type { Investigation, PlaybookStep } from '../lib/api'
import type { Resource } from '../hooks/useResource'
import { useT } from '../i18n/I18nProvider'
import { usePlaybookText, useSay, useTerm } from '../i18n/phrase'
import { ErrorLocation } from '../analysis/ErrorLocation'
import { adviceText } from '../analysis/failureText'
import { issueRecorded } from '../incident/issueText'
import { LoggedErrors } from '../logs/LoggedErrors'
import { formatClock, formatCount, formatRelative, isSetTime } from '../lib/format'
import { EmptyState, ErrorState, Spinner } from '../ui/primitives'
import { componentsOf } from './problemTree'
import type { Problem, ProblemForest } from './problemTree'

/*
 * The deep inspection beside the map: the main problem on top with why it is
 * the one, where in the code and what to do; under it what it led to; and
 * apart from those, the problems nothing ties to it.
 *
 * Every sentence is the engine's. When the evidence is too thin for a cause
 * the panel quotes the strongest candidate's log and lists what was found, rather than crowning the
 * strongest of several weak ones.
 */

const MAX_EVIDENCE = 4
const MAX_ISSUES = 2
const MAX_STEPS = 3
/** Siblings shown before the rest fold away: one database under a hundred
 *  services has a hundred of them, and they all say the same. */
const MAX_SIBLINGS = 5

export function InspectPanel({
  inspection,
  forest,
  onSelect,
}: {
  inspection: Resource<Investigation | null>
  forest: ProblemForest | null
  onSelect: (name: string) => void
}) {
  const t = useT()
  const say = useSay()
  const pb = usePlaybookText()

  const data = inspection.data
  if (inspection.error && !data) return <ErrorState error={inspection.error} onRetry={inspection.reload} />
  if (!data || !forest) return <Spinner label={t('map.inspect.loading')} />

  const { main, others } = forest
  const checked = (
    <footer className="inspect-foot cell-sub">
      <span>{t('map.inspect.checked', { from: formatClock(data.range.from), to: formatClock(data.range.to) })}</span>
      <button type="button" className="button" disabled={inspection.refreshing} onClick={inspection.reload}>
        {t('map.inspect.again')}
      </button>
      {inspection.error && <span role="alert">{inspection.error.message}</span>}
    </footer>
  )
  if (!main && others.length === 0)
    return (
      <>
        <EmptyState title={t('map.inspect.none')} hint={t('map.inspect.none.hint')} />
        {checked}
      </>
    )

  const first = (steps: PlaybookStep[] | null | undefined) => [...(steps ?? [])].sort((a, b) => a.order - b.order)[0]
  const book = [...(data.playbooks ?? [])].sort((a, b) => b.confidence - a.confidence)[0]
  const step = book && ((main && first(book.remediation)) || first(book.diagnostics))
  // What the error itself says beats what the shape of the outage suggests: a
  // database that is full and one that is down look the same from outside.
  const known = main?.issues.find((issue) => issue.advice)
  const steps = known
    ? Array.from({ length: MAX_STEPS }, (_, n) => adviceText(t, known, `fix${n + 1}`)).filter((text) => text !== undefined)
    : book && step
      ? [pb(book.id, step.action)]
      : []
  const cause = main?.candidate
  const behind = componentsOf(main).length - 1

  return (
    <div className="inspect">
      {main ? (
        <section className="inspect-main" aria-label={t('map.inspect.main')}>
          <h3 className="map-side-h">{t('map.inspect.main')}</h3>
          <button type="button" className="inspect-name" onClick={() => onSelect(main.component)}>
            {main.component}
          </button>
          {behind > 0 && <p className="inspect-behind">{t('map.inspect.behind', { count: behind })}</p>}
          {cause && <p>{say(cause.summary_phrase, cause.summary)}</p>}
          {data.certainty?.level === 'ambiguous' && (
            <LoggedErrors
              service={cause?.service || main.component}
              from={data.range.from}
              to={data.range.to}
              env={data.environment}
              otherwise={
                <p className="inspect-doubt">
                  {t('inv.certainty.ambiguous')} {say(data.certainty.reason_phrase, data.certainty.reason)}
                </p>
              }
            />
          )}
          {cause?.first_seen && isSetTime(cause.first_seen) && (
            <p className="cell-sub">
              {t('answer.when')}: {t('answer.when.at', { clock: formatClock(cause.first_seen), ago: formatRelative(cause.first_seen) })}
            </p>
          )}
          <Issues problem={main} />
          {(cause?.evidence ?? []).length > 0 && (
            <ul className="inspect-evidence">
              {cause!.evidence.slice(0, MAX_EVIDENCE).map((piece, index) => (
                <li key={`${piece.kind}-${index}`}>{say(piece.summary_phrase, piece.summary)}</li>
              ))}
            </ul>
          )}
        </section>
      ) : (
        <section className="inspect-main">
          <h3 className="map-side-h">{t('map.inspect.main')}</h3>
          <LoggedErrors
            service={data.root_cause?.service || others[0]?.component}
            from={data.range.from}
            to={data.range.to}
            env={data.environment}
            otherwise={
              <p className="inspect-doubt">
                {t('inv.certainty.insufficient')} {data.certainty && say(data.certainty.reason_phrase, data.certainty.reason)}
              </p>
            }
          />
        </section>
      )}

      {steps.length > 0 && (
        <section className="map-side-section">
          <h3 className="map-side-h">{t('answer.do')}</h3>
          {steps.length === 1 ? (
            <p>{steps[0]}</p>
          ) : (
            <ol className="inspect-steps">
              {steps.map((text) => (
                <li key={text}>{text}</li>
              ))}
            </ol>
          )}
        </section>
      )}

      {main && main.led.length > 0 && (
        <section className="map-side-section">
          <h3 className="map-side-h">{t('map.inspect.led')}</h3>
          <Tree problems={main.led} onSelect={onSelect} />
        </section>
      )}

      {others.length > 0 && (
        <section className="map-side-section">
          <h3 className="map-side-h">{main ? t('map.inspect.others') : t('map.inspect.found')}</h3>
          {main && <p className="cell-sub">{t('map.inspect.others.hint')}</p>}
          <Tree problems={others} onSelect={onSelect} />
        </section>
      )}
      {checked}
    </div>
  )
}

function Tree({ problems, onSelect }: { problems: readonly Problem[]; onSelect: (name: string) => void }) {
  const t = useT()
  if (problems.length <= MAX_SIBLINGS + 1) return <Branches problems={problems} onSelect={onSelect} />
  const rest = problems.slice(MAX_SIBLINGS)
  return (
    <>
      <Branches problems={problems.slice(0, MAX_SIBLINGS)} onSelect={onSelect} />
      <details className="inspect-rest">
        <summary>{t('map.blast.more', { count: rest.length })}</summary>
        <Branches problems={rest} onSelect={onSelect} />
      </details>
    </>
  )
}

function Branches({ problems, onSelect }: { problems: readonly Problem[]; onSelect: (name: string) => void }) {
  const t = useT()
  const say = useSay()
  const term = useTerm()
  return (
    <ul className="inspect-tree">
      {problems.map((problem) => (
        <li key={problem.component}>
          {problem.via && <span className="cell-sub">{term('map.inspect.via', problem.via)} </span>}
          <button type="button" className="inspect-name" onClick={() => onSelect(problem.component)}>
            {problem.component}
          </button>
          {problem.issues.length > 0 ? (
            <Issues problem={problem} />
          ) : (
            problem.candidate && <p>{say(problem.candidate.summary_phrase, problem.candidate.summary)}</p>
          )}
          {problem.also.length > 0 && <p className="cell-sub">{t('map.inspect.also', { names: problem.also.join(', ') })}</p>}
          {problem.led.length > 0 && <Tree problems={problem.led} onSelect={onSelect} />}
        </li>
      ))}
    </ul>
  )
}

/** What the component recorded, word for word, how often and where in the code. */
function Issues({ problem }: { problem: Problem }) {
  const t = useT()
  return (
    <>
      {problem.issues.slice(0, MAX_ISSUES).map((issue) => (
        <p key={issue.fingerprint} className="inspect-issue">
          {issueRecorded(t, issue)} <span className="num cell-sub">×{formatCount(issue.occurrence_count)}</span>{' '}
          {issue.location && <ErrorLocation failure={{ location: issue.location, in_library: issue.in_library }} />}
        </p>
      ))}
    </>
  )
}
