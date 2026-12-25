# Sourced by tests so the host and worker live only for the caller's lifetime.
app="${work:?start_build required}/KotLetterUITests.app"
mkdir -p "$app/Contents/MacOS" "$app/Contents/Resources"
(cd Transport && go test -c -o "$app/Contents/MacOS/fixture.test" ./mailcore)
"$app/Contents/MacOS/fixture.test" -test.list '^TestUIBridge$' | grep -qx TestUIBridge
cat > "$app/Contents/MacOS/kotletter-mail" <<'WORKER'
#!/bin/sh
export KOTLETTER_UI_TEST=1
exec "$(dirname "$0")/fixture.test" -test.run '^TestUIBridge$'
WORKER
chmod +x "$app/Contents/MacOS/kotletter-mail"
# The UI test host never listens on a real LAN, even with the QR panel open.
(cd Transfer && go build -buildvcs=false -mod=readonly -trimpath -tags=transferfixture -o "$app/Contents/MacOS/kotletter-transfer" ./cmd/kotletter-transfer)
swiftc -D UI_TEST_HOST -parse-as-library -swift-version 5 -target "$(uname -m)-apple-macos14.0" -module-cache-path "$work/swift-cache" Sources/KotLetter/*.swift Tests/UIHost.swift -o "$app/Contents/MacOS/KotLetterUITests"
sed -e 's/ru.kotletter.desktop/ru.kotletter.ui-tests/g' -e 's/>KotLetter</>KotLetterUITests</g' Info.plist > "$app/Contents/Info.plist"
cp -R Resources/*.lproj "$app/Contents/Resources/"
cp Resources/KotLetter.icns ../assets/kotletter.png "$app/Contents/Resources/"
# Optional private sender artwork. Public source builds use the existing initials fallback.
for image in Resources/ozon.png ../assets/github.png ../assets/figma.png ../assets/linear.png ../assets/notion.png; do
  if [ -f "$image" ]; then
    cp "$image" "$app/Contents/Resources/"
  fi
done
codesign --force --deep --sign - "$app"
codesign --verify --strict --deep "$app"
