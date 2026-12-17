#!/bin/sh
# Usage: ./package-dmg.sh /path/to/KotLetter.app /path/to/KotLetter.dmg
# Requires a logged-in macOS desktop and permission to automate Finder.
set -eu
[ "$#" = 2 ] || { echo "Usage: $0 KotLetter.app output.dmg" >&2; exit 2; }
src=$(cd "$(dirname "$0")" && pwd)
app=$(cd "$1" && pwd)
out=$(cd "$(dirname "$2")" && pwd)/$(basename "$2")
volume=/Volumes/KotLetter
if [ -e "$volume" ] || [ -L "$volume" ]; then
  echo "Уже существует $volume. Извлеките предыдущий образ KotLetter." >&2
  exit 1
fi
if [ -e "$out" ] || [ -L "$out" ]; then
  echo "Выходной файл уже существует: $out" >&2
  exit 1
fi
info=$app/Contents/Info.plist
[ "$(plutil -extract CFBundleIdentifier raw "$info")" = ru.kotletter.desktop ]
version=$(plutil -extract KotLetterVersion raw "$info" 2>/dev/null || plutil -extract CFBundleShortVersionString raw "$info")
sh "$src/Packaging/sign-app.sh" verify "$app"
for target in KotLetter kotletter-mail; do
  lipo -verify_arch arm64 "$app/Contents/MacOS/$target"
done

# Finder embeds the path of the writable DMG in the background bookmark.
# Keep that path independent of the developer's home and checkout.
work=$(mktemp -d /private/tmp/KotLetter-dmg.XXXXXXXX)
mounted=no
detach() {
  for attempt in 1 2 3 4 5; do
    if hdiutil detach -quiet "$volume"; then
      mounted=no
      return 0
    fi
    sleep 1
  done
  return 1
}
cleanup() {
  if [ "$mounted" = yes ] && ! detach; then
    echo "Не удалось отключить образ. Файлы оставлены в $work" >&2
    return 1
  fi
  rm -rf "$work"
}
trap cleanup EXIT
trap 'exit 1' INT TERM HUP

swift -module-cache-path "$work/swift-cache" "$src/Packaging/Background.swift" "$version" "$work"
tiffutil -cathidpicheck "$work/paper-1.tiff" "$work/paper-2.tiff" -out "$work/paper.tiff"
mb=$(du -sm "$app" | cut -f 1)
hdiutil create -size "$((mb + 64))m" -fs HFS+ -volname KotLetter "$work/writable.dmg"
hdiutil attach -nobrowse -noautoopen -mountpoint "$volume" "$work/writable.dmg"
mounted=yes
touch "$volume/.metadata_never_index"
mkdir "$volume/.background"
cp "$work/paper.tiff" "$volume/.background/"
ditto --noqtn "$app" "$volume/KotLetter.app"
ln -s /Applications "$volume/Applications"
sh "$src/Packaging/sign-app.sh" verify "$volume/KotLetter.app"
osascript "$src/Packaging/Finder.applescript"
for n in 1 2 3 4 5 6 7 8 9 10; do
  [ -s "$volume/.DS_Store" ] && break
  sleep 1
done
[ -s "$volume/.DS_Store" ] || { echo "Finder не сохранил компоновку." >&2; exit 1; }
cp "$app/Contents/Resources/KotLetter.icns" "$volume/.VolumeIcon.icns"
SetFile -a C "$volume"
test -s "$volume/.VolumeIcon.icns"
GetFileInfo -a "$volume" | grep -q C
detach
hdiutil convert -quiet "$work/writable.dmg" -format UDZO -imagekey zlib-level=9 -o "$work/package.dmg"
. "$src/Packaging/identity.sh"
if [ "$identity" != - ]; then
  codesign --timestamp=none --sign "$identity" --identifier ru.kotletter.desktop.diskimage "$work/package.dmg"
  codesign --verify --strict -R="identifier \"ru.kotletter.desktop.diskimage\" and certificate leaf = H\"$identity\"" "$work/package.dmg"
fi
hdiutil verify -quiet "$work/package.dmg"
cp -n "$work/package.dmg" "$out"
cmp "$work/package.dmg" "$out"
shasum -a 256 "$out"
