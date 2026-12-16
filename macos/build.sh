#!/bin/sh
set -eu
cd "$(dirname "$0")"
python3 Tests/check-localization.py
app="$PWD/.build/KotLetter.app"
mkdir -p "$app/Contents/MacOS" "$app/Contents/Resources" "$PWD/.build/cache/go" "$PWD/.build/cache/swift"
export MACOSX_DEPLOYMENT_TARGET=14.0
export GOCACHE="$PWD/.build/cache/go"
. Packaging/identity.sh
cp Info.plist "$app/Contents/Info.plist"
set --
if [ "$identity" != - ]; then
  pin="$PWD/.build/VaultPin.swift"
  sh Packaging/vault.sh embed "$app" "$pin"
  plutil -insert KotLetterVaultVersion -string 1 "$app/Contents/Info.plist"
  set -- -D KOTLETTER_VAULT "$pin"
elif [ -e "$app/Contents/XPCServices" ]; then
  echo "В каталоге сборки остался подписанный KotLetterVault. Проверьте конфигурацию подписи." >&2
  exit 1
fi
(cd Transport && go build -buildvcs=false -mod=readonly -trimpath -o "$app/Contents/MacOS/kotletter-mail" .)
swiftc -O -whole-module-optimization -parse-as-library -swift-version 5 -target "$(uname -m)-apple-macos14.0" -module-cache-path "$PWD/.build/cache/swift" "$@" Sources/KotLetter/*.swift -o "$app/Contents/MacOS/KotLetter"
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
  elif [ -e "$app/Contents/Resources/${image##*/}" ]; then
    echo "Stale sender artwork in $app. Use a clean build directory." >&2
    exit 1
  fi
done
cp Resources/ThirdPartyNotices.txt "$app/Contents/Resources/"
if [ -f ../LICENSE ]; then cp ../LICENSE "$app/Contents/Resources/"; fi
sh Packaging/sign-app.sh sign "$app"
echo "$app"
