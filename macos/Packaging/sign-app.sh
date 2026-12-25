#!/bin/sh
# The Keychain holds the private key. Only the public certificate fingerprint
# lives in the per-user configuration, independent of checkouts and build caches.
set -eu
[ "$#" -eq 2 ] || { echo "Usage: $0 sign|verify KotLetter.app" >&2; exit 2; }
action=$1
app=$2
worker="$app/Contents/MacOS/kotletter-mail"
transfer="$app/Contents/MacOS/kotletter-transfer"
. "$(dirname "$0")/identity.sh"
vault="$app/Contents/XPCServices/KotLetterVault.xpc"

[ "$(/usr/bin/plutil -extract CFBundleIdentifier raw "$app/Contents/Info.plist")" = ru.kotletter.desktop ]
case "$action" in
  sign)
    # Sign inside out. Never re-sign the embedded Vault as part of the outer bundle.
    for target in "$worker" "$transfer" "$app"; do
      /usr/bin/codesign --force --options runtime --timestamp=none --sign "$identity" "$target" || {
        echo "Не удалось подписать KotLetter. Проверьте сертификат и доступ к ключу подписи." >&2
        exit 1
      }
    done ;;
  verify) ;;
  *) exit 2 ;;
esac

/usr/bin/codesign --verify --strict --deep "$app"
if [ "$identity" != - ]; then
  verify_signer() {
    /usr/bin/codesign --verify --strict -R="identifier \"$2\" and certificate leaf = H\"$identity\"" "$1"
  }
  verify_signer "$worker" kotletter-mail
  # Previous releases predate the optional transfer component.
  if [ "$action" = sign ] || [ -e "$transfer" ]; then
    verify_signer "$transfer" kotletter-transfer
  fi
  verify_signer "$app" ru.kotletter.desktop
  if plutil -extract SUPublicEDKey raw "$app/Contents/Info.plist" >/dev/null 2>&1; then
    helper="$app/Contents/Helpers/KotLetterUpdater.app"
    verify_signer "$helper" ru.kotletter.desktop.updater
    verify_signer "$helper/Contents/Frameworks/Sparkle.framework" org.sparkle-project.Sparkle
    for key in SUVerifyUpdateBeforeExtraction SURequireSignedFeed SURequireFeedBundleIdentifier; do
      test "$(plutil -extract "$key" raw "$app/Contents/Info.plist")" = true
    done
  fi
  if [ "$action" = sign ] || [ "$(plutil -extract CFBundleVersion raw "$app/Contents/Info.plist")" -ge 16 ]; then
    verify_signer "$vault" ru.kotletter.desktop.KotLetterVault
    [ "$(plutil -extract KotLetterVaultVersion raw "$app/Contents/Info.plist")" = 1 ]
    lipo -verify_arch "$(uname -m)" "$vault/Contents/MacOS/KotLetterVault"
  fi
fi
