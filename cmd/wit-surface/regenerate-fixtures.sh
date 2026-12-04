#!/usr/bin/env bash
# Regenerate the import-only test components from WASI release checkouts.
# Requires wasm-tools 1.260.0. Pass the v0.2.12 and v0.3.2 checkouts in order.
set -euo pipefail
if [ "$#" -ne 2 ]; then
    echo "usage: $0 path-to-wasi-v0.2.12 path-to-wasi-v0.3.2" >&2
    exit 2
fi
repo=$(cd -- "$(dirname -- "$0")/../.." && pwd)
tmp=$(mktemp -d "$repo/.wasi-import-fixtures.XXXXXX")
trap 'rm -rf -- "$tmp"' EXIT

build() {
    local checkout=$1 version=$2 preview=$3 http_import=$4
    shift 4
    local wit="$tmp/$version" package
    local middleware_import=""
    mkdir -p "$wit/deps"
    local -a packages=(cli clocks filesystem http random sockets)
    if [ "$preview" = 2 ]; then
        packages+=(io)
    else
        middleware_import="  import wasi:http/handler@$version;"
    fi
    for package in "${packages[@]}"; do
        mkdir -p "$wit/deps/$package"
        cp "$checkout/proposals/$package/wit/"*.wit "$wit/deps/$package/"
    done
    cat > "$wit/surface.wit" <<WIT
package test:wasi-surface;

world all-imports {
  include wasi:cli/imports@$version;
  import wasi:http/$http_import@$version;
$middleware_import
}
WIT
    wasm-tools component embed --features clocks-timezone --world all-imports "$@" "$wit" -o "$wit/surface.core.wasm"
    wasm-tools component new "$wit/surface.core.wasm" -o "$repo/p$preview/testdata/imports-$version.component.wasm"
}

build "$1" 0.2.12 2 outgoing-handler --dummy
build "$2" 0.3.2 3 client --dummy-names legacy --async-callback
