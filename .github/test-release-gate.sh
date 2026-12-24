#!/usr/bin/env bash
# Exercise the actual predicate used by the final GitHub Actions job.
set -euo pipefail
file=.github/workflows/ci.yml
test "$(sed -n '/^on:$/,/^permissions:$/p' "$file")" = "on:
  pull_request:
    branches: [development, staging, production, queue-rehearsal]
  merge_group:
  workflow_dispatch:
permissions:"
jq -e '.conditions.ref_name.include == ["refs/heads/development","refs/heads/staging","refs/heads/production"]' .github/permanent-branches.json >/dev/null
jq -e '[.rules[].type] | sort == ["deletion","non_fast_forward"]' .github/permanent-branches.json >/dev/null
grep -qx '    name: Release checks' "$file"
grep -qx '    if: always()' "$file"
grep -Fqx '    needs: [changes, backend, web, contract, diff-coverage, security]' "$file"
gate=$(sed -n "/^  gate:/,\$ { s/^ *jq -e '\(.*\)' <<< .*/\1/p; }" "$file")
test -n "$gate"
green=$(jq -n '["changes","backend","web","contract","diff-coverage","security"] | map({key:.,value:{result:"success"}}) | from_entries')
jq -e "$gate" <<<"$green" >/dev/null
jq '(.backend.result,.web.result,.contract.result,."diff-coverage".result) = "skipped"' <<<"$green" | jq -e "$gate" >/dev/null
for job in changes backend web contract diff-coverage security; do
  for result in failure cancelled skipped; do
    if [[ $result == skipped && $job != security && $job != changes ]]; then continue; fi
    sample=$(jq --arg job "$job" --arg result "$result" '.[$job].result = $result' <<<"$green")
    if jq -e "$gate" <<<"$sample" >/dev/null; then
      echo "Incorrectly allowed $job $result" >&2
      exit 1
    fi
  done
done
