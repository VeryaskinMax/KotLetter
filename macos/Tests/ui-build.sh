#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
app="$PWD/.build/KotLetterUITests.app"
mkdir -p "$app/Contents/MacOS" "$app/Contents/Resources"
export GOCACHE="$PWD/.build/cache/go"
(cd Transport && go test -c -o "$app/Contents/MacOS/fixture.test" .)
cat > "$app/Contents/MacOS/kotletter-mail" <<'WORKER'
#!/bin/sh
export KOTLETTER_UI_TEST=1
exec "$(dirname "$0")/fixture.test" -test.run '^TestUIBridge$'
WORKER
chmod +x "$app/Contents/MacOS/kotletter-mail"
swiftc -D UI_TEST_HOST -parse-as-library -swift-version 5 -target "$(uname -m)-apple-macos14.0" -module-cache-path "$PWD/.build/cache/swift" Sources/KotLetter/*.swift Tests/UIHost.swift -o "$app/Contents/MacOS/KotLetterUITests"
sed -e 's/ru.kotletter.desktop/ru.kotletter.ui-tests/g' -e 's/>KotLetter</>KotLetterUITests</g' Info.plist > "$app/Contents/Info.plist"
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
codesign --force --deep --sign - "$app"
