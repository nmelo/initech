#!/usr/bin/env bash
# named-tests.sh: the two steps of .github/workflows/named-tests.yml (ini-58b3).
# A seat runs a few named tests of one package, on any pushed commit, on the
# shared Mac's runners. Never the full-suite green (scripts/cigreen reads
# ci.yml's runs alone).
#
#   check  validates the inputs before any go command runs, and prints the
#          resolved commit (also to $GITHUB_OUTPUT as full=<sha>)
#   run    checks out that commit and runs go test -json on the package with
#          -run "$TESTS", reported by `shardtests named` ($TOOL)
#
# The inputs arrive only as environment variables (SHA, PKG, TESTS, SHORT,
# RACE; run also FULL and TOOL) and are never spliced into a command line: a
# -run value with shell metacharacters reaches go test as one quoted argument
# and does nothing else. A refusal is one ::error:: line and exit 1; it never
# echoes the value it refused.
set -euo pipefail

die() {
  echo "::error::named tests: $*"
  exit 1
}

check() {
  [[ "${SHA:-}" =~ ^[0-9a-f]{7,40}$ ]] || die "sha must be 7 to 40 lowercase hex characters"
  local full
  full=$(git rev-parse --verify --quiet "${SHA}^{commit}") || die "sha does not name a commit in this repository (push it first)"
  [[ "${PKG:-}" =~ ^\./[A-Za-z0-9_./-]*$ ]] || die "package must be a ./path inside the repository"
  [[ "/${PKG}/" != *"/../"* ]] || die "package must not leave the repository with .."
  local dir=${PKG#./}
  dir=${dir%/}
  # The listing is read whole, never piped into a reader that stops early:
  # under pipefail a SIGPIPE in git would read as "no Go files" on any package
  # whose listing overflows the pipe (./internal/tui does).
  local names
  if [[ -z "$dir" ]]; then
    names=$(git ls-tree --name-only "$full") || die "could not list the repository at that commit"
  else
    names=$(git ls-tree --name-only "$full" -- "$dir/") || die "could not list the package at that commit"
  fi
  [[ "$names"$'\n' == *".go"$'\n'* ]] || die "package has no Go files at that commit"
  [[ -n "${TESTS:-}" ]] || die "tests (the -run value) is empty"
  [[ "$TESTS" != *$'\n'* && "$TESTS" != *$'\r'* ]] || die "tests must be one line"
  ((${#TESTS} <= 500)) || die "tests is longer than 500 characters"
  [[ "${SHORT:-}" == true || "${SHORT:-}" == false ]] || die "short must be true or false"
  [[ "${RACE:-}" == true || "${RACE:-}" == false ]] || die "race must be true or false"
  if [[ -n "${GITHUB_OUTPUT:-}" ]]; then
    echo "full=$full" >> "$GITHUB_OUTPUT"
  fi
  echo "named tests: $full $PKG"
}

run() {
  check
  [[ "${FULL:-}" =~ ^[0-9a-f]{40}$ ]] || die "FULL must be the full sha check resolved"
  [[ -x "${TOOL:-}" ]] || die "TOOL must be the built shardtests binary"
  git checkout -q --detach "$FULL"
  local args=(test -count=1 -json) flags=""
  if [[ "$SHORT" == true ]]; then args+=(-short); flags+=" -short"; fi
  if [[ "$RACE" == true ]]; then args+=(-race); flags+=" -race"; fi
  args+=(-run "$TESTS" "$PKG")
  local out
  out=$(mktemp)
  local rc=0
  go "${args[@]}" > "$out" || rc=$?
  local trc=0
  "$TOOL" named -sha "$FULL" -package "$PKG" -flags "${flags# }" -go-exit "$rc" < "$out" || trc=$?
  rm -f "${out:?}"
  return "$trc"
}

# Everything above is a function, so bash has read this whole file before the
# checkout in run can change it under the running shell.
case "${1:-}" in
  check) check; exit $? ;;
  run) run; exit $? ;;
  *) echo "usage: named-tests.sh check|run" >&2; exit 2 ;;
esac
