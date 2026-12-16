#!/usr/bin/env bash
set -euo pipefail

main() {
  check_matrix '' '[]'
  check_matrix postgres '["postgres"]'
  check_matrix $'a\nb\nc\nd\ne\nf\ng\nh' '["a g","b h","c","d","e","f"]'
  if scripts/live-shards.sh matrix <<<'postgres|mysql' 2>/dev/null; then
    fail "accepted a test filter instead of an integration name"
  fi

  work=$(mktemp -d)
  trap 'rm -rf "$work"' EXIT
  setup_runner
  check_run
  echo "PASS: live shards"
}

check_matrix() {
  local input=${1?} want=${2:?} actual
  actual=$(scripts/live-shards.sh matrix <<<"$input")
  [[ "$actual" == "$want" ]] || fail "expected $want, got $actual"
}

setup_runner() {
  mkdir "$work/scripts" "$work/dist"
  cp scripts/live-shards.sh "$work/scripts/"
  cd "$work"
  export GITHUB_STEP_SUMMARY="$work/summary"
  stub_test >dist/live.test
  chmod +x dist/live.test
}

stub_test() {
  cat <<'STUB'
#!/usr/bin/env bash
set -euo pipefail
[[ "$1" == -test.v && "$2" == -test.timeout=20m ]]
name=${3##*^}
name=${name%$}
[[ "$3" == "-test.run=^TestLive$/^$name$" ]]
echo "=== RUN   TestLive/$name"
case "$name" in
  first) for _ in {1..100}; do
      grep -qs 'live second: passed' "$GITHUB_STEP_SUMMARY" && exit 0
      sleep 0.02
    done
    exit 1 ;;
  broken) exit 1 ;;
  sandbox) echo "    --- SKIP: TestLive/sandbox (0.00s)" ;;
esac
STUB
}

check_run() {
  scripts/live-shards.sh run <<<"first second"
  if scripts/live-shards.sh run <<<"broken sandbox last"; then
    fail "shard ignored a failing test"
  fi
  [[ "$(wc -l <summary)" -eq 5 ]] || fail "missing or repeated spec"
  grep -qx 'live broken: FAILED' summary || fail "failure missing from summary"
  grep -qx 'live sandbox: skipped' summary || fail "skip reported as success"
  grep -qx 'live last: passed' summary || fail "stopped after a failure"
}

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

main
