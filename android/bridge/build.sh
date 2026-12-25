#!/bin/sh
# Called by Gradle from android/bridge. Never install tools into the user's GOPATH.
set -eu
out=${1:?expected an AAR path}
api=${2:?expected a minimum API level}
export GOWORK=off
export PATH="$JAVA_HOME/bin:$PATH:/opt/homebrew/bin:/usr/local/go/bin"
# gomobile creates a temporary module outside this tree. Use the Go version
# selected by bridge/go.mod there too, including when the system Go is older.
goroot=$(go env GOROOT)
export GOTOOLCHAIN=local
dir=$(dirname "$out")
mkdir -p "$dir"
# gomobile records absolute module replacement paths in libgojni.so even
# with -trimpath. Bind from a disposable tree outside the user's home.
work=$(mktemp -d /tmp/kotletter-bind.XXXXXXXX)
trap 'rm -rf "$work"' EXIT
export PATH="$work:$goroot/bin:$PATH"
go build -mod=readonly -o "$work/" golang.org/x/mobile/cmd/gomobile golang.org/x/mobile/cmd/gobind
mkdir -p "$work/android/bridge" "$work/macos/Transfer" "$work/macos/Transport/mailcore"
cp go.mod go.sum ./*.go "$work/android/bridge/"
cp ../../macos/Transfer/go.mod ../../macos/Transfer/*.go "$work/macos/Transfer/"
cp ../../macos/Transport/go.mod ../../macos/Transport/go.sum "$work/macos/Transport/"
cp ../../macos/Transport/mailcore/*.go "$work/macos/Transport/mailcore/"
(
  cd "$work/android/bridge"
  gomobile bind -target=android/arm64 -androidapi "$api" -trimpath -o "$work/mailcore.aar" .
)
mv "$work/mailcore.aar" "$out"
