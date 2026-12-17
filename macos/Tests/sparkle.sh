#!/bin/sh
# Test the last signed build. Never launch the mail client or read any mail credentials.
set -eu
cd "$(dirname "$0")/.."
. Packaging/identity.sh
. Packaging/build-work.sh
start_build
app="$PWD/.build/products.noindex/KotLetter.app"
helper="$app/Contents/Helpers/KotLetterUpdater.app"
sh Packaging/sign-app.sh verify "$app"
test "$(plutil -extract SUPublicEDKey raw "$app/Contents/Info.plist")" = "$(cat "$config/sparkle.pub")"
for target in "$app" "$app/Contents/MacOS/kotletter-mail" "$app/Contents/XPCServices/KotLetterVault.xpc" "$helper"; do
  codesign -d --entitlements - "$target" > "$work/entitlements" 2>/dev/null
  if grep -q 'com.apple.security.cs.disable-library-validation' "$work/entitlements"; then
    test "$target" = "$helper"
  else
    test "$target" != "$helper"
  fi
done
write_vault_pin "$work/VaultPin.swift"
swiftc -D KOTLETTER_VAULT -parse-as-library -swift-version 5 -module-cache-path "$work/swift-cache" \
  Sources/KotLetter/UpdaterSignature.swift Sources/KotLetter/VaultIPC.swift "$work/VaultPin.swift" \
  Tests/SparkleSignatureTests.swift -o "$work/SignatureTests"
"$work/SignatureTests" "$app" "$work"
current=$(plutil -extract CFBundleShortVersionString raw "$app/Contents/Info.plist")
for invalid in "$current" 0.0.0 "1.2.3/.."; do
  result=0
  "$helper/Contents/MacOS/KotLetterUpdater" "$invalid" || result=$?
  test "$result" = 1
done
echo "PASS updater loads, blocks invalid/current/older versions and keeps library validation on the mail processes"
