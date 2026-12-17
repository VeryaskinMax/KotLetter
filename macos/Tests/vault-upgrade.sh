#!/bin/sh
# Two signed containers and a separate, noninteractive Keychain namespace.
set -eu
cd "$(dirname "$0")/.."
. Packaging/identity.sh
umask 077
. Packaging/build-work.sh
start_build
echo "Test directory $work"
sh Packaging/vault.sh fixture "$work"
swiftc -D UI_TEST_HOST -D KOTLETTER_VAULT -D VAULT_TEST -parse-as-library -swift-version 5 \
  -target "$(uname -m)-apple-macos14.0" -whole-module-optimization -Onone \
  -module-cache-path "$work/swift-cache" Sources/KotLetter/*.swift \
  "$work/VaultPin.swift" Tests/VaultUpgrade.swift -o "$work/VaultTest"
key=$(uuidgen)
service=Contents/XPCServices/KotLetterVault.xpc
exe=Contents/MacOS/VaultTest
build_host() {
  app="$work/$1.app"
  mkdir -p "$app/Contents/MacOS" "$app/Contents/XPCServices" "$app/Contents/Resources"
  # Bundled clients resolve the expected rejection message from their own resources.
  cp -R Resources/*.lproj "$app/Contents/Resources/"
  cp "$work/VaultTest" "$app/$exe"
  ditto "$work/KotLetterVault.xpc" "$app/$service"
  if [ "$1" = BadService ]; then
    codesign -f -o runtime -s - "$app/$service"
  fi
  info="$app/Contents/Info.plist"
  plutil -create xml1 "$info"
  plutil -insert CFBundleIdentifier -string "$2" "$info"
  plutil -insert CFBundleVersion -string "$3" "$info"
  plutil -insert CFBundlePackageType -string APPL "$info"
  plutil -insert CFBundleExecutable -string VaultTest "$info"
  codesign -f -o runtime --timestamp=none -s "$4" "$app"
  codesign --verify --strict --deep "$app"
}
hash() {
  codesign -dvvv "$1" 2>&1 | sed -n 's/^CDHash=//p'
}
host=ru.kotletter.vault-test
build_host A "$host" 1 "$identity"
build_host B "$host" 2 "$identity"
build_host WrongID "$host.other" 1 "$identity"
build_host WrongSigner "$host" 1 -
build_host BadService "$host" 1 "$identity"
a="$work/A.app"
b="$work/B.app"
test -n "$(hash "$a")" && test -n "$(hash "$b")"
test "$(hash "$a")" != "$(hash "$b")"
test -n "$(hash "$a/$service")"
test "$(hash "$a/$service")" = "$(hash "$b/$service")"
echo "Client A $(hash "$a"), B $(hash "$b"), shared Vault $(hash "$a/$service")"
finish_test() { "$a/$exe" cleanup "$key"; }
"$a/$exe" create "$key"
for candidate in WrongID WrongSigner BadService; do
  echo "Testing $candidate"
  "$work/$candidate.app/$exe" reject "$key"
done
"$b/$exe" verify "$key"
finish_test() { :; }
