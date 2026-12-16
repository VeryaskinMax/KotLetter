#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
. Packaging/identity.sh
umask 077
mkdir -p .build/cache/swift
work=$(mktemp -d "$PWD/.build/diagnostic-window-XXXXXXXX")
echo "Test directory $work"
sh Packaging/vault.sh fixture "$work"
app="$work/DiagnosticWindow.app"
mkdir -p "$app/Contents/MacOS" "$app/Contents/XPCServices"
ditto "$work/KotLetterVault.xpc" "$app/Contents/XPCServices/KotLetterVault.xpc"
swiftc -D UI_TEST_HOST -D KOTLETTER_VAULT -D VAULT_TEST -parse-as-library -swift-version 5 \
  -target "$(uname -m)-apple-macos14.0" -whole-module-optimization -O \
  -module-cache-path "$PWD/.build/cache/swift" Sources/KotLetter/DiagnosticServices.swift \
  Sources/KotLetter/VaultIPC.swift "$work/VaultPin.swift" Tests/DiagnosticWindow.swift \
  -o "$app/Contents/MacOS/DiagnosticWindow"
info="$app/Contents/Info.plist"
plutil -create xml1 "$info"
plutil -insert CFBundleIdentifier -string ru.kotletter.vault-test "$info"
plutil -insert CFBundleVersion -string 1 "$info"
plutil -insert CFBundlePackageType -string APPL "$info"
plutil -insert CFBundleExecutable -string DiagnosticWindow "$info"
codesign -f -o runtime --timestamp=none -s "$identity" "$app"
codesign --verify --strict --deep "$app"
open -gj -n -W "$app"
cat "$work/result"
grep -q '^PASS' "$work/result"
