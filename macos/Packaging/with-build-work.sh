#!/bin/sh
# Run a one-off development task in macos with a disposable directory.
set -eu
cd "$(dirname "$0")/.."
[ "$#" -gt 0 ] || { echo "Usage: $0 command [args...]" >&2; exit 2; }
. Packaging/build-work.sh
start_build
export KOTLETTER_WORK="$work"
"$@"
