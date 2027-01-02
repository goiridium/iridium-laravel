# Iridium for Laravel (Go)

[Iridium](https://goiridium.dev) admin panels inside your [Laravel for Go](https://github.com/laravel/go-framework)
app. The plugin is a Laravel package, and the panels use what your app already has:

- **Users:** the panels' user is whoever Laravel signed in.
- **Models:** tables and forms read and write your Laravel models, with their hooks, events and scopes.
- **Policies:** the ones your handlers check also gate the panels' pages, records and actions.
- **Validation:** forms run the same rules as your handlers.
- **And the rest:** disks, queues, notifications, logs and tests.

**[Read the docs](https://docs.goiridium.dev/v1/laravel/)** for how each of these works.

The plugin is experimental, and its API may change between releases. Iridium itself doesn't need Laravel, or any other
framework: without one, start at [goiridium.dev](https://goiridium.dev).

## Install

In a Laravel app on `go.laravel.com` v0.7.0 or newer:

```sh
go get github.com/goiridium/iridium-laravel
go run github.com/goiridium/iridium-laravel/cmd/iridium-laravel install
go mod tidy
laravel iridium:make-resource Post
laravel serve   # then open /admin
```

Every user who can sign in to your app can then open the panel, until you
[limit who may](https://docs.goiridium.dev/v1/laravel/sign-in#options).

## With a coding agent

[AGENTS.md](AGENTS.md) takes an agent from an empty folder to a Laravel app with a gated, tested panel. Give it the
file's address:

> Read https://raw.githubusercontent.com/goiridium/iridium-laravel/main/AGENTS.md, then build a Laravel app with an
> admin panel for orders and customers.

## Demo

[`demo/`](demo) is Laravel's stock app with a `Post` model and an admin panel for it. The docs say
[how to run it](https://docs.goiridium.dev/v1/laravel/install#run-the-demo).

## Contributing

[CONTRIBUTING.md](CONTRIBUTING.md) has the checks to run and where things are.
