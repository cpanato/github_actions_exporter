#!/usr/bin/env bash
# Runs the e2e test with a real self-hosted runner. Asks for the settings that are not
# in the environment.
set -euo pipefail

cd "$(dirname "$0")/.."

ask() {
  local name=$1 prompt=$2 silent=${3:-}
  if [[ -z "${!name:-}" ]]; then
    if [[ ! -t 0 ]]; then
      echo "${name} is not set" >&2
      exit 1
    fi
    # -s keeps the token off the screen.
    read -r ${silent:+-s} -p "${prompt}: " "${name?}"
    if [[ -n "${silent}" ]]; then
      echo
    fi
  fi
  if [[ -z "${!name}" ]]; then
    echo "${name} must not be empty" >&2
    exit 1
  fi
  export "${name?}"
}

if ! docker info > /dev/null 2>&1; then
  echo "Docker is not running" >&2
  exit 1
fi

ask E2E_GITHUB_ORG "Organization"
ask E2E_GITHUB_REPO "Private repository of the organization with the exporter-e2e branch"
ask E2E_GITHUB_TOKEN "Token (not shown)" silent

go test -count=1 -v -timeout 15m -run '^Test_RealRunnerLifecycle$' ./e2e/
