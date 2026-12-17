#!/bin/sh
# Exercise the real staging and publication logic without signing or opening any app.
set -eu
cd "$(dirname "$0")/.."
. Packaging/build-work.sh
start_build
src=$PWD
mkdir "$work/sandbox"
cd "$work/sandbox"
mkdir -p .build/work.noindex/job.other .build/signing
touch .build/work.noindex/job.other/busy .build/signing/keep .build/release.dmg

run_job() {
  sh -eu -c '
    . "$1/Packaging/build-work.sh"
    start_build
    app="$work/KotLetter.app"
    mkdir -p "$app/Contents/MacOS"
    cp "$1/Info.plist" "$app/Contents/Info.plist"
    echo "$2" > "$app/Contents/MacOS/KotLetter"
    touch "$GOCACHE/item" "$work/VaultPin.swift"
    case "$2" in
      fail) exit 23 ;;
      interrupt) kill -TERM "$$" ;;
      hook) finish_test() { touch "$PWD/hook-ran"; }; exit 24 ;;
    esac
    python3 "$1/Packaging/publish-app.py" "$app" >/dev/null
  ' sh "$src" "$1"
}

check_clean() {
  test "$(ls -A .build/work.noindex)" = job.other
  test -f .build/work.noindex/job.other/busy
  test -f .build/signing/keep
  test -f .build/release.dmg
}
target=.build/products.noindex/KotLetter.app
run_job first
check_clean
for failure in fail interrupt hook; do
  code=0
  run_job "$failure" || code=$?
  case "$failure" in
    fail) test "$code" = 23 ;;
    interrupt) test "$code" = 143 ;;
    hook) test "$code" = 24; test -f hook-ran ;;
  esac
  check_clean
  test "$(cat "$target/Contents/MacOS/KotLetter")" = first
done
run_job second
check_clean
test "$(cat "$target/Contents/MacOS/KotLetter")" = second
test "$(ls -A .build/products.noindex)" = KotLetter.app
mv "$target" original
ln -s "$PWD/original" "$target"
if run_job third 2>/dev/null; then exit 1; fi
test -L "$target"
test "$(cat original/Contents/MacOS/KotLetter)" = second
check_clean
scratch=$("$src/Packaging/with-build-work.sh" sh -eu -c '
  mkdir "$KOTLETTER_WORK/replace.bundle"
  echo "$KOTLETTER_WORK"
')
test -n "$scratch"
test ! -e "$scratch"
echo "PASS build cleanup, cancellation, isolation and atomic replacement"
