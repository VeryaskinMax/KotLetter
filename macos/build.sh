#!/bin/sh
set -eu
cd "$(dirname "$0")"
python3 Tests/check-localization.py
. Packaging/build-work.sh
start_build
app="$work/KotLetter.app"
mkdir -p "$app/Contents/MacOS" "$app/Contents/Resources"
export MACOSX_DEPLOYMENT_TARGET=14.0
. Packaging/identity.sh
cp Info.plist "$app/Contents/Info.plist"
set --
if [ "$identity" != - ]; then
  pin="$work/VaultPin.swift"
  sh Packaging/vault.sh embed "$app" "$pin"
  plutil -insert KotLetterVaultVersion -string 1 "$app/Contents/Info.plist"
  set -- -D KOTLETTER_VAULT "$pin"
  if [ -e "$config/sparkle.pub" ] || [ -L "$config/sparkle.pub" ]; then
    public_key=$(cat "$config/sparkle.pub")
    . Packaging/sparkle.sh
    configure_sparkle "$public_key"
    embed_sparkle
    set -- "$@" -D KOTLETTER_SPARKLE
  fi
fi
(cd Transport && go build -buildvcs=false -mod=readonly -trimpath -o "$app/Contents/MacOS/kotletter-mail" .)
(cd Transfer && go build -buildvcs=false -mod=readonly -trimpath -o "$app/Contents/MacOS/kotletter-transfer" ./cmd/kotletter-transfer)
swiftc -O -whole-module-optimization -parse-as-library -swift-version 5 -target "$(uname -m)-apple-macos14.0" -module-cache-path "$work/swift-cache" "$@" Sources/KotLetter/*.swift -o "$app/Contents/MacOS/KotLetter"
if [ -n "${KOTLETTER_GOOGLE_CLIENT_ID:-}" ]; then
  plutil -insert KotLetterGoogleClientID -string "$KOTLETTER_GOOGLE_CLIENT_ID" "$app/Contents/Info.plist"
fi
if [ -n "${KOTLETTER_MICROSOFT_CLIENT_ID:-}" ]; then
  plutil -insert KotLetterMicrosoftClientID -string "$KOTLETTER_MICROSOFT_CLIENT_ID" "$app/Contents/Info.plist"
fi
cp -R Resources/*.lproj "$app/Contents/Resources/"
cp Resources/KotLetter.icns ../assets/kotletter.png "$app/Contents/Resources/"
# Optional private sender artwork. Public source builds use the existing initials fallback.
for image in Resources/ozon.png ../assets/github.png ../assets/figma.png ../assets/linear.png ../assets/notion.png; do
  if [ -f "$image" ]; then
    cp "$image" "$app/Contents/Resources/"
  fi
done
cp Resources/ThirdPartyNotices.txt "$app/Contents/Resources/"
if [ -f ../LICENSE ]; then cp ../LICENSE "$app/Contents/Resources/"; fi
sh Packaging/sign-app.sh sign "$app"
python3 Packaging/publish-app.py "$app"
