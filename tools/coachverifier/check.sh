#!/usr/bin/env bash
# Only local fixtures and the pinned dependency tree. No git fetch or real host.
set -euo pipefail

if [[ $# != 1 ]]; then
    echo "usage: $0 /path/to/tls-attest" >&2
    exit 2
fi

root=$(cd "$(dirname "$0")/../.." && pwd)
attest=$(cd "$1" && pwd)
rev=0226e4047da5d0d1b74b81abab369d9a2cadd8d8
work=$(mktemp -d "${TMPDIR:-/tmp}/coach-check.XXXXXXXX")
trap 'rm -rf "$work"' EXIT

cd "$root"
export GOMAXPROCS=1 GOWORK=off GOPROXY=off GOTOOLCHAIN=local
go test -mod=readonly -p 1 -count=1 ./tools/internal/coachbooking
git -C "$attest" archive "$rev" | tar -xf - -C "$work"
(
    cd tools/internal/coachbooking
    # Only this test binary uses the example.com fixture instead of host.go.
    go test -mod=readonly -p 1 -c -o "$work/coach.test" \
        booking.go policy.go stream.go worker.go booking_test.go policy_test.go stream_test.go pipe_test.go
)
tests="$work/tests/coach_booking"
mkdir -p "$tests"
cp tools/coachverifier/suite.rs "$tests/main.rs"
cp tools/coachverifier/{verifier,verifier_test,fixture,pipe,worker}.rs "$tests/"
cp tools/internal/coachbooking/testdata/calendar.json "$tests/"
# Compile the Rust client's fixed, unsigned synthetic example independently
# of the fresh key, signature and credential in the Go child.
while IFS= read -r field; do
    printf '%s' "$field" | base64 | tr -d '=\n\r' | tr '/+' '_-'
    printf .
done <tools/coachverifier/principal.ndjson >"$tests/fixture-prefix"
cd "$work"
for target in src/bin/coach-verifier tests/coach_worker; do
    mkdir -p "$target"
    cp "$tests/verifier.rs" "$target/main.rs"
    cp "$tests/worker.rs" "$target/"
done
cat >>Cargo.toml <<'EOF'

[[test]]
name = "coach_worker"
path = "tests/coach_worker/main.rs"
harness = false
EOF
copy_binary() {
    local name=$1 dest=$2 path
    path=$(python3 -c 'import json, sys
for obj in map(json.loads, sys.stdin):
    if obj.get("executable") and obj.get("target", {}).get("name") == sys.argv[1]:
        print(obj["executable"])' "$name")
    test -x "$path"
    cp "$path" "$work/$dest"
}
cargo build --locked --offline --jobs 1 --bin coach-verifier --message-format=json-render-diagnostics |
    copy_binary coach-verifier coach-verifier
cargo test --locked --offline --jobs 1 --test coach_worker --no-run --message-format=json-render-diagnostics |
    copy_binary coach_worker coach-verifier-fixture
cargo test --locked --offline --jobs 1 --test coach_booking -- --test-threads=1
