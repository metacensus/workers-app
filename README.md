# workers-app

The Temporal workers of MetaCensus's App namespaces. Its one worker today, `seed`, loads a versioned dataset of simulated users, topics, publications and papers, props and votes, and Comparanda's run results, into one environment through that environment's public API routes, signed by identities it derives. The design as code is [`proto/seed/v1/seed.proto`](proto/seed/v1/seed.proto) and [`twf/seed/v1/seed.twf`](twf/seed/v1/seed.twf).

## How a load runs

`seed.v1.LoadDataset` runs `LoadUsers`, then `LoadTopics`, then `LoadPublicationsAndPapers` beside `LoadPropsAndVotes`, then `LoadComparandaResults` when its input names `results`, which loads each run of the release in its own child, `LoadComparandaRun`, so a failed run does not stop the next. Each activity writes one record, or those of one Comparanda paper or run, and is idempotent, and every record comes back with its `Outcome`. A load into a loaded environment writes nothing and reports each record `FOUND`, or `DIFFERS` where a run's record is not the load's. A failed load is finished by starting it again, unless a run it left unsealed holds records that differ: that one needs a new run name.

- **Order and references.** Inputs carry dataset keys and the ids the server minted, never content or secrets. A child resolves a key to an id from the `Loaded` its parent passes it.
- **Identity.** Each user's P-256 key comes from HKDF-SHA256 over the environment's seed secret, with the user's key in `info` ([`identity.go`](lib/seed/v1/identity.go)). A user signs and logs in as a software authenticator under the API's `ParticipantPolicy`, from `SIGNING_ORIGIN`. Losing or replacing the secret changes every identity, and the next load fails with `Seed.Conflict` on sign-up rather than duplicating anyone.
- **The contract seam.** [`contract.go`](lib/seed/v1/contract.go) answers the questions the activities ask of library-api's records: the request that adds a publication, whether a listed topic, paper or prop is the one being loaded, and a user's vote.
- **Comparanda's results.** They are internal, so the image holds none: `results.key` names a zip of run folders in the worker's results bucket; a `topic.json` at its root, one entry of a dataset's `topics.json`, is the release's own topic, which the load creates, signed by the topic's author, and records the runs into; `results.topic` names the dataset topic they record into for a release without one; and `results.files`, when set, a zip of the runs' papers' PDFs in the same bucket, each uploaded as the file of its publication's version of record. [`LoadComparandaRun`](proto/seed/v1/seed.proto) says how a run is checked, recorded paper by paper, and sealed.
- **Datasets.** `datasets/<version>/` is embedded in the image, so one release pins code and data. `TestEmbedded_Get` validates every version, and its users are `@example.org` only.

## Environment

| Variable | Meaning |
|---|---|
| `ENVIRONMENT` | `staging` or `production`: the environment the worker serves and every `LoadDataset` start must name |
| `TEMPORAL_ADDRESS` | the Temporal frontend, `host:port` |
| `TEMPORAL_NAMESPACE` | `app-<environment>`, the worker's namespace |
| `TEMPORAL_TLS_CA_PATH`, `TEMPORAL_TLS_CERT_PATH`, `TEMPORAL_TLS_KEY_PATH`, `TEMPORAL_TLS_SERVER_NAME` | the three paths together or none: with them the worker dials the frontend over mTLS, its certificate named by `TEMPORAL_TLS_SERVER_NAME`; without them, in plaintext |
| `API_URL` | the environment's API origin, in-cluster |
| `SIGNING_ORIGIN` | one of the API's `ALLOWED_ORIGINS`, exactly |
| `SEED_SECRET_PATH` | the mounted seed secret: base64 of at least 32 random bytes |
| `RESULTS_BUCKET`, `AWS_REGION` | the S3 bucket of Comparanda's result archives and its region, together or neither; credentials come from the pod's identity |
| `HEALTH_CHECK_ADDRESS` | `/health` and `/ready`, `:8081` unless set |

## Start a load

From admintools or any `temporal` CLI that reaches the namespace. The input is protojson, so its encoding is named:

```shell
temporal workflow execute --namespace app-staging --task-queue seed \
  --type seed.v1.LoadDataset --workflow-id seed/load \
  --input-meta encoding=json/protobuf --input-meta messageType=seed.v1.LoadDatasetInput \
  --input '{"dataset":"v0.2.0","environment":"ENVIRONMENT_STAGING","excludeUsers":["<key>","<key>"]}'
```

`excludeUsers` holds the reviewers' rejected members, by dataset key; each is dropped with everything that depends on them, and the report lists each as `OUTCOME_EXCLUDED`. Rejecting a topic's author drops the topic with its question, papers, props and votes. The loader only adds, so the list is final before the first load into an environment: a member loaded once stays.

To load Comparanda's results too, add `"results":{"key":"<release>/<archive>.zip","topic":"<dataset topic key>"}` to the input, leaving out `topic` when the archive holds its own `topic.json`. A run's records are written once, so to record a folder afresh, name its run anew: `"runNames":{"<folder>":"<new run name>"}` in `results`; a folder it does not name keeps its manifest's name. To upload the papers' PDFs, add `"files":"<release>/<files>.zip"` to `results`, the zip holding `<run folder>/<engine paper id>.pdf` for each paper of each run.

The result is the outcome of every record, and, for a run folder, what it holds that the API takes only in part, counted. The workflow ids are constants, so a second start while a load runs is refused.

### Load another release

Any release loads with the command above, so a second run's release is the same start with its own `results.key`; its papers' PDFs are left out by leaving out `files`. Its topic comes from the archive's `topic.json`, or from `results.topic` when the archive holds none; `results.topic` named beside a release topic, or a release topic already in the dataset, fails with `Seed.Invalid`. Each start loads the dataset again, idempotently. The start names:

- **The environment**, `ENVIRONMENT_STAGING` or `ENVIRONMENT_PRODUCTION`, and the dataset version. A start naming an environment other than the namespace's worker serves fails before any write with `Seed.WrongEnvironment`, and an unknown version with `Seed.UnknownDataset`.
- **The release**, as `results.key`. These fail before any write: a key the results bucket does not hold (`Seed.UnknownKey`), a `topic.json` that breaks a rule of `topics.json`'s, a `runNames` key naming no folder, and a worker with no `RESULTS_BUCKET` (each `Seed.Invalid`). A run that breaks a rule fails with `Seed.Invalid` inside its own run's workflow, after the dataset and the release's earlier runs are written.

It returns the outcome of every record. A run that fails does not stop the next of its release, and the load then fails naming each failed run, and within it each failed paper, with its error. Starting the same load again completes the run the failure left unsealed, writing only what is missing, and a run that loaded reports `FOUND`.

## Run it locally

Against a local API ([service-api-standard](https://github.com/metacensus/service-api-standard), `ALLOWED_ORIGINS=https://staging.example.test`) and a Temporal dev server:

```shell
temporal server start-dev --namespace app-staging
openssl rand -base64 32 > /tmp/seed.secret
ENVIRONMENT=staging TEMPORAL_ADDRESS=localhost:7233 TEMPORAL_NAMESPACE=app-staging \
  API_URL=http://localhost:8080 SIGNING_ORIGIN=https://staging.example.test \
  SEED_SECRET_PATH=/tmp/seed.secret make run
```

Creating a publication the API does not hold needs the API's PubMed resolver; without one it answers 503, which the loader retries as `Seed.Unavailable`.

## Commands

`make help` lists the targets. `make check` is what CI runs; `make image` builds the worker's image.
