# Contributing

Bug reports, questions and pull requests are welcome.

For a bug, say what you did, what you expected and what happened, with the version
(`curl localhost:8080/api/v1/health` prints it) and the lines from
`docker compose logs api collector` around it. Remove credentials first.

For anything larger than a fix, open an issue before you write it. Phoenix is kept
small on purpose, and [docs/design.md](docs/design.md) lists what is deliberately not
built.

## Setting up

You need Docker with Compose v2, Go (the version is in `go.mod`), Node 22 and `make`.
On Windows, use WSL.

```bash
make up              # the whole stack
make serve-local &   # the API on :8080 from your checkout, against those stores
make console-deps    # once
make console-dev     # the console on :5173, proxying /api to it
```

`make collector-local` and `make migrate-local` run the other two on the host, for
stepping through them in a debugger.

## Before you open a pull request

```bash
make check-all         # formatting, vet, unit tests, both web apps, the scripts
make test-integration  # the storage and investigation tests; needs `make up`
```

- A fix comes with a test that fails without it.
- A route that is added or changed is described in `docs/api.md`, and
  `docs/openapi.json` is regenerated with
  `go test ./internal/api -run TestOpenAPI -update-openapi`.
- Text in the console goes into all three catalogues in `web/console/src/i18n/locales`.
- A setting goes into `.env`, with a comment that says what it does.
- A change to root cause analysis keeps the rules in
  [docs/design.md](docs/design.md#rules-for-changing-the-rca-layer).

Commits follow `type(scope): what changed`, for example
`fix(rules): a disabled rule needs no channel`. The body says why.

## The web apps

`web/console` is React and Vite, shipped as its own image. `make console-check` runs
the type check, the unused-code check and the unit tests, and
`make console-image-test` drives the built image against a stub API.

`web/landing` is the marketing page: plain TypeScript and Vite, no framework and no
runtime configuration. `make landing-dev` serves it on `:5174` and `make landing`
builds the bundle into `web/landing/dist`.

By contributing you agree that your work is released under the [MIT License](LICENSE).
