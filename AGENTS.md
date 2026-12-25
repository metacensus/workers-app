# Working in this repo

[`README.md`](README.md) says what the workers do and how they run. Work lands through a branch and a pull request, with CI green before it merges.

The organization's skills hold how code is written here: `dev-temporal` for workflows and activities, `dev-testing-go` for tests, `dev-ci-github` for CI.

## Layout

The layout is [library-temporal-kube](https://github.com/metacensus/library-temporal-kube)'s, with a worker entrypoint as [workers-chain](https://github.com/metacensus/workers-chain) has:

- `proto/<service>/v1/` the service's proto, and `twf/<service>/v1/` its design; `make check` holds both
- `gen/` and `mocks/`, written only by `make gen`
- `lib/<service>/v1/` the workflows, activities and what they call; `lib/workers/` what every worker shares
- `cmd/workers/<worker>/` each worker's entrypoint and Dockerfile
- `datasets/<version>/` the seed's datasets, embedded in the image; a new dataset is a pull request and a release, with no code change

`make hooks` sets `core.hooksPath` to `.githooks`: pre-commit checks formatting and, when a generator input is staged, proto lint and that `make gen` leaves nothing uncommitted; pre-push runs `make check`.

The workers deploy from the organization's infrastructure repository; this repository builds and releases their images.
