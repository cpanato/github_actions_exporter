# GitHub Actions Exporter

Prometheus exporter exposing [GitHub Actions](https://github.com/features/actions) metrics:

- workflow job and workflow run metrics (durations, queue time, status counts), built from GitHub webhook events
- GitHub Actions billing metrics (minutes used, paid and per runner type), polled from the GitHub API
- self-hosted runner metrics (online/offline and idle/busy runners per runner group of an organization or an enterprise), polled from the GitHub API

## Getting Started

This exporter receives webhook events from GitHub.

If you want to collect metrics from a GitHub repository or organization you will need to create a webhook
in GitHub.

You need to select the `Workflow jobs` and `Workflow runs` events and set your secret (the same one you start your exporter with, see below).

The exporter listens on two addresses: the webhook is received on `--web.listen-address-ingress` (`:8065` by default) and the metrics are exposed on `--web.listen-address` (`:9101` by default).
The webhook will call the `/gh_event` path on your ingress endpoint by default. You can change this with the `--web.gh-webhook-path` option.

![gh_webook](./assets/gh_webhook.png)

Also it collects the Action Billing metrics, for that you will need to setup a GitHub API Access Token

The metrics are built from the GitHub [billing usage report](https://docs.github.com/rest/billing/usage) of the current month (enhanced billing platform), because the legacy Actions billing API was retired by GitHub:

- `actions_total_minutes_used_minutes`: all Actions minutes used.
- `actions_total_paid_minutes`: minutes that were charged.
- `actions_included_minutes`: minutes covered by the included quota or discounts (total minus paid). It is no longer the plan allowance, which the new API does not report.
- `actions_total_minutes_used_by_host_minutes`: minutes per runner type. The `host_type` label is `UBUNTU`, `WINDOWS` or `MACOS` for the standard runners, and the SKU (e.g. `actions_linux_4-core`) for larger runners.

When configuring for an organization, the Access token must belong to an administrator of the organization and the organization must be on the enhanced billing platform. When configuring for an user, the token must belong to that user.

### Metrics

Webhook metrics:

| Metric | Type | Labels | Description |
|--------|------|--------|-------------|
| `workflow_job_duration_seconds` | histogram | `org`, `repo`, `branch`, `state`, `runner_group`, `workflow_name`, `job_name` | Time that a workflow job took to reach a given state (`queued`, `in_progress`). |
| `workflow_job_duration_seconds_total` | counter | `org`, `repo`, `branch`, `status`, `conclusion`, `runner_group`, `workflow_name`, `job_name` | The total duration of jobs. |
| `workflow_job_status_count` | counter | `org`, `repo`, `branch`, `status`, `conclusion`, `runner_group`, `workflow_name`, `job_name` | Count of workflow job events. |
| `workflow_execution_time_seconds` | histogram | `org`, `repo`, `branch`, `workflow_name`, `conclusion` | Time that a workflow took to run. |
| `workflow_status_count` | counter | `org`, `repo`, `branch`, `status`, `conclusion`, `workflow_name` | Count of the occurrences of different workflow states. |

Each branch adds its own series to these metrics, and the exporter keeps them until it restarts. With many short-lived branches (pull requests, merge queue refs) this can add up to a lot of series. Use `--metrics.omit-branch-label` to drop the `branch` label from all five metrics, so every branch of a workflow counts towards the same series.

Self-hosted runner metrics, only exported with `--gh.runners-poll-seconds`, `--gh.github-api-token`, and `--gh.github-org`, `--gh.github-enterprise` or both:

| Metric | Type | Labels | Description |
|--------|------|--------|-------------|
| `actions_runners` | gauge | `enterprise`, `org`, `runner_group`, `status`, `busy` | Number of self-hosted runners by runner group, `status` (`online`, `offline`) and `busy` (`true`, `false`). States without runners are reported as 0. Only the label of the owner of the runners is set, `enterprise` or `org`. |
| `actions_runners_last_success_timestamp_seconds` | gauge | `enterprise`, `org` | Unix time of the last successful poll. When a poll fails, `actions_runners` keeps its last values. |

The token needs access to the self-hosted runners:

- For an organization, the `Self-hosted runners` organization permission (read) for fine-grained tokens and GitHub Apps, or the `admin:org` scope for classic tokens.
- For an enterprise, a classic token with the `manage_runners:enterprise` scope. GitHub does not accept other tokens. The same token is used for the organization, so it needs both scopes to poll both.

GitHub also lists the runner groups that an enterprise shares with an organization as groups of that organization. When polling both, do not add up their runners, as the shared ones would count twice.

Each poll lists the runner groups and then the runners of each group, so it makes one request per group, plus one for the list of groups. Groups with more than 100 runners need one request per 100 runners. For example, 10 groups polled every 60 seconds use about 660 requests per hour of the token's rate limit.

GitHub API metrics:

| Metric | Type | Labels | Description |
|--------|------|--------|-------------|
| `github_api_rate_limit_remaining` | gauge | `resource` | Requests left in the current rate limit window, as of the last API response. |

### Example queries

Time a job waits for a runner (queued until started) per runner group, useful to compare how fast runner groups pick up jobs:

```promql
sum by (runner_group) (rate(workflow_job_duration_seconds_sum{state="queued"}[5m]))
/
sum by (runner_group) (rate(workflow_job_duration_seconds_count{state="queued"}[5m]))
```

95th percentile of the same:

```promql
histogram_quantile(0.95, sum by (le, runner_group) (rate(workflow_job_duration_seconds_bucket{state="queued"}[5m])))
```

Runner groups without an idle runner:

```promql
sum by (enterprise, org, runner_group) (actions_runners{status="online", busy="false"}) == 0
```

Runner metrics that were not updated for 10 minutes:

```promql
time() - actions_runners_last_success_timestamp_seconds > 600
```

### Flags

| Flag | Environment variable | Default | Description |
|------|----------------------|---------|-------------|
| `--web.listen-address` | | `:9101` | Address to listen on for metrics. |
| `--web.listen-address-ingress` | | `:8065` | Address to listen on for the webhook and the web interface. |
| `--web.telemetry-path` | | `/metrics` | Path under which to expose metrics. |
| `--web.gh-webhook-path` | | `/gh_event` | Path that will be called by the GitHub webhook. |
| `--gh.github-webhook-token` | `GITHUB_WEBHOOK_TOKEN` | | GitHub webhook secret (required). |
| `--gh.github-api-token` | `GITHUB_API_TOKEN` | | GitHub API token, only needed for the billing and self-hosted runner metrics. |
| `--gh.github-org` | `GITHUB_ORG` | | GitHub organization to collect the billing and self-hosted runner metrics for. |
| `--gh.github-enterprise` | `GITHUB_ENTERPRISE` | | GitHub Enterprise slug to collect the self-hosted runner metrics for. |
| `--gh.github-user` | | | GitHub user to collect the billing metrics for. |
| `--gh.billing-poll-seconds` | `BILLING_POLL_SECONDS` | `5` | Frequency at which to poll the billing API. |
| `--gh.github-api-url` | `GITHUB_API_URL` | `https://api.github.com/` | Base URL of the GitHub API, e.g. `https://github.example.com/api/v3/` for GitHub Enterprise Server. |
| `--gh.runners-poll-seconds` | `RUNNERS_POLL_SECONDS` | `0` | Frequency at which to poll the self-hosted runners API, e.g. `60`. `0` disables it. |
| `--metrics.omit-branch-label` | `GITHUB_METRICS_OMIT_BRANCH` | `false` | Omit the `branch` label from the webhook metrics. |
| `--log.level` | | `info` | Only log messages with the given severity or above (`debug`, `info`, `warn`, `error`). |
| `--log.format` | | `logfmt` | Output format of log messages (`logfmt`, `json`). |

Run `github_actions_exporter --help` for the complete list.

### Prerequisites

To run this project, you will need a [working Go environment](https://golang.org/doc/install).

### Installing

```bash
go install github.com/cpanato/github_actions_exporter@latest
```

## Building

Build the sources with

```bash
make build
```

## Run the binary

```bash
./github_actions_exporter --gh.github-webhook-token="MY_TOKEN" --gh.github-api-token="Accesstoken" --gh.github-org="honk_org"
```

## Docker

You can deploy this exporter using the [ghcr.io/cpanato/github_actions_exporter](https://github.com/users/cpanato/packages/container/package/github_actions_exporter) Docker image.

For example (replace `<version>` with a [release](https://github.com/cpanato/github_actions_exporter/releases) tag, e.g. `v0.10.1`):

```bash
docker pull ghcr.io/cpanato/github_actions_exporter:<version>
docker run -d -p 9101:9101 -p 8065:8065 ghcr.io/cpanato/github_actions_exporter:<version> --gh.github-webhook-token="1234567890token" --gh.github-api-token="Accesstoken" --gh.github-org="honk_org"
```

Port `9101` serves the metrics and port `8065` receives the GitHub webhooks.

## Helm chart

A Helm chart is available in [charts/github-exporter](./charts/github-exporter).

## Verifying the releases

The container images and the release binaries are signed with [Cosign](https://github.com/sigstore/cosign) (keyless, through the GitHub Actions identity of the release workflow), so you can verify that they were built by this repository. Releases are also published with [SLSA](https://slsa.dev) provenance (`multiple.intoto.jsonl`).
The commands below were tested with Cosign v3 (the `.sigstore.json` bundles of the binaries require it). Releases before v0.11.0 sign the binaries with separate `.sig` and `.pem` files instead.

Verify a container image (replace the version with the one you use):

```bash
VERSION=v0.11.0

cosign verify \
  --certificate-identity "https://github.com/cpanato/github_actions_exporter/.github/workflows/release.yml@refs/tags/${VERSION}" \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  ghcr.io/cpanato/github_actions_exporter:${VERSION}
```

Verify a binary, downloaded together with its `.sigstore.json` bundle from the [release](https://github.com/cpanato/github_actions_exporter/releases):

```bash
VERSION=v0.11.0
BINARY=github-actions-exporter_0.11.0_linux_amd64

cosign verify-blob \
  --bundle ${BINARY}.sigstore.json \
  --certificate-identity "https://github.com/cpanato/github_actions_exporter/.github/workflows/release.yml@refs/tags/${VERSION}" \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  ${BINARY}
```

The same works for `checksums.txt` and its `checksums.txt.sigstore.json`.

## Testing

### Running unit tests

```bash
make test
```

### Running e2e tests

These run the exporter binary against a fake GitHub API, so they need no token. `make test` runs them too.

```bash
make e2e
```

### Running the e2e test with a real runner

This test registers a real self-hosted runner in an organization, and checks its metrics while it is idle, busy, offline and removed. It takes about two minutes and removes the runner and the runner group that it creates. CI does not run it, because it needs a token that can register runners.

You need Docker and:

- A private repository in the organization, with [exporter-e2e.yml](./e2e/testdata/exporter-e2e.yml) in `.github/workflows` on a branch named `exporter-e2e`. The workflow keeps the runner busy.
- A [fine-grained token](https://github.com/settings/personal-access-tokens/new) of the organization with write access to `Self-hosted runners` (organization) and `Actions` (only that repository). Use a short expiration and delete the token when you are done.

```bash
make e2e-real-runner
```

It asks for the organization, the repository and the token, and does not show or store the token. You can also set them as `E2E_GITHUB_ORG`, `E2E_GITHUB_REPO` and `E2E_GITHUB_TOKEN`.

### Manual testing

```bash
cd example/
export GITHUB_WEBHOOK_TOKEN="..."
export GITHUB_API_TOKEN="..."
export GITHUB_ORG="..."
docker-compose up --build
```

Open Prometheus at http://localhost:9090 and explore the available metrics.

## Contributing

Refer to [CONTRIBUTING.md](./CONTRIBUTING.md).

## License

Apache License 2.0, see [LICENSE](./LICENSE).
