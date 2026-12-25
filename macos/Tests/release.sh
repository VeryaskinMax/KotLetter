#!/bin/sh
# No production mailbox, Keychain entries or server connections.
set -eu
cd "$(dirname "$0")/.."
python3 Tests/check-localization.py
python3 Tests/update-notes.py
sh Tests/build-cleanup.sh
. Packaging/build-work.sh
start_build
out="$work/release-tests"
mkdir -p "$out"
(
  cd Transfer
  go vet -mod=readonly ./...
  go test -mod=readonly -count=1 -race ./...
  go test -mod=readonly -count=1 -race -tags transferfixture ./...
)
(
  cd Transport
  go mod verify
  GOBIN="$work/bin" go install golang.org/x/vuln/cmd/govulncheck@v1.11.0
  "$work/bin/govulncheck" ./...
  go vet ./...
  go test -count=1 -race -v ./...
)
. Tests/ui-app.sh
worker="$app/Contents/MacOS"
cp "$worker/fixture.test" "$worker/kotletter-mail" "$out/"
for suite in SecurityTests GitHubReleaseTests ReleaseTests LocalizationTests ImagePolicyTests StorageCheckTests StartupTests AttachmentStoreTests AttachmentMigrationTests PendingSentTests MailingTests InboxNotificationTests FolderPriority SearchTests AndroidTransferTests; do
  swiftc -D UI_TEST_HOST -parse-as-library -swift-version 5 -whole-module-optimization -Onone \
    -target "$(uname -m)-apple-macos14.0" -module-cache-path "$work/swift-cache" \
    Sources/KotLetter/*.swift "Tests/$suite.swift" -o "$out/$suite"
  "$out/$suite"
done
