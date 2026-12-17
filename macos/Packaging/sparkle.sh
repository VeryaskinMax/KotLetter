# Sourced by build and release scripts inside a disposable build directory.
sparkle_account=ru.kotletter.desktop.sparkle
sparkle_tools() {
  archive=${KOTLETTER_SPARKLE_ARCHIVE:-"$work/Sparkle.tar.xz"}
  if [ -z "${KOTLETTER_SPARKLE_ARCHIVE:-}" ]; then
    curl --fail --silent --show-error --location --proto '=https' --retry 2 --max-time 120 \
      https://github.com/sparkle-project/Sparkle/releases/download/2.11.0/Sparkle-2.11.0.tar.xz -o "$archive"
  fi
  expected=34940e60a4f8a0b1c3bcbb8a6ecc15a0708b55d0b667e9a3bfc732df354bb89e
  [ "$(shasum -a 256 < "$archive" | cut -d' ' -f1)" = "$expected" ] || {
    echo "Sparkle 2.11.0 SHA-256 mismatch" >&2
    exit 1
  }
  tar -xf "$archive" -C "$work" ./bin ./Sparkle.framework ./LICENSE
}

embed_sparkle() {
  sparkle_tools
  helper="$app/Contents/Helpers/KotLetterUpdater.app"
  contents="$helper/Contents"
  mkdir -p "$contents/MacOS" "$contents/Frameworks" "$contents/Resources"
  cp "$work/LICENSE" "$contents/Resources/Sparkle-LICENSE.txt"
  cp Sources/Updater/Info.plist "$contents/Info.plist"
  cp Resources/KotLetter.icns "$contents/Resources/"
  swiftc -O -parse-as-library -swift-version 5 -target "$(uname -m)-apple-macos14.0" \
    -module-cache-path "$work/swift-cache" -F "$work" -framework Sparkle \
    -Xlinker -rpath -Xlinker @executable_path/../Frameworks \
    Sources/KotLetter/StableVersion.swift Sources/Updater/Updater.swift -o "$contents/MacOS/KotLetterUpdater"
  mv "$work/Sparkle.framework" "$contents/Frameworks/"
  framework="$contents/Frameworks/Sparkle.framework"
  for target in "$framework/Versions/B/XPCServices/"*.xpc "$framework/Versions/B/Updater.app" \
                "$framework/Versions/B/Autoupdate" "$framework"; do
    codesign -f --options runtime --timestamp=none --sign "$identity" "$target"
  done
  codesign -f --options runtime --timestamp=none --sign "$identity" \
    --entitlements Sources/Updater/Updater.entitlements "$helper"
}

configure_sparkle() {
  info="$app/Contents/Info.plist"
  python3 - "$info" "$1" <<'PY'
import base64, plistlib, sys
path, key = sys.argv[1:]
if len(base64.b64decode(key, validate=True)) != 32:
    sys.exit("Invalid Sparkle public key")
with open(path, "rb") as f:
    info = plistlib.load(f)
info.update(SUPublicEDKey=key, SUEnableAutomaticChecks=False, SUAutomaticallyUpdate=False,
            SUVerifyUpdateBeforeExtraction=True, SURequireSignedFeed=True,
            SURequireFeedBundleIdentifier=True, SUAllowsKeyRotationBeforeExtraction=False,
            SUFeedURL="https://github.com/VeryaskinMax/KotLetter/releases/latest/download/appcast.xml")
with open(path, "wb") as f:
    plistlib.dump(info, f)
PY
}
