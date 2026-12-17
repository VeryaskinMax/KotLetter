#!/bin/sh
# Create local assets only. Upload both files with the corresponding stable GitHub release.
set -eu
cd "$(dirname "$0")/.."
[ "$#" = 1 ] || { echo "Usage: sh Packaging/package-update.sh NEW_OUTPUT_DIRECTORY" >&2; exit 2; }
out=$1
[ ! -e "$out" ] && [ ! -L "$out" ] || { echo "Output already exists" >&2; exit 1; }
. Packaging/build-work.sh
start_build
. Packaging/identity.sh
. Packaging/sparkle.sh
app="$PWD/.build/products.noindex/KotLetter.app"
info="$app/Contents/Info.plist"
[ "$identity" != - ]
sh Packaging/sign-app.sh verify "$app"
key=$(plutil -extract SUPublicEDKey raw "$info")
version=$(plutil -extract CFBundleShortVersionString raw "$info")
build=$(plutil -extract CFBundleVersion raw "$info")
test "$version" = "$(plutil -extract KotLetterVersion raw "$info")"
printf '%s\n' "$version" | grep -Eq '^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$'
printf '%s\n' "$build" | grep -Eq '^[1-9][0-9]*$'
sparkle_tools
test "$key" = "$("$work/bin/generate_keys" --account "$sparkle_account" -p)" || {
  echo "Sparkle signing key does not match this build" >&2
  exit 1
}
sign_update() { "$work/bin/sign_update" --account "$sparkle_account" "$@"; }
name="KotLetter-$version-$(uname -m).zip"
base="https://github.com/VeryaskinMax/KotLetter/releases"
ditto -c -k --keepParent "$app" "$work/$name"
signature=$(sign_update -p "$work/$name")
sign_update --verify "$work/$name" "$signature"
size=$(stat -f %z "$work/$name")
cat > "$work/appcast.xml" <<XML
<?xml version="1.0" encoding="utf-8"?>
<rss version="2.0" xmlns:sparkle="http://www.andymatuschak.org/xml-namespaces/sparkle">
  <channel>
    <title>KotLetter</title>
    <sparkle:bundleIdentifier>ru.kotletter.desktop</sparkle:bundleIdentifier>
    <item>
      <title>KotLetter $version</title>
      <sparkle:version>$build</sparkle:version>
      <sparkle:shortVersionString>$version</sparkle:shortVersionString>
      <sparkle:minimumSystemVersion>14.0</sparkle:minimumSystemVersion>
      <description><![CDATA[<a href="$base/tag/v$version">KotLetter $version · GitHub</a>]]></description>
      <enclosure url="$base/download/v$version/$name" sparkle:edSignature="$signature" length="$size" type="application/octet-stream"/>
    </item>
  </channel>
</rss>
XML
sign_update "$work/appcast.xml"
sign_update --verify "$work/appcast.xml"
mkdir "$out"
cp "$work/$name" "$work/appcast.xml" "$out/"
shasum -a 256 "$out/$name" "$out/appcast.xml"
