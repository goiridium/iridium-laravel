# Working on the plugin

This is for changing the plugin itself. To build an app with it, read the
[docs](https://docs.goiridium.dev/v1/laravel/), or [AGENTS.md](AGENTS.md) if you are a coding agent.

| Where | What |
|---|---|
| [`demo/`](demo) | The stock `laravel/go` skeleton with the plugin, a module of its own. `go.work` builds the two together |
| [`internal/scaffold/`](internal/scaffold) | What `install` and `iridium:make-resource` write into an app |
| [`INTEGRATION-PLAN.md`](INTEGRATION-PLAN.md) | The design and its reasons, the Iridium changes it needed, and the decisions left to the owner. The research behind it is in [`research/`](research), and what the plugin asked of Iridium in [`core-issues/`](core-issues) |

## Checks

`scripts/check-all.sh` runs every check as CI does, leaving the demo's `.env`, database and binary alone:

- `go test -race ./...` here and in `demo/`. `internal/scaffold`'s tests build an application the commands installed
  into.
- `scripts/check-serve.sh`, which serves the built demo binary and checks what package tests can't: startup notices, a
  long event stream, a stalled form and stopping with a stream open.

Setting `LARAVELDRIVER_POSTGRES_URL` (such as `postgres://postgres@localhost:5432/postgres`) also runs the driver's
suites and the tests of long messages on Postgres, in databases of their own: the driver's are dropped, and the other
(`postgres_test_1`) stays for the next run.

The test bench in [`testbench/`](testbench/compose.yaml) runs it all in Docker with a Postgres of its own, so nothing is
skipped:

```sh
docker compose -f testbench/compose.yaml run --rm bench
```

`docker compose -f testbench/compose.yaml up -d postgres` starts the Postgres alone, at
`postgres://iridium:secret@127.0.0.1:5433/iridium_test?sslmode=disable`, for `LARAVELDRIVER_POSTGRES_URL`.

## The demo

The demo's posts have an owner, a policy, an image and a Laravel handler. Their resource is on `laraveldriver`, with
live updates, validation from the handler's form struct, and row and bulk actions (a bulk Publish runs as a queued
batch). Its admins also get an inbox, the failed jobs and the workflow runs.
[How to run it](https://docs.goiridium.dev/v1/laravel/install#run-the-demo) is in the docs.

`demo/tests/feature` holds its feature tests, and `demo/tests/e2e` its end-to-end tests: a Go test that runs two
servers, a worker and commands on one database, and Playwright specs that give each test a server of its own:

```sh
cd demo/tests/e2e
npm install && npx playwright install chromium
npx playwright test
```

## The guide for agents

`install` writes [AGENTS.md](AGENTS.md) and the skill in `internal/scaffold/skill/` into apps, the demo included. After
changing either, write their copies again:

```sh
go generate ./internal/scaffold
(cd demo && go run . iridium:install --skill)
```

A test fails while a copy is out of date.
