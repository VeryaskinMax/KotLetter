#!/bin/sh
# Explicit one-time enrollment. A normal app build may only reuse a verified service.
set -eu
cd "$(dirname "$0")/.."
. Packaging/identity.sh
[ "$identity" != - ] || { echo "Для KotLetterVault нужен сертификат локальной подписи." >&2; exit 1; }
umask 077
cache="$config/Vault-v1-$(uname -m)"
bundle=KotLetterVault.xpc
host=ru.kotletter.desktop
sources="Sources/KotLetter/VaultIPC.swift Sources/KotLetter/VaultStore.swift Sources/Vault/Service.swift"
plist=Sources/Vault/Info.plist

hash_code() {
  hash=$(codesign -dvvv "$1" 2>&1 | sed -n 's/^CDHash=//p')
  [ -n "$hash" ] || exit 1
  echo "$hash"
}

check_vault() {
  test -d "$1" && test ! -L "$1"
  codesign --verify --strict -R="identifier \"$host.KotLetterVault\" and certificate leaf = H\"$identity\"" "$1"
  lipo -verify_arch "$(uname -m)" "$1/Contents/MacOS/KotLetterVault"
  test "$(plutil -extract CFBundleVersion raw "$1/Contents/Info.plist")" = 1
}

compile_vault() {
  out=$1
  shift
  mkdir -p "$out/$bundle/Contents/MacOS"
  sed "s/ru.kotletter.desktop/$host/" "$plist" > "$out/$bundle/Contents/Info.plist"
  write_vault_pin "$out/VaultPin.swift"
  swiftc -D VAULT_SERVICE "$@" -parse-as-library -swift-version 5 -O -whole-module-optimization \
    -target "$(uname -m)-apple-macos14.0" -module-cache-path "$out/swift-cache" \
    $sources "$out/VaultPin.swift" -o "$out/$bundle/Contents/MacOS/KotLetterVault"
  codesign --force --options runtime --timestamp=none --sign "$identity" "$out/$bundle"
  check_vault "$out/$bundle"
}

case "$1" in
  fixture)
    host=ru.kotletter.vault-test
    test -d "$2" && test ! -e "$2/$bundle"
    compile_vault "$2" -D VAULT_TEST ;;
  prepare)
    if [ -e "$cache" ] || [ -L "$cache" ]; then
      echo "KotLetterVault уже подготовлен. Перезапись запрещена." >&2
      exit 1
    fi
    stage=$(mktemp -d "$config/.vault-XXXXXXXX")
    trap 'rm -rf "$stage"' EXIT
    trap 'exit 1' HUP INT TERM
    compile_vault "$stage"
    rm -rf "$stage/swift-cache"
    shasum -a 256 $sources "$plist" > "$stage/sources.sha256"
    hash_code "$stage/$bundle" > "$stage/cdhash"
    mv -n "$stage" "$cache"
    echo "Подготовлен $cache/$bundle" ;;
  embed)
    if [ ! -d "$cache" ] || [ -L "$cache" ]; then
      echo "Нет сохранённого KotLetterVault. Восстановите его из копии. Для первой установки выполните sh Packaging/vault.sh prepare." >&2
      exit 1
    fi
    shasum -a 256 -c "$cache/sources.sha256" || {
      echo "Исходники KotLetterVault изменились. Подготовьте отдельное обновление модуля." >&2
      exit 1
    }
    check_vault "$cache/$bundle"
    test "$(hash_code "$cache/$bundle")" = "$(cat "$cache/cdhash")"
    target="$2/Contents/XPCServices/$bundle"
    mkdir -p "$2/Contents/XPCServices"
    test ! -L "$target"
    ditto "$cache/$bundle" "$target"
    check_vault "$target"
    test "$(hash_code "$target")" = "$(cat "$cache/cdhash")"
    write_vault_pin "$3" ;;
  *) echo "Usage: $0 prepare | embed APP PIN | fixture TEMP_DIR" >&2; exit 2 ;;
esac
