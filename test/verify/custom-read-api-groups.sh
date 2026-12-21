#!/usr/bin/env bash
# Verify validation of optional read-only API groups.
set -euo pipefail

cd "$(dirname "$0")/../.."

chart=helm/kubeatlas

render() {
  helm template kubeatlas "$chart" \
    --kube-version 1.36.4 \
    --set-json "rbac.customReadAPIGroups=$1" \
    --show-only templates/clusterrole.yaml
}

expect_rejection() {
  local description=$1
  local groups=$2
  local output

  if output=$(render "$groups" 2>&1); then
    echo "FAIL: $description was accepted" >&2
    exit 1
  fi

  if [[ "$output" != *customReadAPIGroups* ]]; then
    echo "FAIL: unexpected rendering error" >&2
    echo "$output" >&2
    exit 1
  fi

  echo "PASS: $description rejected"
}

render '["example.com","platform.example.org"]' >/dev/null
echo "PASS: valid API groups accepted"

expect_rejection "wildcard API group" '["*"]'
expect_rejection "core API group" '[""]'
expect_rejection "duplicate API groups" '["example.com","example.com"]'
expect_rejection "wildcard subdomain" '["*.example.com"]'
expect_rejection "uppercase API group" '["Example.COM"]'
expect_rejection "leading hyphen" '["-example.com"]'
expect_rejection "invalid API group type" '[123]'
expect_rejection "mixed valid and wildcard groups" '["example.com","*"]'

echo "All custom read API group validation checks passed."
