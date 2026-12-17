#!/bin/sh
# No production mailbox, Keychain entries or server connections.
set -eu
cd "$(dirname "$0")/.."
python3 Tests/check-localization.py
out="$PWD/.build/release-tests"
mkdir -p "$out" "$PWD/.build/cache/swift" "$PWD/.build/cache/go"
export GOCACHE="$PWD/.build/cache/go"
(cd Transport && go vet ./... && go test -count=1 -race -v ./...)
Tests/ui-build.sh
worker="$PWD/.build/KotLetterUITests.app/Contents/MacOS"
cp "$worker/fixture.test" "$worker/kotletter-mail" "$out/"
for suite in GitHubReleaseTests ReleaseTests LocalizationTests ImagePolicyTests StorageCheckTests StartupTests PendingSentTests MailingTests InboxNotificationTests FolderPriority; do
  swiftc -D UI_TEST_HOST -parse-as-library -swift-version 5 -whole-module-optimization -Onone \
    -target "$(uname -m)-apple-macos14.0" -module-cache-path "$PWD/.build/cache/swift" \
    Sources/KotLetter/*.swift "Tests/$suite.swift" -o "$out/$suite"
  "$out/$suite"
done
