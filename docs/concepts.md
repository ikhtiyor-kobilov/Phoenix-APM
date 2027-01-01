# How Phoenix works

What each part of Phoenix does and why it is built that way. The
[README](../README.md) is the short version, [`api.md`](api.md) is the endpoint
reference and [`operations.md`](operations.md) is about running it.

## The console

The views, reading the API below:

| View | What it shows |
|------|---------------|
| Services | the system's requests graded (normal, slow, very slow, stalled, failed, 5xx, 4xx, suspicious) and charted against a baseline, the problems behind the failures, what is being handled, and the RED rollup per service |
| Applications | the estate as its owners group it; inside one, its flow map beside its request scorecard, its charts, its business transactions and its problems |
| Service map | the discovered graph as a left-to-right flow map drawn by WebGL, requests moving along every line (count = throughput, speed = latency, red = failures); above 120 nodes grouped by application and backend technology, a click opens a group; pick a node for its graded requests and why it is red, or a line for the calls along it |
| Service detail | one service: throughput, errors and latency over time, the latency heatmap with the traces and attributes behind a slow band, the kinds of failure it is producing, the instances answering for it (pick one for its runtime over time: CPU, heap by pool, GC, threads, event loop, DB connection pool), its operations and its neighbours |
| Databases & backends | where the database time goes, statement by statement, and every database, cache, broker and third-party API the estate calls but does not run, ranked by time spent waiting, with who calls one and what they ask it to do |
| Traces | the trace list, filterable by service and status |
| Trace waterfall | one trace: every span in time and depth, with the attributes behind a slow or failed call |
| Errors | every kind of failure as the service recorded it, with where it happened and how often |
| Performance | requests against their usual behaviour, what the detectors flagged, and what is climbing towards a limit |
| Infrastructure, Resources | hosts and containers, and what is close to its limit, from the host agent or a Collector |
| Dashboards | charts of your own, over any metric that has reported |
| Changes | the deploy and config timeline, grouped by day, filterable by kind |
| Alerts | what is firing, the cause frozen when it fired, and the silences in force |
| Logs | the stream with its volume histogram, and the patterns a million lines collapse into |
| Incidents | the Incident Center — critical services, anomalies, potential failures, top root causes, recent deployments — over what is broken now, least handled first |
| Incident | one outage: the investigation — root cause, why, first bad event, evidence, causal chain, blast radius, timeline, deployments, traces, actions, autopsy — beside the frozen analysis and the postmortem |

The window — a preset, or a fixed from/to picked in the top bar or dragged
across any chart — the environment, the refresh interval, the comparison, the
selected node and the selected span all live in the query string, so the
useful artefact of any view is its link.

The shell subscribes to `/api/v1/stream` once and stops polling while that
subscription is up: a live connection already says when the rollup moved, so a
timer asking the same question would be duplicate load and a second source of
truth. The header says **live** when the stream is connected, because a console
on a wall display is only trustworthy if it can admit it has stopped being one.
Change events arrive on the same channel and are merged into the timeline as
they land — a deploy that happens while somebody is looking at that page is
exactly the deploy they need to see.

Charts are drawn as SVG by the console itself rather than by a plotting
library, and each measure gets its own axes: throughput, error rate and latency
share nothing as numbers, and putting two of them on one pair of axes would
draw a relationship the data does not claim. Every chart answers "what was the
value at 14:32" on hover, opens the requests of the bucket under a click, zooms
the whole console into a stretch dragged across it (Back undoes it), and
carries the same numbers as a table for screen readers.

The waterfall keeps working on the traces that matter during an incident: a
span whose parent was never sampled is shown at the top level and marked
detached rather than dropped, a child that outlives its root widens the window
instead of overflowing it, and a parent cycle from broken instrumentation is
drawn rather than recursed into. Self time is the span minus the *union* of its
children, so a service that fans out never reports a negative.

The map starts from the direction requests travel, left to right, then connected
services pull together and all of them push apart, so lines cross as little as they
can and nothing lies on top of anything. The layout depends on the graph's shape only,
so a refresh moves nothing and the eye learns the map. Every service shows its health as a ring, every
line its calls a minute, response time and errors. Drag a service to move it, and it
stays where you put it; drag the empty space to pan, use the wheel or the buttons to
zoom, click a service for its own requests, and double-click it for a map of just its
connections.

The console speaks English, Uzbek and Russian, and the picker in the top bar
changes every string on every page rather than only the chrome. A missing
translation falls back to English, so a partial catalogue degrades to a usable
screen instead of a page of dotted key names; `web/console/src/i18n` holds the
whole of it, and its tests insist the two translations carry every key English
defines. Sentences with a link, a command or a path inside them keep the
placeholder in the one translated string, because the element does not sit in
the same place in all three languages.

Nothing renders without a boundary above it: a panel that throws leaves the
rail and the top bar standing so the way out of a broken view is a click rather
than a reload, and a throw in the chrome itself still leaves a message rather
than an empty document.

## Why, not just what

The intelligence plane answers the question an operator actually has at 03:00.

- **Baseline** (`internal/intelligence/baseline`) fits Holt-Winters triple
  exponential smoothing per series — a level, a trend and a repeating shape —
  and reports a departure as a multiple of its own prediction interval, so
  "abnormal" is a number rather than a threshold somebody guessed.
- **Change-point detection** (`internal/intelligence/changepoint`) runs CUSUM
  over a series and reports the bucket at which a shift *began*, not the one at
  which it became obvious. That distinction is the difference between "the
  deploy landed 23 seconds before" and "the deploy landed two minutes after".
- **RCA** (`internal/intelligence/rca`) walks the service graph downstream from
  the symptom, up to three hops, and scores every candidate on four terms:
  correlation (0.30), how much of the symptom's change it accounts for (0.35),
  whether it moved first (0.20), and how close a logged deploy or config change
  was (0.15).

A candidate can be a service or a *call*: PostgreSQL and Redis emit no spans, so
the edge that reaches them is the only evidence they exist, and the only way
they can be named as a cause.

Every weight and every intermediate value is in the response, and the console
puts the four terms on screen with the numbers they came from — they add up to
the score exactly. An opaque ranking would not be trusted during an incident, so
the design refuses one. The response also carries `notes`: when the control
plane is unreachable, "nothing was deployed" and "nobody told us what was
deployed" are different claims, and the API makes the second one out loud.

The service page shows the ranking under the rollup, one metric at a time, and
re-runs only when asked. Analysis is a dozen ClickHouse queries and a question
somebody asked, not a dashboard tile that polls.

## Deep inspection: the one main problem

With a hundred services, one failure shows up as errors in thirty of them. The
**Deep inspection** button on the service map answers which of them to start with.

- **Failed requests are followed down.** A request that fails leaves a failed span
  in every service on its way back up, and the parent links say which called which.
  Followed from the top, the failure ends at one place: a service whose own work
  failed, or a dependency that did not answer. That is read, not inferred, and it
  does not depend on any clock.
- **Slow requests are followed the same way**, so a service or a database that only
  got slow is found without a single error.
- **A call nobody reported is found from the other side.** Some SDKs send no span for
  a call that ran into its timeout. The service that was still working when its caller
  gave up is in the same trace, and the request is followed into it.
- **A refusal is an answer, not a failure.** Phoenix counts a 404 or a 422 as an error,
  and a public site gives them all day. A refused request is left out, unless something
  failed behind the refusal.
- **The other callers are the control group.** When a dependency failed everybody,
  it is the cause; when it failed one caller only, that caller's access to it is. The
  same goes for refusals: a service that fails because one call of its own was refused
  sent something wrong, and one that refuses everybody has changed what it takes.
- **Everything else is tied to it.** The problems it led to are listed under it and
  lit on the map. A problem with no proven link is listed apart, and when the
  evidence is not enough the answer says so instead of naming a favourite.

It covers up to the last six hours of the window. The same answer is available from
`GET /api/v1/investigation`, and an incident gets one of its own when it opens.

How often it is right is measured rather than claimed.
`internal/investigate/accuracy_integration_test.go` plays 31 kinds of outage, and three
windows in which nothing is wrong, through simulated companies. On two of them, of 60
and 120 services, that were not looked at while the engine was tuned, it named the right
component in 124 of 124 runs and was never certain and wrong (2026-12-31). Companies of
250 and 500 services were last measured with the first 24 kinds: 287 of 288. Each outage
is also asked about as an incident, while it goes on and when it was over before the alert
fired: 93 of 93 both ways in three companies of 60 services (2027-01-01). That is
generated traffic, written by the people who wrote the engine: treat it as a regression
test, not as a promise about your estate.

```bash
PHOENIX_ACCURACY_SIZES=120,250,500 make test-integration GO_PACKAGES=./internal/investigate
```

## Every deploy is judged

Every deploy is **judged on its own**, `PHOENIX_DEPLOY_VERDICT_DELAY` (15m) after
it ships, whether or not anybody opens its releases page — the deploy that
needed the question is the one nobody asked it for. The new build is compared
with the one it replaced, operation by operation, through the same comparison
as `/services/{name}/releases`; a service that sends no `service.version` is
compared by time instead (the minutes after the deploy against the half hour
before), and the verdict says which it was, because that one is weaker. The
verdict — `regressed`, `improved`, `unchanged` or `insufficient` — rides on the
event in `/changes` and as a mark on the console's timeline; a regression is
also sent, as a warning, to the channels named in `PHOENIX_DEPLOY_CHANNELS`. A
deploy is judged once: the minutes after it do not change, and a deploy still
unjudged six hours later is left alone.

## Alerting

A rule fires when its condition holds for its whole `for` window: one scrape
over a bound is a spike, five minutes over it is a problem. Three kinds are
evaluated today — a `threshold` on a metric, a `baseline_deviation` from the
band the Holt-Winters model predicts, and a `heartbeat` for a service that was
reporting and stopped, which is the failure a threshold cannot see.

The state machine is `ok → pending → firing → resolved`, and only the firing
transition notifies. What keeps that survivable is everything around it:

- **Deduplication** by a fingerprint over rule, service, environment and
  operation, so a condition re-evaluated every 30 seconds updates one row
  rather than sending a message every 30 seconds.
- **Grouping** of alerts that fire together and share their group labels: a
  deploy that breaks six services is one incident to a human.
- **Silences** with a matcher, a reason, an author and an expiry — and a weekly
  recurrence for the batch job that always spikes at 02:00. Nothing is silenced
  forever by accident.
- **Escalation** to a second set of channels when nobody acknowledges in time,
  which stops on acknowledgement or resolution and never on repetition.
- **The cause**, frozen at the moment the alert fired. By the time somebody
  opens it the telemetry has moved on, and what fired it is the question.

**Telegram** is the first-class channel, because it is the one that works on
the device an engineer actually has at 03:00. It uses long polling rather than
a webhook: `getUpdates` needs no inbound port, no public DNS name and no TLS
certificate, none of which a self-hosted install behind NAT can assume. The
message carries the RCA summary and inline **Acknowledge**, **Silence 1h** and
**Open** buttons, and is edited in place when somebody taps one, so a group
chat shows who acknowledged instead of accumulating replies. A tap is recorded
as the Telegram user who made it, not as a Phoenix account: claiming otherwise
would put a name in the audit log that nobody proved. Webhook, Slack and email
share the same queue, retry policy and receipts.

Channels, rules and silences are stored in PostgreSQL and edited in the
console, not in `.env` — a bot token in an environment file ends up in every
`docker compose config` and every screen share. The evaluator runs inside `phoenix
serve` on a 30-second ticker, holding a PostgreSQL advisory lock so two API
replicas cannot both evaluate and both notify.

## Incidents and postmortems

An alert is a moment. An incident is the story of that moment, and it is the
artefact that outlives the telemetry: the evaluator opens one when an alert
starts firing, freezes the RCA answer onto it, and resolves it when the alert
recovers.

- **One incident per alert**, enforced by a partial unique index on the
  fingerprint rather than by a check in the evaluator. An alert that flaps
  every few minutes appends to the story it already has instead of starting a
  new one, and two evaluators racing cannot both win.
- **A silenced alert still opens an incident.** A silence says do not tell
  anybody, not do not record it: an outage during a maintenance window still
  has a postmortem to write.
- **One timeline.** Comments, status changes and assignments are rows in one
  table with a kind, because a postmortem reads one chronology. The actor is a
  display name copied at write time, so the timeline still says who did what
  after somebody leaves.
- **Reopening is allowed.** A problem that returns twenty minutes later is the
  same problem, and splitting it into a second incident splits its evidence.
  Reopening clears the resolution stamp so the duration stays honest.
- **The postmortem is Markdown**, generated from what Phoenix already knows and
  marked where only a human can fill it in. It is pasted into whatever the team
  already uses; a document that needs Phoenix running to be read is one nobody
  keeps.

**Annotations** put the rest of the context on the axis — a deploy nobody
logged, a maintenance window, a load test. They are drawn under the latency and
error charts as a hairline, or as a band when they have an end. Change events
stay their own store and are drawn beside them: neither owns the other.

## Business transactions

A service rollup measures a service. A customer does not buy a service: they
buy a checkout, which crosses eight of them, and none of those eight is the
thing that either worked or did not. A checkout that takes four seconds because
it makes forty 100ms calls has no slow service in it anywhere.

So the root operation of every trace is rolled up on its own, kept for
forty-five days — long enough for an objective to be made over it — and named
after what was asked for rather than after which one: `GET /orders/8412` and
`GET /orders/8413` are one transaction called `GET /orders/{id}`. Only whole
path segments are replaced, so `/v2/orders` keeps its `v2`, and the trace keeps
the raw name for whoever is debugging one order.

Each window is graded call by call against what that transaction normally costs
— its own median over the week before, three times it is slow, five very slow,
ten stalled — because a percentile says where the tail was and not how many
people were in it. A failed call is counted as failed and nowhere else,
however fast it was.

Selecting one shows where its time goes, measured **exclusively**: a span's own
duration minus what its children took. Inclusive time ranks the entry point
first every time — a checkout's root span is by definition as slow as the
checkout — and a list topped by it answers nothing. Beside it are the traces
worth opening: the most recent failures and the slowest calls, asked for
separately, because "show me one that broke" and "show me one that crawled" are
two questions.

## Backends

A database is usually the busiest thing in a system and the only one with no
page of its own, which is why "the database is slow" is said in every incident
and nobody can put a number on it.

Everything the estate calls but does not run — databases, caches, brokers,
third-party APIs — is listed with what it costs, ranked by time spent waiting
rather than by latency: a 2ms cache read taken a million times costs more than
a 4s report taken twice. Opening one shows who calls it and what they ask it to
do, with the literals collapsed out of the statements, so a thousand queries
that differ only in an order id are one row taken a thousand times.

Set `peer.service` on the calls that leave your processes. Without it a
database is named after its engine, and every PostgreSQL in the estate is drawn
as a single node called `postgresql`.

An investigation reads the same statements a second way: each one against
itself before the incident. A lookup that went from 5ms to 340ms never errors
and never crosses a one-second line, so a fixed threshold never sees it and the
service that waited on it takes the blame. Compared with its own p95 it is
sixty-eight times slower, and that puts the database on the timeline, in the
root cause's summary and in the plan command — `EXPLAIN (GENERIC_PLAN)` with
the statement's literals numbered as `$1, $2…`, which PostgreSQL 16 plans
without running. A MySQL or MariaDB is asked the same questions in its own
catalogue — `information_schema`, `performance_schema`, plain `EXPLAIN` with a
`?` where each value goes — and a database with no dialect here is offered its
logs rather than SQL it would only reject. A statement made fifteen times per
request where it used to be made once is an N+1: it gets its own playbook, and is not mistaken for a
retry storm.

## Service graph

The collector matches each client span to the server span it invoked, joining
them on the server span's parent id inside a ten-second window. The join cannot
be done in SQL: the two spans arrive independently, from two processes, seconds
apart.

A client span whose peer never reports is not always a lost edge. A database,
a broker or a third-party API emits no span of its own, so where the span names
its peer — `db.system`, `messaging.system` or an explicit `peer.service` — the
edge is inferred. Where it does not, the span is dropped rather than inventing
a node from a hostname: `payment.internal` and `payment` as two nodes would be
worse than one missing edge.

That is why PostgreSQL, Redis and Kafka appear on the map without being
instrumented, tagged `infrastructure` rather than `service`.
