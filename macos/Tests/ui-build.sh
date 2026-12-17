#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
. Packaging/build-work.sh
start_build
. Tests/ui-app.sh
python3 Packaging/publish-app.py "$app"
