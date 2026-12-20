#!/usr/bin/env bash
# Fetch and build the last public Darkbloom coordinator as a local test fixture.
#
# The source is fetched into .ref/ (ignored by git) at a pinned commit and is
# never copied into this repository. It is run only on loopback, by the devnet
# tests, as an interoperability research fixture.
set -euo pipefail

PIN="dccc9ee0333393e70e79f189f02284f0f2767d3e"
UPSTREAM="https://github.com/Layr-Labs/d-inference.git"

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
src="$root/.ref/public-coordinator"
bin="$root/.ref/bin/coordinator"

if [ ! -d "$src/.git" ]; then
  mkdir -p "$src"
  git -C "$src" init -q
  git -C "$src" remote add origin "$UPSTREAM"
  git -C "$src" config core.sparseCheckout true
  git -C "$src" config extensions.partialClone origin
  git -C "$src" config remote.origin.promisor true
  git -C "$src" config remote.origin.partialclonefilter blob:none
  # Everything except the large trees the coordinator build does not need.
  printf '%s\n' '/*' '!/landing/' '!/console-ui/' '!/admin-ui/' '!/papers/' \
    '!/output/' '!/status/' '!/automations/' '!/docs/reports/' '!/libs/' \
    '!/fixtures/' > "$src/.git/info/sparse-checkout"
fi

have="$(git -C "$src" rev-parse -q --verify HEAD 2>/dev/null || true)"
if [ "$have" != "$PIN" ]; then
  git -C "$src" fetch -q --depth 1 --filter=blob:none origin "$PIN"
  git -C "$src" checkout -q FETCH_HEAD
fi

got="$(git -C "$src" rev-parse HEAD)"
if [ "$got" != "$PIN" ]; then
  echo "fetch-coordinator: expected $PIN, have $got" >&2
  exit 1
fi

mkdir -p "$(dirname "$bin")"
(cd "$src" && go build -o "$bin" ./coordinator/cmd/coordinator)
echo "coordinator $PIN built at $bin"
