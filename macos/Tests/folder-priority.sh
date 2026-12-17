#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
. Packaging/build-work.sh
start_build
. Tests/ui-app.sh
worker="$app/Contents/MacOS"
out="$work/priority"
mkdir -p "$out"
cp "$worker/fixture.test" "$worker/kotletter-mail" "$out/"
swiftc -D UI_TEST_HOST -parse-as-library -swift-version 5 -target "$(uname -m)-apple-macos14.0" \
  -module-cache-path "$work/swift-cache" Sources/KotLetter/*.swift Tests/FolderPriority.swift -o "$out/FolderPriorityTests"
"$out/FolderPriorityTests"
