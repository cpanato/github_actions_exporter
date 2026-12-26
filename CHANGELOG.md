## 0.14.0 / 2026-12-26

- Add self-hosted runner metrics for enterprises, with `--gh.github-enterprise` (`GITHUB_ENTERPRISE`) (#328).
  - They use the same metrics as the organizations, with the `enterprise` label set and `org` empty.
  - The API token must be a classic token with the `manage_runners:enterprise` scope.
- Helm chart 0.7.0: use the v0.13.0 image and add `config.runnersPollSeconds` to enable the self-hosted runner metrics (#326).
- Add `make e2e-real-runner`, an e2e test with a real self-hosted runner (#327).

## 0.13.0 / 2026-12-26

- Add self-hosted runner metrics for organizations (#322, #324).
  - `actions_runners` is the number of runners by runner group, status (online or offline) and busy state. `actions_runners_last_success_timestamp_seconds` is the time of the last successful poll.
  - They are off by default, enable them with `--gh.runners-poll-seconds` (`RUNNERS_POLL_SECONDS`). The API token needs read access to the self-hosted runners of the organization.
  - Each poll makes at least one API request per runner group, so organizations with many groups need a longer interval.
- Add the `github_api_rate_limit_remaining` metric (#322).
- Add `--gh.github-api-url` (`GITHUB_API_URL`) to use another GitHub API, e.g. GitHub Enterprise Server. It applies to the billing and the self-hosted runner metrics (#322).
- Helm chart 0.6.1: `deployment.affinity` and `deployment.tolerations` are no longer ignored. They take precedence over the top-level `affinity` and `tolerations`, which still work (#321).
- Retry publishing the Helm chart to `ghcr.io` (#323).

## 0.12.0 / 2026-12-06

- Add `--metrics.omit-branch-label` (`GITHUB_METRICS_OMIT_BRANCH`) to drop the `branch` label from the five workflow metrics, which reduces the number of series. It is off by default (#313).
- Document how to verify the signed images and binaries (#307).
- Update dependencies (`prometheus/common` 0.74) and the CI tooling.

## 0.11.0 / 2026-10-09

**Breaking / action required**

- Billing metrics now use the GitHub billing usage report of the current month (#296). GitHub retired the legacy Actions billing API.
  - Metric names and labels are unchanged, but `actions_included_minutes` is now the number of minutes covered by the included quota or discounts (total minus paid). It is no longer the plan allowance, which the new API does not report.
  - `host_type` is still `UBUNTU`, `WINDOWS` or `MACOS` for the standard runners. Larger runners use their SKU name, e.g. `actions_linux_4-core`.
  - Organization billing requires a token of an organization administrator and an organization on the enhanced billing platform.
  - The report can be large for big organizations, consider increasing `BILLING_POLL_SECONDS` (default `5`).
- Logging moved from go-kit/log to `log/slog` (#295). `--log.level` and `--log.format` are unchanged, but log lines are now structured with `time`, `level`, `source` and `msg` keys, so anything parsing the old output may need an update.
- Release binaries and the checksums file are now signed with Cosign v3 as a single Sigstore bundle, `<artifact>.sigstore.json`, instead of separate `.sig` and `.pem` files (#294). Verify them with `cosign verify-blob --bundle <artifact>.sigstore.json ...`.

**Other changes**

- The webhook handler verifies the `X-Hub-Signature-256` signature (falling back to the legacy SHA-1 `X-Hub-Signature` only when it is absent), compares it in constant time and rejects malformed signature headers instead of panicking (#300). It no longer logs the expected signature on a mismatch, and bodies over 25 MB (GitHub's maximum) are rejected with `413`.
- Fix the ping event handling and stop the billing pollers on shutdown (#300).
- Build with Go 1.27.2 and update dependencies (`prometheus/client_golang` 1.25, `prometheus/common` 0.72, `go-github` v92).
- Refresh the README: metrics and flags reference, webhook events, Docker image and example queries (#298, #299).
- Add a security policy, issue templates and tests for the webhook event decoders (#303, #304).
- Bump the Helm chart to 0.4.0 (#302). The chart for this release needs another bump to the new image once it is published.

## 0.3.0 / 2022-04-20

- Add more metrics
- Add tests
- Sign the binaries and images with cosign

## 0.2.0 / 2020-11-23

- Add support to show metrics regarding the Actions billing.

## 0.1.0 / 2020-11-23

- Initial release.
