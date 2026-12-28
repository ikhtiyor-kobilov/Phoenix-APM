# Security policy

## Reporting a vulnerability

Please do not open a public issue. Use **Security → Report a vulnerability** on
this repository: the report is visible to the maintainer alone.

Say which version you run (`curl localhost:8080/api/v1/health` prints it), what an
attacker needs to have first, and the steps that show the problem. Remove real
credentials and telemetry from anything you attach.

## Supported versions

Fixes go to `main`. There are no maintained older releases.

## Before you expose an instance

The defaults are made for one machine. Before anybody else can reach it:

1. Change the first owner's password, `CLICKHOUSE_PASSWORD` and
   `POSTGRES_PASSWORD`: the values in `.env` are public.
2. Put TLS in front of the console and set `PHOENIX_SESSION_COOKIE_SECURE=true`.
3. Set `PHOENIX_INGEST_REQUIRE_KEY=true` once every sender has a key.
4. Set `PHOENIX_SECRETS_KEY`, so that channel tokens and two-factor seeds are
   encrypted in the database.

What is protected and how is in
[docs/operations.md](docs/operations.md#security-posture).
