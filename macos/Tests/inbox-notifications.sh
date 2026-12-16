#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
Tests/ui-build.sh
worker="$PWD/.build/KotLetterUITests.app/Contents/MacOS"
out="$PWD/.build/instant"
mkdir -p "$out"
cp "$worker/fixture.test" "$worker/kotletter-mail" "$out/"
swiftc -D UI_TEST_HOST -parse-as-library -swift-version 5 -target "$(uname -m)-apple-macos14.0" \
  -module-cache-path "$PWD/.build/cache/swift" Sources/KotLetter/*.swift Tests/InboxNotificationTests.swift -o "$out/InboxNotificationTests"
"$out/InboxNotificationTests"
