#!/bin/sh
# Create a throwaway copy. Only its dev APK trusts the loopback fixture CA.
# Never install the certificate into the emulator or the host trust store.
set -eu
work=${1:?Pass the temporary directory containing ca.pem}
test -f "$work/ca.pem"
root=$(cd "$(dirname "$0")/../.." && pwd)
project=$(mktemp -d "$work/project.XXXXXXXX")
mkdir -p "$project/macos/Transport/mailcore" "$project/android/app"
cp "$root/macos/Transport/go.mod" "$root/macos/Transport/go.sum" "$project/macos/Transport/"
cp "$root/macos/Transport/mailcore/"*.go "$project/macos/Transport/mailcore/"
cp -R "$root/macos/Transfer" "$project/macos/"
cp -R "$root/android/app/src" "$root/android/app/build.gradle" "$project/android/app/"
sed -i.bak "s/'TRANSFER_FIXTURE', 'false'/'TRANSFER_FIXTURE', 'true'/" "$project/android/app/build.gradle"
cp -R "$root/android/bridge" "$root/android/gradle" "$root/android/gradlew" "$root/android/"*.gradle "$root/android/gradle.properties" "$project/android/"
cp "$work/ca.pem" "$project/android/bridge/"
cat > "$project/android/bridge/fixture_android.go" <<'GO'
package bridge

import (
    "crypto/x509"
    _ "embed"
    "os"
)

//go:embed ca.pem
var fixtureCA []byte

func init() {
    allowTransferFixture = true
    roots := x509.NewCertPool()
    if !roots.AppendCertsFromPEM(fixtureCA) { panic("invalid fixture certificate") }
    if err := os.Setenv("GODEBUG", "x509usefallbackroots=1"); err != nil { panic(err) }
    x509.SetFallbackRoots(roots)
}
GO
(cd "$project/android" && ./gradlew --offline --console=plain :app:assembleDebug)
cp "$project/android/app/build/outputs/apk/debug/app-debug.apk" "$work/fixture.apk"
