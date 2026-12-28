<div align="center">

<img src="web/console/public/phoenix-login.png" alt="Phoenix" width="150">

# Phoenix

**Self-hosted, OpenTelemetry-native observability that answers why.**

[![ci](https://github.com/ikhtiyor-kobilov/Phoenix-APM/actions/workflows/ci.yml/badge.svg)](https://github.com/ikhtiyor-kobilov/Phoenix-APM/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

[Watch it](#watch-it) · [Quick start](#quick-start) · [Screenshots](#screenshots) · [How it works](docs/concepts.md) · [API](docs/api.md) · [Operations](docs/operations.md) · [Connect a service](docs/ulanish/README.md)

</div>

Most APM tools show you *what* changed and leave *why* to you. Phoenix takes in
traces, logs and metrics over OTLP, draws the service map from the traffic itself,
and follows every failed and slow request to the place where it broke.

![The service map with every service, and the panel that adds up their requests](docs/screenshots/service-map.png)

## Watch it

https://github.com/user-attachments/assets/c55a40d2-e5a8-44e9-9cb3-8b7afaeec856

Three minutes, no sound needed. Everything on screen is the real console, fed by the
two demo shops in [`practice/`](practice/README.md).

| | English | Oʻzbekcha |
|---|---|---|
| **Phoenix in three minutes** | [watch](https://github.com/user-attachments/assets/c55a40d2-e5a8-44e9-9cb3-8b7afaeec856) · [1080p file](https://github.com/ikhtiyor-kobilov/Phoenix-APM/releases/download/videos/phoenix-overview-en.mp4) | [watch](https://github.com/user-attachments/assets/058ee70c-979c-4968-b0a9-9ed6748df0e9) · [1080p file](https://github.com/ikhtiyor-kobilov/Phoenix-APM/releases/download/videos/phoenix-overview-uz.mp4) |
| **From an alert to a line of code**, one failure followed to its cause | [watch](https://github.com/user-attachments/assets/4534d73f-b801-47cf-acfc-5a96ead54031) · [1080p file](https://github.com/ikhtiyor-kobilov/Phoenix-APM/releases/download/videos/phoenix-walkthrough-en.mp4) | [watch](https://github.com/user-attachments/assets/1013a0de-31d6-4adc-995a-710e348370e8) · [1080p file](https://github.com/ikhtiyor-kobilov/Phoenix-APM/releases/download/videos/phoenix-walkthrough-uz.mp4) |

## What it does

- **One main problem, not a wall of errors.** Deep inspection checks every service
  in view and puts the problem the others come from on top, with the line of code
  and the first step to fix it. When the evidence is not enough, it says so.
- **Every score shows its numbers.** Root causes are ranked by weights you can read
  on screen. No LLM, no ML model: the same data always gives the same answer.
- **Deploys are judged on their own.** Fifteen minutes after a release the new build
  is compared with the old one, operation by operation.
- **Requests are graded against themselves.** Slow means three times what that
  request normally costs, not a threshold somebody guessed.
- **Databases without an agent.** PostgreSQL, Redis, Kafka and third-party APIs
  appear on the map from their callers' spans, with the statements that cost most.
- **Traces, logs and metrics joined.** A trace opens its logs, a log line opens its
  trace, and a million lines collapse into a few patterns.
- **Alerts and incidents.** Threshold, baseline and heartbeat rules; Telegram with
  Acknowledge and Silence buttons, Slack, email and webhooks; an incident with its
  cause frozen at the moment it fired, a timeline and a Markdown postmortem.
- **Ready for a team.** Roles, teams, per-service visibility, API keys, two-factor
  sign-in and an audit log. The console speaks English, Uzbek and Russian.

## Screenshots

Taken from a local `docker compose up -d` with two deliberately broken shops from
[`practice/`](practice/README.md) sending their telemetry over OTLP.

![Deep inspection: the main problem, what it led to and what to do first](docs/screenshots/deep-inspection.png)

*Deep inspection: the main problem on top, what it led to underneath.*

| | |
|---|---|
| ![Applications](docs/screenshots/applications.png) | ![An application's overview](docs/screenshots/application-overview.png) |
| **Applications**: load, error rate and open incidents of each. | **One application**: the flow between its tiers and its requests, graded. |
| ![Errors and exceptions](docs/screenshots/errors.png) | ![An incident](docs/screenshots/incident.png) |
| **Errors & exceptions**: each failure as the service recorded it. | **An incident**: its cause, the evidence and what to do. |
| ![Traces](docs/screenshots/traces.png) | ![Trace waterfall](docs/screenshots/trace-waterfall.png) |
| **Traces**: duration against time, by service, status or attribute. | **A trace**: every span and where the time went. |
| ![Logs](docs/screenshots/logs.png) | ![Databases](docs/screenshots/databases.png) |
| **Logs**: search, volume by level and the stream, joined to traces. | **Databases**: where the database time goes, by statement. |
| ![The day theme](docs/screenshots/service-map-day.png) | ![Sign in](docs/screenshots/login.png) |
| **Day theme**: follows your clock, or pick one. | **Sign in**: accounts are created by invitation. |

## Quick start

You need Docker with Compose v2 and about 3 GB of free memory.

```bash
git clone https://github.com/ikhtiyor-kobilov/Phoenix-APM.git && cd Phoenix-APM
docker compose up -d
```

That is the whole installation. `.env` is tracked in git with working defaults, so
there is nothing to copy or generate first: the command builds the images, starts
ClickHouse and PostgreSQL, applies both schemas, creates the first owner and starts
the collector, the API and the console. The first start takes several minutes,
because it compiles the binaries and the console.

Open **`http://localhost:8081`** and sign in with the credentials `.env` ships:

| | |
|---|---|
| e-mail | `admin@phoenix.local` |
| password | `phoenix-change-me` |

**Change that password before anyone else can reach the port.** It is in a public
file, so every Phoenix checkout starts with the same one. Use the Account page, or:

```bash
docker compose exec -e PHOENIX_BOOTSTRAP_PASSWORD='<new password>' api phoenix bootstrap --reset-password
```

`CLICKHOUSE_PASSWORD` and `POSTGRES_PASSWORD` are public defaults too. Everything is
published on `127.0.0.1` until you set `PHOENIX_BIND_IP=0.0.0.0`; change all three
passwords first, and read the
[security posture](docs/operations.md#security-posture) before you expose it.

### Send it something

Point any OpenTelemetry SDK or Collector at it:

```bash
OTEL_EXPORTER_OTLP_ENDPOINT=http://localhost:4318     # HTTP; gRPC is on 4317
OTEL_SERVICE_NAME=checkout
OTEL_RESOURCE_ATTRIBUTES=service.namespace=shop,deployment.environment=production,service.version=1.4.2
```

`service.namespace` is the application a service belongs to. **Quick setup** in the
console gives a snippet for your language with this instance's address and a new
ingest key already in it, and tells you whether the first span arrived.

Nothing to connect yet? Start one of the demo shops:

```bash
cd practice/13-bugshop && docker compose up -d --build
```

## Architecture

```
your services --OTLP--> phoenix-collector --> ClickHouse --> phoenix --> phoenix-console
                        ring buffer + WAL     spans, logs    REST/SSE    React app behind
                        tail sampler          metrics        RCA         nginx, proxies /api/
                        service graph         rollups        alerting
                                              PostgreSQL (users, rules, incidents, changes)
```

`phoenix-collector` owns the ingest path and holds no query state, so a heavy query
never slows ingest down. `phoenix` serves the API and is the only component that
changes the schema. The browser sees one origin: the console's nginx proxies `/api/`.

| Port | What answers |
|---|---|
| `8081` | the console |
| `8080` | the API alone, for `curl` and scrape jobs |
| `4318`, `4317` | OTLP over HTTP and gRPC |

## Running it for real

Phoenix does not pick a platform for you. The same images and settings run on one
host with `docker compose`, on any Docker orchestrator, or on Kubernetes with the
Helm chart in [`deploy/helm/`](deploy/helm/phoenix). `.env` documents every setting
in place; compose reads it when a container is **created**, so apply a change with
`docker compose up -d --force-recreate`.

```bash
make up                          # start and wait until every service answers
make backup                      # dump both stores, with a manifest and digests
make backup-verify FROM=<dir>    # restore it into throwaway databases and compare
make help                        # everything else
```

Keep your own values out of git with
`git update-index --skip-worktree .env`. Sizing, tuning, upgrades, backup, Telegram
and Kubernetes are in [`docs/operations.md`](docs/operations.md).

## API

Everything the console does goes through a REST and JSON API that is meant to be
usable from a shell during an incident:

```bash
export AUTH="Authorization: Bearer phsk_..."      # Administration -> API keys
curl -H "$AUTH" 'localhost:8080/api/v1/topology'
curl -H "$AUTH" 'localhost:8080/api/v1/traces?service=checkout&status=error&limit=10'
curl -H "$AUTH" 'localhost:8080/api/v1/investigation?app=shop'
curl -H "$AUTH" -XPOST localhost:8080/api/v1/ingest/changes \
  -d '{"service":"checkout","kind":"deploy","version":"v2.4.1","author":"ci"}'
```

The full reference is [`docs/api.md`](docs/api.md), and
[`docs/openapi.json`](docs/openapi.json) is the machine-readable contract, tested
against the route table.

## Documentation

| Document | What it covers |
|---|---|
| [`docs/concepts.md`](docs/concepts.md) | how each part works: root cause, deep inspection, alerting, incidents, transactions |
| [`docs/operations.md`](docs/operations.md) | running, sizing, tuning, backup, security, Kubernetes |
| [`docs/api.md`](docs/api.md) | every endpoint, with its parameters and errors |
| [`docs/design.md`](docs/design.md) | what is deliberately not built, and the rules for changing the RCA layer |
| [`docs/failure-matrix.md`](docs/failure-matrix.md) | what happens to telemetry when a component dies |
| [`docs/ulanish/`](docs/ulanish/README.md) | connecting a service, by language (in Uzbek; Quick setup covers the same in English) |
| [`docs/tizim.md`](docs/tizim.md) | the whole system described in Uzbek |
| [`practice/`](practice/README.md) | fourteen small apps to learn on, two of them broken on purpose (in Uzbek) |

## Repository layout

| Path | Contents |
|------|----------|
| `cmd/` | the two binaries, `phoenix` and `phoenix-collector` |
| `internal/otlp/`, `internal/pipeline/`, `internal/sampler/`, `internal/servicegraph/` | the ingest path |
| `internal/storage/` | ClickHouse and PostgreSQL, and their migrations |
| `internal/api/`, `internal/auth/` | the REST API, identity and permissions |
| `internal/intelligence/`, `internal/causal/`, `internal/investigate/`, `internal/playbook/` | baselines, root cause, investigations and advice |
| `internal/alerting/`, `internal/incident/`, `internal/notify/` | rules, incidents and delivery channels |
| `web/console/`, `web/landing/` | the console and the landing page |
| `deploy/` | ClickHouse configuration, the host agent, the Helm chart |

## Contributing

Bug reports and pull requests are welcome: see [CONTRIBUTING.md](CONTRIBUTING.md).
Report a vulnerability privately, as [SECURITY.md](SECURITY.md) describes.

## License

[MIT](LICENSE) © ikhtiyor-kobilov
