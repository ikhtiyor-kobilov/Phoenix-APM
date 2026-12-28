# Design notes

What Phoenix deliberately does not do, where the root cause layer lives in the code,
and the rules for changing it.

## No AI in a diagnosis

No LLM, no ML model, no embeddings, no vector store. Every diagnosis is
deterministic and explainable: the root cause, the evidence, the timeline, the causal
chain, the score, why it was selected, what competed with it, the blast radius and the
next actions. The same telemetry always gives the same answer.

## Deliberately not built

Each of these is a decision with a reason, not an omission.

- **Kafka in front of ingest.** The collector's write-ahead log already survives a
  store that is down ([failure-matrix.md](failure-matrix.md)). A broker is one more
  system to run, for a scale this design does not aim at.
- **Machine-learned anomaly detection.** A Holt-Winters band and CUSUM can say in one
  sentence why they fired.
- **Multi-tenancy in storage.** One instance serves one organisation. Teams and
  service scoping decide who sees what inside it.
- **Single sign-on.** Accounts are local, with optional two-factor sign-in.
- **SLOs, real-user monitoring, continuous profiling pages and repository indexing.**
  These existed and were taken out to keep Phoenix small. Code beside a failure is read
  from your repository on demand (`PHOENIX_SOURCE_MAP`), never indexed or copied.
- **Running commands for you.** A playbook writes the command down and says what it
  risks. There is no endpoint that runs one.
- **A health score as the main indicator.** `/services/{name}/health` exists beside
  the measurements, with every factor that earned it.

**A uniform latency rise is explained, not blamed.** When every measured path slows by
the same factor, with no errors and nothing saturated, the investigation adds a note:
no component stands out, and nothing in this telemetry measures the network, the hosts
or DNS. The note is not a candidate, because "the network" with nothing behind it is a
guess. `uniformLatencyRise` is in `internal/investigate/timeout.go`.

## Where the root cause layer lives

| Concern | Place |
|---|---|
| The event model, the evidence and the causal vocabulary | `internal/model` (`signal.go`, `causal.go`) |
| Classification, fingerprints, first bad event, causal graph, scoring, blast radius, prediction, redaction | `internal/causal` |
| Following failed and slow requests to where they broke | `internal/causal/origin.go`, `internal/investigate/origins.go` |
| The pipeline: projection, detection, graph, score, playbook, explanation | `internal/investigate` |
| Playbooks and the advice for a recognised error | `internal/playbook` |
| The caller's timeout budget | `internal/investigate/timeout.go` |
| Queries: issues, events, coverage, resources, origins | `internal/storage/clickhouse` (`signals.go`, `origins.go`) |
| What the console shows | `web/console/src/{map,incident,rca,trace}` |

`internal/investigate/scenario_test.go` decides each answer before the engine runs, the
negative cases included: correlated but not causal, two incidents at once, and a deploy
that landed after the failure and is therefore not a regression.
`accuracy_integration_test.go` measures the same thing on simulated companies of
hundreds of services ([concepts.md](concepts.md#deep-inspection-the-one-main-problem)).

## Rules for changing the RCA layer

1. A conclusion without evidence is a bug, not a shortcut.
2. Correlation is labelled `correlated_with`. `caused` needs a dependency path, a shared
   trace and an ordering.
3. A condition nobody measured leaves the denominator. It never scores zero.
4. An incident's analysis is computed by the worker, not on the request that opens the
   page. A window's deep inspection is asked for explicitly, and the answer is shared
   for a minute.
5. A destructive command is written down, labelled and dropped at the package boundary.
   Nothing in Phoenix runs one.
6. No AI.
