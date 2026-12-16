#!/usr/bin/env bash
# Split live-targets.sh output round-robin, then run each shard on its own runner.
set -euo pipefail

main() {
  case "${1:-}" in
    matrix) matrix ;;
    run)
      logs=$(mktemp -d)
      trap 'rm -rf "$logs"' EXIT
      run_shard
      ;;
    spec) run_spec "${2:?missing log directory}" "${3:?missing name}" ;;
    *) exit 2 ;;
  esac
}

matrix() {
  jq -Rnc '
    [inputs | select(length > 0)]
    | if any(.[]; test("^[a-zA-Z0-9_-]+$") | not) then error("invalid live target") else . end
    | to_entries | group_by(.key % 6)
    | map(map(.value) | join(" "))
  '
}

run_shard() {
  export SWITCHBOARD_LIVE=1
  export SWITCHBOARD_UI_BINARY="$PWD/dist/switchboard"
  export SWITCHBOARD_UI_ARTIFACTS="$PWD/dist/live-artifacts"
  local status=0 log
  xargs -n 1 -P 2 scripts/live-shards.sh spec "$logs" || status=1
  for log in "$logs"/*.log; do
    echo "::group::live $(basename "$log" .log)"
    cat "$log"
    echo "::endgroup::"
  done
  return "$status"
}

run_spec() {
  local name=${2:?} result=FAILED
  local log="${1:?}/$name.log"
  echo "Running live $name"
  if dist/live.test -test.v -test.timeout=20m "-test.run=^TestLive$/^${name}$" >"$log" 2>&1; then
    if grep -Fq -- "--- SKIP: TestLive/$name (" "$log"; then
      result=skipped
    elif grep -Fqx "=== RUN   TestLive/$name" "$log"; then
      result=passed
    fi
  fi
  echo "live $name: $result" >>"$GITHUB_STEP_SUMMARY"
  [[ "$result" != FAILED ]]
}

main "$@"
